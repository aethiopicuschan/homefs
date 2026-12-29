package storage_test

import (
	"archive/zip"
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

func TestWriteZip(t *testing.T) {
	t.Parallel()
	fx := fixture{
		dirs: []string{"docs/empty"},
		files: map[string]string{
			"docs/a.txt":                        "a",
			"docs/sub/b.txt":                    "b",
			"docs/.hidden":                      "h",
			"docs/" + storage.TempPrefix + "zz": "partial",
			"top.txt":                           "top",
			"docs/日本語.txt":                      "jp",
		},
		links: map[string]string{
			"docs/link-a":    "a.txt",
			"docs/link-top":  "../top.txt",
			"docs/loop":      ".",
			"docs/link-sub":  "sub",
			"docs/out":       "../../outside/secret.txt",
			"docs/abs":       "@outside/secret.txt",
			"docs/broken":    "nope",
			"out-file":       "../outside/secret.txt",
			"docs/sub/cycle": "..",
		},
	}
	docs := map[string]string{
		"docs/":          "",
		"docs/empty/":    "",
		"docs/sub/":      "",
		"docs/a.txt":     "a",
		"docs/sub/b.txt": "b",
		"docs/.hidden":   "h",
		"docs/日本語.txt":   "jp",
		"docs/link-a":    "a",
	}
	tests := []struct {
		name    string
		path    string
		want    map[string]string
		wantErr error
	}{
		{name: "directory", path: "/docs/", want: docs},
		{name: "single file", path: "top.txt", want: map[string]string{"top.txt": "top"}},
		{name: "file via internal symlink", path: "docs/link-a", want: map[string]string{"link-a": "a"}},
		{name: "empty directory", path: "docs/empty", want: map[string]string{"empty/": ""}},
		{name: "subdirectory", path: "docs/sub", want: map[string]string{"sub/": "", "sub/b.txt": "b"}},
		{name: "missing", path: "nope", wantErr: storage.ErrNotFound},
		{name: "dotdot", path: "../outside", wantErr: storage.ErrInvalidPath},
		{name: "escaping file symlink", path: "out-file", wantErr: storage.ErrInvalidPath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fx)
			var buf bytes.Buffer
			err := e.st.WriteZip(&buf, tt.path)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, readZip(t, buf.Bytes()))
		})
	}
}

func TestWriteZipRoot(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		path string
	}{
		{name: "empty path", path: ""},
		{name: "slash", path: "/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fixture{
				files: map[string]string{"a.txt": "a", "d/b.txt": "b", storage.TempPrefix + "x": "tmp"},
				links: map[string]string{"top": "a.txt", "escape": "../outside/secret.txt"},
			})
			var buf bytes.Buffer
			require.NoError(t, e.st.WriteZip(&buf, tt.path))
			assert.Equal(t, map[string]string{
				"homefs/":        "",
				"homefs/a.txt":   "a",
				"homefs/d/":      "",
				"homefs/d/b.txt": "b",
				"homefs/top":     "a",
			}, readZip(t, buf.Bytes()))
		})
	}
}

func TestZipEntryName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain", in: "docs/a.txt", want: "docs/a.txt"},
		{name: "backslash traversal", in: `docs/..\..\evil.bat`, want: "docs/.._.._evil.bat"},
		{name: "drive letter path", in: `docs/C:\Windows\x`, want: "docs/C:_Windows_x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, storage.ZipEntryName(tt.in))
		})
	}
}

func TestWriteZipBackslashNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		path string
		want map[string]string
	}{
		{
			name: "file inside directory",
			path: "docs",
			want: map[string]string{"docs/": "", `docs/.._.._evil.bat`: "x", "docs/a_b/": "", "docs/a_b/c.txt": "c"},
		},
		{
			name: "single file",
			path: `docs/..\..\evil.bat`,
			want: map[string]string{".._.._evil.bat": "x"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// Such names can exist on disk (created outside HomeFS).
			e := newEnv(t, fixture{files: map[string]string{`docs/..\..\evil.bat`: "x", `docs/a\b/c.txt`: "c"}})
			var buf bytes.Buffer
			require.NoError(t, e.st.WriteZip(&buf, tt.path))
			assert.Equal(t, tt.want, readZip(t, buf.Bytes()))
			zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
			require.NoError(t, err)
			for _, f := range zr.File {
				assert.NotContains(t, f.Name, `\`)
			}
		})
	}
}
