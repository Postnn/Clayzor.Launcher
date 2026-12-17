package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type freshness struct {
	checked time.Time
	hash    string
}
type Manager struct {
	cache map[string]freshness
	root  string
	store *Store
	exe   string
	build sync.Mutex
	mu    sync.Mutex
	busy  map[string]string
}

func manager(root, exe string, store *Store) *Manager {
	return &Manager{cache: map[string]freshness{}, root: root, exe: exe, store: store, busy: map[string]string{}}
}
func (m *Manager) read(id string, build bool) (record, error) {
	var r record
	err := readJSON(filepath.Join(appDir(m.root, id), fileFor(build)+".json"), &r)
	return r, err
}
func (m *Manager) stop(r record) error {
	if !ident.MatchString(r.ID) || !r.owned(r.Project) {
		return fmt.Errorf("принадлежность процесса не подтверждена")
	}
	if b, err := hex.DecodeString(r.Key); err != nil || len(b) != 16 {
		return fmt.Errorf("неверный ключ запуска")
	}
	if err := atomicWrite(filepath.Join(appDir(m.root, r.ID), r.Key+".stop"), nil); err != nil {
		return err
	}
	until := time.Now().Add(10 * time.Second)
	for time.Now().Before(until) {
		if !r.Host.live() && !r.Child.live() {
			if !r.Build && !freePort(r.Port) {
				return fmt.Errorf("порт %d остался занят", r.Port)
			}
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("процесс не остановлен за 10 секунд")
}

func (m *Manager) spawn(ctx context.Context, s launchSpec) (record, error) {
	s.Key = nonce()
	payload, err := json.Marshal(s)
	if err != nil {
		return record{}, err
	}
	cmd := exec.Command(m.exe, "--root", m.root, "__host")
	cmd.Dir = m.root
	cmd.Stdin = bytes.NewReader(payload)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x10, HideWindow: true}
	if err = cmd.Start(); err != nil {
		return record{}, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var r record
	for {
		fresh, readErr := m.read(s.ID, s.Build)
		if readErr == nil && fresh.Key == s.Key && fresh.Host.PID == cmd.Process.Pid {
			r = fresh
			if r.Exit != nil {
				if s.Build && *r.Exit == 0 {
					return r, nil
				}
				return r, fmt.Errorf("%s: код %d, %s. Проверьте журнал %s", s.ID, *r.Exit, r.Error, fileFor(s.Build))
			}
			if !s.Build && r.owned(r.Project) {
				return r, nil
			}
		}
		select {
		case <-done:
			if final, e := m.read(s.ID, s.Build); e == nil && final.Key == s.Key && final.Exit != nil {
				if s.Build && *final.Exit == 0 {
					return final, nil
				}
				return final, fmt.Errorf("%s: %s. См. журнал %s", s.ID, final.Error, fileFor(s.Build))
			}
			return r, fmt.Errorf("%s: служебный процесс завершился до запуска", s.ID)
		case <-ctx.Done():
			if r.Key == s.Key && r.owned(r.Project) {
				if err := m.stop(r); err != nil {
					return r, err
				}
			} else {
				// Запрос остановки относится только к уникальному ключу этого запуска.
				stop := filepath.Join(appDir(m.root, s.ID), s.Key+".stop")
				if err := atomicWrite(stop, nil); err != nil {
					return r, err
				}
				// Отмена может опередить первую публикацию PID. Не освобождаем
				// слот сборки, пока процесс-владелец задания не завершится.
				select {
				case <-done:
					_ = os.Remove(stop)
				case <-time.After(12 * time.Second):
					return r, fmt.Errorf("ожидание остановки %s превысило 12 секунд", s.ID)
				}
			}
			return r, ctx.Err()
		case <-tick.C:
		}
	}
}
func (m *Manager) artifact(ctx context.Context, project string, s launchSpec, build bool) (BuildInfo, error) {
	path := filepath.Join(appDir(m.root, s.ID), "last-"+s.Configuration+".json")
	b := BuildInfo{Configuration: s.Configuration}
	if build {
		m.build.Lock()
		defer m.build.Unlock()
		if err := ctx.Err(); err != nil {
			return b, err
		}
		hash, err := fingerprint(m.root, project, s.Configuration)
		if err != nil {
			return b, err
		}
		b.Fingerprint = hash
		m.mu.Lock()
		delete(m.cache, project+s.Configuration)
		m.mu.Unlock()
		s.Binary = b
		s.Build = true
		result, err := m.spawn(ctx, s)
		if err != nil {
			return b, err
		}
		b = result.Binary
		exe, err := b.path(project)
		if err != nil {
			return b, err
		}
		b.BinaryHash, err = binaryHash(exe)
		if err != nil {
			return b, err
		}
		post, err := fingerprint(m.root, project, s.Configuration)
		if err != nil || post != hash {
			return b, fmt.Errorf("исходники изменились во время сборки, повторите")
		}
		return b, writeJSON(path, b)
	}
	if err := readJSON(path, &b); err != nil {
		if !os.IsNotExist(err) {
			return b, err
		}
		b.Binary = filepath.Join(s.Configuration, "net10.0", appName(project)+".exe")
		exe, err := b.path(project)
		if err != nil {
			return b, err
		}
		b.BinaryHash, err = binaryHash(exe)
		return b, err
	}
	if b.Configuration != s.Configuration {
		return b, fmt.Errorf("неверная конфигурация сборки")
	}
	file, err := b.path(project)
	if err != nil {
		return b, err
	}
	if hash, err := binaryHash(file); err != nil || hash != b.BinaryHash {
		return b, fmt.Errorf("файл сборки изменён. Выполните сборку")
	}
	return b, nil
}

type Request struct {
	Action        string `json:"action"`
	ID            string `json:"id"`
	Port          int    `json:"port,omitempty"`
	Configuration string `json:"configuration,omitempty"`
	Build         bool   `json:"build"`
}

func (m *Manager) operate(ctx context.Context, req Request) (record, error) {
	if !ident.MatchString(req.ID) || !filepath.IsLocal(req.ID) {
		return record{}, fmt.Errorf("неверный ID")
	}
	previous, _ := m.read(req.ID, false)
	if previous.owned(previous.Project) && strings.EqualFold(previous.ID, req.ID) && inside(filepath.Join(m.root, "src"), previous.Project) {
		if req.Action == "stop" {
			m.mu.Lock()
			key := lower(req.ID)
			if m.busy[key] != "" {
				m.mu.Unlock()
				return record{}, fmt.Errorf("дождитесь текущей операции")
			}
			m.busy[key] = "stop"
			m.mu.Unlock()
			defer func() { m.mu.Lock(); delete(m.busy, key); m.mu.Unlock() }()
			return previous, m.stop(previous)
		}
	}
	snap := m.store.reload()
	if snap.Error != "" {
		return record{}, fmt.Errorf("%s", snap.Error)
	}
	app := snap.Config.find(req.ID)
	if app == nil {
		return record{}, fmt.Errorf("нет приложения %q", req.ID)
	}
	a := *app
	switch req.Action {
	case "start", "restart", "stop", "build":
	default:
		return record{}, fmt.Errorf("неизвестное действие")
	}
	project, err := projectFile(m.root, a)
	if err != nil {
		return record{}, err
	}
	if previous.owned(previous.Project) && !strings.EqualFold(previous.Project, project) {
		return record{}, fmt.Errorf("под этим ID остаётся запущенным другой проект. Сначала остановите его")
	}
	port := req.Port
	if port == 0 {
		port = a.Port
	}
	if err = checkPort(snap.Config, a, port); err != nil {
		return record{}, err
	}
	cfg := req.Configuration
	if cfg == "" {
		cfg = a.Configuration
	}
	if cfg == "" {
		cfg = "Debug"
	}
	if cfg != "Debug" && cfg != "Release" {
		return record{}, fmt.Errorf("неизвестная конфигурация")
	}
	key := lower(a.ID)
	pkey := fmt.Sprintf(":%d", port)
	m.mu.Lock()
	if m.busy[key] != "" || m.busy[pkey] != "" {
		m.mu.Unlock()
		return record{}, fmt.Errorf("для %s или порта %d уже выполняется операция", a.ID, port)
	}
	m.busy[key] = req.Action
	m.busy[pkey] = req.Action
	m.mu.Unlock()
	defer func() { m.mu.Lock(); delete(m.busy, key); delete(m.busy, pkey); m.mu.Unlock() }()
	current, _ := m.read(a.ID, false)
	own := current.owned(project)
	if req.Action == "stop" {
		if !own {
			return record{}, fmt.Errorf("нет подтверждённого собственного процесса %s", a.ID)
		}
		return current, m.stop(current)
	}
	if own && req.Action == "start" {
		if port != current.Port {
			return current, fmt.Errorf("приложение уже запущено на %d", current.Port)
		}
		return current, ready(ctx, a, current)
	}
	if prior, e := m.read(a.ID, true); e == nil && prior.owned(project) {
		return record{}, fmt.Errorf("сборка %s уже выполняется", a.ID)
	}
	if req.Action != "build" {
		procs, err := processes()
		if err != nil {
			return record{}, err
		}
		skip := 0
		if own {
			skip = current.Child.PID
		}
		for _, other := range detect(procs, project, skip) {
			if own && inJob(current.job(), other) {
				continue
			}
			return record{}, fmt.Errorf("%s уже запущен вне Launcher, PID %d", a.ID, other.PID)
		}
		if (!own || port != current.Port) && !freePort(port) {
			return record{}, fmt.Errorf("порт %d занят", port)
		}
	}
	overrides := map[string]int{}
	for _, dep := range snap.Config.Apps {
		r, _ := m.read(dep.ID, false)
		if r.Host.PID > 0 && r.owned(filepath.Join(m.root, dep.Project)) {
			overrides[lower(dep.ID)] = r.Port
		}
	}
	s := launchSpec{ID: a.ID, Port: port, Configuration: cfg, Revision: snap.Revision, Ports: overrides}
	b, err := m.artifact(ctx, project, s, req.Build || req.Action == "build")
	if err != nil {
		return record{}, err
	}
	s.Binary = b
	if req.Action == "build" {
		return record{ID: a.ID, Build: true, Binary: b}, nil
	}
	if _, err = environment(project, a, port, nil); err != nil {
		return record{}, err
	}
	if err = ctx.Err(); err != nil {
		return record{}, err
	}
	if fresh := m.store.reload(); fresh.Error != "" || fresh.Revision != s.Revision {
		return record{}, fmt.Errorf("конфигурация изменилась во время сборки")
	}
	if own {
		if err = m.stop(current); err != nil {
			return record{}, err
		}
	}
	r, err := m.spawn(ctx, s)
	if err != nil {
		return r, err
	}
	if err = ready(ctx, a, r); err != nil {
		if r.owned(project) {
			if stopErr := m.stop(r); stopErr != nil {
				return r, fmt.Errorf("%v; %w", err, stopErr)
			}
		}
		return r, err
	}
	return r, nil
}
func ready(ctx context.Context, a App, r record) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	url := fmt.Sprintf("http://localhost:%d%s", r.Port, a.ReadyPath)
	for {
		if !r.Child.live() {
			return fmt.Errorf("приложение завершилось до готовности")
		}
		ports, err := listeners()
		if err != nil {
			return err
		}
		if len(ports[r.Port]) > 0 {
			if !ports.owner(r.Port, r.Child.PID) {
				return fmt.Errorf("не подтверждён владелец порта %d", r.Port)
			}
			req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
			if err != nil {
				return err
			}
			res, err := client.Do(req)
			if err == nil {
				res.Body.Close()
				if res.StatusCode >= 200 && res.StatusCode < 300 || res.StatusCode == 401 && strings.Contains(lower(res.Header.Get("WWW-Authenticate")), "negotiate") {
					return nil
				}
				if res.StatusCode < 500 {
					return fmt.Errorf("проверка готовности %s: HTTP %d", a.ID, res.StatusCode)
				}
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("ожидание %s: %w", url, ctx.Err())
		case <-time.After(230 * time.Millisecond):
		}
	}
}
