package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

type Step struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	State  string `json:"state"`
	Port   int    `json:"port,omitempty"`
	PID    int    `json:"pid,omitempty"`
	Error  string `json:"error,omitempty"`
}
type Plan struct {
	Steps    []Step `json:"steps"`
	Failures int    `json:"failures"`
}

func (c *Config) sequence(keys []string, dependencies bool) ([]App, error) {
	var order []App
	seen := map[string]bool{}
	var add func(string) error
	add = func(key string) error {
		a := c.find(key)
		if a == nil {
			return fmt.Errorf("неизвестное приложение %s", key)
		}
		if seen[a.ID] {
			return nil
		}
		seen[a.ID] = true
		if dependencies {
			for _, id := range a.Dependencies {
				if err := add(id); err != nil {
					return err
				}
			}
		}
		order = append(order, *a)
		return nil
	}
	for _, key := range keys {
		if err := add(key); err != nil {
			return nil, err
		}
	}
	return order, nil
}
func (c *Config) members(id string) ([]string, error) {
	for _, g := range c.Groups {
		if strings.EqualFold(g.ID, id) {
			return g.Apps, nil
		}
	}
	return nil, fmt.Errorf("неизвестная группа %s", id)
}

func (m *Manager) batch(ctx context.Context, c command) (Plan, error) {
	plan := Plan{}
	snap := m.store.reload()
	if snap.Error != "" {
		return plan, fmt.Errorf("%s", snap.Error)
	}
	cfg := snap.Config
	if c.Revision != "" && c.Revision != snap.Revision {
		return plan, fmt.Errorf("реестр изменился")
	}
	keys := []string{c.ID}
	var err error
	group := c.Action == "start-group" || c.Action == "stop-group"
	stopping := c.Action == "stop-group"
	if group {
		if len(c.IDs) != 0 {
			keys = c.IDs
		} else {
			keys, err = cfg.members(c.ID)
			if err != nil {
				return plan, err
			}
		}
		if c.Port != 0 {
			return plan, fmt.Errorf("группа использует зарегистрированные порты")
		}
	}
	order, err := cfg.sequence(keys, true)
	if err != nil {
		return plan, err
	}
	if stopping {
		slices.Reverse(order)
	}
	statuses, err := m.statuses()
	if err != nil {
		return plan, err
	}
	current := map[string]Status{}
	for _, s := range statuses {
		if s.State != "detached" {
			current[lower(s.ID)] = s
		}
	}
	failed := map[string]bool{}
	for _, app := range order {
		if ctx.Err() != nil {
			return plan, ctx.Err()
		}
		req := c.Request
		req.ID = app.ID
		if stopping {
			// Неявные зависимости могут обслуживать другие проекты.
			if !slices.ContainsFunc(keys, func(k string) bool { return strings.EqualFold(k, app.ID) }) {
				continue
			}
			req.Action = "stop"
		} else if group || !strings.EqualFold(app.ID, c.ID) {
			req.Action = "start"
			req.Port = 0
		}
		st := current[lower(app.ID)]
		if req.Action == "start" && req.Port != 0 && req.Port != st.Actual {
			for _, inst := range st.Instances {
				if inst.Port == req.Port {
					st.State = "external"
					st.Actual = inst.Port
					st.PID = inst.PID
					st.Owned = false
					break
				}
			}
		}
		step := Step{ID: app.ID, Action: req.Action, State: "pending", Port: app.Port}
		if req.Port > 0 {
			step.Port = req.Port
		}
		if !stopping {
			for _, dep := range app.Dependencies {
				if failed[lower(dep)] {
					step.Error = "Не запущена зависимость " + dep
					break
				}
			}
		}
		if step.Error == "" {
			switch {
			case stopping && !st.Owned:
				step.State = "skipped"
			case req.Action == "start" && st.State == "external" && st.Actual > 0 && (req.Port == 0 || req.Port == st.Actual):
				ports, e := listeners()
				if e != nil || !ports.owner(st.Actual, st.PID) || checkPort(cfg, app, st.Actual) != nil {
					step.Error = "Не подтверждён порт внешнего экземпляра"
					break
				}
				step.State = "external"
				step.Port = st.Actual
				step.PID = st.PID
			case !stopping && st.State == "external":
				step.Error = "Внешний процесс. Перезапуск требует отдельного подтверждения"
			default:
				if fresh := m.store.reload(); fresh.Revision != snap.Revision || fresh.Error != "" {
					return plan, fmt.Errorf("реестр изменился во время запуска")
				}
				if req.Action == "start" && st.Owned && req.Port == 0 {
					req.Port = st.Actual
				}
				r, e := m.operate(ctx, req)
				if e != nil {
					step.Error = e.Error()
				} else if stopping {
					step.State = "stopped"
				} else {
					step.PID = r.Child.PID
					step.Port = r.Port
					step.State = "ready"
				}
			}
		}
		if step.Error != "" {
			step.State = "error"
			failed[lower(app.ID)] = true
			plan.Failures++
		}
		plan.Steps = append(plan.Steps, step)
	}
	return plan, nil
}
