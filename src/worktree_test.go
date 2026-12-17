package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Два независимых диспетчера запускают только временные проекты.
// Третья копия распознаёт их, но не должна получить право их остановки.
func TestWorktreeIsolation(t *testing.T) {
	if os.Getenv("CLAY_INTEGRATION") != "1" {
		t.Skip("CLAY_INTEGRATION=1 для тестового проекта .NET")
	}
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", filepath.Join(base, "local"))
	exe := filepath.Join(base, "Launcher.exe")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	listeners := []net.Listener{}
	for i := 0; i < 2; i++ {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		listeners = append(listeners, l)
	}
	ports := []int{listeners[0].Addr().(*net.TCPAddr).Port, listeners[1].Addr().(*net.TCPAddr).Port}
	create := func(name string, port int) *Manager {
		root := filepath.Join(base, name)
		folder := filepath.Join(root, "src", "WorktreeFixture")
		for _, dir := range []string{folder, filepath.Dir(registry(root))} {
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}
		write(t, filepath.Join(root, "Clayzor.sln"), "")
		app := App{ID: "Fixture", Project: "src/WorktreeFixture/WorktreeFixture.csproj", Title: "Копия", Port: port, Forms: []Form{}}
		write(t, filepath.Join(root, app.Project), `<Project Sdk="Microsoft.NET.Sdk.Web"><PropertyGroup><TargetFramework>net10.0</TargetFramework><ImplicitUsings>enable</ImplicitUsings></PropertyGroup></Project>`)
		write(t, filepath.Join(folder, "Program.cs"), `var app = WebApplication.CreateBuilder(args).Build();app.MapGet("/",()=>"OK");app.Run();`)
		c, _ := parseConfig([]byte(seed))
		c.Apps = []App{app}
		if err := writeJSON(registry(root), c); err != nil {
			t.Fatal(err)
		}
		st := &Store{path: registry(root)}
		if s := st.reload(); s.Error != "" {
			t.Fatal(s.Error)
		}
		return manager(root, exe, st)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var started []record
	for i, port := range ports {
		listeners[i].Close()
		m := create(fmt.Sprint("Копия ", i), port)
		r, err := m.operate(ctx, Request{Action: "start", ID: "Fixture", Build: true})
		if err != nil {
			t.Fatal(err)
		}
		started = append(started, r)
		defer func() {
			if err := m.stop(r); err != nil {
				t.Error(err)
			}
		}()
	}
	observer := create("Основная", ports[1])
	states, err := observer.statuses()
	if err != nil || len(states) != 1 || states[0].Owned || states[0].Actual != ports[1] || len(states[0].Instances) != 2 {
		t.Fatal(states, err)
	}
	for _, port := range ports {
		plan, err := observer.batch(ctx, command{Request: Request{Action: "start", ID: "Fixture", Port: port}})
		if err != nil || len(plan.Steps) != 1 || plan.Steps[0].State != "external" || plan.Steps[0].Port != port {
			t.Fatal(plan, err)
		}
		t.Log(plan.Steps[0])
	}
	for _, op := range []string{"stop", "restart"} {
		if _, err := observer.operate(ctx, Request{Action: op, ID: "Fixture"}); err == nil {
			t.Fatal("управление чужим процессом", op)
		}
	}
	if _, err := externalCandidate(observer.root, observer.store.snapshot().Config.Apps[0]); err == nil {
		t.Fatal("не разрешать остановку worktree")
	}
	for _, r := range started {
		if !r.Child.live() {
			t.Fatal("чужой процесс остановлен")
		}
	}
}
