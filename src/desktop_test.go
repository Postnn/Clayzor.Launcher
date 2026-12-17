package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"unsafe"
)

type fakeLogin map[string]string

func (f fakeLogin) read(name string) (string, error) { return f[name], nil }
func (f fakeLogin) apply(name, value string) error {
	if value == "" {
		delete(f, name)
	} else {
		f[name] = value
	}
	return nil
}
func TestLoginAdapter(t *testing.T) {
	if unsafe.Sizeof(trayIcon{}) != 976 || unsafe.Sizeof(wndClass{}) != 72 {
		t.Fatal("неверный размер структуры Win64", unsafe.Sizeof(trayIcon{}), unsafe.Sizeof(wndClass{}))
	}
	store := fakeLogin{}
	root := t.TempDir()
	exe := filepath.Join(root, "Папка с пробелами", "Launcher.exe")
	if on, err := loginValue(store, root, exe, nil); on || err != nil || len(store) != 0 {
		t.Fatal(on, err)
	}
	for _, value := range []bool{true, true, false, false} {
		on, err := loginValue(store, root, exe, &value)
		if on != value || err != nil {
			t.Fatal(on, err)
		}
		if on {
			if len(store) != 1 {
				t.Fatal(store)
			}
			for _, cmd := range store {
				if cmd != "\""+exe+"\" serve" {
					t.Fatal(cmd)
				}
			}
			other := false
			if _, err := loginValue(store, root, "other.exe", &other); err == nil {
				t.Fatal("перезапись чужой команды")
			}
		} else if len(store) != 0 {
			t.Fatal(store)
		}
	}
}
func TestUserPreferences(t *testing.T) {
	root := fixture(t)
	t.Setenv("LOCALAPPDATA", t.TempDir())
	before, _ := os.ReadFile(registry(root))
	d := dispatcher{mgr: manager(root, "", nil)}
	set := func(raw string) error {
		_, err := d.preferences(command{Request: Request{Action: "set-preferences"}, Data: json.RawMessage(raw)})
		return err
	}
	if err := set(`{"browser":"cmd.exe"}`); err == nil {
		t.Fatal("произвольная команда")
	}
	if err := set(`{"dark":true,"favorites":["users.home"],"browser":"chrome","secret":"sensitive"}`); err != nil {
		t.Fatal(err)
	}
	if err := set(`{"width":325}`); err != nil {
		t.Fatal(err)
	}
	p, err := preferences(root)
	if err != nil || p.Width != 325 || p.Dark == nil || !*p.Dark || p.Browser != "chrome" || len(p.Favorites) != 1 {
		t.Fatal(p, err)
	}
	raw, _ := os.ReadFile(settingsPath(root))
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil || fields["secret"] != nil {
		t.Fatal("лишнее поле")
	}
	other, _ := preferences(root + "-other")
	if other.Browser != "" {
		t.Fatal("пересечение копий")
	}
	write(t, settingsPath(root), "{")
	if p, err = preferences(root); err == nil || p.Browser != "" {
		t.Fatal("нет диагностики")
	}
	after, _ := os.ReadFile(registry(root))
	if digest(before) != digest(after) {
		t.Fatal("изменён общий реестр")
	}
}
