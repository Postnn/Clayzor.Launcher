package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalAPI(t *testing.T) {
	t.Setenv("CLAY_LAUNCHER_TEST_NO_TRAY", "1")
	root := fixture(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	host := l.Addr().String()
	go serveListener(l, host, root, false)
	origin := "http://" + host
	request := func(url, method, authority, from, key, body string, want int) string {
		t.Helper()
		r, err := http.NewRequest(method, origin+url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Host = authority
		r.Header.Set("X-Clayzor-Client", "launcher")
		r.Header.Set("Origin", from)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Clayzor-Session", key)
		res, err := (&http.Client{Timeout: 4 * time.Second}).Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d вместо %d", method, url, res.StatusCode, want)
		}
		var data struct{ Key string }
		if url == "/api/session" && want == 200 {
			if err = json.NewDecoder(res.Body).Decode(&data); err != nil {
				t.Fatal(err)
			}
		}
		return data.Key
	}
	const api = "/api/command"
	request("/api/session", "GET", "outside.invalid", "", "", "", 403)
	request("/api/session", "GET", host, "https://outside.invalid", "", "", 403)
	key := request("/api/session", "GET", host, "", "", "", 200)
	if len(key) != 64 {
		t.Fatal("не выдан ключ")
	}
	request(api, "GET", host, origin, key, "", 405)
	request(api, "POST", host, origin, "", "{}", 403)
	request(api, "POST", host, "", key, "{}", 403)
	request(api, "POST", host, "https://outside.invalid", key, "{}", 403)
	request(api, "POST", host, origin, key, `{"action":"stop","pid":88}`, 400)
	request(api, "POST", host, origin, key, `{"action":"start","id":"../foo"}`, 409)
	request(api, "POST", host, origin, key, `{"action":"start","id":"unregistered"}`, 409)
	request(api, "POST", host, origin, key, `{"action":"shell"}`, 409)
	request(api, "POST", host, origin, key, `{"action":"status"}`, 200)
	request(api, "POST", host, origin, key, `{"action":"save","revision":"wrong","data":`+seed+`}`, 409)
}

func TestDispatcherIntegration(t *testing.T) {
	if os.Getenv("CLAY_INTEGRATION") != "1" {
		t.Skip("интеграционный тест")
	}
	t.Setenv("CLAY_LAUNCHER_TEST_NO_TRAY", "1")
	root := fixture(t)
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "local"))
	exe := filepath.Join(root, "Launcher.exe")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	write(t, filepath.Join(root, "Clayzor.sln"), "")
	app := example("One")
	app.Project = "src/One/One.csproj"
	project := filepath.Join(root, app.Project)
	os.MkdirAll(filepath.Dir(project), 0700)
	write(t, project, `<Project Sdk="Microsoft.NET.Sdk.Web"><PropertyGroup><TargetFramework>net10.0</TargetFramework><ImplicitUsings>enable</ImplicitUsings></PropertyGroup></Project>`)
	write(t, filepath.Join(filepath.Dir(project), "Program.cs"), `var app = WebApplication.CreateBuilder(args).Build();app.MapGet("/",()=>"OK");app.Run();`)
	c, _ := parseConfig([]byte(seed))
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	c.Server.Port = occupied.Addr().(*net.TCPAddr).Port
	app.Port, err = c.nextPort()
	if err != nil {
		t.Fatal(err)
	}
	// Тестовый проект работает на случайном порту вне основных приложений.
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	app.Port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	two := example("Two")
	two.Project = "src/Two/Two.csproj"
	two.Dependencies = []string{app.ID}
	two.Bindings = []Binding{{"URI_example", app.ID, "/search"}}
	two.Profile = "Development"
	two.Configuration = "Release"
	consumer := filepath.Join(root, "src", "Two")
	if err = os.MkdirAll(filepath.Join(consumer, "Properties"), 0700); err != nil {
		t.Fatal(err)
	}
	csproj, _ := os.ReadFile(project)
	write(t, filepath.Join(root, two.Project), string(csproj))
	write(t, filepath.Join(consumer, "Properties", "launchSettings.json"), `{"profiles":{"Development":{"commandName":"Project","environmentVariables":{"ASPNETCORE_ENVIRONMENT":"Development"}}}}`)
	write(t, filepath.Join(consumer, "Program.cs"), `var app = WebApplication.CreateBuilder(args).Build();app.MapGet("/",()=>app.Environment.EnvironmentName+" "+app.Configuration["URI_example"]);app.Run();`)
	spare := func() int {
		socket, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer socket.Close()
		return socket.Addr().(*net.TCPAddr).Port
	}
	two.Port = spare()
	missing := example("Missing")
	missing.Port = spare()
	c.Apps = []App{app, two, missing}
	c.Groups = []Group{{"pair", "Пара", []string{"Two", "One"}}, {"partial", "Частичная", []string{"Missing", "Two"}}}
	if err = writeJSON(registry(root), c); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, append([]string{"--root", root}, args...)...)
		data, err := cmd.CombinedOutput()
		return string(data), err
	}
	if out, err := run("serve"); err == nil {
		t.Fatal(out)
	}
	if err = occupied.Close(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		var ep endpoint
		if readJSON(endpointPath(root), &ep) == nil && ep.valid(root, exe) {
			run("stop", "Two")
			run("stop", "One")
			run("shutdown")
		}
	}()
	start := func() int {
		out, err := run("serve", "--json")
		if err != nil {
			t.Fatal(out, err)
		}
		var x struct{ PID int }
		if json.Unmarshal([]byte(out), &x) != nil || x.PID <= 0 {
			t.Fatal(out)
		}
		return x.PID
	}
	first := start()
	if start() != first {
		t.Fatal("два диспетчера")
	}
	temporary := spare()
	out, err := run("start", "One", "--build", "--port", fmt.Sprint(temporary), "--json")
	if err != nil {
		t.Fatal(out, err)
	}
	var proc struct{ PID int }
	if json.Unmarshal([]byte(out), &proc) != nil || proc.PID <= 0 {
		t.Fatal(out)
	}
	original, err := identify(proc.PID)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := run("logs", "One", "--tail", "10"); err != nil || !strings.Contains(out, "One") {
		t.Fatal(out, err)
	}
	shutdown := func() {
		out, err := run("shutdown")
		if err != nil {
			t.Fatal(out, err)
		}
		until := time.Now().Add(5 * time.Second)
		for !freePort(c.Server.Port) && time.Now().Before(until) {
			time.Sleep(50 * time.Millisecond)
		}
		if !freePort(c.Server.Port) {
			t.Fatal("не освобождён порт диспетчера")
		}
	}
	shutdown()
	if !original.live() {
		t.Fatal("приложение завершено вместе с диспетчером")
	}
	second := start()
	if first == second {
		t.Fatal("повторно использован PID")
	}
	out, err = run("status", "--json")
	if err != nil || !strings.Contains(out, fmt.Sprintf(`"pid":%d`, proc.PID)) || !strings.Contains(out, `"owned":true`) {
		t.Fatal(out, err)
	}
	t.Log("диспетчеры", first, second, "управляемый процесс", proc.PID)
	out, err = run("start-group", "partial", "--build", "--json")
	if err == nil || !strings.Contains(out, `"failures":1`) || !strings.Contains(out, `"state":"ready"`) {
		t.Fatal(out, err)
	}
	expect := func(port int) {
		res, err := (&http.Client{Timeout: 3 * time.Second}).Get(fmt.Sprintf("http://localhost:%d/", two.Port))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || string(body) != fmt.Sprintf("Development http://localhost:%d/search", port) {
			t.Fatal(string(body), err)
		}
		t.Log(string(body))
	}
	expect(temporary)
	if out, err = run("restart", "One", "--no-build"); err != nil {
		t.Fatal(out, err)
	}
	expect(temporary)
	if out, err = run("status", "--json"); err != nil || !strings.Contains(out, "отличаются") {
		t.Fatal(out, err)
	}
	if out, err = run("restart", "Two", "--no-build"); err != nil {
		t.Fatal(out, err)
	}
	expect(app.Port)
	if out, err = run("stop-group", "pair"); err != nil || original.live() || !freePort(two.Port) || !freePort(app.Port) {
		t.Fatal(out, err)
	}
	shutdown()
}
