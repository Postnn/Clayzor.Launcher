package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdditionalDirectories(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "Clayzor")
	other := filepath.Join(base, "Второй проект")
	a := App{ID: "Persons", Project: "src/Persons/Persons.csproj"}
	mock := func(dir string) string {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, ext := range []string{"dll", "runtimeconfig.json", "exe"} {
			write(t, filepath.Join(dir, "Persons."+ext), "")
		}
		return filepath.Join(dir, "Persons.dll")
	}
	output := mock(filepath.Join(base, "Компиляция", "release"))
	if kind, _ := matchInstance(root, a, output); kind != "" {
		t.Fatal("неизвестный каталог принят")
	}
	t.Setenv("TEMP", base)
	a.InstanceDirs = []string{"%TEMP%/Компиляция/release"}
	if kind, _ := matchInstance(root, a, output); kind != "output" {
		t.Fatal(kind)
	}
	if kind, _ := matchInstance(root, a, filepath.Join(filepath.Dir(output), "wrong.dll")); kind != "" {
		t.Fatal(kind)
	}
	wt := mock(filepath.Join(other, "src", "Persons", "bin", "Release", "net10.0"))
	write(t, filepath.Join(other, a.Project), "")
	write(t, filepath.Join(other, "Clayzor.sln"), "")
	if kind, _ := matchInstance(root, a, strings.TrimSuffix(wt, "dll")+"exe"); kind != "worktree" {
		t.Fatal(kind)
	}
	if (identity{Image: wt}).appImage(filepath.Join(root, a.Project)) {
		t.Fatal("чужой путь признан собственным")
	}
	if err := os.Remove(filepath.Join(other, "Clayzor.sln")); err != nil {
		t.Fatal(err)
	}
	if kind, _ := matchInstance(root, a, wt); kind != "" {
		t.Fatal("без решения и регистрации принят чужой проект")
	}
	a.InstanceDirs = []string{"../Второй проект/src/Persons"}
	if kind, _ := matchInstance(root, a, wt); kind != "worktree" {
		t.Fatal(kind)
	}
	for _, raw := range []string{"", "//remote/share", "C:/", "%UNKNOWN%/foo", "C:/temp/*", "C:relative"} {
		if _, err := instanceDir(root, raw); err == nil {
			t.Fatal(raw)
		}
	}
}
