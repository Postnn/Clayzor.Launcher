package main

import (
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

type Status struct {
	Instances []Instance `json:"instances,omitempty"`
	Source    string     `json:"source,omitempty"`
	Directory string     `json:"directory,omitempty"`
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	State     string     `json:"state"`
	PID       int        `json:"pid,omitempty"`
	Started   string     `json:"started,omitempty"`
	Port      int        `json:"port"`
	Actual    int        `json:"actual,omitempty"`
	Owned     bool       `json:"owned"`
	Build     string     `json:"configuration,omitempty"`
	Fresh     string     `json:"freshness,omitempty"`
	Note      string     `json:"note,omitempty"`
	Busy      string     `json:"busy,omitempty"`
}

var processInfo = syscall.NewLazyDLL("ntdll.dll").NewProc("NtQueryInformationProcess")

// Для внешних dotnet учитываем только абсолютный путь DLL или --project.
// Не сохраняем командные строки и не используем их как подтверждение владения.
func dotnetTarget(id identity) string {
	if !strings.EqualFold(filepath.Base(id.Image), "dotnet.exe") {
		return ""
	}
	h, err := syscall.OpenProcess(0x1000, false, uint32(id.PID))
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)
	current, err := identityOf(h, id.PID)
	if err != nil || current != id {
		return ""
	}
	buf := make([]byte, 65536+32)
	var n uint32
	rc, _, _ := processInfo.Call(uintptr(h), 60, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)))
	if rc != 0 || n < 16 {
		return ""
	}
	length := int(binary.LittleEndian.Uint16(buf))
	offset := int(binary.LittleEndian.Uint64(buf[8:])) - int(uintptr(unsafe.Pointer(&buf[0])))
	if length == 0 || length%2 != 0 || offset < 16 || offset+length+2 > len(buf) {
		return ""
	}
	var argc int32
	argv, err := syscall.CommandLineToArgv((*uint16)(unsafe.Pointer(&buf[offset])), &argc)
	if err != nil {
		return ""
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(argv)))
	if argc < 2 || argc > 8192 {
		return ""
	}
	arg := func(i int) string { return syscall.UTF16ToString(argv[i][:]) }
	target := arg(1)
	if target == "run" {
		for i := 2; i+1 < int(argc); i++ {
			if arg(i) == "--project" {
				target = arg(i + 1)
				break
			}
		}
	} else if target == "exec" && argc > 2 {
		target = arg(2)
	}
	if !filepath.IsAbs(target) {
		return ""
	}
	return filepath.Clean(target)
}
func detect(procs map[int]syscall.ProcessEntry32, project string, skip int) []identity {
	var out []identity
	for pid, p := range procs {
		if pid == skip {
			continue
		}
		exe := syscall.UTF16ToString(p.ExeFile[:])
		if !strings.EqualFold(exe, appName(project)+".exe") && !strings.EqualFold(exe, "dotnet.exe") {
			continue
		}
		id, err := identify(pid)
		if err != nil {
			continue
		}
		if id.appImage(project) {
			out = append(out, id)
			continue
		}
		target := dotnetTarget(id)
		if target != "" && (strings.EqualFold(target, project) || strings.EqualFold(target, filepath.Dir(project)) ||
			(strings.EqualFold(filepath.Base(target), appName(project)+".dll") && inside(filepath.Join(filepath.Dir(project), "bin"), target))) {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out
}

func (m *Manager) cachedHash(project, configuration string) string {
	key := project + configuration
	m.mu.Lock()
	last, ok := m.cache[key]
	m.mu.Unlock()
	if ok && time.Since(last.checked) < 4*time.Second {
		return last.hash
	}
	value, _ := fingerprint(m.root, project, configuration)
	m.mu.Lock()
	m.cache[key] = freshness{time.Now(), value}
	m.mu.Unlock()
	return value
}
func (m *Manager) statuses() ([]Status, error) {
	snap := m.store.snapshot()
	if snap.Config == nil {
		return nil, fmt.Errorf("%s", snap.Error)
	}
	procs, err := processes()
	if err != nil {
		return nil, err
	}
	ports, err := listeners()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	busy := maps.Clone(m.busy)
	m.mu.Unlock()
	var rows []Status
	overrides := map[string]int{}
	runs := map[string]record{}
	for _, a := range snap.Config.Apps {
		r, _ := m.read(a.ID, false)
		if r.Host.PID > 0 && r.owned(filepath.Join(m.root, a.Project)) {
			overrides[lower(a.ID)] = r.Port
			runs[a.ID] = r
		}
	}
	for _, a := range snap.Config.Apps {
		s := Status{ID: a.ID, Title: a.Title, State: "stopped", Port: a.Port, Busy: busy[lower(a.ID)]}
		project, err := projectFile(m.root, a)
		run, own := runs[a.ID]
		s.Instances = additionalInstances(m.root, a, ports, procs, run.Child.PID)
		switch {
		case own:
			s.State = "starting"
			s.Owned = true
			s.PID = run.Child.PID
			s.Started = run.Child.started()
			s.Actual = run.Port
			s.Build = run.Binary.Configuration
			s.Fresh = "unknown"
			if ports.owner(run.Port, s.PID) {
				s.State = "running"
			}
			if run.Binary.Fingerprint != "" && err == nil {
				if hash := m.cachedHash(project, s.Build); hash != "" {
					if hash != run.Binary.Fingerprint {
						s.Fresh = "stale"
					} else {
						s.Fresh = "current"
					}
				}
			}
			urls, _ := (launchSpec{Ports: overrides, Port: run.Port}).urls(snap.Config, a)
			if !maps.Equal(urls, run.URLs) || a.Port != s.Actual {
				s.Note = "Фактические настройки отличаются от реестра"
			}
		case len(s.Instances) > 0:
			inst := s.Instances[0]
			s.State = "external"
			s.Fresh = "unknown"
			s.PID = inst.PID
			s.Actual = inst.Port
			s.Started = inst.Started
			s.Source = inst.Source
			s.Directory = inst.Directory
		case err != nil:
			s.State = "missing"
			s.Note = err.Error()
		default:
			candidates := detect(procs, project, 0)
			if len(candidates) > 0 {
				s.State = "external"
				s.Fresh = "unknown"
				for _, id := range candidates {
					if s.PID == 0 {
						s.PID = id.PID
						s.Started = id.started()
					}
					for p := range ports {
						if ports.owner(p, id.PID) && (s.Actual == 0 || p == a.Port || s.Actual != a.Port && p < s.Actual) {
							s.PID = id.PID
							s.Started = id.started()
							s.Actual = p
						}
					}
				}
			} else if ls := ports[a.Port]; len(ls) > 0 {
				s.State = "occupied"
				s.PID = ls[0].PID
				s.Note = "Порт занят другим процессом"
			} else if prev, e := m.read(a.ID, false); e == nil && prev.Exit != nil && *prev.Exit != 0 {
				s.State = "error"
				s.Note = prev.Error
			}
		}
		if b, e := m.read(a.ID, true); e == nil && b.Host.Created >= run.Host.Created {
			if b.owned(project) {
				s.Busy = "build"
			} else if b.Exit != nil && *b.Exit != 0 {
				s.Note = "Последняя сборка завершилась с ошибкой"
				if s.State == "stopped" {
					s.State = "error"
				}
			}
		}
		rows = append(rows, s)
	}
	// Снятые с регистрации запуски не перестают существовать при обновлении дерева.
	dirs, _ := os.ReadDir(filepath.Dir(appDir(m.root, "registry")))
	for _, d := range dirs {
		if !d.IsDir() || !ident.MatchString(d.Name()) {
			continue
		}
		if _, exists := overrides[lower(d.Name())]; exists {
			continue
		}
		r, err := m.read(d.Name(), false)
		if err != nil || !strings.EqualFold(r.ID, d.Name()) || !inside(filepath.Join(m.root, "src"), r.Project) || !r.owned(r.Project) {
			continue
		}
		rows = append(rows, Status{ID: r.ID, Title: r.ID, State: "detached", Owned: true, PID: r.Child.PID, Actual: r.Port, Started: r.Child.started(), Note: "Регистрация удалена или путь изменён"})
	}
	return rows, nil
}
