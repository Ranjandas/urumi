// Command notices writes the licences of everything that is part of an Urumi release.
//
//	go run ./scripts/notices          write the file
//	go run ./scripts/notices -check   fail if the file is out of date
//
// It needs "pnpm install" first. It fails on a licence that is not in allowed, so that a person
// looks at it before it ships.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/Ranjandas/urumi/internal/sandbox"
)

// The web build copies this folder, so the app can link to the file.
const outFile = "web/public/third-party-notices.txt"

var allowed = []string{"MIT", "ISC", "Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "MPL-2.0", "OFL-1.1"}

// chosen resolves packages that offer a choice of licences.
var chosen = map[string]string{"(MPL-2.0 OR Apache-2.0)": "Apache-2.0"}

type component struct {
	name, version, license, source string
	files                          []string
}

var noticeFileRe = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|patents|thirdpartynotices)`)

func main() {
	check := flag.Bool("check", false, "fail if the file is out of date")
	flag.Parse()
	if err := run(*check); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func run(check bool) error {
	comps, err := goModules()
	if err != nil {
		return err
	}
	web, err := webPackages()
	if err != nil {
		return err
	}
	comps = append(comps, web...)
	comps = append(comps, component{
		name: "Funnel Display, Funnel Sans and JetBrains Mono fonts", license: "OFL-1.1",
		files: []string{"packages/tokens/fonts/OFL-LICENSE.txt"},
	})
	// The Windows download includes Microsoft's wxc-exec.exe, which runs the sandbox.
	comps = append(comps, component{
		name: "Microsoft eXecution Container (MXC) wxc-exec.exe, in the Windows download", version: sandbox.MXCVersion,
		license: "MIT", files: []string{"scripts/notices/mxc-LICENSE.txt"},
	})

	for _, c := range comps {
		if !slices.Contains(allowed, c.license) {
			return fmt.Errorf("%s has the licence %q, which is not in the allowed list in scripts/notices/main.go", c.name, c.license)
		}
		if len(c.files) == 0 {
			return fmt.Errorf("%s has no licence file", c.name)
		}
	}
	slices.SortFunc(comps, func(a, b component) int {
		return strings.Compare(strings.ToLower(a.name+" "+a.version), strings.ToLower(b.name+" "+b.version))
	})

	text, err := render(comps)
	if err != nil {
		return err
	}
	if check {
		// Git may check the file out with other line endings.
		old, err := os.ReadFile(outFile)
		if err != nil || !bytes.Equal(bytes.ReplaceAll(old, []byte("\r\n"), []byte("\n")), text) {
			return fmt.Errorf("%s is out of date: run \"go run ./scripts/notices\" and commit it", outFile)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(outFile), 0o755); err != nil {
		return err
	}
	return os.WriteFile(outFile, text, 0o644)
}

func render(comps []component) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("THIRD-PARTY NOTICES\n\nUrumi includes the software and fonts below. This file is made by scripts/notices.\n\n")
	for _, c := range comps {
		fmt.Fprintf(&b, "%s: %s\n", strings.TrimSpace(c.name+" "+c.version), c.license)
	}

	b.WriteString("\n\nSOURCE CODE UNDER THE MOZILLA PUBLIC LICENSE 2.0\n\n" +
		"Urumi uses these files unchanged. You can get their source code here:\n\n")
	for _, c := range comps {
		if c.license == "MPL-2.0" {
			fmt.Fprintf(&b, "%s %s\n  %s\n", c.name, c.version, c.source)
		}
	}

	// Many packages share one text, so print each text once.
	users := map[string][]string{}
	var order []string
	for _, c := range comps {
		for _, f := range c.files {
			raw, err := os.ReadFile(f)
			if err != nil {
				return nil, err
			}
			var lines []string
			for line := range strings.SplitSeq(strings.ToValidUTF8(string(raw), "?"), "\n") {
				lines = append(lines, strings.TrimRight(line, " \t\r"))
			}
			text := strings.Trim(strings.Join(lines, "\n"), "\n")
			if text == "" {
				continue
			}
			if _, seen := users[text]; !seen {
				order = append(order, text)
			}
			if user := strings.TrimSpace(c.name + " " + c.version); !slices.Contains(users[text], user) {
				users[text] = append(users[text], user)
			}
		}
	}
	for _, text := range order {
		fmt.Fprintf(&b, "\n\n%s\n%s\n%s\n\n%s\n", strings.Repeat("=", 80), strings.Join(users[text], "\n"), strings.Repeat("-", 80), text)
	}
	return b.Bytes(), nil
}

// goModules returns the modules linked into either program on any released system.
func goModules() ([]component, error) {
	seen := map[string]component{}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			cmd := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}", "./cmd/...")
			cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+arch, "CGO_ENABLED=0")
			cmd.Stderr = os.Stderr
			out, err := cmd.Output()
			if err != nil {
				return nil, fmt.Errorf("go list: %w", err)
			}
			for line := range strings.Lines(string(out)) {
				f := strings.Split(strings.TrimSpace(line), "\t")
				if len(f) != 3 || f[1] == "" || seen[f[0]].name != "" { // Urumi itself has no version.
					continue
				}
				c := component{name: f[0], version: f[1], source: "https://pkg.go.dev/" + f[0] + "@" + f[1]}
				if c.files, err = noticeFiles(f[2]); err != nil {
					return nil, err
				}
				if len(c.files) > 0 {
					c.license = classify(c.files[0])
				}
				if c.license == "MPL-2.0" {
					c.source = "https://proxy.golang.org/" + escapePath(f[0]) + "/@v/" + f[1] + ".zip"
				}
				seen[f[0]] = c
			}
		}
	}
	root, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return nil, err
	}
	goLicense := filepath.Join(strings.TrimSpace(string(root)), "LICENSE")
	comps := []component{{name: "Go", version: strings.TrimPrefix(runtime.Version(), "go"), license: classify(goLicense), files: []string{goLicense}}}
	for _, c := range seen {
		comps = append(comps, c)
	}
	return comps, nil
}

// escapePath writes capital letters the way the Go module proxy expects them.
func escapePath(path string) string {
	return regexp.MustCompile(`[A-Z]`).ReplaceAllStringFunc(path, func(s string) string { return "!" + strings.ToLower(s) })
}

// classify names a licence from the words that only that licence has.
func classify(file string) string {
	raw, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	text := strings.Join(strings.Fields(string(raw)), " ")
	switch {
	case strings.Contains(text, "Mozilla Public License"):
		return "MPL-2.0"
	case strings.Contains(text, "Apache License") && strings.Contains(text, "Version 2.0"):
		return "Apache-2.0"
	case strings.Contains(text, "Redistribution and use in source and binary forms"):
		if strings.Contains(text, "endorse or promote") {
			return "BSD-3-Clause"
		}
		return "BSD-2-Clause"
	case strings.Contains(text, "Permission is hereby granted, free of charge"):
		return "MIT"
	case strings.Contains(text, "Permission to use, copy, modify, and") && strings.Contains(text, "with or without fee"):
		return "ISC"
	}
	return "unknown"
}

func webPackages() ([]component, error) {
	cmd := exec.Command("pnpm", "licenses", "list", "--prod", "--filter", "web", "--json")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("pnpm licenses (run \"pnpm install\" first): %w", err)
	}
	var byLicense map[string][]struct {
		Name     string   `json:"name"`
		Versions []string `json:"versions"`
		Paths    []string `json:"paths"`
	}
	if err := json.Unmarshal(out, &byLicense); err != nil {
		return nil, err
	}
	var comps []component
	for license, pkgs := range byLicense {
		if c, ok := chosen[license]; ok {
			license = c
		}
		for _, p := range pkgs {
			if strings.HasPrefix(p.Name, "@types/") { // Types are not part of the build.
				continue
			}
			for i, dir := range p.Paths {
				files, err := noticeFiles(dir)
				if err != nil {
					return nil, err
				}
				comps = append(comps, component{name: p.Name, version: p.Versions[min(i, len(p.Versions)-1)], license: license, files: files})
			}
		}
	}

	// A build tool, but its base styles end up in the CSS.
	dir := "web/node_modules/tailwindcss"
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return nil, err
	}
	var tw struct{ Version, License string }
	if err := json.Unmarshal(raw, &tw); err != nil {
		return nil, err
	}
	files, err := noticeFiles(dir)
	return append(comps, component{name: "tailwindcss", version: tw.Version, license: tw.License, files: files}), err
}

func noticeFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && noticeFileRe.MatchString(e.Name()) {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	return files, nil
}
