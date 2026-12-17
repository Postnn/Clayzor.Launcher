package main

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

type FormCall struct {
	Preset string             `json:"preset,omitempty"`
	Values map[string]*string `json:"values,omitempty"`
}
type FormURL struct {
	URL  string `json:"url"`
	App  string `json:"app"`
	Form string `json:"form"`
}

func findForm(forms []Form, id string) *Form {
	for i := range forms {
		f := &forms[i]
		if f.Path != "" && strings.EqualFold(f.ID, id) {
			return f
		}
		if child := findForm(f.Children, id); child != nil {
			return child
		}
	}
	return nil
}
func (c *Config) lookupForm(id string) (*App, *Form, error) {
	for i := range c.Apps {
		a := &c.Apps[i]
		if f := findForm(a.Forms, id); f != nil {
			return a, f, nil
		}
	}
	return nil, nil, fmt.Errorf("форма %s не зарегистрирована", id)
}
func rawValue(value any) string {
	if list, ok := value.([]any); ok {
		items := []string{}
		for _, v := range list {
			items = append(items, fmt.Sprint(v))
		}
		return strings.Join(items, ",")
	}
	return fmt.Sprint(value)
}
func (p Param) fromText(raw string) (string, error) {
	var value any = raw
	switch p.Type {
	case "int":
		n, err := strconv.Atoi(raw)
		if err != nil {
			return "", fmt.Errorf("%s — ожидается целое число", p.Label)
		}
		value = n
	case "bool":
		if raw != "true" && raw != "false" {
			return "", fmt.Errorf("%s — ожидается true или false", p.Label)
		}
		value = raw == "true"
	case "ids":
		var list []any
		if raw != "" {
			for _, part := range strings.Split(raw, ",") {
				n, err := strconv.Atoi(strings.TrimSpace(part))
				if err != nil || n < 1 {
					return "", fmt.Errorf("%s — укажите положительные коды через запятую", p.Label)
				}
				list = append(list, n)
			}
		}
		value = list
	}
	if !p.accepts(value) || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("недопустимое значение поля «%s»", p.Label)
	}
	return rawValue(value), nil
}
func buildLink(f Form, port int, call FormCall) (string, error) {
	if port < 1 || port > 65535 || !validPath(f.Path) {
		return "", fmt.Errorf("некорректный адрес формы")
	}
	path := f.Path
	defs := map[string]Param{}
	values := map[string]string{}
	for _, p := range f.Parameters {
		k := lower(p.Key)
		defs[k] = p
		if p.Default != nil {
			values[k] = rawValue(p.Default)
		}
	}
	if call.Preset != "" {
		found := false
		for _, s := range f.Presets {
			if strings.EqualFold(s.ID, call.Preset) {
				for k, v := range s.Values {
					values[lower(k)] = rawValue(v)
				}
				found = true
				break
			}
		}
		if !found {
			return "", fmt.Errorf("неизвестный сценарий %s", call.Preset)
		}
	}
	seen := map[string]bool{}
	for name, v := range call.Values {
		k := lower(name)
		if _, ok := defs[k]; !ok || seen[k] {
			return "", fmt.Errorf("неизвестный или повторный параметр %s", name)
		}
		seen[k] = true
		if v == nil {
			delete(values, k)
		} else {
			values[k] = *v
		}
	}
	query := url.Values{}
	for _, p := range f.Parameters {
		raw, present := values[lower(p.Key)]
		if !present {
			if p.Required || p.In == "path" {
				return "", fmt.Errorf("заполните поле «%s»", p.Label)
			}
			continue
		}
		text, err := p.fromText(raw)
		if err != nil {
			return "", err
		}
		if p.In == "path" {
			if text == "" || text == "." || text == ".." || strings.ContainsAny(text, "\\/%?#:{}") {
				return "", fmt.Errorf("некорректный сегмент пути %s", p.Label)
			}
			path = strings.ReplaceAll(path, "{"+p.Key+"}", text)
		} else {
			if lower(p.Key) == "return" && f.Selector == "single" && text == "2" {
				return "", fmt.Errorf("форма поддерживает только одиночный выбор")
			}
			query.Set(p.Key, text)
		}
	}
	if strings.ContainsAny(path, "{}") || !validPath(path) {
		return "", fmt.Errorf("проверьте параметры пути")
	}
	u := url.URL{Scheme: "http", Host: fmt.Sprintf("localhost:%d", port), Path: path, RawQuery: query.Encode()}
	return u.String(), nil
}
func (d *dispatcher) form(ctx context.Context, c command) (FormURL, error) {
	snap := d.mgr.store.snapshot()
	if snap.Config == nil || snap.Error != "" || c.Revision != "" && c.Revision != snap.Revision {
		return FormURL{}, fmt.Errorf("проверьте актуальность реестра")
	}
	a, f, err := snap.Config.lookupForm(c.ID)
	if err != nil {
		return FormURL{}, err
	}
	port := c.Port
	if port == 0 {
		port = a.Port
	}
	if err = checkPort(snap.Config, *a, port); err != nil {
		return FormURL{}, err
	}
	link, err := buildLink(*f, port, c.FormCall)
	if err != nil {
		return FormURL{}, err
	}
	if c.Action == "open" {
		c.Action = "start"
		c.ID = a.ID
		c.Revision = snap.Revision
		// Все параметры проверяются до команды запуска.
		result, err := d.execute(ctx, c)
		if err != nil {
			return FormURL{}, err
		}
		step := result.(Step)
		if step.Port != port {
			link, err = buildLink(*f, step.Port, c.FormCall)
			if err != nil {
				return FormURL{}, err
			}
		}
	}
	if c.Kind == "browser" && c.Action == "open" {
		if err = navigate(d.ep.Root, link); err != nil {
			return FormURL{}, err
		}
	}
	return FormURL{link, a.ID, f.ID}, nil
}
