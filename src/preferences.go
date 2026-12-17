package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Preferences struct {
	Dark      *bool    `json:"dark,omitempty"`
	Width     float64  `json:"width,omitempty"`
	Selected  string   `json:"selected,omitempty"`
	Favorites []string `json:"favorites,omitempty"`
	Recent    []string `json:"recent,omitempty"`
	Expanded  []string `json:"expanded,omitempty"`
	Browser   string   `json:"browser,omitempty"`
	IDE       string   `json:"ide,omitempty"`
}

func (p Preferences) check() error {
	if p.Width < 0 || p.Width > 16384 || len(p.Recent) > 20 || len(p.Favorites)+len(p.Expanded) > 4000 {
		return fmt.Errorf("неверный размер настроек")
	}
	for _, list := range [][]string{p.Favorites, p.Recent, p.Expanded} {
		for _, id := range list {
			if !ident.MatchString(id) {
				return fmt.Errorf("неверная ссылка формы")
			}
		}
	}
	if p.Selected != "" && !ident.MatchString(p.Selected) {
		return fmt.Errorf("неверное выделение")
	}
	switch p.Browser {
	case "", "chrome", "edge", "firefox":
	default:
		return fmt.Errorf("неизвестный браузер")
	}
	switch p.IDE {
	case "", "code", "visualstudio", "rider":
	default:
		return fmt.Errorf("неизвестная среда разработки")
	}
	return nil
}
func settingsPath(root string) string {
	return filepath.Join(filepath.Dir(endpointPath(root)), "preferences.json")
}
func preferences(root string) (Preferences, error) {
	var p Preferences
	if err := readJSON(settingsPath(root), &p); err != nil {
		if os.IsNotExist(err) {
			return Preferences{}, nil
		}
		return Preferences{}, fmt.Errorf("не удалось прочитать персональные настройки. Открыты значения по умолчанию")
	}
	if err := p.check(); err != nil {
		return Preferences{}, err
	}
	return p, nil
}
func (d *dispatcher) preferences(c command) (any, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, err := preferences(d.mgr.root)
	if c.Action == "set-preferences" {
		// Изменяем только присланные свойства. Никогда не сериализуем произвольные поля.
		if len(c.Data) > 128<<10 {
			return nil, fmt.Errorf("слишком большой набор настроек")
		}
		if err = json.Unmarshal(c.Data, &p); err != nil {
			return nil, fmt.Errorf("неверные настройки")
		}
		if err = p.check(); err != nil {
			return nil, err
		}
		if err = writeJSON(settingsPath(d.mgr.root), p); err != nil {
			return nil, err
		}
	}
	note := ""
	if err != nil {
		note = err.Error()
	}
	return map[string]any{"settings": p, "warning": note}, nil
}

func programs() map[string]string {
	options := map[string]string{}
	for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")} {
		if !filepath.IsAbs(base) {
			continue
		}
		for k, rel := range map[string]string{
			"chrome":       "Google/Chrome/Application/chrome.exe",
			"edge":         "Microsoft/Edge/Application/msedge.exe",
			"firefox":      "Mozilla Firefox/firefox.exe",
			"code":         "Microsoft VS Code/Code.exe",
			"code-user":    "Programs/Microsoft VS Code/Code.exe",
			"visualstudio": "Microsoft Visual Studio/*/*/Common7/IDE/devenv.exe",
			"rider":        "JetBrains/JetBrains Rider*/bin/rider64.exe",
			"rider-user":   "JetBrains/Toolbox/apps/Rider*/bin/rider64.exe",
		} {
			id := strings.TrimSuffix(k, "-user")
			if options[id] != "" {
				continue
			}
			matches, _ := filepath.Glob(filepath.Join(base, rel))
			for _, path := range matches {
				if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
					options[id] = path
				}
			}
		}
	}
	return options
}
func openProgram(path string, args ...string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("программа не установлена")
	}
	cmd := exec.Command(path, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
func navigate(root, address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.Hostname() != "localhost" || u.User != nil || u.Port() == "" {
		return fmt.Errorf("разрешены только локальные ссылки")
	}
	p, _ := preferences(root)
	if p.Browser != "" {
		if exe := programs()[p.Browser]; exe != "" {
			return openProgram(exe, address)
		}
	}
	return openBrowser(address)
}
func (d *dispatcher) desktop(c command) (any, error) {
	p, _ := preferences(d.mgr.root)
	available := programs()
	if c.Action == "desktop" {
		tools := map[string]bool{}
		for name := range available {
			tools[name] = true
		}
		enabled, err := loginSetting(d.ep, d.mgr.exe, nil)
		warning := ""
		if err != nil {
			warning = err.Error()
		}
		return map[string]any{"available": tools, "autostart": enabled, "warning": warning, "tray": d.tray.Load()}, nil
	}
	if c.Action == "autostart" {
		var want *bool
		if err := json.Unmarshal(c.Data, &want); err != nil || want == nil {
			return nil, fmt.Errorf("укажите желаемое состояние")
		}
		if !confirmStartup(*want) {
			return nil, fmt.Errorf("изменение отменено")
		}
		return loginSetting(d.ep, d.mgr.exe, want)
	}
	snap := d.mgr.store.snapshot()
	if snap.Config == nil || snap.Error != "" {
		return nil, fmt.Errorf("исправьте реестр")
	}
	a := snap.Config.find(c.ID)
	if a == nil {
		return nil, fmt.Errorf("нет такого проекта")
	}
	project, err := projectFile(d.mgr.root, *a)
	if err != nil {
		return nil, err
	}
	folder := filepath.Dir(project)
	switch c.Action {
	case "folder":
		return true, openProgram(filepath.Join(os.Getenv("SystemRoot"), "explorer.exe"), folder)
	case "ide":
		ide := p.IDE
		if ide == "" {
			for _, k := range []string{"code", "visualstudio", "rider"} {
				if available[k] != "" {
					ide = k
					break
				}
			}
		}
		if available[ide] == "" {
			return nil, fmt.Errorf("IDE не найдена. Выберите установленную среду в настройках")
		}
		if ide == "code" {
			project = folder
		}
		return true, openProgram(available[ide], project)
	}
	return nil, fmt.Errorf("неизвестное действие")
}
