package licenses_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/licenses"
)

func TestDetectLicense(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "mit", text: mitText, want: licenses.MIT},
		{name: "bsd 3 clause", text: bsd3Text, want: licenses.BSD3Clause},
		{name: "bsd 2 clause", text: bsd2Text, want: licenses.BSD2Clause},
		{name: "apache 2.0", text: apacheText, want: licenses.Apache20},
		{name: "isc", text: iscText, want: licenses.ISC},
		{name: "isc without and/or", text: "Permission to use, copy, modify, and distribute this software for any\npurpose with or without fee is hereby granted.", want: licenses.ISC},
		{name: "crlf and odd wrapping", text: "PERMISSION is hereby\r\ngranted,   free of charge, to any\tperson obtaining a copy\r\nThe above copyright notice and this\r\npermission notice shall be included", want: licenses.MIT},
		{name: "mit-0 is not mit", text: mit0Text, want: ""},
		{name: "bsd 3 clause and apache 2.0 in one file", text: bsd3Text + "\n" + apacheText, want: ""},
		{name: "mit and apache 2.0 in one file", text: mitText + "\n" + apacheText, want: ""},
		{name: "mit and isc in one file", text: mitText + "\n" + iscText, want: ""},
		{name: "unknown", text: "All rights reserved.", want: ""},
		{name: "empty", text: "", want: ""},
		{name: "patents only", text: patentsText, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, licenses.DetectLicense(tt.text))
		})
	}
}

// fakeGo answers "go env GOROOT" and "go list" like the go command.
// list is printed for every architecture and archList[GOARCH] after it.
type fakeGo struct {
	goroot   string
	list     string
	archList map[string]string
	envErr   error
	listErr  error
}

func (f fakeGo) run(t *testing.T) licenses.Runner {
	return func(_ context.Context, _ string, env []string, args ...string) ([]byte, error) {
		switch {
		case slices.Equal(args, []string{"env", "GOROOT"}):
			return []byte(f.goroot + "\n"), f.envErr
		case len(args) > 0 && args[0] == "list":
			assert.Contains(t, env, "GOOS=linux")
			assert.Contains(t, env, "CGO_ENABLED=0")
			assert.Contains(t, env, "GOFLAGS=-mod=readonly")
			assert.Contains(t, args, "-deps")
			assert.Equal(t, ".", args[len(args)-1])
			var arch string
			for _, e := range env {
				if a, ok := strings.CutPrefix(e, "GOARCH="); ok {
					arch = a
				}
			}
			assert.Contains(t, []string{"amd64", "arm64"}, arch, "GOARCH must be pinned to a shipped architecture")
			return []byte(f.list + f.archList[arch]), f.listErr
		default:
			return nil, errors.New("unexpected go " + strings.Join(args, " "))
		}
	}
}

func TestCollect(t *testing.T) {
	t.Parallel()
	homefs := licenses.Module{
		Name: "HomeFS", License: licenses.MIT, URL: "https://github.com/aethiopicuschan/homefs",
		Files: []licenses.File{{Name: "LICENSE", Text: mitText}},
	}
	std := licenses.Module{
		Name: "Go standard library", License: licenses.BSD3Clause, URL: "https://go.dev/LICENSE",
		Files: []licenses.File{{Name: "LICENSE", Text: bsd3Text}, {Name: "PATENTS", Text: patentsText}},
	}
	goroot := map[string]string{"libexec/LICENSE": bsd3Text, "libexec/PATENTS": patentsText}
	root := map[string]string{"LICENSE": mitText}
	mainLine := "example.com/homefs\t\t{root}\ttrue\n"

	tests := []struct {
		name     string
		root     map[string]string // files of the main module
		goroot   map[string]string // files below the parent of GOROOT (GOROOT is "libexec")
		mods     map[string]string // files of the module cache
		list     string            // go list output; {mod} and {root} are replaced
		archList map[string]string // extra go list output per GOARCH
		envErr   error
		listErr  error
		want     []licenses.Module
		wantErr  string
	}{
		{
			name: "no dependencies", root: root, goroot: goroot, list: mainLine,
			want: []licenses.Module{homefs, std},
		},
		{
			name: "dependencies are deduplicated and sorted", root: root, goroot: goroot,
			mods: map[string]string{
				"b/COPYING":    bsd2Text,
				"a/LICENSE":    apacheText,
				"a/NOTICE.txt": noticeText,
				"a/main.go":    "package a",
			},
			list: mainLine + "example.com/b\tv1.0.0\t{mod}/b\tfalse\n" +
				"example.com/a\tv0.2.0\t{mod}/a\tfalse\n" + mainLine +
				"example.com/b\tv1.0.0\t{mod}/b\tfalse\n\n",
			want: []licenses.Module{homefs, std,
				{Name: "example.com/a", Version: "v0.2.0", License: licenses.Apache20, URL: "https://pkg.go.dev/example.com/a",
					Files: []licenses.File{{Name: "LICENSE", Text: apacheText}, {Name: "NOTICE.txt", Text: noticeText}}},
				{Name: "example.com/b", Version: "v1.0.0", License: licenses.BSD2Clause, URL: "https://pkg.go.dev/example.com/b",
					Files: []licenses.File{{Name: "COPYING", Text: bsd2Text}}},
			},
		},
		{
			name: "dependencies of every shipped architecture are merged", root: root, goroot: goroot,
			mods: map[string]string{"a/LICENSE": mitText, "b/LICENSE": iscText, "c/LICENSE": bsd2Text},
			list: mainLine + "example.com/c\tv1.0.0\t{mod}/c\tfalse",
			archList: map[string]string{
				"amd64": "\nexample.com/a\tv1.0.0\t{mod}/a\tfalse\n",
				"arm64": "\nexample.com/b\tv2.0.0\t{mod}/b\tfalse",
			},
			want: []licenses.Module{homefs, std,
				{Name: "example.com/a", Version: "v1.0.0", License: licenses.MIT, URL: "https://pkg.go.dev/example.com/a",
					Files: []licenses.File{{Name: "LICENSE", Text: mitText}}},
				{Name: "example.com/b", Version: "v2.0.0", License: licenses.ISC, URL: "https://pkg.go.dev/example.com/b",
					Files: []licenses.File{{Name: "LICENSE", Text: iscText}}},
				{Name: "example.com/c", Version: "v1.0.0", License: licenses.BSD2Clause, URL: "https://pkg.go.dev/example.com/c",
					Files: []licenses.File{{Name: "LICENSE", Text: bsd2Text}}},
			},
		},
		{
			name: "dependency with two licenses in one file", root: root, goroot: goroot,
			mods: map[string]string{"m/LICENSE": bsd3Text + "\n" + apacheText},
			list: "example.com/m\tv1.0.0\t{mod}/m\tfalse\n", wantErr: "example.com/m: cannot tell the license",
		},
		{
			name: "license file selection", root: root, goroot: goroot,
			mods: map[string]string{
				"m/PATENTS":         patentsText,
				"m/license.md":      iscText,
				"m/Licence-ISC":     iscText,
				"m/LICENSES/":       "",
				"m/license.go":      "package m",
				"m/README.md":       "readme",
				"m/sub/LICENSE":     mitText,
				"m/copying_test.go": "package m",
			},
			list: "example.com/m\tv1.2.3\t{mod}/m\tfalse\n",
			want: []licenses.Module{homefs, std,
				{Name: "example.com/m", Version: "v1.2.3", License: licenses.ISC, URL: "https://pkg.go.dev/example.com/m",
					Files: []licenses.File{{Name: "Licence-ISC", Text: iscText}, {Name: "PATENTS", Text: patentsText}, {Name: "license.md", Text: iscText}}},
			},
		},
		{
			name: "crlf line endings are normalized", root: root, goroot: goroot,
			mods: map[string]string{"m/LICENSE": strings.ReplaceAll(mitText, "\n", "\r\n")},
			list: "example.com/m\tv1.0.0\t{mod}/m\tfalse\n",
			want: []licenses.Module{homefs, std,
				{Name: "example.com/m", Version: "v1.0.0", License: licenses.MIT, URL: "https://pkg.go.dev/example.com/m",
					Files: []licenses.File{{Name: "LICENSE", Text: mitText}}},
			},
		},
		{
			name: "go license next to GOROOT", root: root,
			goroot: map[string]string{"LICENSE": bsd3Text, "libexec/PATENTS": patentsText},
			list:   mainLine,
			want:   []licenses.Module{homefs, std},
		},
		{name: "main module without license", root: map[string]string{"go.mod": "module x"}, goroot: goroot, list: mainLine, wantErr: "HomeFS"},
		{name: "main module with unknown license", root: map[string]string{"LICENSE": "All rights reserved."}, goroot: goroot, list: mainLine, wantErr: "cannot tell the license"},
		{name: "go license missing", root: root, goroot: map[string]string{"libexec/PATENTS": patentsText}, list: mainLine, wantErr: "the LICENSE file of the Go standard library is not found"},
		{name: "go patents missing", root: root, goroot: map[string]string{"libexec/LICENSE": bsd3Text}, list: mainLine, wantErr: "the PATENTS file of the Go standard library is not found"},
		{name: "go env fails", root: root, goroot: goroot, envErr: errors.New("no go"), wantErr: "no go"},
		{name: "go list fails", root: root, goroot: goroot, listErr: errors.New("list failed"), wantErr: "list failed"},
		{name: "malformed go list output", root: root, goroot: goroot, list: "example.com/m v1.0.0\n", wantErr: "unexpected go list output"},
		{
			name: "dependency without license file", root: root, goroot: goroot,
			mods: map[string]string{"m/README": "readme", "m/LICENSE/": ""},
			list: "example.com/m\tv1.0.0\t{mod}/m\tfalse\n", wantErr: "module example.com/m: no license file",
		},
		{
			name: "dependency with unknown license", root: root, goroot: goroot,
			mods: map[string]string{"m/LICENSE": "Do what you want."},
			list: "example.com/m\tv1.0.0\t{mod}/m\tfalse\n", wantErr: "example.com/m: cannot tell the license",
		},
		{
			name: "dependency with only a notice", root: root, goroot: goroot,
			mods: map[string]string{"m/NOTICE": noticeText},
			list: "example.com/m\tv1.0.0\t{mod}/m\tfalse\n", wantErr: "example.com/m: no LICENSE, LICENCE or COPYING file",
		},
		{
			name: "dependency with conflicting licenses", root: root, goroot: goroot,
			mods: map[string]string{"m/LICENSE": mitText, "m/COPYING": apacheText},
			list: "example.com/m\tv1.0.0\t{mod}/m\tfalse\n", wantErr: "cannot tell the license",
		},
		{
			name: "dependency not downloaded", root: root, goroot: goroot,
			list: "example.com/m\tv1.0.0\t\tfalse\n", wantErr: "not in the module cache",
		},
		{
			name: "dependency directory missing", root: root, goroot: goroot,
			list: "example.com/m\tv1.0.0\t{mod}/missing\tfalse\n", wantErr: "module example.com/m",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tmp := t.TempDir()
			rootDir := filepath.Join(tmp, "root")
			modDir := filepath.Join(tmp, "mod")
			goDir := filepath.Join(tmp, "go")
			require.NoError(t, os.MkdirAll(filepath.Join(goDir, "libexec"), 0o755))
			require.NoError(t, os.MkdirAll(rootDir, 0o755))
			writeFiles(t, rootDir, tt.root)
			writeFiles(t, goDir, tt.goroot)
			writeFiles(t, modDir, tt.mods)
			r := strings.NewReplacer("{mod}", filepath.ToSlash(modDir), "{root}", rootDir)
			archList := map[string]string{}
			for arch, l := range tt.archList {
				archList[arch] = r.Replace(l)
			}
			f := fakeGo{goroot: filepath.Join(goDir, "libexec"), list: r.Replace(tt.list), archList: archList, envErr: tt.envErr, listErr: tt.listErr}

			got, err := licenses.CollectWith(t.Context(), rootDir, f.run(t))
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestMarshal(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		mods []licenses.Module
		want string
	}{
		{
			name: "no html escaping and no empty version",
			mods: []licenses.Module{{Name: "a", License: licenses.MIT, URL: "https://example.com/?a&b", Files: []licenses.File{{Name: "LICENSE", Text: "<x> & \"y\"\n"}}}},
			want: "[\n\t{\n\t\t\"name\": \"a\",\n\t\t\"license\": \"MIT\",\n\t\t\"url\": \"https://example.com/?a&b\",\n\t\t\"files\": [\n\t\t\t{\n\t\t\t\t\"name\": \"LICENSE\",\n\t\t\t\t\"text\": \"<x> & \\\"y\\\"\\n\"\n\t\t\t}\n\t\t]\n\t}\n]\n",
		},
		{
			name: "version",
			mods: []licenses.Module{{Name: "b", Version: "v1.0.0", License: licenses.ISC, URL: "u"}},
			want: "[\n\t{\n\t\t\"name\": \"b\",\n\t\t\"version\": \"v1.0.0\",\n\t\t\"license\": \"ISC\",\n\t\t\"url\": \"u\",\n\t\t\"files\": null\n\t}\n]\n",
		},
		{name: "empty", mods: []licenses.Module{}, want: "[]\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := licenses.Marshal(tt.mods)
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(got))
		})
	}
}

func TestFindModuleRoot(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files map[string]string
		start string
		want  string // relative to the temporary directory
	}{
		{name: "at the root", files: map[string]string{"m/go.mod": "module m"}, start: "m", want: "m"},
		{name: "below the root", files: map[string]string{"m/go.mod": "module m", "m/a/b/": ""}, start: "m/a/b", want: "m"},
		{name: "nearest go.mod wins", files: map[string]string{"m/go.mod": "module m", "m/n/go.mod": "module n", "m/n/c/": ""}, start: "m/n/c", want: "m/n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tmp := t.TempDir()
			writeFiles(t, tmp, tt.files)
			got, err := licenses.FindModuleRoot(filepath.Join(tmp, tt.start))
			require.NoError(t, err)
			want, err := filepath.Abs(filepath.Join(tmp, tt.want))
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}
