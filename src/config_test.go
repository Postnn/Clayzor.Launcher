package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const seed = `{"schemaVersion":1,"server":{"port":5099},"ports":{"first":5020,"last":65535,"reserved":[9081]},"apps":[],"groups":[]}`

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(registry(root)), 0700); err != nil {
		t.Fatal(err)
	}
	write(t, registry(root), seed)
	for _, id := range []string{"One", "Two"} {
		path := filepath.Join(root, "src", id+".csproj")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		write(t, path, "<Project/>")
	}
	return root
}
func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
func example(id string) App {
	return App{ID: id, Project: "src/" + id + ".csproj", Title: id, Forms: []Form{}}
}
func TestInvalidRegistry(t *testing.T) {
	for _, raw := range []string{"{", seed + seed, strings.Replace(seed, "5099", "9081", 1), strings.Replace(seed, "Version\":1", "Version\":2", 1), strings.Replace(seed, "\"apps\":[]", "\"apps\":[],\"Apps\":[]", 1)} {
		if _, err := parseConfig([]byte(raw)); err == nil {
			t.Fatal(raw)
		}
	}
	for _, fn := range []func(*Config){
		func(c *Config) { c.Apps[1].Port = 5020 }, func(c *Config) { c.Apps[1].ID = "one" },
		func(c *Config) { c.Apps[1].Project = "src/../Two.csproj" }, func(c *Config) { c.Apps[1].Port = 5099 },
		func(c *Config) { c.Apps[1].Project = "src/one.csproj" }, func(c *Config) { c.Apps[1].Dependencies = []string{"absent"} },
		func(c *Config) { c.Apps[0].Dependencies = []string{"Two"}; c.Apps[1].Dependencies = []string{"One"} },
		func(c *Config) { c.Apps[0].Home = "missing" }, func(c *Config) { c.Apps[0].Forms = []Form{{ID: "a", Title: "a", Path: "//other"}} },
	} {
		c, _ := parseConfig([]byte(seed))
		c.Apps = []App{example("One"), example("Two")}
		c.Apps[0].Port = 5020
		c.Apps[1].Port = 5021
		if err := c.validate(); err != nil {
			t.Fatal(err)
		}
		fn(c)
		if c.validate() == nil {
			t.Fatal("неверная конфигурация принята")
		}
	}
}
func TestPorts(t *testing.T) {
	for _, network := range []string{"tcp4", "tcp6"} {
		addr := "127.0.0.1:0"
		if network == "tcp6" {
			addr = "[::1]:0"
		}
		l, err := net.Listen(network, addr)
		if err != nil {
			t.Fatal(err)
		}
		p := l.Addr().(*net.TCPAddr).Port
		c, _ := parseConfig([]byte(seed))
		c.Ports.First = p
		c.Ports.Last = p
		_, err = c.nextPort()
		l.Close()
		if err == nil {
			t.Fatal("занятый порт выдан")
		}
		if got, err := c.nextPort(); err != nil || got != p {
			t.Fatal(got, err)
		}
		c.Apps = []App{{Port: p}}
		if _, err = c.nextPort(); err == nil {
			t.Fatal("порт остановленного приложения выдан")
		}
	}
}
func TestRegisterProcess(t *testing.T) {
	if root := os.Getenv("CLAY_TEST_REGISTER"); root != "" {
		if _, err := register(root, example(os.Getenv("CLAY_TEST_ID"))); err != nil {
			t.Fatal(err)
		}
		return
	}
	root := fixture(t)
	cmds := []*exec.Cmd{}
	for _, id := range []string{"One", "Two"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestRegisterProcess$")
		cmd.Env = append(os.Environ(), "CLAY_TEST_REGISTER="+root, "CLAY_TEST_ID="+id)
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
	}
	for _, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	s := &Store{path: registry(root)}
	snap := s.reload()
	if snap.Error != "" || len(snap.Config.Apps) != 2 {
		t.Fatal(snap.Error)
	}
	for _, a := range snap.Config.Apps {
		r, err := register(root, example(a.ID))
		if err != nil || r.Port != a.Port {
			t.Fatal(r, err)
		}
	}
	if s.reload().Revision != snap.Revision {
		t.Fatal("повторная запись")
	}
}
func TestExternalChanges(t *testing.T) {
	root := fixture(t)
	path := registry(root)
	s := &Store{path: path}
	initial := s.reload()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.watch(ctx)
	wait := func(port int, valid bool) {
		t.Helper()
		start := time.Now()
		for time.Since(start) < 2*time.Second {
			snap := s.snapshot()
			if (snap.Error == "") == valid && snap.Config != nil && snap.Config.Server.Port == port {
				t.Log(port, valid, time.Since(start))
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("%d: %+v", port, s.snapshot())
	}
	stat, _ := os.Stat(path)
	changed := strings.Replace(seed, "5099", "5098", 1)
	write(t, path, changed)
	if err := os.Chtimes(path, stat.ModTime(), stat.ModTime()); err != nil {
		t.Fatal(err)
	}
	wait(5098, true)
	if err := s.save(initial.Revision, []byte(seed)); err == nil {
		t.Fatal("пропущен конфликт")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != changed {
		t.Fatal("затёрта внешняя запись")
	}
	write(t, path, "{")
	wait(5098, false)
	tmp := path + ".swap"
	write(t, tmp, seed)
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	wait(5099, true)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	wait(5099, false)
	for i := 0; i < 20; i++ {
		write(t, path, strings.Replace(seed, "5099", fmt.Sprint(5100+i), 1))
	}
	wait(5119, true)
	if err := s.save(s.snapshot().Revision, []byte(seed)); err != nil {
		t.Fatal(err)
	}
	wait(5099, true)
}
