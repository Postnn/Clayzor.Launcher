package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var user32 = syscall.NewLazyDLL("user32.dll")
var advapi = syscall.NewLazyDLL("advapi32.dll")
var notifyIcon = syscall.NewLazyDLL("shell32.dll").NewProc("Shell_NotifyIconW")

func utf(s string) *uint16  { p, _ := syscall.UTF16PtrFromString(s); return p }
func ptr(p *uint16) uintptr { return uintptr(unsafe.Pointer(p)) }
func message(question string, flags uintptr) bool {
	text, title := utf(question), utf("Clayzor Launcher")
	result, _, _ := user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), flags|0x10000)
	return result == 6
}
func confirmStartup(want bool) bool {
	if want {
		return message("Запускать панель Clayzor Launcher при входе текущего пользователя в Windows?", 0x124)
	}
	return message("Отключить запуск Clayzor Launcher при входе в Windows?", 0x124)
}

type loginStore interface {
	read(string) (string, error)
	apply(string, string) error
}
type runKey struct{ key syscall.Handle }

func (r runKey) read(name string) (string, error) {
	var kind uint32
	data := make([]uint16, 1024)
	size := uint32(len(data) * 2)
	err := syscall.RegQueryValueEx(r.key, utf(name), nil, &kind, (*byte)(unsafe.Pointer(&data[0])), &size)
	if err == syscall.ERROR_FILE_NOT_FOUND {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if kind != syscall.REG_SZ {
		return "", fmt.Errorf("неизвестный тип записи автозапуска")
	}
	return syscall.UTF16ToString(data), nil
}
func (r runKey) apply(name, value string) error {
	key := utf(name)
	var rc uintptr
	if value == "" {
		rc, _, _ = advapi.NewProc("RegDeleteValueW").Call(uintptr(r.key), uintptr(unsafe.Pointer(key)))
	} else {
		b, err := syscall.UTF16FromString(value)
		if err != nil {
			return err
		}
		rc, _, _ = advapi.NewProc("RegSetValueExW").Call(uintptr(r.key), uintptr(unsafe.Pointer(key)), 0, syscall.REG_SZ, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)*2))
	}
	if rc != 0 {
		return syscall.Errno(rc)
	}
	return nil
}
func loginValue(store loginStore, root, exe string, want *bool) (bool, error) {
	name := "Clayzor.Launcher." + digest([]byte(lower(root)))[:16]
	value, err := store.read(name)
	if err != nil {
		return false, err
	}
	line := fmt.Sprintf("\"%s\" serve", exe)
	if value != "" && !strings.EqualFold(value, line) {
		return false, fmt.Errorf("автозапуск указывает на другой файл. Настройка сохранена без изменений")
	}
	enabled := value != ""
	if want == nil || *want == enabled {
		return enabled, nil
	}
	if !*want {
		line = ""
	} else if len(syscall.StringToUTF16(line)) > 260 {
		return false, fmt.Errorf("слишком длинный путь")
	}
	if err = store.apply(name, line); err != nil {
		return enabled, err
	}
	return *want, nil
}
func loginSetting(ep endpoint, exe string, want *bool) (bool, error) {
	expected := filepath.Join(ep.Root, "tools", "Clayzor.Launcher", "artifacts", "Clayzor.Launcher.exe")
	if !strings.EqualFold(exe, expected) {
		return false, fmt.Errorf("автозапуск доступен только для EXE из artifacts")
	}
	var h syscall.Handle
	access := uint32(syscall.KEY_QUERY_VALUE)
	if want != nil {
		access |= syscall.KEY_SET_VALUE
	}
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, utf("Software\\Microsoft\\Windows\\CurrentVersion\\Run"), 0, access, &h); err != nil {
		return false, err
	}
	defer syscall.RegCloseKey(h)
	return loginValue(runKey{h}, ep.Root, exe, want)
}

// Win32 x64. Все обращения к окну трея проходят в одном потоке.
type wndClass struct {
	Style                              uint32
	Proc                               uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	Menu, Name                         *uint16
}
type trayIcon struct {
	Size               uint32
	Window             uintptr
	ID, Flags, Message uint32
	Icon               uintptr
	Tip                [128]uint16
	State, Mask        uint32
	Info               [256]uint16
	Version            uint32
	Title              [64]uint16
	InfoFlags          uint32
	GUID               [16]byte
	Balloon            uintptr
}

func ucall(name string, args ...uintptr) uintptr {
	ret, _, _ := user32.NewProc(name).Call(args...)
	return ret
}

func makeIcon() uintptr {
	var pixels [32 * 32]uint32
	var mask [128]byte
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			dx, dy := x-16, y-16
			d := dx*dx + dy*dy
			if d <= 244 {
				pixels[y*32+x] = 0xff3265ee
				if d > 35 && d < 117 && (dx < 0 || dy > 4 || dy < -4) {
					pixels[y*32+x] = 0xffffffff
				}
			}
		}
	}
	r, _, _ := user32.NewProc("CreateIcon").Call(0, 32, 32, 1, 32, uintptr(unsafe.Pointer(&mask[0])), uintptr(unsafe.Pointer(&pixels[0])))
	return r
}
func (d *dispatcher) trayLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const callback = 0x8001
	const quitMsg = 0x8002
	className := utf("ClayzorLauncherTray")
	module, _, _ := kernel.NewProc("GetModuleHandleW").Call(0)
	taskbar := ucall("RegisterWindowMessageW", ptr(utf("TaskbarCreated")))
	var icon trayIcon
	add := func() {
		ok, _, _ := notifyIcon.Call(0, uintptr(unsafe.Pointer(&icon)))
		d.tray.Store(ok != 0)
	}
	show := func() {
		go func() {
			if err := navigate(d.ep.Root, d.ep.url()); err != nil {
				message(err.Error(), 0x10)
			}
		}()
	}
	menu := func(hwnd uintptr) {
		h := ucall("CreatePopupMenu")
		if h == 0 {
			return
		}
		defer ucall("DestroyMenu", h)
		for i, text := range []string{"Открыть Launcher", "Открыть папку Clayzor", "Перечитать реестр", "Завершить Launcher"} {
			buf := utf(text)
			user32.NewProc("AppendMenuW").Call(h, 0, uintptr(i+1), uintptr(unsafe.Pointer(buf)))
		}
		var pos struct{ X, Y int32 }
		user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pos)))
		ucall("SetForegroundWindow", hwnd)
		choice := ucall("TrackPopupMenu", h, 0x102, uintptr(pos.X), uintptr(pos.Y), 0, hwnd, 0)
		ucall("PostMessageW", hwnd, 0, 0, 0)
		switch choice {
		case 1:
			show()
		case 2:
			openProgram(filepath.Join(os.Getenv("SystemRoot"), "explorer.exe"), d.ep.Root)
		case 3:
			d.mgr.store.reload()
		case 4:
			if message("Завершить Launcher? Запущенные приложения продолжат работать.", 0x124) {
				if _, err := d.execute(ctx, command{Request: Request{Action: "shutdown"}}); err != nil {
					message(err.Error(), 0x30)
				}
			}
		}
	}
	wndproc := syscall.NewCallback(func(hwnd, msg, w, l uintptr) uintptr {
		switch msg {
		case callback:
			switch l {
			case 0x202:
				show()
			case 0x205, 0x7b:
				menu(hwnd)
			}
			return 0
		case quitMsg:
			ucall("PostQuitMessage", 0)
			return 0
		case taskbar:
			if icon.Window != 0 {
				add()
			}
			return 0
		}
		return ucall("DefWindowProcW", hwnd, msg, w, l)
	})
	wc := wndClass{Instance: module, Name: className, Proc: wndproc}
	atom, _, _ := user32.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return
	}
	defer ucall("UnregisterClassW", atom, module)
	hwnd := ucall("CreateWindowExW", 0, atom, 0, 0, 0, 0, 0, 0, 0, 0, module, 0)
	if hwnd == 0 {
		return
	}
	defer ucall("DestroyWindow", hwnd)
	icon = trayIcon{Size: uint32(unsafe.Sizeof(icon)), Window: hwnd, ID: 1, Flags: 7, Message: callback, Icon: makeIcon()}
	if icon.Icon == 0 {
		return
	}
	defer ucall("DestroyIcon", icon.Icon)
	copy(icon.Tip[:], syscall.StringToUTF16("Clayzor Launcher · "+d.host))
	add()
	defer notifyIcon.Call(2, uintptr(unsafe.Pointer(&icon)))
	go func() { <-ctx.Done(); ucall("PostMessageW", hwnd, quitMsg, 0, 0) }()
	var msg [48]byte
	for {
		r, _, _ := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		user32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg[0])))
		user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg[0])))
	}
	d.tray.Store(false)
}
