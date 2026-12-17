package main

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRootFromExecutable(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Копия Clayzor")
	exe := filepath.Join(root, "tools", "Clayzor.Launcher", "artifacts", "Clayzor.Launcher.exe")
	for _, dir := range []string{filepath.Dir(exe), filepath.Join(root, "src")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := projectRoot(exe, ""); err == nil {
		t.Fatal("каталог без решения принят")
	}
	if err := os.WriteFile(filepath.Join(root, "Clayzor.sln"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"", root} {
		got, err := projectRoot(exe, arg)
		if err != nil || got != want {
			t.Fatalf("%q %v", got, err)
		}
	}
}

func TestLoopback(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	host := l.Addr().String()
	root := t.TempDir()
	go serveListener(l, host, root, false)
	client := http.Client{Timeout: 3 * time.Second}
	for _, tc := range []struct {
		path, method, origin string
		status               int
	}{
		{"/", "GET", "", 200}, {"/style.css", "GET", "", 200}, {"/", "POST", "", 405}, {"/", "GET", "https://other.invalid", 403},
	} {
		req, err := http.NewRequest(tc.method, "http://"+host+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", tc.origin)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.status {
			t.Errorf("%v: %d", tc, res.StatusCode)
		}
	}
}
