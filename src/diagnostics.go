package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Check struct {
	Path   string `json:"path"`
	Code   int    `json:"code"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}

func checkURL(ctx context.Context, client *http.Client, port int, path, mime string) Check {
	check := Check{Path: path, State: "error"}
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://localhost:%d%s", port, path), nil)
	if err != nil {
		check.Detail = "Неверный путь"
		return check
	}
	res, err := client.Do(req)
	if err != nil {
		check.Detail = "Нет ответа"
		return check
	}
	defer res.Body.Close()
	check.Code = res.StatusCode
	if res.StatusCode == 401 && strings.Contains(lower(strings.Join(res.Header.Values("WWW-Authenticate"), ",")), "negotiate") {
		check.State = "auth"
		check.Detail = "Требуется вход Windows. Проверьте в браузере."
		return check
	}
	if res.StatusCode != 200 {
		check.Detail = res.Status
		return check
	}
	if mime != "" && !strings.Contains(lower(res.Header.Get("Content-Type")), mime) {
		check.Detail = "Неверный тип содержимого"
		return check
	}
	if n, err := io.Copy(io.Discard, io.LimitReader(res.Body, 1024)); n == 0 || err != nil {
		check.Detail = "Пустой или недоступный ответ"
		return check
	}
	check.State = "ok"
	check.Detail = "Доступно"
	return check
}
func clientChecks(ctx context.Context, a App, port int) []Check {
	path := a.ReadyPath
	if path == "" {
		path = "/"
	}
	client := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	checks := []Check{checkURL(ctx, client, port, path, "")}
	if strings.EqualFold(a.ID, "Styles") {
		return checks
	}
	for _, item := range [][2]string{{"/_framework/blazor.web.js", "javascript"}, {"/_content/MudBlazor/MudBlazor.min.css", "text/css"}, {"/_content/Clayzor/css/clay.css", "text/css"}, {"/_content/Clayzor/js/claySelectAdvancedSearch.js", "javascript"}} {
		checks = append(checks, checkURL(ctx, client, port, item[0], item[1]))
	}
	return checks
}
func (m *Manager) diagnose(ctx context.Context, id string) ([]Check, error) {
	snap := m.store.snapshot()
	if snap.Config == nil {
		return nil, fmt.Errorf("%s", snap.Error)
	}
	a := snap.Config.find(id)
	if a == nil {
		return nil, fmt.Errorf("нет такого проекта")
	}
	rows, err := m.statuses()
	if err != nil {
		return nil, err
	}
	for _, s := range rows {
		if s.ID == a.ID && s.Actual > 0 && (s.State == "running" || s.State == "external") {
			ports, err := listeners()
			if err != nil || !ports.owner(s.Actual, s.PID) {
				return nil, fmt.Errorf("сменился владелец порта")
			}
			return clientChecks(ctx, *a, s.Actual), nil
		}
	}
	return nil, fmt.Errorf("нет подтверждённого слушателя приложения")
}
