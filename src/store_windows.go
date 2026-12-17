package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

func registry(root string) string {
	return filepath.Join(root, "tools", "Clayzor.Launcher", "launcher.json")
}
func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

const maxFile = 4 << 20

func readShared(path string) ([]byte, error) {
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(ptr, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "открытие", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if len(b) > maxFile {
		return nil, fmt.Errorf("размер файла превышает %d байт", maxFile)
	}
	return b, err
}

type Snapshot struct {
	Config   *Config `json:"config"`
	Revision string  `json:"revision"`
	Error    string  `json:"error,omitempty"`
}
type Store struct {
	path    string
	mu      sync.RWMutex
	current Snapshot
}

func (s *Store) snapshot() Snapshot { s.mu.RLock(); defer s.mu.RUnlock(); return s.current }
func (s *Store) reload() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := readShared(s.path)
	if err == nil {
		rev := digest(b)
		if rev == s.current.Revision {
			s.current.Error = ""
			return s.current
		}
		var c *Config
		c, err = parseConfig(b)
		if err == nil {
			s.current = Snapshot{Config: c, Revision: rev}
			return s.current
		}
	}
	s.current.Error = fmt.Sprintf("%s: %v", s.path, err)
	return s.current
}

// Два одинаковых снимка подряд отличают завершённое сохранение от серии быстрых записей.
func (s *Store) watch(ctx context.Context) {
	ticker := time.NewTicker(230 * time.Millisecond)
	defer ticker.Stop()
	prev := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b, err := readShared(s.path)
			tag := digest(b)
			if err != nil {
				tag = err.Error()
			}
			snap := s.snapshot()
			if tag == prev && (tag != snap.Revision || snap.Error != "") {
				s.reload()
			}
			prev = tag
		}
	}
}

var kernel = syscall.NewLazyDLL("kernel32.dll")
var createMutex = kernel.NewProc("CreateMutexW")
var releaseMutex = kernel.NewProc("ReleaseMutex")
var replaceFile = kernel.NewProc("MoveFileExW")

// Мьютекс принадлежит потоку Windows. Файл реестра остаётся доступен редактору.
func withWriter(path string, fn func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	name, _ := syscall.UTF16PtrFromString("Local\\Clayzor.Config." + digest([]byte(lower(path))))
	h, _, e := createMutex.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return e
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	result, err := syscall.WaitForSingleObject(syscall.Handle(h), 5000)
	if err != nil {
		return err
	}
	if result != 0 && result != 0x80 {
		return fmt.Errorf("реестр занят другим писателем")
	}
	defer releaseMutex.Call(h)
	return fn()
}
func replaceJSON(path, base string, data []byte) error {
	if len(data) > maxFile {
		return fmt.Errorf("слишком большой файл")
	}
	if _, err := parseConfig(data); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".registry-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	old, err := readShared(path)
	if err != nil {
		return err
	}
	if digest(old) != base {
		return fmt.Errorf("конфликт версий launcher.json. Перечитайте файл и сравните изменения")
	}
	src, _ := syscall.UTF16PtrFromString(name)
	dst, _ := syscall.UTF16PtrFromString(path)
	ok, _, e := replaceFile.Call(uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), 9)
	if ok == 0 {
		return e
	}
	return nil
}
func (s *Store) save(base string, data []byte) error {
	return withWriter(s.path, func() error {
		old := s.reload()
		if old.Error != "" || old.Revision != base {
			return fmt.Errorf("конфликт версий launcher.json. Перечитайте реестр")
		}
		next, err := parseConfig(data)
		if err != nil {
			return err
		}
		root := filepath.Clean(filepath.Join(filepath.Dir(s.path), "..", ".."))
		for _, app := range next.Apps {
			prev := old.Config.find(app.ID)
			if prev == nil || prev.Project != app.Project {
				if _, err := projectFile(root, app); err != nil {
					return err
				}
			}
			if (prev == nil || prev.Port != app.Port) && !freePort(app.Port) {
				return fmt.Errorf("порт %d занят, выберите другой", app.Port)
			}
		}
		if err := replaceJSON(s.path, base, data); err != nil {
			return err
		}
		snap := s.reload()
		if snap.Error != "" || snap.Revision != digest(data) {
			return fmt.Errorf("проверьте состояние файла после внешнего изменения")
		}
		return nil
	})
}

func freePort(p int) bool {
	if p < 1 || p > 65535 {
		return false
	}
	a, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", p))
	if err != nil {
		return false
	}
	defer a.Close()
	b, err := net.Listen("tcp6", fmt.Sprintf("[::1]:%d", p))
	if err != nil {
		return false
	}
	b.Close()
	return true
}
func (c *Config) nextPort() (int, error) {
	used := map[int]bool{c.Server.Port: true, 9081: true}
	for _, p := range c.Ports.Reserved {
		used[p] = true
	}
	for _, a := range c.Apps {
		used[a.Port] = true
	}
	for p := c.Ports.First; p <= c.Ports.Last; p++ {
		if !used[p] && freePort(p) {
			return p, nil
		}
	}
	return 0, fmt.Errorf("свободных портов в диапазоне %d–%d нет", c.Ports.First, c.Ports.Last)
}
func register(root string, a App) (App, error) {
	if _, err := projectFile(root, a); err != nil {
		return App{}, err
	}
	path := registry(root)
	err := withWriter(path, func() error {
		old, err := readShared(path)
		if err != nil {
			return err
		}
		cfg, err := parseConfig(old)
		if err != nil {
			return err
		}
		if prev := cfg.find(a.ID); prev != nil {
			if strings.EqualFold(prev.Project, a.Project) && prev.Title == a.Title {
				a = *prev
				return nil
			}
			return fmt.Errorf("приложение %s уже зарегистрировано", a.ID)
		}
		a.Port, err = cfg.nextPort()
		if err != nil {
			return err
		}
		cfg.Apps = append(cfg.Apps, a)
		if err = cfg.validate(); err != nil {
			return err
		}
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return err
		}
		return replaceJSON(path, digest(old), append(data, '\n'))
	})
	return a, err
}
