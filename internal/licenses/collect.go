package licenses

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const (
	// homeFSURL is the project page of HomeFS itself.
	homeFSURL = "https://github.com/aethiopicuschan/homefs"
	// goURL is the license page of the Go project.
	goURL = "https://go.dev/LICENSE"
	// pkgSiteURL is the prefix of the pkg.go.dev page of a module.
	pkgSiteURL = "https://pkg.go.dev/"
)

// SPDX identifiers of the licenses that DetectLicense recognizes.
const (
	MIT        = "MIT"
	BSD3Clause = "BSD-3-Clause"
	BSD2Clause = "BSD-2-Clause"
	Apache20   = "Apache-2.0"
	ISC        = "ISC"
)

// licenseFilePrefixes are the (upper-case) name prefixes of the files that
// are copied from a module.
var licenseFilePrefixes = []string{"LICENSE", "LICENCE", "COPYING", "NOTICE", "PATENTS"}

// mainLicensePrefixes are the prefixes of the files that state the license
// itself; NOTICE and PATENTS files only add to it.
var mainLicensePrefixes = []string{"LICENSE", "LICENCE", "COPYING"}

// shippedArchs are the architectures HomeFS is released for (GOOS is always
// linux). The dependencies of every one are listed, so the result covers all
// release binaries and does not depend on the machine that runs Collect.
var shippedArchs = []string{"amd64", "arm64"}

// goListFormat prints one line per package: the path, version, directory and
// main flag of its module. Packages of the standard library print nothing.
const goListFormat = "{{with .Module}}{{.Path}}\t{{.Version}}\t{{.Dir}}\t{{.Main}}{{end}}"

// runner runs the go command with args in dir, with env added to the
// environment, and returns its standard output.
type runner func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error)

// runGo runs the real go command.
func runGo(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// Collect returns the licenses of the software compiled into the HomeFS
// binary built from the module in moduleRoot: HomeFS itself, the Go standard
// library and every module the main package depends on (sorted by path), as
// built for Linux without cgo. It runs the go command, which needs the
// dependencies in the module cache.
func Collect(ctx context.Context, moduleRoot string) ([]Module, error) {
	return collect(ctx, moduleRoot, runGo)
}

func collect(ctx context.Context, moduleRoot string, run runner) ([]Module, error) {
	homefs, err := readModule("HomeFS", "", homeFSURL, []string{filepath.Join(moduleRoot, "LICENSE")})
	if err != nil {
		return nil, err
	}

	out, err := run(ctx, moduleRoot, nil, "env", "GOROOT")
	if err != nil {
		return nil, err
	}
	goroot := strings.TrimSpace(string(out))
	if goroot == "" {
		return nil, errors.New("go env GOROOT printed nothing")
	}
	var stdFiles []string
	for _, name := range []string{"LICENSE", "PATENTS"} {
		p, err := goRootFile(goroot, name)
		if err != nil {
			return nil, err
		}
		stdFiles = append(stdFiles, p)
	}
	std, err := readModule("Go standard library", "", goURL, stdFiles)
	if err != nil {
		return nil, err
	}

	var lists []byte
	for _, arch := range shippedArchs {
		// GOFLAGS is pinned so that -tags or -mod=vendor in the environment
		// of the developer cannot change the dependency set.
		env := []string{"GOOS=linux", "GOARCH=" + arch, "CGO_ENABLED=0", "GOWORK=off", "GOFLAGS=-mod=readonly"}
		out, err := run(ctx, moduleRoot, env, "list", "-deps", "-f", goListFormat, ".")
		if err != nil {
			return nil, err
		}
		lists = append(lists, out...)
		if len(out) > 0 && out[len(out)-1] != '\n' {
			lists = append(lists, '\n')
		}
	}
	deps, err := parseGoList(lists)
	if err != nil {
		return nil, err
	}
	mods := []Module{homefs, std}
	for _, d := range deps {
		files, err := licenseFiles(d.dir)
		if err != nil {
			return nil, fmt.Errorf("module %s: %w", d.path, err)
		}
		paths := make([]string, len(files))
		for i, f := range files {
			paths[i] = filepath.Join(d.dir, f)
		}
		m, err := readModule(d.path, d.version, pkgSiteURL+d.path, paths)
		if err != nil {
			return nil, err
		}
		mods = append(mods, m)
	}
	return mods, nil
}

// dependency is a module listed by go list.
type dependency struct {
	path, version, dir string
}

// parseGoList parses the output of go list with goListFormat. It skips the
// main module and the standard library, removes duplicates and sorts the
// modules by path.
func parseGoList(out []byte) ([]dependency, error) {
	seen := map[string]bool{}
	var deps []dependency
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 4 {
			return nil, fmt.Errorf("unexpected go list output %q", line)
		}
		path, version, dir, isMain := fields[0], fields[1], fields[2], fields[3]
		if isMain == "true" || seen[path] {
			continue
		}
		seen[path] = true
		if dir == "" {
			return nil, fmt.Errorf("module %s is not in the module cache; run go mod download", path)
		}
		deps = append(deps, dependency{path: path, version: version, dir: dir})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(deps, func(a, b dependency) int { return strings.Compare(a.path, b.path) })
	return deps, nil
}

// licenseFiles returns the names of the license files in the top directory
// of a module (LICENSE*, LICENCE*, COPYING*, NOTICE* and PATENTS*, in any
// case), sorted. It fails if there are none.
func licenseFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && hasPrefix(e.Name(), licenseFilePrefixes) && filepath.Ext(e.Name()) != ".go" {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no license file in %s", dir)
	}
	slices.Sort(names)
	return names, nil
}

// hasPrefix reports whether the upper-case name starts with one of prefixes.
func hasPrefix(name string, prefixes []string) bool {
	upper := strings.ToUpper(name)
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(upper, p) })
}

// goRootFile returns the path of the file name of the Go distribution in
// goroot. Some packagings move the files at the top of GOROOT one directory
// up (Homebrew installs GOROOT in <prefix>/libexec and the license in
// <prefix>), so the parent directory is tried too.
func goRootFile(goroot, name string) (string, error) {
	for _, dir := range []string{goroot, filepath.Dir(goroot)} {
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", fmt.Errorf("the %s file of the Go standard library is not found in %s or its parent directory", name, goroot)
}

// readModule reads the license files at paths and detects the license. The
// files are named by their base name.
func readModule(name, version, url string, paths []string) (Module, error) {
	m := Module{Name: name, Version: version, URL: url}
	var mainTexts []string
	for _, p := range paths {
		n := filepath.Base(p)
		data, err := os.ReadFile(p)
		if err != nil {
			return Module{}, fmt.Errorf("%s: %w", name, err)
		}
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		m.Files = append(m.Files, File{Name: n, Text: text})
		if hasPrefix(n, mainLicensePrefixes) {
			mainTexts = append(mainTexts, text)
		}
	}
	if len(m.Files) == 0 {
		return Module{}, fmt.Errorf("%s: no license file", name)
	}
	for _, text := range mainTexts {
		id := DetectLicense(text)
		if id == "" || (m.License != "" && m.License != id) {
			return Module{}, fmt.Errorf("%s: cannot tell the license from the license files; check them and extend DetectLicense", name)
		}
		m.License = id
	}
	if m.License == "" {
		return Module{}, fmt.Errorf("%s: no LICENSE, LICENCE or COPYING file", name)
	}
	return m, nil
}

// DetectLicense returns the SPDX identifier of the license text, or "" if it
// is none of the licenses it knows or if it matches more than one of them
// (for example a file holding two licenses, which a human has to review).
func DetectLicense(text string) string {
	t := strings.ToLower(strings.Join(strings.Fields(text), " "))
	has := func(s string) bool { return strings.Contains(t, s) }
	bsd := has("redistribution and use in source and binary forms, with or without modification, are permitted")
	matches := map[string]bool{
		Apache20: has("apache license") && has("version 2.0"),
		// MIT-0 grants the same rights without the notice condition, so the
		// condition is required too.
		MIT: has("permission is hereby granted, free of charge, to any person obtaining a copy") &&
			has("the above copyright notice and this permission notice shall be included"),
		ISC: has("permission to use, copy, modify, and/or distribute this software for any purpose with or without fee is hereby granted") ||
			has("permission to use, copy, modify, and distribute this software for any purpose with or without fee is hereby granted"),
		BSD3Clause: bsd && (has("neither the name") || has("may be used to endorse or promote products")),
	}
	matches[BSD2Clause] = bsd && !matches[BSD3Clause]
	found := ""
	for id, ok := range matches {
		if !ok {
			continue
		}
		if found != "" {
			return ""
		}
		found = id
	}
	return found
}

// Marshal encodes modules the way the generated file stores them: indented
// JSON without HTML escaping, with a trailing newline.
func Marshal(mods []Module) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "\t")
	if err := enc.Encode(mods); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// FindModuleRoot returns the nearest directory at or above dir that contains
// a go.mod file.
func FindModuleRoot(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("go.mod not found")
		}
		dir = parent
	}
}
