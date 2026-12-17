package main

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"syscall"
)

func processUser(pid int) (string, error) {
	handle, err := syscall.OpenProcess(0x1000, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(handle)
	var token syscall.Token
	if err = syscall.OpenProcessToken(handle, syscall.TOKEN_QUERY, &token); err != nil {
		return "", err
	}
	defer token.Close()
	u, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String()
}

// Проверяем владельца именно клиентского конца TCP-соединения.
func localUser(remote string, server int) error {
	host, p, err := net.SplitHostPort(remote)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(p)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if !ip.IsLoopback() {
		return fmt.Errorf("ожидается локальное соединение")
	}
	rows, err := readTCP(4, server)
	if err != nil {
		return err
	}
	me, err := processUser(os.Getpid())
	if err != nil {
		return err
	}
	for _, row := range rows[port] {
		if row.IP.Equal(ip) {
			sid, err := processUser(row.PID)
			if err == nil && sid == me {
				return nil
			}
		}
	}
	return fmt.Errorf("не подтверждён пользователь Windows")
}
