package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestListeners(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", "[::1]:0"} {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		p := l.Addr().(*net.TCPAddr).Port
		table, err := listeners()
		if err != nil || !table.owner(p, os.Getpid()) {
			t.Fatal(table[p], err)
		}
		if table.owner(p, os.Getpid()+1) {
			t.Fatal("неверный PID принят")
		}
	}
	id, err := identify(os.Getpid())
	if err != nil || !id.live() {
		t.Fatal(id, err)
	}
	id.Created++
	if id.live() {
		t.Fatal("не проверяется время создания")
	}
}
func TestJournal(t *testing.T) {
	j := &journal{path: filepath.Join(t.TempDir(), "history.log")}
	fmt.Fprint(j, "готово\npass")
	fmt.Fprint(j, "word=секрет\n"+strings.Repeat("x", 70000)+"\n")
	j.flush()
	b, err := os.ReadFile(j.path)
	if err != nil || strings.Contains(string(b), "секрет") || !strings.Contains(string(b), "готово") || len(b) > 1024 {
		t.Fatal(string(b), err)
	}
}
func TestLifecycle(t *testing.T) {
	if os.Getenv("CLAY_INTEGRATION") != "1" {
		t.Skip("CLAY_INTEGRATION=1 для тестового проекта .NET")
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "Копия Clayzor")
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "local"))
	exe := filepath.Join(dir, "launcher.exe")
	cmd := exec.Command("go", "build", "-o", exe, ".")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(b), err)
	}
	path := filepath.Join(root, "src", "Demo")
	for _, d := range []string{path, filepath.Dir(registry(root))} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(root, "Clayzor.sln"), "")
	app := App{ID: "Demo", Title: "Демо", Forms: []Form{}, Project: "src/Demo/Demo.csproj", Configuration: "Release", ReadyPath: "/ready"}
	project := filepath.Join(root, app.Project)
	write(t, project, `<Project Sdk="Microsoft.NET.Sdk.Web"><PropertyGroup><TargetFramework>net10.0</TargetFramework><ImplicitUsings>enable</ImplicitUsings></PropertyGroup></Project>`)
	program := filepath.Join(path, "Program.cs")
	source := `if (args.Length == 1 && args[0]=="child") { await Task.Delay(120000); return; }
var app = WebApplication.CreateBuilder(args).Build();
var helper = System.Diagnostics.Process.Start(new System.Diagnostics.ProcessStartInfo(Environment.ProcessPath!, "child") { UseShellExecute=false });
File.WriteAllText(Path.Combine("bin","child.pid"),helper!.Id.ToString());
app.MapGet("/slow", async () => {await Task.Delay(15000); return "Slow";});
app.MapGet("/broken", () => Results.NotFound());
app.MapGet("/ready", () => "OK");
app.Run();`
	write(t, program, source)
	c, _ := parseConfig([]byte(seed))
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	app.Port = l.Addr().(*net.TCPAddr).Port
	c.Apps = []App{app}
	store := &Store{path: registry(root)}
	save := func() {
		b, _ := json.Marshal(c)
		write(t, store.path, string(b))
		if s := store.reload(); s.Error != "" {
			t.Fatal(s.Error)
		}
	}
	save()
	m := manager(root, exe, store)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	defer func() {
		for _, kind := range []bool{false, true} {
			r, _ := m.read(app.ID, kind)
			if r.owned(project) {
				if err := m.stop(r); err != nil {
					t.Error(err)
				}
			}
			if t.Failed() {
				b, _ := os.ReadFile(filepath.Join(appDir(root, app.ID), fileFor(kind)+".log"))
				t.Log(string(b))
			}
		}
	}()
	act := func(action string, build bool) (record, error) {
		return m.operate(ctx, Request{ID: app.ID, Action: action, Build: build})
	}
	if _, err := act("start", true); err == nil || !strings.Contains(err.Error(), "занят") {
		t.Fatal(err)
	}
	if _, err := act("stop", false); err == nil {
		t.Fatal("чужой слушатель")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := act("start", false); err == nil {
		t.Fatal("нет сборки")
	}
	first, err := act("start", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("первый PID", first.Child.PID, "порт", app.Port)
	pidFile, err := os.ReadFile(filepath.Join(path, "bin", "child.pid"))
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err = fmt.Sscan(string(pidFile), &pid); err != nil {
		t.Fatal(err)
	}
	child, err := identify(pid)
	if err != nil || !inJob(first.job(), child) {
		t.Fatal("дочерний процесс вне задания", err)
	}
	m = manager(root, exe, store)
	status := func(fresh string) {
		rows, err := m.statuses()
		if err != nil || len(rows) != 1 || !rows[0].Owned || rows[0].State != "running" || rows[0].Fresh != fresh {
			t.Fatal(rows, err)
		}
	}
	status("current")
	again, err := act("start", false)
	if err != nil || again.Child != first.Child {
		t.Fatal(again, err)
	}
	write(t, program, "invalid source")
	for until := time.Now().Add(6 * time.Second); time.Now().Before(until); {
		stats, err := m.statuses()
		if err != nil {
			t.Fatal(err)
		}
		if stats[0].Fresh == "stale" {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	status("stale")
	if _, err := act("restart", true); err == nil || !first.Child.live() {
		t.Fatal("сбой сборки повредил запущенный экземпляр", err)
	}
	write(t, program, source)
	next, err := act("restart", false)
	if err != nil || first.Child.live() || next.Child == first.Child {
		t.Fatal(next, err)
	}
	t.Log("второй PID", next.Child.PID)
	if child.live() {
		t.Fatal("после перезапуска остался дочерний процесс")
	}
	if _, err = act("stop", false); err != nil || next.Child.live() || !freePort(app.Port) {
		t.Fatal("остановка", err)
	}
	stopped, err := m.read(app.ID, false)
	if err != nil || stopped.Exit == nil || *stopped.Exit != 0 {
		t.Fatal("нет штатной остановки", stopped, err)
	}
	c.Apps[0].ReadyPath = "/broken"
	save()
	if _, err := act("start", false); err == nil || !strings.Contains(err.Error(), "404") || !freePort(app.Port) {
		t.Fatal("не обработан сбой готовности", err)
	}
	c.Apps[0].ReadyPath = "/slow"
	save()
	slow, cancelSlow := context.WithTimeout(ctx, 2*time.Second)
	defer cancelSlow()
	done := make(chan error, 1)
	go func() { _, err := m.operate(slow, Request{ID: app.ID, Action: "start"}); done <- err }()
	for slow.Err() == nil {
		m.mu.Lock()
		active := m.busy[lower(app.ID)] != ""
		m.mu.Unlock()
		if active {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := act("start", false); err == nil || !strings.Contains(err.Error(), "операция") {
		t.Fatal("двойной запуск", err)
	}
	if err := <-done; err == nil || !freePort(app.Port) {
		t.Fatal("отмена медленной операции", err)
	}
	buildCtx, abort := context.WithCancel(ctx)
	defer abort()
	go func() { _, err := m.operate(buildCtx, Request{ID: app.ID, Action: "build"}); done <- err }()
	var building record
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		building, _ = m.read(app.ID, true)
		if building.owned(project) {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	abort()
	if err := <-done; err == nil || building.Child.PID <= 0 || building.Child.live() {
		t.Fatal("отмена сборки", err)
	}
}
