package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var tcpTable = syscall.NewLazyDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")
var imageName = kernel.NewProc("QueryFullProcessImageNameW")
var jobCreate = kernel.NewProc("CreateJobObjectW")
var jobSet = kernel.NewProc("SetInformationJobObject")
var jobAssign = kernel.NewProc("AssignProcessToJobObject")
var jobOpen = kernel.NewProc("OpenJobObjectW")
var jobMember = kernel.NewProc("IsProcessInJob")
var consoleSignal = kernel.NewProc("GenerateConsoleCtrlEvent")
var consoleList = kernel.NewProc("GetConsoleProcessList")

// Junction и прочие точки повторной обработки запрещены даже до разрешения пути.
func checkSegments(root, relative string) error {
	if !filepath.IsLocal(relative) {
		return fmt.Errorf("ожидается локальный путь")
	}
	for _, part := range strings.Split(filepath.ToSlash(relative), "/") {
		root = filepath.Join(root, part)
		ptr, err := syscall.UTF16PtrFromString(root)
		if err != nil {
			return err
		}
		attrs, err := syscall.GetFileAttributes(ptr)
		if err != nil {
			return &os.PathError{Op: "проверка пути", Path: root, Err: err}
		}
		if attrs&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("перенаправление пути запрещено: %s", root)
		}
	}
	return nil
}

// TCP_TABLE_OWNER_PID_LISTENER, таблицы MIB_TCPROW_OWNER_PID и MIB_TCP6ROW_OWNER_PID.
type listenerInfo struct {
	PID int
	IP  net.IP
}
type portsMap map[int][]listenerInfo

func listeners() (portsMap, error) {
	return readTCP(3, 0)
}

func readTCP(class, serverPort int) (portsMap, error) {
	ports := portsMap{}
	for _, v := range []struct{ family, stride, offset int }{{syscall.AF_INET, 24, 8}, {syscall.AF_INET6, 56, 20}} {
		var n uint32
		var data []byte
		for i := 0; i < 6; i++ {
			var ptr *byte
			if len(data) > 0 {
				ptr = &data[0]
			}
			rc, _, _ := tcpTable.Call(uintptr(unsafe.Pointer(ptr)), uintptr(unsafe.Pointer(&n)), 0, uintptr(v.family), uintptr(class), 0)
			if rc == 0 {
				break
			}
			if rc != 122 || n > 64<<20 || i == 5 {
				return nil, fmt.Errorf("таблица TCP: %w", syscall.Errno(rc))
			}
			data = make([]byte, n)
		}
		if len(data) < 4 {
			return nil, fmt.Errorf("неполная таблица TCP")
		}
		count := int(binary.LittleEndian.Uint32(data))
		if count > (len(data)-4)/v.stride {
			return nil, fmt.Errorf("неверная длина таблицы TCP")
		}
		for i := 0; i < count; i++ {
			row := data[4+i*v.stride:]
			if serverPort != 0 {
				offset := 16
				remote := net.IP(row[12:16])
				if v.family == syscall.AF_INET6 {
					offset = 44
					remote = net.IP(row[24:40])
				}
				if !remote.IsLoopback() || int(binary.BigEndian.Uint16(row[offset:])) != serverPort {
					continue
				}
			}
			port := int(binary.BigEndian.Uint16(row[v.offset:]))
			pid := int(binary.LittleEndian.Uint32(row[v.stride-4:]))
			ip := net.IP(row[:16])
			if v.family == syscall.AF_INET {
				ip = net.IP(row[4:8])
			}
			ports[port] = append(ports[port], listenerInfo{pid, ip})
		}
	}
	return ports, nil
}
func (ports portsMap) owner(port int, pid int) bool {
	if pid <= 0 || len(ports[port]) == 0 {
		return false
	}
	for _, l := range ports[port] {
		if l.PID != pid || !l.IP.IsLoopback() {
			return false
		}
	}
	return true
}

type identity struct {
	PID     int    `json:"pid"`
	Image   string `json:"image"`
	Created int64  `json:"created"`
}

func identify(pid int) (identity, error) {
	h, err := syscall.OpenProcess(0x1000, false, uint32(pid))
	if err != nil {
		return identity{}, err
	}
	defer syscall.CloseHandle(h)
	return identityOf(h, pid)
}
func identityOf(h syscall.Handle, pid int) (identity, error) {
	var c, e, k, u syscall.Filetime
	if err := syscall.GetProcessTimes(h, &c, &e, &k, &u); err != nil {
		return identity{}, err
	}
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	ok, _, err := imageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if ok == 0 {
		return identity{}, err
	}
	return identity{pid, syscall.UTF16ToString(buf[:n]), c.Nanoseconds()}, nil
}
func (id identity) live() bool      { now, err := identify(id.PID); return err == nil && id == now }
func (id identity) started() string { return time.Unix(0, id.Created).Local().Format(time.RFC3339) }
func processes() (map[int]syscall.ProcessEntry32, error) {
	h, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(h)
	var p syscall.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	out := map[int]syscall.ProcessEntry32{}
	for err = syscall.Process32First(h, &p); err == nil; err = syscall.Process32Next(h, &p) {
		out[int(p.ProcessID)] = p
	}
	if err != syscall.ERROR_NO_MORE_FILES {
		return nil, err
	}
	return out, nil
}
func appName(path string) string { return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)) }
func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}
func (id identity) appImage(project string) bool {
	return strings.EqualFold(filepath.Base(id.Image), appName(project)+".exe") && inside(filepath.Join(filepath.Dir(project), "bin"), id.Image)
}

// Только отдельный служебный процесс с собственной консолью вызывает этот метод.
// Он входит в задание до старта дочернего приложения. Дескриптор не наследуется.
func containHost(name string) (syscall.Handle, error) {
	key, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	job, _, e := jobCreate.Call(0, uintptr(unsafe.Pointer(key)))
	if job == 0 {
		return 0, e
	}
	h := syscall.Handle(job)
	if e == syscall.ERROR_ALREADY_EXISTS {
		syscall.CloseHandle(h)
		return 0, e
	}
	// JOBOBJECT_EXTENDED_LIMIT_INFORMATION для Windows x64, LimitFlags на смещении 16.
	var limits [144]byte
	binary.LittleEndian.PutUint32(limits[16:], 0x2000) // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	ok, _, err := jobSet.Call(job, 9, uintptr(unsafe.Pointer(&limits[0])), uintptr(len(limits)))
	if ok == 0 {
		syscall.CloseHandle(h)
		return 0, err
	}
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		syscall.CloseHandle(h)
		return 0, err
	}
	ok, _, err = jobAssign.Call(job, uintptr(self))
	if ok == 0 {
		syscall.CloseHandle(h)
		return 0, err
	}
	return h, nil
}
func inJob(name string, id identity) bool {
	key, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	job, _, _ := jobOpen.Call(4, 0, uintptr(unsafe.Pointer(key)))
	if job == 0 {
		return false
	}
	defer syscall.CloseHandle(syscall.Handle(job))
	h, err := syscall.OpenProcess(0x1000, false, uint32(id.PID))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	now, err := identityOf(h, id.PID)
	if err != nil || now != id {
		return false
	}
	var member int32
	ok, _, _ := jobMember.Call(uintptr(h), job, uintptr(unsafe.Pointer(&member)))
	return ok != 0 && member != 0
}

// CTRL_C_EVENT не должен попасть в терминал пользователя или несвязанный процесс.
func notifyConsole(job string, child identity) bool {
	var ids [128]uint32
	n, _, _ := consoleList.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	if n < 2 || n > uintptr(len(ids)) {
		return false
	}
	target := false
	for _, pid := range ids[:n] {
		if int(pid) == os.Getpid() {
			continue
		}
		id, err := identify(int(pid))
		if err != nil || !inJob(job, id) {
			return false
		}
		if id == child {
			target = true
		}
	}
	if !target {
		return false
	}
	ok, _, _ := consoleSignal.Call(0, 0)
	return ok != 0
}
