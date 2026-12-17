package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"

	"strings"
	"syscall"
	"time"
)

const usage = `Clayzor.Launcher [--root каталог] [команда] [--json]
Без аргументов открывает веб-панель. Для CLI браузер не нужен.
  version | root | serve [--port N] | shutdown
  list | status | diagnose ID | folder ID | ide ID
  open ID-формы [--preset сценарий] [--param ключ=значение] [--no-build] [--url-only]
  start ID | restart ID [--build | --no-build] [--configuration Debug|Release] [--port N] [--timeout секунды]
  start-group ID [--build] | stop-group ID
  build ID | stop ID | cancel ID
  logs ID [--kind build|run] [--tail N]
  config validate [--file путь] | config scan | config reload | config next-port
  config register --id ID --title Название --project src/.../Project.csproj --auto-port [--profile Development]
Действие start без --build использует готовую сборку. shutdown оставляет приложения запущенными.`

// Проверяем конкретный процесс и порт до первого запроса и после каждого подключения.
func (ep endpoint) call(ctx context.Context, exe string, c command) (json.RawMessage, error) {
	tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp4", fmt.Sprintf("127.0.0.1:%d", ep.Port))
		if err != nil {
			return nil, err
		}
		if !ep.valid(ep.Root, exe) {
			conn.Close()
			return nil, fmt.Errorf("адрес диспетчера изменился")
		}
		return conn, nil
	}}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	send := func(method, path, key string, body []byte) (json.RawMessage, error) {
		req, err := http.NewRequestWithContext(ctx, method, ep.url()+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("X-Clayzor-Client", "launcher")
		if key != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://"+ep.address())
			req.Header.Set("X-Clayzor-Session", key)
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
		if err != nil {
			return nil, err
		}
		if res.StatusCode != 200 {
			var failure struct{ Error string }
			if json.Unmarshal(data, &failure) == nil && failure.Error != "" {
				return nil, fmt.Errorf("%s", failure.Error)
			}
			return nil, fmt.Errorf("диспетчер вернул HTTP %d", res.StatusCode)
		}
		return data, nil
	}
	info, err := send("GET", "api/session", "", nil)
	if err != nil {
		return nil, err
	}
	var session struct {
		Key string
		PID int
	}
	if json.Unmarshal(info, &session) != nil || session.PID != ep.Host.PID || len(session.Key) != 64 {
		return nil, fmt.Errorf("не подтверждён диспетчер")
	}
	body, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return send("POST", "api/command", session.Key, body)
}
func connect(root, exe string, port int, spawn bool) (ep endpoint, err error) {
	path := endpointPath(root)
	err = withWriter(path+".connect", func() error {
		if readJSON(path, &ep) == nil && ep.valid(root, exe) {
			if port != 0 && port != ep.Port {
				return fmt.Errorf("уже работает диспетчер на порту %d", ep.Port)
			}
			return nil
		}
		if !spawn {
			return fmt.Errorf("диспетчер не запущен")
		}
		cmd := exec.Command(exe, "--root", root, "__serve", fmt.Sprint(port))
		cmd.Dir = root
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		if err := cmd.Start(); err != nil {
			return err
		}
		defer cmd.Process.Release()
		for start := time.Now(); time.Since(start) < 8*time.Second; {
			time.Sleep(90 * time.Millisecond)
			if readJSON(path, &ep) == nil && ep.valid(root, exe) {
				return nil
			}
			if _, err := identify(cmd.Process.Pid); err != nil {
				break
			}
		}
		return fmt.Errorf("диспетчер не запущен. Проверьте занятость порта и выберите свободный через serve --port N")
	})
	return ep, err
}

func cli(root, exe string, args []string) error {
	var c command
	launch := len(args) == 0
	if launch {
		args = []string{"serve"}
	}
	c.Action = args[0]
	args = args[1:]
	flags := flag.NewFlagSet(c.Action, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "")
	var noBuild, urlOnly bool
	switch c.Action {
	case "serve":
		flags.IntVar(&c.Port, "port", 0, "")
	case "status", "list", "reload", "shutdown":
	case "open", "start", "restart", "stop", "build", "cancel", "logs", "folder", "ide", "start-group", "stop-group", "diagnose":
		if len(args) == 0 || !ident.MatchString(args[0]) {
			return fmt.Errorf("укажите ID приложения")
		}
		c.ID = args[0]
		args = args[1:]
		if c.Action == "open" {
			c.Values = map[string]*string{}
			flags.StringVar(&c.Preset, "preset", "", "")
			flags.BoolVar(&urlOnly, "url-only", false, "")
			flags.Func("param", "", func(pair string) error {
				key, value, ok := strings.Cut(pair, "=")
				if !ok || key == "" || c.Values[lower(key)] != nil {
					return fmt.Errorf("ожидается уникальная пара ключ=значение")
				}
				c.Values[lower(key)] = &value
				return nil
			})
		}
		if c.Action == "open" || c.Action == "start-group" || c.Action == "start" || c.Action == "restart" || c.Action == "build" {
			flags.StringVar(&c.Configuration, "configuration", "", "")
			flags.IntVar(&c.Timeout, "timeout", 300, "")
			if c.Action != "build" {
				flags.IntVar(&c.Port, "port", 0, "")
				flags.BoolVar(&c.Build, "build", false, "")
				flags.BoolVar(&noBuild, "no-build", false, "")
			}
		}
		if c.Action == "logs" {
			flags.IntVar(&c.Tail, "tail", 100, "")
			flags.StringVar(&c.Kind, "kind", "run", "")
		}
	default:
		return fmt.Errorf("неизвестная команда. См. --help")
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || c.Build && noBuild || c.Port < 0 || c.Port > 65535 {
		return fmt.Errorf("неверные параметры команды")
	}
	if c.Action == "open" {
		if urlOnly {
			c.Action = "preview"
		} else if !noBuild {
			c.Build = true
		}
	}
	port := 0
	if c.Action == "serve" {
		port = c.Port
	}
	ep, err := connect(root, exe, port, c.Action != "shutdown" && c.Action != "cancel")
	if err != nil {
		return err
	}
	if c.Action == "serve" {
		if launch {
			return navigate(root, ep.url())
		}
		if *asJSON {
			return output(map[string]any{"url": ep.url(), "pid": ep.Host.PID})
		}
		fmt.Println(ep.url())
		return nil
	}
	timeout := c.Timeout
	if timeout <= 0 || timeout > 1800 {
		timeout = 300
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout+15)*time.Second)
	defer cancel()
	data, err := ep.call(ctx, exe, c)
	if err != nil {
		return err
	}
	if c.Action == "reload" {
		var snapshot Snapshot
		if err = json.Unmarshal(data, &snapshot); err != nil {
			return err
		}
		if snapshot.Error != "" {
			return fmt.Errorf("%s", snapshot.Error)
		}
	}
	if c.Action == "open" || c.Action == "preview" {
		var entry FormURL
		if err = json.Unmarshal(data, &entry); err != nil {
			return err
		}
		if !urlOnly {
			if err = navigate(root, entry.URL); err != nil {
				return err
			}
		}
		if *asJSON {
			return output(entry)
		}
		fmt.Println(entry.URL)
		return nil
	}
	if c.Action == "start-group" || c.Action == "stop-group" {
		var plan Plan
		if err = json.Unmarshal(data, &plan); err != nil {
			return err
		}
		if *asJSON {
			if err = output(plan); err != nil {
				return err
			}
		} else {
			for _, step := range plan.Steps {
				fmt.Println(step.ID, step.State, step.Error)
			}
		}
		if plan.Failures > 0 {
			return fmt.Errorf("ошибки в группе: %d", plan.Failures)
		}
		return nil
	}
	if *asJSON {
		_, err = os.Stdout.Write(data)
		return err
	}
	switch c.Action {
	case "status":
		var rows []Status
		if err = json.Unmarshal(data, &rows); err != nil {
			return err
		}
		for _, s := range rows {
			fmt.Printf("%-16s %-12s порт %d, активный %d, PID %d %s\n", s.ID, s.State, s.Port, s.Actual, s.PID, s.Note)
			for _, i := range s.Instances {
				fmt.Printf("  %s · %d · PID %d · %s\n", i.Source, i.Port, i.PID, i.Directory)
			}
		}
	case "list":
		var rows []App
		if err = json.Unmarshal(data, &rows); err != nil {
			return err
		}
		for _, a := range rows {
			fmt.Printf("%-16s %d  %s\n", a.ID, a.Port, a.Title)
		}
	case "logs":
		var rows []string
		if err = json.Unmarshal(data, &rows); err != nil {
			return err
		}
		fmt.Println(strings.Join(rows, "\n"))
	case "reload":
		var snap Snapshot
		if err = json.Unmarshal(data, &snap); err != nil {
			return err
		}
		if snap.Error != "" {
			return fmt.Errorf("%s", snap.Error)
		}
		fmt.Printf("Версия %.12s\n", snap.Revision)
	default:
		fmt.Print(string(data))
	}
	return nil
}
