package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// Дополнительные каталоги используются только для распознавания слушателей.
// Они не участвуют в выборе проекта, сборке или остановке.
type Instance struct {
	PID       int    `json:"pid"`
	Port      int    `json:"port"`
	Started   string `json:"started"`
	Directory string `json:"directory"`
	Source    string `json:"source"`
}

func instanceDir(root, raw string) (string, error) {
	path := filepath.FromSlash(strings.TrimSpace(raw))
	for _, name := range []string{"TEMP", "LOCALAPPDATA"} {
		prefix := "%" + name + "%\\"
		if strings.HasPrefix(strings.ToUpper(path), prefix) {
			base := os.Getenv(name)
			if !filepath.IsAbs(base) {
				return "", fmt.Errorf("нет каталога %s", name)
			}
			path = filepath.Join(base, path[len(prefix):])
			break
		}
	}
	if path == "" || strings.ContainsAny(path, "%*?\"\r\n\x00") || strings.HasPrefix(path, "\\") || strings.Contains(path[len(filepath.VolumeName(path)):], ":") {
		return "", fmt.Errorf("ожидается локальная папка проекта или сборки")
	}
	if !filepath.IsAbs(path) {
		if filepath.VolumeName(path) != "" {
			return "", fmt.Errorf("неполный путь")
		}
		path = filepath.Join(root, path)
	}
	path = filepath.Clean(path)
	if filepath.Dir(path) == path || strings.HasPrefix(path, "\\\\") {
		return "", fmt.Errorf("укажите каталог приложения")
	}
	return path, nil
}
func validateDirs(a App) error {
	seen := map[string]bool{}
	for _, raw := range a.InstanceDirs {
		path, err := instanceDir("C:\\Clayzor", raw)
		if err != nil {
			return fmt.Errorf("%s.instanceDirs: %w", a.ID, err)
		}
		if seen[lower(path)] {
			return fmt.Errorf("%s.instanceDirs: повтор папки %s", a.ID, raw)
		}
		seen[lower(path)] = true
	}
	return nil
}
func regular(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func matchInstance(root string, a App, target string) (string, string) {
	name := appName(a.Project)
	file := filepath.Base(target)
	if !filepath.IsAbs(target) || strings.HasPrefix(target, "\\\\") || (!strings.EqualFold(file, name+".dll") && !strings.EqualFold(file, name+".exe")) {
		return "", ""
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil || !regular(real) || !strings.EqualFold(file, filepath.Base(real)) {
		return "", ""
	}
	dir := filepath.Dir(real)
	if !regular(filepath.Join(dir, name+".runtimeconfig.json")) || !regular(filepath.Join(dir, name+".dll")) {
		return "", ""
	}
	main := filepath.Dir(filepath.Join(root, a.Project))
	if inside(filepath.Join(main, "bin"), real) {
		return "project", dir
	}
	// Распознаём стандартную структуру src/<project>/bin в других копиях Clayzor.
	for p := dir; filepath.Dir(p) != p; p = filepath.Dir(p) {
		if !strings.EqualFold(filepath.Base(p), "bin") {
			continue
		}
		other := filepath.Dir(p)
		base := filepath.Dir(filepath.Dir(other))
		if strings.EqualFold(filepath.Join(base, a.Project), filepath.Join(other, name+".csproj")) && regular(filepath.Join(base, "Clayzor.sln")) && regular(filepath.Join(base, a.Project)) {
			return "worktree", dir
		}
	}
	for _, raw := range a.InstanceDirs {
		p, err := instanceDir(root, raw)
		if err != nil {
			continue
		}
		if strings.EqualFold(p, dir) {
			return "output", dir
		}
		if inside(filepath.Join(p, "bin"), real) && regular(filepath.Join(p, name+".csproj")) {
			return "worktree", dir
		}
	}
	return "", ""
}
func additionalInstances(root string, a App, ports portsMap, procs map[int]syscall.ProcessEntry32, skip int) []Instance {
	var result []Instance
	me, err := processUser(os.Getpid())
	if err != nil {
		return nil
	}
	for port, ls := range ports {
		if port == 9081 || len(ls) == 0 || !ports.owner(port, ls[0].PID) {
			continue
		}
		pid := ls[0].PID
		if pid == skip {
			continue
		}
		p := procs[pid]
		exe := syscall.UTF16ToString(p.ExeFile[:])
		if !strings.EqualFold(exe, "dotnet.exe") && !strings.EqualFold(exe, appName(a.Project)+".exe") {
			continue
		}
		parent := procs[int(p.ParentProcessID)]
		switch lower(syscall.UTF16ToString(parent.ExeFile[:])) {
		case "w3wp.exe", "iisexpress.exe", "services.exe":
			continue
		}
		user, err := processUser(pid)
		if err != nil || user != me {
			continue
		}
		id, err := identify(pid)
		if err != nil {
			continue
		}
		target := id.Image
		if strings.EqualFold(exe, "dotnet.exe") {
			target = dotnetTarget(id)
		}
		kind, dir := matchInstance(root, a, target)
		if kind == "" || !id.live() {
			continue
		}
		result = append(result, Instance{pid, port, id.started(), dir, kind})
	}
	sort.Slice(result, func(i, j int) bool {
		if (result[i].Port == a.Port) != (result[j].Port == a.Port) {
			return result[i].Port == a.Port
		}
		return result[i].Port < result[j].Port
	})
	return result
}
