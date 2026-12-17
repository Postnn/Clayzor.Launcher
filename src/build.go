package main

import (
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

func appDir(root, id string) string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Clayzor.Launcher", digest([]byte(lower(root)))[:20], "apps", lower(id))
}
func atomicWrite(file string, data []byte) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".write-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	e := tmp.Close()
	if err != nil {
		return err
	}
	if e != nil {
		return e
	}
	return os.Rename(tmp.Name(), file)
}
func writeJSON(path string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return atomicWrite(path, b)
}
func readJSON(path string, out any) error {
	b, err := readShared(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

type BuildInfo struct {
	Binary        string `json:"binary"`
	Configuration string `json:"configuration"`
	Fingerprint   string `json:"fingerprint"`
	BinaryHash    string `json:"binaryHash"`
}

func (b BuildInfo) path(project string) (string, error) {
	dir := filepath.Join(filepath.Dir(project), "bin")
	if b.Configuration != "Debug" && b.Configuration != "Release" {
		return "", fmt.Errorf("неверный режим сборки")
	}
	file := filepath.Join(dir, filepath.FromSlash(b.Binary))
	if !filepath.IsLocal(b.Binary) || !inside(dir, file) || !strings.EqualFold(filepath.Base(file), appName(project)+".exe") {
		return "", fmt.Errorf("недопустимый артефакт")
	}
	if err := checkSegments(filepath.Dir(project), filepath.Join("bin", b.Binary)); err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(file)
	if err != nil || !strings.EqualFold(real, file) {
		return "", fmt.Errorf("сборка %s отсутствует или путь подменён. Выполните сборку", b.Configuration)
	}
	st, err := os.Stat(real)
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("недоступен файл сборки")
	}
	return real, nil
}
func binaryHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Отпечаток строится по содержимому, включая незакоммиченные правки зависимостей.
func fingerprint(root, project, configuration string) (string, error) {
	files := map[string]bool{}
	seen := map[string]bool{}
	var collect func(string) error
	collect = func(file string) error {
		if seen[lower(file)] {
			return nil
		}
		seen[lower(file)] = true
		real, err := filepath.EvalSymlinks(file)
		if err != nil {
			return err
		}
		if !inside(filepath.Join(root, "src"), real) || !strings.EqualFold(real, file) || lower(filepath.Ext(real)) != ".csproj" {
			return fmt.Errorf("внешняя ссылка проекта %s", file)
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		var refs struct {
			Items []struct {
				Include string `xml:"Include,attr"`
			} `xml:"ItemGroup>ProjectReference"`
		}
		if err = xml.Unmarshal(b, &refs); err != nil {
			return err
		}
		for _, r := range refs.Items {
			if err = collect(filepath.Clean(filepath.Join(filepath.Dir(file), r.Include))); err != nil {
				return err
			}
		}
		return filepath.WalkDir(filepath.Dir(file), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := lower(d.Name())
			if d.IsDir() {
				switch name {
				case "bin", "obj", ".git", ".vs", "node_modules", "artifacts":
					return filepath.SkipDir
				}
				return nil
			}
			if name == ".git" || strings.HasSuffix(name, ".tmp") || strings.HasSuffix(name, ".log") || strings.HasSuffix(name, ".user") {
				return nil
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("нестандартный файл %s", path)
			}
			files[path] = true
			return nil
		})
	}
	if err := collect(project); err != nil {
		return "", err
	}
	for _, base := range []string{root, filepath.Join(root, "src"), filepath.Join(root, "build")} {
		entries, err := os.ReadDir(base)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		for _, e := range entries {
			switch lower(filepath.Ext(e.Name())) {
			case ".targets", ".props":
				files[filepath.Join(base, e.Name())] = true
			}
			switch lower(e.Name()) {
			case "global.json", "nuget.config":
				files[filepath.Join(base, e.Name())] = true
			}
		}
	}
	list := make([]string, 0, len(files))
	for k := range files {
		list = append(list, k)
	}
	sort.Strings(list)
	h := sha256.New()
	fmt.Fprintln(h, configuration)
	// Учитываем изменения доступных версий SDK и правила выбора в global.json.
	dotnet, err := exec.LookPath("dotnet.exe")
	if err != nil {
		return "", fmt.Errorf("для сборки не найден dotnet.exe в PATH")
	}
	if resolved, e := filepath.EvalSymlinks(dotnet); e == nil {
		dotnet = resolved
	}
	sdk, err := os.ReadDir(filepath.Join(filepath.Dir(dotnet), "sdk"))
	if err != nil || len(sdk) == 0 {
		return "", fmt.Errorf("не найден .NET SDK рядом с %s", dotnet)
	}
	fmt.Fprintln(h, dotnet)
	for _, v := range sdk {
		if v.IsDir() {
			fmt.Fprintln(h, v.Name())
		}
	}

	for _, file := range list {
		hash, err := binaryHash(file)
		if err != nil {
			return "", err
		}
		rel, _ := filepath.Rel(root, file)
		fmt.Fprintf(h, "%s\x00%s\n", rel, hash)
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

type buildProfile struct {
	CommandName string            `json:"commandName"`
	Env         map[string]string `json:"environmentVariables"`
}

func environment(project string, a App, port int, urls map[string]string) ([]string, error) {
	env := []string{}
	for _, v := range os.Environ() {
		key, _, _ := strings.Cut(v, "=")
		k := strings.ToUpper(key)
		if k == "CLAYZOR_CONFIG" || k == "ASPNETCORE_URLS" || k == "DOTNET_URLS" || k == "URLS" || strings.HasPrefix(k, "ASPNETCORE_IIS_") || strings.HasPrefix(k, "CLAY_LAUNCHER_") {
			continue
		}
		env = append(env, v)
	}
	if a.Profile != "" {
		var launch struct {
			Profiles map[string]buildProfile `json:"profiles"`
		}
		if err := readJSON(filepath.Join(filepath.Dir(project), "Properties", "launchSettings.json"), &launch); err != nil {
			return nil, err
		}
		p, ok := launch.Profiles[a.Profile]
		if !ok || p.CommandName != "Project" {
			return nil, fmt.Errorf("профиль %s не найден или не поддерживается", a.Profile)
		}
		for k, v := range p.Env {
			if !ident.MatchString(k) || strings.HasPrefix(strings.ToUpper(k), "CLAY_LAUNCHER_") {
				return nil, fmt.Errorf("недопустимая переменная профиля")
			}
			env = append(env, k+"="+v)
		}
	}
	for k, v := range urls {
		if !uriKey.MatchString(k) || !strings.HasPrefix(v, "http://localhost:") {
			return nil, fmt.Errorf("недопустимая привязка URI")
		}
		env = append(env, k+"="+v)
	}
	return append(env, fmt.Sprintf("ASPNETCORE_URLS=http://localhost:%d", port)), nil
}

// Храним только ограниченный хвост очищенного журнала, не записываем сырой поток.
var sensitive = regexp.MustCompile("(?i)(password|passwd|pwd|token|secret|bearer|authorization|cookie|connectionstring|data source|server|initial catalog|user id|пароль|строка подключения|apikey|api.key|requestid|returnorigin|returnack)")

type journal struct {
	mu       sync.Mutex
	path     string
	tail     []byte
	partial  []byte
	dropping bool
	dirty    bool
}

func (j *journal) line(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if sensitive.MatchString(line) {
		line = "[скрыто]"
	}
	j.tail = append(j.tail, time.Now().Format("15:04:05 ")...)
	j.tail = append(j.tail, line...)
	j.tail = append(j.tail, '\n')
	if len(j.tail) > 256<<10 {
		j.tail = j.tail[len(j.tail)-(192<<10):]
	}
	j.dirty = true
}
func (j *journal) Write(b []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	n := len(b)
	for _, ch := range b {
		if ch == '\n' {
			if !j.dropping {
				j.line(string(j.partial))
			}
			j.partial = j.partial[:0]
			j.dropping = false
		} else if !j.dropping {
			if len(j.partial) >= 4096 {
				j.line("[длинная строка пропущена]")
				j.dropping = true
				j.partial = j.partial[:0]
			} else {
				j.partial = append(j.partial, ch)
			}
		}
	}
	return n, nil
}
func (j *journal) flush() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.dirty && atomicWrite(j.path, j.tail) == nil {
		j.dirty = false
	}
}
