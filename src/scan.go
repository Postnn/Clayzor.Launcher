package main

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var pageRoute = regexp.MustCompile(`(?m)^\s*@page\s+"(/[^"\r\n]*)"`)
var handlerRoute = regexp.MustCompile(`\bMap(?:Get|Post|Methods|Group|Put|Delete|Patch)\s*\(\s*"(/[^"\r\n]*)"`)
var soapRoute = regexp.MustCompile(`\.Path\s*=\s*"(/[^"\r\n]+\.asmx)"`)

type Finding struct {
	App    string `json:"app"`
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Source string `json:"source"`
}
type Scan struct {
	Forms    int       `json:"forms"`
	Routes   int       `json:"routes"`
	Matched  int       `json:"matched"`
	Findings []Finding `json:"findings"`
}

func scan(root string, c *Config) Scan {
	result := Scan{Findings: []Finding{}}
	for _, a := range c.Apps {
		project, err := projectFile(root, a)
		if err != nil {
			result.Findings = append(result.Findings, Finding{a.ID, a.Project, "unavailable", err.Error()})
			continue
		}
		declared := map[string]Form{}
		var walk func([]Form)
		walk = func(items []Form) {
			for _, f := range items {
				if f.Path == "" {
					walk(f.Children)
					continue
				}
				result.Forms++
				for _, p := range append([]string{f.Path}, f.Aliases...) {
					declared[lower(p)] = f
				}
			}
		}
		walk(a.Forms)
		seen := map[string]bool{}
		err = filepath.WalkDir(filepath.Dir(project), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				switch lower(d.Name()) {
				case "bin", "obj", "wwwroot", "node_modules", ".git", ".vs":
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			patterns := []*regexp.Regexp{handlerRoute, soapRoute}
			switch lower(filepath.Ext(path)) {
			case ".razor":
				patterns = []*regexp.Regexp{pageRoute}
			case ".cs":
			default:
				return nil
			}
			raw, err := readShared(path)
			if err != nil {
				return err
			}
			source, _ := filepath.Rel(root, path)
			text := strings.TrimPrefix(string(raw), "\ufeff")
			for _, pattern := range patterns {
				for _, match := range pattern.FindAllStringSubmatch(text, -1) {
					route := match[1]
					k := lower(route)
					if seen[k] {
						continue
					}
					seen[k] = true
					result.Routes++
					if _, ok := declared[k]; ok {
						result.Matched++
						continue
					}
					kind := "missing"
					switch {
					case k == "/error":
						kind = "error-page"
					case pattern == soapRoute:
						kind = "soap"
					case pattern == handlerRoute:
						kind = "endpoint"
					}
					result.Findings = append(result.Findings, Finding{a.ID, route, kind, filepath.ToSlash(source)})
				}
			}
			return nil
		})
		if err != nil {
			result.Findings = append(result.Findings, Finding{a.ID, a.Project, "unavailable", err.Error()})
			continue
		}
		for k, f := range declared {
			if !seen[k] {
				result.Findings = append(result.Findings, Finding{a.ID, k, "stale", f.ID})
			}
		}
	}
	sort.Slice(result.Findings, func(i, j int) bool {
		x, y := result.Findings[i], result.Findings[j]
		return x.App+" "+x.Path < y.App+" "+y.Path
	})
	return result
}
func printScan(r Scan) {
	fmt.Printf("Форм %d, маршрутов %d, зарегистрировано %d\n", r.Forms, r.Routes, r.Matched)
	for _, f := range r.Findings {
		fmt.Printf("%s %s %s (%s)\n", f.Kind, f.App, f.Path, f.Source)
	}
}
