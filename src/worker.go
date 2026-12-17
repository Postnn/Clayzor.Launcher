package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func nonce() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

type launchSpec struct {
	ID, Revision, Key, Configuration string
	Build                            bool
	Port                             int
	Ports                            map[string]int
	Binary                           BuildInfo
}
type record struct {
	ID      string            `json:"id"`
	Project string            `json:"project"`
	Host    identity          `json:"host"`
	Child   identity          `json:"child"`
	Port    int               `json:"port"`
	Key     string            `json:"key"`
	Build   bool              `json:"build"`
	Binary  BuildInfo         `json:"binary"`
	URLs    map[string]string `json:"urls"`
	Exit    *int              `json:"exit,omitempty"`
	Error   string            `json:"error,omitempty"`
}

func (r record) job() string { return "Local\\Clayzor.Run." + r.Key }
func (r record) owned(project string) bool {
	if r.Exit != nil || !strings.EqualFold(r.Project, project) || !r.Host.live() || !r.Child.live() {
		return false
	}
	if !r.Build && !r.Child.appImage(project) {
		return false
	}
	return inJob(r.job(), r.Host) && inJob(r.job(), r.Child)
}
func fileFor(build bool) string {
	if build {
		return "build"
	}
	return "run"
}
func (s launchSpec) urls(c *Config, a App) (map[string]string, error) {
	result := map[string]string{}
	for _, b := range a.Bindings {
		target := c.find(b.App)
		if target == nil {
			return nil, fmt.Errorf("неизвестное приложение %s", b.App)
		}
		port := target.Port
		if p, ok := s.Ports[lower(target.ID)]; ok {
			port = p
		}
		if target.ID == a.ID {
			port = s.Port
		}
		if port < 1 || port > 65535 || port == 9081 || port == c.Server.Port {
			return nil, fmt.Errorf("неверный порт URI %s", b.Key)
		}
		result[b.Key] = fmt.Sprintf("http://localhost:%d%s", port, b.Path)
	}
	return result, nil
}
func checkPort(c *Config, a App, port int) error {
	if port < 1 || port > 65535 || port == c.Server.Port {
		return fmt.Errorf("недопустимый порт %d", port)
	}
	if strings.EqualFold(appName(a.Project), "Clayzor.App.Web.Styles") && port != 5040 {
		return fmt.Errorf("Styles поддерживает только порт 5040")
	}
	for _, p := range c.Ports.Reserved {
		if p == port {
			return fmt.Errorf("порт %d зарезервирован", p)
		}
	}
	for _, b := range c.Apps {
		if b.Port == port && b.ID != a.ID {
			return fmt.Errorf("порт %d зарегистрирован для %s", port, b.ID)
		}
	}
	return nil
}

// Служебный процесс переживает закрытие CLI и HTTP-сервера. Никаких команд из JSON.
func worker(root string) error {
	var spec launchSpec
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 65536)).Decode(&spec); err != nil {
		return err
	}
	if b, err := hex.DecodeString(spec.Key); err != nil || len(b) != 16 {
		return fmt.Errorf("неверный ключ запуска")
	}
	snap := (&Store{path: registry(root)}).reload()
	if snap.Config == nil || snap.Revision != spec.Revision {
		return fmt.Errorf("реестр изменился")
	}
	a := snap.Config.find(spec.ID)
	if a == nil {
		return fmt.Errorf("приложение не зарегистрировано")
	}
	project, err := projectFile(root, *a)
	if err != nil {
		return err
	}
	if spec.Configuration != "Debug" && spec.Configuration != "Release" {
		return fmt.Errorf("неверный режим")
	}
	if err = checkPort(snap.Config, *a, spec.Port); err != nil {
		return err
	}
	dir := appDir(root, a.ID)
	base := filepath.Join(dir, fileFor(spec.Build))
	stop := filepath.Join(dir, spec.Key+".stop")
	host, err := identify(os.Getpid())
	if err != nil {
		return err
	}
	r := record{ID: a.ID, Project: project, Host: host, Key: spec.Key, Port: spec.Port, Binary: spec.Binary, Build: spec.Build}
	log := &journal{path: base + ".log"}
	defer log.flush()
	finish := func(code int, msg string) error {
		r.Exit = &code
		r.Error = msg
		fmt.Fprintf(log, "\nЗавершение, код %d. %s\n", code, msg)
		return writeJSON(base+".json", r)
	}
	// Дескриптор остаётся за этим процессом до выхода. При его закрытии Windows
	// удаляет исключительно дочерние процессы данного запуска.
	if _, err = containHost(r.job()); err != nil {
		return finish(-1, err.Error())
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	var cmd *exec.Cmd
	if spec.Build {
		out := filepath.Join(filepath.Dir(project), "bin", "Launcher", spec.Configuration, spec.Key)
		for _, sub := range []string{"bin", "obj", filepath.Join("bin", "Launcher"), filepath.Join("bin", "Launcher", spec.Configuration)} {
			if err := checkSegments(filepath.Dir(project), sub); err != nil && !os.IsNotExist(err) {
				return finish(-1, err.Error())
			}
		}
		cmd = exec.Command("dotnet", "build", project, "-c", spec.Configuration, "-o", out, "--nologo", "--disable-build-servers", "-p:NuGetAudit=false", "-v:minimal")
		cmd.Env = append(os.Environ(), "MSBUILDDISABLENODEREUSE=1")
		r.Binary.Binary = filepath.Join("Launcher", spec.Configuration, spec.Key, appName(project)+".exe")
	} else {
		exe, err := spec.Binary.path(project)
		if err != nil {
			return finish(-1, err.Error())
		}
		if hash, err := binaryHash(exe); err != nil || hash != spec.Binary.BinaryHash {
			return finish(-1, "артефакт изменён")
		}
		if !freePort(spec.Port) {
			return finish(-1, "порт уже занят")
		}
		r.URLs, err = spec.urls(snap.Config, *a)
		if err != nil {
			return finish(-1, err.Error())
		}
		cmd = exec.Command(exe, "--urls", fmt.Sprintf("http://localhost:%d", spec.Port))
		cmd.Env, err = environment(project, *a, spec.Port, r.URLs)
		if err != nil {
			return finish(-1, err.Error())
		}
	}
	cmd.Dir = filepath.Dir(project)
	cmd.Stdout = log
	cmd.Stderr = log
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	fmt.Fprintf(log, "%s · %s · %s\n", r.ID, spec.Configuration, fileFor(spec.Build))
	if err = cmd.Start(); err != nil {
		return finish(-1, err.Error())
	}
	r.Child, err = identify(cmd.Process.Pid)
	if err != nil {
		return finish(-1, err.Error())
	}
	if !r.owned(project) {
		return finish(-1, "не подтверждена принадлежность процесса")
	}
	if err = writeJSON(base+".json", r); err != nil {
		return err
	}
	log.flush()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(220 * time.Millisecond)
	defer tick.Stop()
	var deadline time.Time
	for {
		select {
		case err := <-done:
			if err != nil {
				return finish(cmd.ProcessState.ExitCode(), err.Error())
			}
			return finish(0, "")
		case <-tick.C:
			log.flush()
			if !deadline.IsZero() {
				if time.Now().After(deadline) {
					return finish(-1, "Истёк срок штатной остановки. Закрыто собственное задание Windows.")
				}
				continue
			}
			if _, err := os.Stat(stop); err == nil {
				os.Remove(stop)
				if !r.owned(project) {
					continue
				}
				if notifyConsole(r.job(), r.Child) {
					fmt.Fprintln(log, "Отправлен сигнал штатной остановки")
				} else {
					fmt.Fprintln(log, "Нет изолированной консоли для штатной остановки")
				}
				deadline = time.Now().Add(5 * time.Second)
			}
		}
	}
}
