package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Config struct {
	SchemaVersion int `json:"schemaVersion"`
	Server        struct {
		Port int `json:"port"`
	} `json:"server"`
	Ports struct {
		First    int   `json:"first"`
		Last     int   `json:"last"`
		Reserved []int `json:"reserved"`
	} `json:"ports"`
	Apps   []App   `json:"apps"`
	Groups []Group `json:"groups"`
}
type App struct {
	InstanceDirs  []string  `json:"instanceDirs,omitempty"`
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Project       string    `json:"project"`
	Port          int       `json:"port"`
	Profile       string    `json:"profile,omitempty"`
	Configuration string    `json:"configuration,omitempty"`
	ReadyPath     string    `json:"readyPath,omitempty"`
	Home          string    `json:"home,omitempty"`
	Dependencies  []string  `json:"dependencies,omitempty"`
	Bindings      []Binding `json:"uriBindings,omitempty"`
	Forms         []Form    `json:"forms"`
}
type Binding struct {
	Key  string `json:"key"`
	App  string `json:"app"`
	Path string `json:"path"`
}
type Group struct {
	ID    string   `json:"id"`
	Title string   `json:"title"`
	Apps  []string `json:"apps"`
}
type Form struct {
	Selector   string   `json:"selector,omitempty"`
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Path       string   `json:"path,omitempty"`
	Aliases    []string `json:"aliases,omitempty"`
	Children   []Form   `json:"children,omitempty"`
	Parameters []Param  `json:"parameters,omitempty"`
	Presets    []Preset `json:"presets,omitempty"`
}

// Пустая папка должна остаться папкой при повторной сериализации.
func (f Form) MarshalJSON() ([]byte, error) {
	type plain Form
	if f.Children != nil && len(f.Children) == 0 {
		return json.Marshal(struct {
			plain
			Children []Form `json:"children"`
		}{plain(f), f.Children})
	}
	return json.Marshal(plain(f))
}

type Param struct {
	Key         string   `json:"key"`
	Type        string   `json:"type"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	In          string   `json:"in,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Default     any      `json:"default,omitempty"`
	Min         *int     `json:"min,omitempty"`
	Max         *int     `json:"max,omitempty"`
	Options     []string `json:"options,omitempty"`
}
type Preset struct {
	ID     string         `json:"id"`
	Title  string         `json:"title"`
	Values map[string]any `json:"values"`
}

var ident = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9._-]{0,119}$")
var uriKey = regexp.MustCompile("^URI_[a-zA-Z0-9_]+$")
var placeholder = regexp.MustCompile("[{]([a-zA-Z0-9_]+)[}]")
var lower = strings.ToLower

// encoding/json иначе молча принимает повтор ключа и оставляет последнее значение.
func uniqueJSON(d *json.Decoder, depth int) error {
	if depth > 64 {
		return fmt.Errorf("слишком глубокая вложенность JSON")
	}
	t, err := d.Token()
	if err != nil {
		return err
	}
	if t != json.Delim('{') && t != json.Delim('[') {
		return nil
	}
	keys := map[string]bool{}
	for d.More() {
		if t == json.Delim('{') {
			k, err := d.Token()
			if err != nil {
				return err
			}
			name := lower(k.(string))
			if keys[name] {
				return fmt.Errorf("повтор ключа %q, байт %d", name, d.InputOffset())
			}
			keys[name] = true
		}
		if err := uniqueJSON(d, depth+1); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}
func parseConfig(data []byte) (*Config, error) {
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("ожидается UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if err := uniqueJSON(d, 0); err != nil {
		return nil, fmt.Errorf("JSON, байт %d: %w", d.InputOffset(), err)
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("лишние данные после JSON")
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	d.UseNumber()
	var c Config
	if err := d.Decode(&c); err != nil {
		return nil, err
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}
func validPath(path string) bool {
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "//") || strings.ContainsAny(path, "\\?#:%\r\n\t\x00") {
		return false
	}
	for _, p := range strings.Split(path, "/") {
		if p == "." || p == ".." {
			return false
		}
	}
	return !strings.ContainsAny(placeholder.ReplaceAllString(path, ""), "{}")
}
func validProject(path string) bool {
	if !strings.HasPrefix(path, "src/") || !filepath.IsLocal(path) || strings.ContainsAny(path, "\\:") || filepath.ToSlash(filepath.Clean(path)) != path || lower(filepath.Ext(path)) != ".csproj" {
		return false
	}
	for _, p := range strings.Split(path, "/") {
		if strings.TrimRight(p, ". ") != p {
			return false
		}
	}
	return true
}

// Проверять заново непосредственно перед каждым запуском, даже при неизменном JSON.
func projectFile(root string, a App) (string, error) {
	if !validProject(a.Project) {
		return "", fmt.Errorf("%s: недопустимый путь проекта", a.ID)
	}
	path := filepath.Join(root, a.Project)
	if err := checkSegments(root, a.Project); err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(real, path) {
		return "", fmt.Errorf("%s: перенаправление пути проекта запрещено", a.ID)
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s: ожидается файл проекта", a.ID)
	}
	return real, nil
}
func (c *Config) find(id string) *App {
	for i := range c.Apps {
		if strings.EqualFold(c.Apps[i].ID, id) {
			return &c.Apps[i]
		}
	}
	return nil
}
func (c *Config) validate() error {
	if c.SchemaVersion != 1 {
		return fmt.Errorf("неподдерживаемая schemaVersion %d", c.SchemaVersion)
	}
	if c.Apps == nil || c.Groups == nil || c.Ports.Reserved == nil {
		return fmt.Errorf("обязательны массивы apps, groups и ports.reserved")
	}
	if c.Ports.First < 1 || c.Ports.Last > 65535 || c.Ports.First > c.Ports.Last {
		return fmt.Errorf("неверный диапазон ports")
	}
	used := map[int]string{}
	for _, p := range c.Ports.Reserved {
		if p < 1 || p > 65535 || used[p] != "" {
			return fmt.Errorf("ports.reserved: неверный или повторный порт %d", p)
		}
		used[p] = "резерв"
	}
	if used[9081] == "" {
		return fmt.Errorf("укажите порт IIS 9081 в ports.reserved")
	}
	if p := c.Server.Port; p < 1 || p > 65535 || used[p] != "" {
		return fmt.Errorf("server.port: недопустимый порт %d", p)
	}
	used[c.Server.Port] = "Launcher"
	projects, ids, forms := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, a := range c.Apps {
		if err := validateDirs(a); err != nil {
			return err
		}
		if !ident.MatchString(a.ID) || !filepath.IsLocal(a.ID) || strings.HasSuffix(a.ID, ".") || ids[lower(a.ID)] || strings.TrimSpace(a.Title) == "" || a.Forms == nil {
			return fmt.Errorf("apps[%d]: проверьте уникальный id, title и forms", i)
		}
		ids[lower(a.ID)] = true
		if !validProject(a.Project) || projects[lower(a.Project)] {
			return fmt.Errorf("%s: недопустимый или повторный project %q", a.ID, a.Project)
		}
		projects[lower(a.Project)] = true
		if a.Port < 1 || a.Port > 65535 || used[a.Port] != "" {
			return fmt.Errorf("%s: порт %d недопустим или занят (%s)", a.ID, a.Port, used[a.Port])
		}
		used[a.Port] = a.ID
		if a.Configuration != "" && a.Configuration != "Debug" && a.Configuration != "Release" || a.Profile != "" && !ident.MatchString(a.Profile) {
			return fmt.Errorf("%s: проверьте configuration и profile", a.ID)
		}
		if a.ReadyPath != "" && (!validPath(a.ReadyPath) || strings.Contains(a.ReadyPath, "{")) {
			return fmt.Errorf("%s: неверный readyPath", a.ID)
		}
		keys := map[string]bool{}
		for _, b := range a.Bindings {
			if !uriKey.MatchString(b.Key) || keys[lower(b.Key)] || c.find(b.App) == nil || !validPath(b.Path) || strings.Contains(b.Path, "{") {
				return fmt.Errorf("%s: неверная привязка %q", a.ID, b.Key)
			}
			keys[lower(b.Key)] = true
		}
		home := a.Home == ""
		if err := validateForms(a.Forms, forms, map[string]bool{}, a.Home, &home); err != nil {
			return fmt.Errorf("%s: %w", a.ID, err)
		}
		if !home {
			return fmt.Errorf("%s: форма home %q не найдена", a.ID, a.Home)
		}
	}
	state := map[string]int{}
	var visit func(string) error
	visit = func(id string) error {
		a := c.find(id)
		if a == nil {
			return fmt.Errorf("проект %q не найден", id)
		}
		if state[a.ID] == 1 {
			return fmt.Errorf("цикл зависимостей %s", id)
		}
		if state[a.ID] == 2 {
			return nil
		}
		state[a.ID] = 1
		seen := map[string]bool{}
		for _, key := range a.Dependencies {
			if seen[lower(key)] {
				return fmt.Errorf("%s: повтор зависимости %s", id, key)
			}
			seen[lower(key)] = true
			if err := visit(key); err != nil {
				return fmt.Errorf("%s: %w", id, err)
			}
		}
		state[a.ID] = 2
		return nil
	}
	for _, a := range c.Apps {
		if err := visit(a.ID); err != nil {
			return err
		}
	}
	for _, g := range c.Groups {
		if !ident.MatchString(g.ID) || ids[lower(g.ID)] || strings.TrimSpace(g.Title) == "" || len(g.Apps) == 0 {
			return fmt.Errorf("неверная группа %s", g.ID)
		}
		ids[lower(g.ID)] = true
		seen := map[string]bool{}
		for _, id := range g.Apps {
			if c.find(id) == nil || seen[lower(id)] {
				return fmt.Errorf("%s: проверьте проект %s", g.ID, id)
			}
			seen[lower(id)] = true
		}
	}
	return nil
}

func validateForms(list []Form, ids, paths map[string]bool, home string, found *bool) error {
	for _, f := range list {
		if !ident.MatchString(f.ID) || ids[lower(f.ID)] || strings.TrimSpace(f.Title) == "" {
			return fmt.Errorf("неверный или повторный узел %q", f.ID)
		}
		ids[lower(f.ID)] = true
		if f.Selector != "" && (f.Path == "" || f.Selector != "single" && f.Selector != "both") {
			return fmt.Errorf("%s: selector должен быть single или both", f.ID)
		}
		if f.Path == "" {
			if f.Children == nil || len(f.Parameters)+len(f.Presets)+len(f.Aliases) != 0 {
				return fmt.Errorf("%s: ожидается папка либо форма", f.ID)
			}
			if err := validateForms(f.Children, ids, paths, home, found); err != nil {
				return err
			}
			continue
		}
		if f.Children != nil {
			return fmt.Errorf("%s: path и children несовместимы", f.ID)
		}
		if strings.EqualFold(f.ID, home) {
			*found = true
		}
		for _, path := range append([]string{f.Path}, f.Aliases...) {
			if !validPath(path) || paths[lower(path)] {
				return fmt.Errorf("%s: неверный или повторный маршрут %q", f.ID, path)
			}
			paths[lower(path)] = true
		}
		keys := map[string]Param{}
		for _, p := range f.Parameters {
			k := lower(p.Key)
			switch k {
			case "requestid", "returnorigin", "returnack", "password", "token", "connectionstring":
				return fmt.Errorf("%s: служебный параметр %s", f.ID, p.Key)
			}
			if !ident.MatchString(p.Key) || keys[k].Key != "" || p.Label == "" || p.Description == "" || p.In != "" && p.In != "query" && p.In != "path" || p.Min != nil && p.Max != nil && *p.Min > *p.Max {
				return fmt.Errorf("%s: проверьте параметр %q", f.ID, p.Key)
			}
			switch p.Type {
			case "int", "bool", "date", "ids", "string":
			case "enum":
				if len(p.Options) == 0 {
					return fmt.Errorf("%s: отсутствуют options", p.Key)
				}
			default:
				return fmt.Errorf("%s: неверный тип %q", f.ID, p.Type)
			}
			if p.In == "path" && !strings.Contains(f.Path, "{"+p.Key+"}") {
				return fmt.Errorf("%s: нет заполнителя %s", f.ID, p.Key)
			}
			if p.Default != nil && !p.accepts(p.Default) {
				return fmt.Errorf("%s: неверное значение default для %s", f.ID, p.Key)
			}
			keys[k] = p
		}
		for _, m := range placeholder.FindAllStringSubmatch(f.Path, -1) {
			if keys[lower(m[1])].In != "path" || keys[lower(m[1])].Key != m[1] {
				return fmt.Errorf("%s: отсутствует параметр пути %s", f.ID, m[1])
			}
		}
		scenarios := map[string]bool{}
		for _, s := range f.Presets {
			if !ident.MatchString(s.ID) || scenarios[lower(s.ID)] || s.Title == "" || s.Values == nil {
				return fmt.Errorf("%s: проверьте сценарий %s", f.ID, s.ID)
			}
			scenarios[lower(s.ID)] = true
			for key, v := range s.Values {
				if !keys[lower(key)].accepts(v) {
					return fmt.Errorf("%s/%s: неверный параметр %q", f.ID, s.ID, key)
				}
			}
		}
	}
	return nil
}
func (p Param) accepts(v any) bool {
	s, str := v.(string)
	switch p.Type {
	case "string":
		return str && (!p.Required || s != "")
	case "date":
		_, err := time.Parse("2006-01-02", s)
		return err == nil
	case "bool":
		_, ok := v.(bool)
		return ok
	case "int":
		switch v.(type) {
		case int, json.Number, float64:
		default:
			return false
		}
		n, err := strconv.Atoi(fmt.Sprint(v))
		return err == nil && (p.Min == nil || n >= *p.Min) && (p.Max == nil || n <= *p.Max)
	case "enum":
		for _, item := range p.Options {
			if str && item == s {
				return true
			}
		}
	case "ids":
		values, ok := v.([]any)
		if !ok {
			return false
		}
		for _, x := range values {
			n, err := strconv.Atoi(fmt.Sprint(x))
			if err != nil || n < 1 {
				return false
			}
		}
		return !p.Required || len(values) > 0
	}
	return false
}
