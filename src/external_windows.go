package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Разрешена только просьба о штатной остановке отдельного локального apphost.
// Никакого завершения dotnet.exe, деревьев внешних процессов или IIS.
type externalTarget struct {
	ID       string
	Identity identity
	Port     int
	Revision string
}

func externalCandidate(root string, a App) (externalTarget, error) {
	project, err := projectFile(root, a)
	if err != nil {
		return externalTarget{}, err
	}
	procs, err := processes()
	if err != nil {
		return externalTarget{}, err
	}
	found := detect(procs, project, 0)
	if len(found) != 1 {
		return externalTarget{}, fmt.Errorf("не удалось однозначно определить экземпляр %s", a.ID)
	}
	id := found[0]
	if !id.appImage(project) || inside(filepath.Join(filepath.Dir(project), "bin", "Launcher"), id.Image) {
		return externalTarget{}, fmt.Errorf("остановка доступна только для отдельного apphost текущего проекта")
	}
	real, err := filepath.EvalSymlinks(id.Image)
	if err != nil || !strings.EqualFold(real, id.Image) {
		return externalTarget{}, fmt.Errorf("не подтверждён путь приложения")
	}
	user, err := processUser(id.PID)
	if err != nil {
		return externalTarget{}, err
	}
	self, err := processUser(os.Getpid())
	if err != nil || user != self {
		return externalTarget{}, fmt.Errorf("не подтверждён владелец приложения")
	}
	parent := procs[id.PID].ParentProcessID
	p := procs[int(parent)]
	switch lower(syscall.UTF16ToString(p.ExeFile[:])) {
	case "w3wp.exe", "iisexpress.exe", "services.exe", "":
		return externalTarget{}, fmt.Errorf("не подтверждён локальный запуск")
	}
	ports, err := listeners()
	if err != nil {
		return externalTarget{}, err
	}
	if !ports.owner(a.Port, id.PID) {
		return externalTarget{}, fmt.Errorf("нет однозначного владельца зарегистрированного порта")
	}
	for port, rows := range ports {
		for _, row := range rows {
			if row.PID == id.PID && (port != a.Port || !row.IP.IsLoopback()) {
				return externalTarget{}, fmt.Errorf("обнаружен другой слушатель")
			}
		}
	}
	return externalTarget{ID: a.ID, Identity: id, Port: a.Port}, nil
}

func (d *dispatcher) requestExternal(ctx context.Context, c command) (any, error) {
	s := d.mgr.store.reload()
	if s.Config == nil || s.Error != "" || c.Revision != "" && c.Revision != s.Revision {
		return nil, fmt.Errorf("реестр изменён или недоступен")
	}
	a := s.Config.find(c.ID)
	if a == nil {
		return nil, fmt.Errorf("нет приложения")
	}
	target, err := externalCandidate(d.ep.Root, *a)
	if err != nil {
		return nil, err
	}
	target.Revision = s.Revision
	// Помощник запускается без консоли. Повторно проверяет процесс и спрашивает владельца.
	data, _ := json.Marshal(target)
	cmd := exec.CommandContext(ctx, d.mgr.exe, "--root", d.ep.Root, "__request-close")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000, HideWindow: true}
	cmd.Stdin = strings.NewReader(string(data))
	if out, err := cmd.CombinedOutput(); err != nil {
		if len(out) == 0 {
			return nil, fmt.Errorf("не удалось запросить штатную остановку")
		}
		return nil, fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	for limit := time.Now().Add(10 * time.Second); time.Now().Before(limit); {
		if !target.Identity.live() && freePort(target.Port) {
			return map[string]string{"id": a.ID, "state": "stopped"}, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return nil, fmt.Errorf("приложение не освободило порт. Остановите его в исходной среде")
}

func requestClose(root string, confirm func(string) bool) error {
	var t externalTarget
	if err := json.NewDecoder(os.Stdin).Decode(&t); err != nil {
		return err
	}
	verify := func() error {
		snap := (&Store{path: registry(root)}).reload()
		if snap.Config == nil || snap.Revision != t.Revision {
			return fmt.Errorf("реестр изменён")
		}
		a := snap.Config.find(t.ID)
		if a == nil {
			return fmt.Errorf("проект недоступен")
		}
		now, err := externalCandidate(root, *a)
		if err != nil {
			return err
		}
		if now.Identity != t.Identity || now.Port != t.Port {
			return fmt.Errorf("процесс или порт изменился")
		}
		return nil
	}
	if err := verify(); err != nil {
		return err
	}
	if !confirm(fmt.Sprintf("Приложение %s запущено вне Launcher. Отправить ему Ctrl+C?\n\n%s\nPID %d, порт %d, запуск %s", t.ID, t.Identity.Image, t.Identity.PID, t.Port, t.Identity.started())) {
		return fmt.Errorf("отменено владельцем")
	}
	if err := verify(); err != nil {
		return err
	}
	ok, _, _ := kernel.NewProc("AttachConsole").Call(uintptr(t.Identity.PID))
	if ok == 0 {
		return fmt.Errorf("нет отдельной консоли. Остановите приложение в исходной среде")
	}
	defer kernel.NewProc("FreeConsole").Call()
	var ids [2]uint32
	n, _, _ := consoleList.Call(uintptr(unsafe.Pointer(&ids[0])), 2)
	if n != 2 || !(ids[0] == uint32(t.Identity.PID) && ids[1] == uint32(os.Getpid()) || ids[1] == uint32(t.Identity.PID) && ids[0] == uint32(os.Getpid())) || !t.Identity.live() {
		return fmt.Errorf("консоль используется другими процессами. Остановка запрещена")
	}
	ok, _, _ = kernel.NewProc("SetConsoleCtrlHandler").Call(0, 1)
	if ok == 0 {
		return fmt.Errorf("не удалось подготовить изолированный сигнал")
	}
	ok, _, err := consoleSignal.Call(0, 0)
	if ok == 0 {
		return err
	}
	return nil
}
