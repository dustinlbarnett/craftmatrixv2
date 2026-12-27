package licenses

import (
	"errors"
	"flag"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write go.txt again")

// separator stands between two notices. web/vite.config.ts reads the format too.
var separator = "\n" + strings.Repeat("=", 80) + "\n"

func TestGoNotices(t *testing.T) {
	want := goNotices(t)
	if *update {
		if err := os.WriteFile("go.txt", []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if Go != want {
		t.Error("go.txt does not match the Go modules in use. Run: go test ./licenses -update")
	}
}

// goNotices lists what is linked into the two programs, by license text.
func goNotices(t *testing.T) string {
	modules := map[string]string{} // its line in the list: its folder
	for _, arch := range []string{"amd64", "arm64"} {
		c := exec.Command("go", "list", "-deps", "-f", `{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} https://pkg.go.dev/{{.Path}}@{{.Version}}{{"\t"}}{{.Dir}}{{end}}{{end}}`, "../cmd/api", "../cmd/agent")
		c.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
		c.Stderr = os.Stderr
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(out)) {
			if name, dir, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
				modules[name] = dir
			}
		}
	}
	byText := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(modules)) {
		text := legalFiles(t, modules[name])
		byText[text] = append(byText[text], name)
	}
	goText := legalFiles(t, runtime.GOROOT())
	byText[goText] = append([]string{"Go standard library https://go.dev"}, byText[goText]...)

	var notices []string
	for text, names := range byText {
		notices = append(notices, kind(t, names[0], text)+"\n"+strings.Join(names, "\n")+"\n\n"+text+"\n")
	}
	slices.SortFunc(notices, func(a, b string) int {
		_, a, _ = strings.Cut(a, "\n")
		_, b, _ = strings.Cut(b, "\n")
		return strings.Compare(a, b)
	})
	return strings.Join(notices, separator)
}

var legalFile = regexp.MustCompile(`(?i)^(licen[sc]e|copying|notice)(\.(md|txt))?$`)

func legalFiles(t *testing.T, dir string) string {
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, f := range files {
		if !legalFile.MatchString(f.Name()) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		texts = append(texts, strings.Trim(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n"))
	}
	if len(texts) == 0 {
		t.Fatalf("%s has no license file, so it may not be passed on", dir)
	}
	return strings.Join(texts, "\n\n")
}

// kind names a license. A new kind needs a person to read what it asks for.
func kind(t *testing.T, name, text string) string {
	has := func(s string) bool { return strings.Contains(strings.Join(strings.Fields(text), " "), s) }
	switch {
	case has("Mozilla Public License Version 2.0"):
		return "MPL-2.0"
	case has("Apache License Version 2.0"):
		return "Apache-2.0"
	case has("Permission is hereby granted, free of charge"):
		return "MIT"
	case has("Redistribution and use in source and binary forms") && has("Neither the name"):
		return "BSD-3-Clause"
	}
	t.Fatalf("the license of %s is of a new kind. Check what it asks for and add it here", name)
	return ""
}
