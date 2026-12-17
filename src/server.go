package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type endpoint struct {
	Host identity `json:"host"`
	Root string   `json:"root"`
	Port int      `json:"port"`
}

func endpointPath(root string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(appDir(root, "session"))), "dispatcher.json")
}
func (ep endpoint) address() string { return fmt.Sprintf("localhost:%d", ep.Port) }
func (ep endpoint) url() string     { return "http://" + ep.address() + "/" }
func (ep endpoint) valid(root, exe string) bool {
	if ep.Root != root || !strings.EqualFold(ep.Host.Image, exe) || !ep.Host.live() || ep.Port <= 0 || ep.Port > 65535 {
		return false
	}
	ports, err := listeners()
	return err == nil && ports.owner(ep.Port, ep.Host.PID)
}

type command struct {
	Text string `json:"text,omitempty"`
	FormCall
	IDs []string `json:"ids,omitempty"`
	Request
	Timeout  int             `json:"timeout,omitempty"`
	Tail     int             `json:"tail,omitempty"`
	Kind     string          `json:"kind,omitempty"`
	Revision string          `json:"revision,omitempty"`
	Data     json.RawMessage `json:"data,omitempty"`
}
type dispatcher struct {
	tray   atomic.Bool
	ep     endpoint
	host   string
	mgr    *Manager
	key    string
	cancel context.CancelFunc
	mu     sync.Mutex
	tasks  map[string]context.CancelFunc
}

func (d *dispatcher) execute(ctx context.Context, c command) (any, error) {
	s := d.mgr.store
	if c.Revision != "" && c.Action != "save" && c.Action != "validate" {
		fresh := s.reload()
		if fresh.Error != "" || fresh.Revision != c.Revision {
			return nil, fmt.Errorf("конфигурация изменилась. Проверьте проект и повторите команду")
		}
	}
	switch c.Action {
	case "preferences", "set-preferences":
		return d.preferences(c)
	case "desktop", "ide", "folder", "autostart":
		return d.desktop(c)
	case "preview", "open":
		return d.form(ctx, c)
	case "request-close":
		return d.requestExternal(ctx, c)
	case "status":
		return d.mgr.statuses()
	case "diagnose":
		return d.mgr.diagnose(ctx, c.ID)
	case "scan":
		snap := s.snapshot()
		if snap.Config == nil {
			return nil, fmt.Errorf("%s", snap.Error)
		}
		return scan(d.mgr.root, snap.Config), nil
	case "config":
		return s.snapshot(), nil
	case "list":
		snap := s.snapshot()
		if snap.Config == nil {
			return nil, fmt.Errorf("%s", snap.Error)
		}
		return snap.Config.Apps, nil
	case "reload":
		return s.reload(), nil
	case "candidate":
		snap := s.snapshot()
		if snap.Config == nil || snap.Error != "" {
			return nil, fmt.Errorf("сначала исправьте реестр")
		}
		port, err := snap.Config.nextPort()
		if err != nil {
			return nil, err
		}
		return map[string]int{"port": port}, nil
	case "validate", "save":
		if c.Text != "" {
			c.Data = []byte(c.Text + "\n")
		}
		if c.Action == "validate" {
			snap := s.reload()
			if snap.Error != "" || snap.Revision != c.Revision {
				return nil, fmt.Errorf("конфликт версий launcher.json. Перечитайте реестр")
			}
			if _, err := parseConfig(c.Data); err != nil {
				return nil, err
			}
			return map[string]bool{"valid": true}, nil
		}
		if err := s.save(c.Revision, c.Data); err != nil {
			return nil, err
		}
		return s.snapshot(), nil
	case "logs":
		if !ident.MatchString(c.ID) {
			return nil, fmt.Errorf("неверный ID")
		}
		if c.Kind == "" {
			c.Kind = "run"
		}
		if c.Kind != "build" && c.Kind != "run" {
			return nil, fmt.Errorf("неизвестный журнал")
		}
		if c.Tail == 0 {
			c.Tail = 100
		}
		if c.Tail < 1 || c.Tail > 2000 {
			return nil, fmt.Errorf("запросите от 1 до 2000 строк")
		}
		path := filepath.Join(appDir(d.mgr.root, c.ID), c.Kind+".log")
		b, err := readShared(path)
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		if err != nil {
			return nil, err
		}
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(lines) > c.Tail {
			lines = lines[len(lines)-c.Tail:]
		}
		return lines, nil
	case "shutdown":
		d.mu.Lock()
		defer d.mu.Unlock()
		if len(d.tasks) > 0 {
			return nil, fmt.Errorf("дождитесь завершения операций или отмените их")
		}
		d.cancel()
		return map[string]bool{"shutdown": true}, nil
	case "cancel":
		d.mu.Lock()
		defer d.mu.Unlock()
		fn := d.tasks[lower(c.ID)]
		if fn == nil {
			return nil, fmt.Errorf("нет активной операции")
		}
		fn()
		return map[string]string{"cancel": c.ID}, nil
	case "start", "restart", "stop", "build", "start-group", "stop-group":
		if c.Timeout == 0 {
			c.Timeout = 300
		}
		if c.Timeout < 1 || c.Timeout > 1800 {
			return nil, fmt.Errorf("тайм-аут от 1 до 1800 секунд")
		}
		if !ident.MatchString(c.ID) {
			return nil, fmt.Errorf("неверный ID")
		}
		key := lower(c.ID)
		d.mu.Lock()
		if d.tasks[key] != nil {
			d.mu.Unlock()
			return nil, fmt.Errorf("уже выполняется операция для %s", c.ID)
		}
		timed, cancel := context.WithTimeout(ctx, time.Duration(c.Timeout)*time.Second)
		d.tasks[key] = cancel
		d.mu.Unlock()
		defer func() { cancel(); d.mu.Lock(); delete(d.tasks, key); d.mu.Unlock() }()
		if c.Action == "start-group" || c.Action == "stop-group" {
			return d.mgr.batch(timed, c)
		}
		if c.Action == "start" || c.Action == "restart" {
			plan, err := d.mgr.batch(timed, c)
			if err != nil {
				return nil, err
			}
			if plan.Failures > 0 {
				for _, step := range plan.Steps {
					if step.Error != "" {
						return nil, fmt.Errorf("%s: %s", step.ID, step.Error)
					}
				}
			}
			return plan.Steps[len(plan.Steps)-1], nil
		}
		r, err := d.mgr.operate(timed, c.Request)
		if err != nil {
			return nil, err
		}
		return map[string]any{"action": c.Action, "id": r.ID, "pid": r.Child.PID, "port": r.Port, "configuration": r.Binary.Configuration}, nil
	}
	return nil, fmt.Errorf("неизвестная команда")
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, code int, err string) {
	reply(w, code, map[string]string{"error": err})
}
func (d *dispatcher) handler() http.Handler {
	files, _ := fs.Sub(web, "web")
	static := http.FileServer(http.FS(files))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; object-src 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "strict-origin")
		origin := r.Header.Get("Origin")
		if r.Host != d.host || origin != "" && origin != "http://"+d.host {
			fail(w, 403, "Недопустимый адрес")
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Method != "GET" && r.Method != "HEAD" {
				fail(w, 405, "Метод недоступен")
				return
			}
			static.ServeHTTP(w, r)
			return
		}
		site := r.Header.Get("Sec-Fetch-Site")
		if site != "" && site != "same-origin" || r.URL.RawQuery != "" || r.Header.Get("X-Clayzor-Client") != "launcher" {
			fail(w, 403, "Недопустимый источник")
			return
		}
		if r.URL.Path == "/api/session" && r.Method == "GET" {
			if err := localUser(r.RemoteAddr, d.ep.Port); err != nil {
				fail(w, 403, "Не подтверждён пользователь Windows")
				return
			}
			reply(w, 200, map[string]any{"key": d.key, "pid": d.ep.Host.PID, "version": version, "port": d.ep.Port})
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Clayzor-Session")), []byte(d.key)) != 1 {
			fail(w, 403, "Недействительный сеанс")
			return
		}
		if r.URL.Path == "/api/revision" && r.Method == "GET" {
			s := d.mgr.store.snapshot()
			reply(w, 200, map[string]any{"revision": s.Revision, "error": s.Error})
			return
		}
		if r.URL.Path != "/api/command" || r.Method != "POST" {
			fail(w, 405, "Метод недоступен")
			return
		}
		if origin != "http://"+d.host || r.Header.Get("Content-Type") != "application/json" {
			fail(w, 403, "Требуется исходное окно Launcher")
			return
		}
		if err := localUser(r.RemoteAddr, d.ep.Port); err != nil {
			fail(w, 403, "Не подтверждён пользователь Windows")
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFile+65536))
		if err != nil {
			fail(w, 413, "Запрос слишком велик")
			return
		}
		if uniqueJSON(json.NewDecoder(bytes.NewReader(b)), 0) != nil {
			fail(w, 400, "Повтор или ошибка в JSON")
			return
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		var c command
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
			fail(w, 400, "Некорректная команда")
			return
		}
		result, err := d.execute(r.Context(), c)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		reply(w, 200, result)
	})
}

func serve(root, exe string, port int) error {
	path := endpointPath(root)
	return withWriter(path+".server", func() error {
		store := &Store{path: registry(root)}
		snap := store.reload()
		if port == 0 {
			port = 5099
			if snap.Config != nil {
				port = snap.Config.Server.Port
			}
		}
		if port < 1 || port > 65535 || port == 9081 {
			return fmt.Errorf("недопустимый порт Launcher")
		}
		if snap.Config != nil {
			for _, a := range snap.Config.Apps {
				if a.Port == port {
					return fmt.Errorf("порт зарегистрирован для %s", a.ID)
				}
			}
			for _, p := range snap.Config.Ports.Reserved {
				if p == port {
					return fmt.Errorf("порт зарезервирован")
				}
			}
		}
		listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return fmt.Errorf("порт %d занят или недоступен", port)
		}
		defer listener.Close()
		six, err := net.Listen("tcp6", fmt.Sprintf("[::1]:%d", port))
		if err != nil {
			return fmt.Errorf("порт %d недоступен на IPv6", port)
		}
		defer six.Close()
		return runServer(store, root, exe, fmt.Sprintf("localhost:%d", port), true, listener, six)
	})
}

func runServer(store *Store, root, exe, host string, publish bool, ls ...net.Listener) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id, err := identify(os.Getpid())
	if err != nil {
		return err
	}
	d := dispatcher{ep: endpoint{id, root, ls[0].Addr().(*net.TCPAddr).Port}, host: host, mgr: manager(root, exe, store), key: nonce() + nonce(), cancel: cancel, tasks: map[string]context.CancelFunc{}}
	go store.watch(ctx)
	server := &http.Server{Handler: d.handler(), ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 12 * time.Second, WriteTimeout: 1820 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	defer server.Close()
	if publish {
		path := endpointPath(root)
		if err := writeJSON(path, d.ep); err != nil {
			return err
		}
		defer os.Remove(path)
		if os.Getenv("CLAY_LAUNCHER_TEST_NO_TRAY") != "1" {
			done := make(chan struct{})
			go d.trayLoop(ctx, done)
			defer func() {
				cancel()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
				}
			}()
		}
	}
	results := make(chan error, len(ls))
	for _, l := range ls {
		go func() { results <- server.Serve(l) }()
	}
	select {
	case <-ctx.Done():
		drain, stop := context.WithTimeout(context.Background(), 4*time.Second)
		defer stop()
		return server.Shutdown(drain)
	case err := <-results:
		return err
	}
}
func serveListener(l net.Listener, host, root string, launch bool) error {
	st := &Store{path: registry(root)}
	st.reload()
	return runServer(st, root, os.Args[0], host, false, l)
}
