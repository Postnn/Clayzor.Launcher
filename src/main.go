package main

import (
	"embed"
	"encoding/json"
	"fmt"

	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

//go:embed web
var web embed.FS
var version = "dev"

func projectRoot(exe, explicit string) (string, error) {
	root := explicit
	if root == "" {
		root = filepath.Join(filepath.Dir(exe), "..", "..", "..")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	for _, name := range []string{"Clayzor.sln", "src"} {
		st, err := os.Stat(filepath.Join(root, name))
		if err != nil || st.IsDir() != (name == "src") {
			return "", fmt.Errorf("не найден %s в %s. Укажите --root", name, root)
		}
	}
	return root, nil
}

func openBrowser(url string) error {
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "rundll32.exe"), "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func run(args []string) error {
	var explicit string
	if len(args) >= 2 && args[0] == "--root" {
		explicit = args[1]
		args = args[2:]
	}
	command := strings.Join(args, " ")
	switch command {
	case "version":
		fmt.Println("Clayzor.Launcher", version)
		return nil
	case "--help":
		fmt.Println(usage)
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	root, err := projectRoot(exe, explicit)
	if err != nil {
		return err
	}
	if command == "root" {
		fmt.Println(root)
		return nil
	}
	if command == "__request-close" {
		return requestClose(root, func(text string) bool { return message(text, 0x134) })
	}
	if command == "__host" {
		return worker(root)
	}
	if len(args) == 2 && args[0] == "__serve" {
		port, err := strconv.Atoi(args[1])
		if err != nil {
			return err
		}
		return serve(root, exe, port)
	}
	if len(args) > 0 && args[0] == "config" {
		if len(args) > 1 && args[1] == "reload" {
			return cli(root, exe, args[1:])
		}
		return configCLI(root, args[1:])
	}
	return cli(root, exe, args)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		for _, arg := range os.Args[1:] {
			if arg == "--json" {
				json.NewEncoder(os.Stderr).Encode(map[string]string{"error": err.Error()})
				os.Exit(1)
			}
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
