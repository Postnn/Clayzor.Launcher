package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func output(value any) error { return json.NewEncoder(os.Stdout).Encode(value) }
func configCLI(root string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("укажите validate, scan, next-port, register или reload")
	}
	flags := flag.NewFlagSet("config", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "")
	path := registry(root)
	if args[0] == "validate" {
		flags.StringVar(&path, "file", path, "")
	}
	a := App{Forms: []Form{}, Configuration: "Debug"}
	auto := false
	if args[0] == "register" {
		flags.StringVar(&a.ID, "id", "", "")
		flags.StringVar(&a.Project, "project", "", "")
		flags.StringVar(&a.Title, "title", "", "")
		flags.StringVar(&a.Profile, "profile", "", "")
		flags.BoolVar(&auto, "auto-port", false, "")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("лишний аргумент %s", flags.Arg(0))
	}
	if args[0] == "register" {
		if !auto || a.ID == "" || a.Project == "" || a.Title == "" {
			return fmt.Errorf("нужны --id, --project, --title и --auto-port")
		}
		a.Project = filepath.ToSlash(a.Project)
		app, err := register(root, a)
		if err != nil {
			return err
		}
		if *asJSON {
			return output(app)
		}
		fmt.Printf("%s — %d\n", app.ID, app.Port)
		return nil
	}
	st := &Store{path: path}
	snap := st.reload()
	if snap.Error != "" {
		return fmt.Errorf("%s", snap.Error)
	}
	switch args[0] {
	case "scan":
		result := scan(root, snap.Config)
		if *asJSON {
			return output(result)
		}
		printScan(result)
		return nil
	case "validate":
		issues := []string{}
		for _, app := range snap.Config.Apps {
			if _, err := projectFile(root, app); err != nil {
				issues = append(issues, err.Error())
			}
		}
		if *asJSON {
			return output(map[string]any{"revision": snap.Revision, "apps": len(snap.Config.Apps), "warnings": issues})
		}
		fmt.Printf("Конфигурация прочитана. Приложений %d, версия %.12s\n", len(snap.Config.Apps), snap.Revision)
		for _, issue := range issues {
			fmt.Println(issue)
		}
	case "next-port":
		port, err := snap.Config.nextPort()
		if err != nil {
			return err
		}
		if *asJSON {
			return output(map[string]int{"port": port})
		}
		fmt.Println(port)
	default:
		return fmt.Errorf("неизвестная команда config %s", args[0])
	}
	return nil
}
