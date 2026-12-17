package main

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormURL(t *testing.T) {
	text := "Сервис + 100% & «Проверка» / \"URL\""
	path := "Тема 4"
	empty := ""
	ids := "1, 23"
	f := Form{Path: "/search/{key}", Parameters: []Param{
		{Key: "key", Type: "string", In: "path"}, {Key: "q", Type: "string"}, {Key: "opt", Type: "string"},
		{Key: "state", Type: "bool", Default: false}, {Key: "n", Type: "int", Default: 0}, {Key: "ids", Type: "ids"},
		{Key: "omit", Type: "int", Default: 1},
	}}
	args := FormCall{Values: map[string]*string{"key": &path, "Q": &text, "opt": &empty, "ids": &ids, "omit": nil}}
	raw, err := buildLink(f, 5025, args)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := parsed.Query()
	if parsed.Path != "/search/Тема 4" || parsed.Host != "localhost:5025" || q.Get("q") != text || !q.Has("opt") || q.Get("state") != "false" || q.Get("n") != "0" || q.Has("omit") || q.Get("ids") != "1,23" {
		t.Fatal(raw)
	}
	for _, value := range []string{"..", "//host", "%2f", "..\\foo", "."} {
		args.Values["key"] = &value
		if _, err := buildLink(f, 5025, args); err == nil {
			t.Fatal(value)
		}
	}
	args.Values["key"] = &path
	args.Values["requestId"] = &text
	if _, err := buildLink(f, 5025, args); err == nil {
		t.Fatal("допущена подмена протокола")
	}
}
func TestScanner(t *testing.T) {
	root := fixture(t)
	c, _ := parseConfig([]byte(seed))
	a := example("One")
	a.Forms = []Form{{ID: "list", Path: "/list", Aliases: []string{"/List.aspx"}}, {ID: "stale", Path: "/old"}}
	c.Apps = []App{a}
	write(t, filepath.Join(root, "src", "Home.razor"), "@page \"/List\"\n@page \"/List.aspx\"\n@page \"/new\"")
	write(t, filepath.Join(root, "src", "Program.cs"), `app.MapGet("/helper", () => "ok");`)
	result := scan(root, c)
	kinds := []string{}
	for _, row := range result.Findings {
		kinds = append(kinds, row.Kind)
	}
	if result.Matched != 2 || result.Routes != 4 || strings.Join(kinds, ",") != "endpoint,missing,stale" {
		t.Fatal(result)
	}
}
func TestRegistryExamples(t *testing.T) {
	raw, err := readShared("../launcher.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := parseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	var visit func([]Form)
	visit = func(forms []Form) {
		for _, f := range forms {
			visit(f.Children)
			for _, p := range f.Presets {
				total++
				if _, err := buildLink(f, 5020, FormCall{Preset: p.ID}); err != nil {
					t.Errorf("%s/%s: %v", f.ID, p.ID, err)
				}
			}
		}
	}
	for _, a := range cfg.Apps {
		visit(a.Forms)
	}
	t.Log("Сценариев", total)
}
