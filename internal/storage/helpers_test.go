package storage_test

import (
	"archive/zip"
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

// fixture describes the initial contents of a test data directory.
type fixture struct {
	// dirs are created with MkdirAll.
	dirs []string
	// files maps slash paths to contents; parents are created.
	files map[string]string
	// links maps slash paths to raw symlink targets. A target starting with
	// "@outside" has that prefix replaced by the absolute path of a directory
	// next to (outside of) the data directory.
	links map[string]string
}

// env is a test data directory and a sibling directory outside of it.
type env struct {
	st      *storage.Storage
	data    string
	outside string
}

func newEnv(t *testing.T, fx fixture) env {
	t.Helper()
	base := t.TempDir()
	e := env{data: filepath.Join(base, "data"), outside: filepath.Join(base, "outside")}
	require.NoError(t, os.MkdirAll(filepath.Join(e.outside, "dir"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(e.outside, "secret.txt"), []byte("secret"), 0o644))
	require.NoError(t, os.MkdirAll(e.data, 0o755))
	for _, d := range fx.dirs {
		require.NoError(t, os.MkdirAll(filepath.Join(e.data, filepath.FromSlash(d)), 0o755))
	}
	for p, c := range fx.files {
		full := filepath.Join(e.data, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(c), 0o644))
	}
	for p, target := range fx.links {
		if rest, ok := strings.CutPrefix(target, "@outside"); ok {
			target = e.outside + filepath.FromSlash(rest)
		}
		full := filepath.Join(e.data, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.Symlink(target, full))
	}
	st, err := storage.Open(e.data)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	e.st = st
	return e
}

func (e env) read(t *testing.T, p string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.data, filepath.FromSlash(p)))
	if err != nil {
		return "", false
	}
	return string(b), true
}

func (e env) exists(p string) bool {
	_, err := os.Lstat(filepath.Join(e.data, filepath.FromSlash(p)))
	return err == nil
}

// tempFiles returns all internal temporary files left in the data directory.
func (e env) tempFiles(t *testing.T) []string {
	t.Helper()
	var found []string
	require.NoError(t, filepath.WalkDir(e.data, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), storage.TempPrefix) {
			found = append(found, p)
		}
		return nil
	}))
	return found
}

func names(entries []storage.Entry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Path)
	}
	return out
}

// escapeFixture contains links escaping the root in every known way.
var escapeFixture = fixture{
	dirs:  []string{"dir/sub"},
	files: map[string]string{"file.txt": "hello", "dir/inner.txt": "inner"},
	links: map[string]string{
		"rel-out":      "../outside/secret.txt",
		"rel-out-dir":  "../outside/dir",
		"abs-out":      "@outside/secret.txt",
		"abs-out-dir":  "@outside",
		"dir/deep-out": "../../outside/secret.txt",
		"ok-link":      "file.txt",
		"ok-dir-link":  "dir",
		"dir/up-link":  "../file.txt",
		"broken":       "missing.txt",
		"loop-a":       "loop-b",
		"loop-b":       "loop-a",
		"self":         "self",
	},
}

// hookReader calls hook once before returning the first byte.
type hookReader struct {
	r    io.Reader
	hook func()
	once sync.Once
}

func (h *hookReader) Read(p []byte) (int, error) {
	h.once.Do(h.hook)
	return h.r.Read(p)
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

func readZip(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	out := map[string]string{}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			assert.True(t, f.FileInfo().IsDir(), f.Name)
			out[f.Name] = ""
			continue
		}
		rc, err := f.Open()
		require.NoError(t, err)
		b, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		out[f.Name] = string(b)
	}
	return out
}
