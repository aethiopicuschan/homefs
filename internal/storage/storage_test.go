package storage_test

import (
	"errors"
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

func TestReservedPrefix(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		prefix string
	}{
		// Names reserved for homes (see config.ValidateHome) must cover every
		// internal name, so that no home can look like a temporary file.
		{name: "temp files", prefix: storage.TempPrefix},
		{name: "trash", prefix: storage.TrashDir},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.True(t, strings.HasPrefix(tt.prefix, storage.ReservedPrefix))
		})
	}
}

func TestClean(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr error
	}{
		{name: "empty", in: "", want: "."},
		{name: "slash", in: "/", want: "."},
		{name: "dot", in: ".", want: "."},
		{name: "many slashes", in: "///", want: "."},
		{name: "simple", in: "a", want: "a"},
		{name: "leading slash", in: "/a/b", want: "a/b"},
		{name: "double and trailing slash", in: "a//b/", want: "a/b"},
		{name: "dot components", in: "./a/./b/.", want: "a/b"},
		{name: "dotfile", in: "/.config", want: ".config"},
		{name: "triple dot is a name", in: "...", want: "..."},
		{name: "dots inside name", in: "a..b", want: "a..b"},
		{name: "backslash is a regular char", in: `a\b`, want: `a\b`},
		{name: "unicode", in: "/写真/2024", want: "写真/2024"},
		{name: "spaces", in: " a b /c ", want: " a b /c "},
		{name: "dotdot", in: "..", wantErr: storage.ErrInvalidPath},
		{name: "leading dotdot", in: "../etc/passwd", wantErr: storage.ErrInvalidPath},
		{name: "absolute dotdot", in: "/../etc", wantErr: storage.ErrInvalidPath},
		{name: "inner dotdot", in: "a/../b", wantErr: storage.ErrInvalidPath},
		{name: "trailing dotdot", in: "a/..", wantErr: storage.ErrInvalidPath},
		{name: "nul", in: "a\x00b", wantErr: storage.ErrInvalidPath},
		{name: "component 255 bytes", in: strings.Repeat("x", 255), want: strings.Repeat("x", 255)},
		{name: "component too long", in: "a/" + strings.Repeat("x", 256), wantErr: storage.ErrInvalidPath},
		{name: "path too long", in: strings.Repeat("ab/", 2000), wantErr: storage.ErrInvalidPath},
		{name: "temp prefix", in: "a/" + storage.TempPrefix + "123", wantErr: storage.ErrInvalidPath},
		{name: "temp prefix only part of name", in: "x" + storage.TempPrefix, want: "x" + storage.TempPrefix},
		{name: "trash", in: storage.TrashDir, wantErr: storage.ErrInvalidPath},
		{name: "inside the trash", in: "/" + storage.TrashDir + "/x/item", wantErr: storage.ErrInvalidPath},
		{name: "trash name only part of name", in: storage.TrashDir + "-x", want: storage.TrashDir + "-x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := storage.Clean(tt.in)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestOpen(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   func(t *testing.T, base string) string
		wantErr bool
	}{
		{
			name:  "existing dir",
			setup: func(_ *testing.T, base string) string { return base },
		},
		{
			name:  "creates missing dirs",
			setup: func(_ *testing.T, base string) string { return filepath.Join(base, "a", "b") },
		},
		{
			name: "path is a file",
			setup: func(t *testing.T, base string) string {
				p := filepath.Join(base, "file")
				require.NoError(t, os.WriteFile(p, nil, 0o644))
				return p
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := tt.setup(t, t.TempDir())
			st, err := storage.Open(dir)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, dir, st.Dir())
			assert.DirExists(t, dir)
			assert.NoError(t, st.Close())
		})
	}
}

func TestStat(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		path    string
		want    storage.Entry
		wantErr error
	}{
		{name: "root", path: "/", want: storage.Entry{Name: "", Path: "", IsDir: true}},
		{name: "file", path: "/file.txt", want: storage.Entry{Name: "file.txt", Path: "file.txt", Size: 5}},
		{name: "dir", path: "dir/", want: storage.Entry{Name: "dir", Path: "dir", IsDir: true}},
		{name: "nested file", path: "dir/inner.txt", want: storage.Entry{Name: "inner.txt", Path: "dir/inner.txt", Size: 5}},
		{name: "symlink inside root", path: "ok-link", want: storage.Entry{Name: "ok-link", Path: "ok-link", Size: 5}},
		{name: "symlink up within root", path: "dir/up-link", want: storage.Entry{Name: "up-link", Path: "dir/up-link", Size: 5}},
		{name: "file through dir symlink", path: "ok-dir-link/inner.txt", want: storage.Entry{Name: "inner.txt", Path: "ok-dir-link/inner.txt", Size: 5}},
		{name: "missing", path: "nope", wantErr: storage.ErrNotFound},
		{name: "file as dir", path: "file.txt/x", wantErr: storage.ErrNotDir},
		{name: "dotdot", path: "../outside/secret.txt", wantErr: storage.ErrInvalidPath},
		{name: "dotdot after dir", path: "dir/../../outside", wantErr: storage.ErrInvalidPath},
		{name: "relative symlink out", path: "rel-out", wantErr: storage.ErrInvalidPath},
		{name: "relative symlink out deep", path: "dir/deep-out", wantErr: storage.ErrInvalidPath},
		{name: "through relative dir symlink out", path: "rel-out-dir", wantErr: storage.ErrInvalidPath},
		{name: "absolute symlink out", path: "abs-out", wantErr: storage.ErrInvalidPath},
		{name: "through absolute dir symlink out", path: "abs-out-dir/secret.txt", wantErr: storage.ErrInvalidPath},
		{name: "broken symlink", path: "broken", wantErr: storage.ErrNotFound},
		{name: "symlink loop", path: "loop-a", wantErr: storage.ErrInvalidPath},
		{name: "self symlink", path: "self", wantErr: storage.ErrInvalidPath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, escapeFixture)
			got, err := e.st.Stat(tt.path)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				assert.NotContains(t, err.Error(), e.data)
				return
			}
			require.NoError(t, err)
			assert.False(t, got.ModTime.IsZero())
			got.ModTime = tt.want.ModTime
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestList(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		fx      fixture
		path    string
		want    []string
		wantErr error
	}{
		{
			name: "sorted dirs first case-insensitive",
			fx: fixture{
				dirs:  []string{"b-dir", "A-dir", "c-dir"},
				files: map[string]string{"b2.txt": "", "c.txt": "", "a.txt": "", "B.txt": ""},
			},
			path: "/",
			want: []string{"A-dir", "b-dir", "c-dir", "a.txt", "B.txt", "b2.txt", "c.txt"},
		},
		{
			name: "temp files hidden dotfiles shown",
			fx: fixture{
				files: map[string]string{".hidden": "", storage.TempPrefix + "abc": "", "x": ""},
				dirs:  []string{".git"},
			},
			path: "",
			want: []string{".git", ".hidden", "x"},
		},
		{
			name: "subdirectory paths",
			fx:   fixture{files: map[string]string{"a/b/c.txt": "x"}, dirs: []string{"a/b/d"}},
			path: "/a/b/",
			want: []string{"a/b/d", "a/b/c.txt"},
		},
		{
			name: "symlinks escaping broken and looping skipped",
			fx:   escapeFixture,
			path: "",
			want: []string{"dir", "ok-dir-link", "file.txt", "ok-link"},
		},
		{
			name: "list through dir symlink",
			fx:   escapeFixture,
			path: "ok-dir-link",
			want: []string{"ok-dir-link/sub", "ok-dir-link/inner.txt", "ok-dir-link/up-link"},
		},
		{name: "empty dir", fx: fixture{dirs: []string{"e"}}, path: "e", want: []string{}},
		{name: "missing", path: "missing", wantErr: storage.ErrNotFound},
		{name: "file", fx: fixture{files: map[string]string{"f": ""}}, path: "f", wantErr: storage.ErrNotDir},
		{name: "dotdot", path: "..", wantErr: storage.ErrInvalidPath},
		{name: "escaping dir symlink", fx: escapeFixture, path: "rel-out-dir", wantErr: storage.ErrInvalidPath},
		{name: "absolute dir symlink", fx: escapeFixture, path: "abs-out-dir", wantErr: storage.ErrInvalidPath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, tt.fx)
			got, err := e.st.List(tt.path)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, names(got))
		})
	}
}

func TestListEntryFields(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		want storage.Entry
	}{
		{name: "file", want: storage.Entry{Name: "f.txt", Path: "d/f.txt", Size: 3}},
		{name: "dir has zero size", want: storage.Entry{Name: "sub", Path: "d/sub", IsDir: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fixture{files: map[string]string{"d/f.txt": "abc", "d/sub/x": "12345"}})
			entries, err := e.st.List("d")
			require.NoError(t, err)
			var got *storage.Entry
			for i := range entries {
				if entries[i].Path == tt.want.Path {
					got = &entries[i]
				}
			}
			require.NotNil(t, got)
			assert.False(t, got.ModTime.IsZero())
			got.ModTime = tt.want.ModTime
			assert.Equal(t, tt.want, *got)
		})
	}
}

func TestOpenFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		path    string
		want    string
		wantErr error
	}{
		{name: "file", path: "/file.txt", want: "hello"},
		{name: "symlink inside", path: "ok-link", want: "hello"},
		{name: "dir", path: "dir", wantErr: storage.ErrIsDir},
		{name: "root", path: "", wantErr: storage.ErrIsDir},
		{name: "missing", path: "nope", wantErr: storage.ErrNotFound},
		{name: "dotdot", path: "../outside/secret.txt", wantErr: storage.ErrInvalidPath},
		{name: "relative symlink out", path: "rel-out", wantErr: storage.ErrInvalidPath},
		{name: "absolute symlink out", path: "abs-out", wantErr: storage.ErrInvalidPath},
		{name: "through dir symlink out", path: "rel-out-dir/../secret.txt", wantErr: storage.ErrInvalidPath},
		{name: "loop", path: "loop-a", wantErr: storage.ErrInvalidPath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, escapeFixture)
			f, entry, err := e.st.OpenFile(tt.path)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				assert.Nil(t, f)
				return
			}
			require.NoError(t, err)
			defer f.Close()
			b, err := io.ReadAll(f)
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(b))
			assert.Equal(t, int64(len(tt.want)), entry.Size)
			assert.False(t, entry.IsDir)
		})
	}
}

func TestMkdir(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		path    string
		wantErr error
		check   func(t *testing.T, e env)
	}{
		{name: "new", path: "/new", check: func(t *testing.T, e env) { assert.DirExists(t, filepath.Join(e.data, "new")) }},
		{name: "with parents", path: "a/b/c", check: func(t *testing.T, e env) { assert.DirExists(t, filepath.Join(e.data, "a", "b", "c")) }},
		{name: "inside existing", path: "dir/new", check: func(t *testing.T, e env) { assert.DirExists(t, filepath.Join(e.data, "dir", "new")) }},
		{name: "through dir symlink", path: "ok-dir-link/n", check: func(t *testing.T, e env) { assert.DirExists(t, filepath.Join(e.data, "dir", "n")) }},
		{name: "existing dir", path: "dir", wantErr: storage.ErrExist},
		{name: "existing file", path: "file.txt", wantErr: storage.ErrExist},
		{name: "root", path: "/", wantErr: storage.ErrExist},
		{name: "under file", path: "file.txt/x", wantErr: storage.ErrNotDir},
		{name: "dotdot", path: "../outside/new", wantErr: storage.ErrInvalidPath, check: func(t *testing.T, e env) {
			assert.NoDirExists(t, filepath.Join(e.outside, "new"))
		}},
		{name: "through relative symlink out", path: "rel-out-dir/new", wantErr: storage.ErrInvalidPath, check: func(t *testing.T, e env) {
			assert.NoDirExists(t, filepath.Join(e.outside, "dir", "new"))
		}},
		{name: "through absolute symlink out", path: "abs-out-dir/new/deeper", wantErr: storage.ErrInvalidPath, check: func(t *testing.T, e env) {
			assert.NoDirExists(t, filepath.Join(e.outside, "new"))
		}},
		{name: "temp name", path: storage.TempPrefix + "x", wantErr: storage.ErrInvalidPath},
		{name: "backslash", path: `..\..\evil`, wantErr: storage.ErrInvalidPath},
		{name: "backslash in parent", path: `a\b/c`, wantErr: storage.ErrInvalidPath, check: func(t *testing.T, e env) {
			assert.NoDirExists(t, filepath.Join(e.data, `a\b`))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, escapeFixture)
			err := e.st.Mkdir(tt.path)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
			if tt.check != nil {
				tt.check(t, e)
			}
		})
	}
}

func TestRemove(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		path    string
		wantErr error
		gone    []string
		kept    []string
	}{
		{name: "file", path: "file.txt", gone: []string{"file.txt"}, kept: []string{"dir"}},
		{name: "dir recursive", path: "/dir/", gone: []string{"dir", "dir/inner.txt"}, kept: []string{"file.txt"}},
		{name: "symlink removes link only", path: "ok-link", gone: []string{"ok-link"}, kept: []string{"file.txt"}},
		{name: "dir symlink removes link only", path: "ok-dir-link", gone: []string{"ok-dir-link"}, kept: []string{"dir/inner.txt"}},
		{name: "escaping symlink removes link only", path: "abs-out-dir", gone: []string{"abs-out-dir"}},
		{name: "broken symlink", path: "broken", gone: []string{"broken"}},
		{name: "root", path: "/", wantErr: storage.ErrIsRoot, kept: []string{"file.txt", "dir"}},
		{name: "root dot", path: ".", wantErr: storage.ErrIsRoot, kept: []string{"file.txt"}},
		{name: "missing", path: "nope", wantErr: storage.ErrNotFound},
		{name: "dotdot", path: "../outside", wantErr: storage.ErrInvalidPath},
		{name: "through escaping symlink", path: "rel-out-dir/../secret.txt", wantErr: storage.ErrInvalidPath},
		{name: "through absolute symlink", path: "abs-out-dir/secret.txt", wantErr: storage.ErrInvalidPath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, escapeFixture)
			err := e.st.Remove(tt.path)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
			for _, p := range tt.gone {
				assert.False(t, e.exists(p), p)
			}
			for _, p := range tt.kept {
				assert.True(t, e.exists(p), p)
			}
			assert.FileExists(t, filepath.Join(e.outside, "secret.txt"))
			assert.DirExists(t, filepath.Join(e.outside, "dir"))
		})
	}
}

func TestMove(t *testing.T) {
	t.Parallel()
	fx := fixture{
		dirs:  []string{"a/b/c", "empty", "ab"},
		files: map[string]string{"a/f.txt": "f", "x.txt": "x", "y.txt": "y", "a/b/c/deep.txt": "deep"},
		links: map[string]string{"link-b": "a/b", "out": "../outside/dir"},
	}
	tests := []struct {
		name    string
		src     string
		dst     string
		wantErr error
		gone    []string
		present map[string]string // path -> content ("" for dirs)
	}{
		{name: "rename file", src: "x.txt", dst: "z.txt", gone: []string{"x.txt"}, present: map[string]string{"z.txt": "x"}},
		{name: "move file into dir", src: "/x.txt", dst: "/a/x.txt", gone: []string{"x.txt"}, present: map[string]string{"a/x.txt": "x"}},
		{name: "move dir", src: "a", dst: "empty/a", gone: []string{"a"}, present: map[string]string{"empty/a/b/c/deep.txt": "deep"}},
		{name: "name prefix is not subtree", src: "a", dst: "ab/a", present: map[string]string{"ab/a/f.txt": "f"}},
		{name: "move up", src: "a/b/c", dst: "c", gone: []string{"a/b/c"}, present: map[string]string{"c/deep.txt": "deep"}},
		{name: "unicode name", src: "x.txt", dst: "写真.txt", present: map[string]string{"写真.txt": "x"}},
		{name: "dst exists file", src: "x.txt", dst: "y.txt", wantErr: storage.ErrExist, present: map[string]string{"x.txt": "x", "y.txt": "y"}},
		{name: "dst exists dir", src: "x.txt", dst: "empty", wantErr: storage.ErrExist, present: map[string]string{"x.txt": "x"}},
		{name: "same path", src: "x.txt", dst: "/x.txt/", wantErr: storage.ErrExist, present: map[string]string{"x.txt": "x"}},
		{name: "into own child", src: "a", dst: "a/b/a", wantErr: storage.ErrInvalidMove, present: map[string]string{"a/f.txt": "f"}},
		{name: "into own grandchild", src: "/a/", dst: "a/b/c/a", wantErr: storage.ErrInvalidMove},
		{name: "into own subtree via symlink", src: "a", dst: "link-b/a", wantErr: storage.ErrInvalidMove, present: map[string]string{"a/f.txt": "f"}},
		{name: "src root", src: "/", dst: "r", wantErr: storage.ErrIsRoot},
		{name: "dst root", src: "x.txt", dst: "", wantErr: storage.ErrIsRoot},
		{name: "missing src", src: "nope", dst: "z", wantErr: storage.ErrNotFound},
		{name: "missing dst parent", src: "x.txt", dst: "no/such/z.txt", wantErr: storage.ErrNotFound, present: map[string]string{"x.txt": "x"}},
		{name: "dst parent is file", src: "x.txt", dst: "y.txt/z", wantErr: storage.ErrNotDir},
		{name: "dst dotdot", src: "x.txt", dst: "../outside/x.txt", wantErr: storage.ErrInvalidPath},
		{name: "src dotdot", src: "../outside/secret.txt", dst: "s.txt", wantErr: storage.ErrInvalidPath},
		{name: "dst through escaping symlink", src: "x.txt", dst: "out/x.txt", wantErr: storage.ErrInvalidPath, present: map[string]string{"x.txt": "x"}},
		{name: "src through escaping symlink", src: "out/../secret.txt", dst: "s.txt", wantErr: storage.ErrInvalidPath},
		{name: "escaping symlink itself can be moved", src: "out", dst: "a/out", gone: []string{"out"}},
		{name: "dst temp name", src: "x.txt", dst: storage.TempPrefix + "x", wantErr: storage.ErrInvalidPath},
		{name: "dst backslash", src: "x.txt", dst: `..\evil.bat`, wantErr: storage.ErrInvalidPath, present: map[string]string{"x.txt": "x"}},
		{name: "move dir keeps contents", src: "a/b", dst: "b", gone: []string{"a/b"}, present: map[string]string{"b/c/deep.txt": "deep"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fx)
			err := e.st.Move(tt.src, tt.dst)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
			for _, p := range tt.gone {
				assert.False(t, e.exists(p), p)
			}
			for p, want := range tt.present {
				got, ok := e.read(t, p)
				assert.True(t, ok, p)
				assert.Equal(t, want, got, p)
			}
			assert.FileExists(t, filepath.Join(e.outside, "secret.txt"))
			assert.NoFileExists(t, filepath.Join(e.outside, "x.txt"))
			assert.NoFileExists(t, filepath.Join(e.outside, "dir", "x.txt"))
		})
	}
}

func TestMoveCaseOnly(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		src  string
		dst  string
	}{
		{name: "file", src: "readme.md", dst: "README.md"},
		{name: "dir", src: "photos", dst: "Photos"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fixture{files: map[string]string{"readme.md": "r"}, dirs: []string{"photos"}})
			require.NoError(t, e.st.Move(tt.src, tt.dst))
			entries, err := e.st.List("")
			require.NoError(t, err)
			assert.Contains(t, names(entries), tt.dst)
			assert.NotContains(t, names(entries), tt.src)
		})
	}
}

func TestMoveNoReplace(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		files   map[string]string
		wantErr error
		present map[string]string
		gone    []string
	}{
		{
			name:    "moves file",
			files:   map[string]string{"src.txt": "src"},
			present: map[string]string{"dst.txt": "src"},
			gone:    []string{"src.txt"},
		},
		{
			// Simulates a destination created after Move's existence check:
			// it must not be replaced.
			name:    "destination created concurrently is kept",
			files:   map[string]string{"src.txt": "src", "dst.txt": "uploaded"},
			wantErr: storage.ErrExist,
			present: map[string]string{"src.txt": "src", "dst.txt": "uploaded"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fixture{files: tt.files})
			err := storage.MoveNoReplace(e.st, "src.txt", "dst.txt")
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
			for p, want := range tt.present {
				got, ok := e.read(t, p)
				assert.True(t, ok, p)
				assert.Equal(t, want, got, p)
			}
			for _, p := range tt.gone {
				assert.False(t, e.exists(p), p)
			}
		})
	}
}

func TestSave(t *testing.T) {
	t.Parallel()
	fx := fixture{
		dirs:  []string{"dir", "docs/sub"},
		files: map[string]string{"exist.txt": "old", "docs/a.txt": "a"},
		links: map[string]string{"out": "../outside/dir", "abs": "@outside/dir", "docs-link": "docs"},
	}
	errBoom := errors.New("boom")
	tests := []struct {
		name      string
		dir       string
		file      string
		body      io.Reader
		overwrite bool
		want      storage.Entry
		wantErr   error
		present   map[string]string
		absent    []string
	}{
		{
			name: "new file in root", dir: "/", file: "new.txt", body: strings.NewReader("hi"),
			want: storage.Entry{Name: "new.txt", Path: "new.txt", Size: 2}, present: map[string]string{"new.txt": "hi"},
		},
		{
			name: "new file in dir", dir: "docs", file: "b.txt", body: strings.NewReader("bb"),
			want: storage.Entry{Name: "b.txt", Path: "docs/b.txt", Size: 2}, present: map[string]string{"docs/b.txt": "bb"},
		},
		{
			name: "folder upload relative path creates parents", dir: "/dir/", file: "album/2024/pic.jpg", body: strings.NewReader("jpg"),
			want: storage.Entry{Name: "pic.jpg", Path: "dir/album/2024/pic.jpg", Size: 3}, present: map[string]string{"dir/album/2024/pic.jpg": "jpg"},
		},
		{
			name: "missing dir created", dir: "brand/new", file: "f", body: strings.NewReader(""),
			want: storage.Entry{Name: "f", Path: "brand/new/f"}, present: map[string]string{"brand/new/f": ""},
		},
		{
			name: "through internal symlink", dir: "docs-link", file: "c.txt", body: strings.NewReader("c"),
			want: storage.Entry{Name: "c.txt", Path: "docs-link/c.txt", Size: 1}, present: map[string]string{"docs/c.txt": "c"},
		},
		{
			name: "conflict without overwrite", dir: "", file: "exist.txt", body: strings.NewReader("new"),
			wantErr: storage.ErrExist, present: map[string]string{"exist.txt": "old"},
		},
		{
			name: "overwrite", dir: "", file: "exist.txt", body: strings.NewReader("new!"), overwrite: true,
			want: storage.Entry{Name: "exist.txt", Path: "exist.txt", Size: 4}, present: map[string]string{"exist.txt": "new!"},
		},
		{
			name: "target is dir", dir: "", file: "docs", body: strings.NewReader("x"),
			wantErr: storage.ErrIsDir, present: map[string]string{"docs/a.txt": "a"},
		},
		{
			name: "target is dir with overwrite", dir: "", file: "docs", body: strings.NewReader("x"), overwrite: true,
			wantErr: storage.ErrIsDir, present: map[string]string{"docs/a.txt": "a"},
		},
		{name: "parent is file", dir: "exist.txt", file: "x", body: strings.NewReader("x"), wantErr: storage.ErrNotDir},
		{name: "empty name", dir: "dir", file: "", body: strings.NewReader("x"), wantErr: storage.ErrInvalidPath},
		{name: "slash name", dir: "dir", file: "/", body: strings.NewReader("x"), wantErr: storage.ErrInvalidPath},
		{name: "root target", dir: "", file: ".", body: strings.NewReader("x"), wantErr: storage.ErrInvalidPath},
		{name: "dotdot name", dir: "dir", file: "../../outside/x", body: strings.NewReader("x"), wantErr: storage.ErrInvalidPath},
		{name: "dotdot dir", dir: "..", file: "x", body: strings.NewReader("x"), wantErr: storage.ErrInvalidPath},
		{name: "temp name", dir: "", file: storage.TempPrefix + "1", body: strings.NewReader("x"), wantErr: storage.ErrInvalidPath},
		{name: "backslash name", dir: "dir", file: `..\..\evil.bat`, body: strings.NewReader("x"), wantErr: storage.ErrInvalidPath, absent: []string{`dir/..\..\evil.bat`}},
		{name: "through relative symlink out", dir: "out", file: "x", body: strings.NewReader("x"), wantErr: storage.ErrInvalidPath},
		{name: "through absolute symlink out", dir: "abs", file: "sub/x", body: strings.NewReader("x"), wantErr: storage.ErrInvalidPath},
		{name: "name with symlink out", dir: "", file: "out/x", body: strings.NewReader("x"), wantErr: storage.ErrInvalidPath},
		{
			name: "reader error leaves nothing", dir: "dir", file: "partial.txt",
			body:    io.MultiReader(strings.NewReader("part"), errReader{err: errBoom}),
			wantErr: errBoom, absent: []string{"dir/partial.txt"},
		},
		{
			name: "reader error keeps old file", dir: "", file: "exist.txt", overwrite: true,
			body:    io.MultiReader(strings.NewReader("part"), errReader{err: errBoom}),
			wantErr: errBoom, present: map[string]string{"exist.txt": "old"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fx)
			got, err := e.st.Save(tt.dir, tt.file, tt.body, tt.overwrite)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else if assert.NoError(t, err) {
				assert.False(t, got.ModTime.IsZero())
				got.ModTime = tt.want.ModTime
				assert.Equal(t, tt.want, got)
			}
			for p, want := range tt.present {
				content, ok := e.read(t, p)
				assert.True(t, ok, p)
				assert.Equal(t, want, content, p)
			}
			for _, p := range tt.absent {
				assert.False(t, e.exists(p), p)
			}
			assert.Empty(t, e.tempFiles(t))
			outside, err := os.ReadDir(filepath.Join(e.outside, "dir"))
			require.NoError(t, err)
			assert.Empty(t, outside)
			_, err = os.Stat(filepath.Join(e.outside, "x"))
			assert.ErrorIs(t, err, fs.ErrNotExist)
		})
	}
}

func TestSaveAtomic(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		file      string
		overwrite bool
		// during is the content expected at the target while the upload is
		// still in progress; "" means the target must not exist yet.
		during string
	}{
		{name: "new file invisible until complete", file: "new.txt"},
		{name: "overwrite keeps old content until complete", file: "old.txt", overwrite: true, during: "old"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fixture{files: map[string]string{"old.txt": "old"}})
			body := &hookReader{r: strings.NewReader("complete"), hook: func() {
				content, ok := e.read(t, tt.file)
				if tt.during == "" {
					assert.False(t, ok)
				} else {
					assert.Equal(t, tt.during, content)
				}
				entries, err := e.st.List("")
				assert.NoError(t, err)
				for _, en := range entries {
					assert.False(t, strings.HasPrefix(en.Name, storage.TempPrefix))
				}
				assert.Len(t, e.tempFiles(t), 1)
			}}
			_, err := e.st.Save("", tt.file, body, tt.overwrite)
			require.NoError(t, err)
			content, ok := e.read(t, tt.file)
			assert.True(t, ok)
			assert.Equal(t, "complete", content)
			assert.Empty(t, e.tempFiles(t))
		})
	}
}

func TestSaveConcurrentNoOverwrite(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		writers int
	}{
		{name: "two writers", writers: 2},
		{name: "many writers", writers: 16},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fixture{})
			var (
				wg        sync.WaitGroup
				mu        sync.Mutex
				successes []string
				conflicts int
			)
			start := make(chan struct{})
			for i := range tt.writers {
				wg.Go(func() {
					content := strings.Repeat(string(rune('a'+i%26)), 1000)
					<-start
					_, err := e.st.Save("", "race.txt", strings.NewReader(content), false)
					mu.Lock()
					defer mu.Unlock()
					switch {
					case err == nil:
						successes = append(successes, content)
					case errors.Is(err, storage.ErrExist):
						conflicts++
					default:
						assert.NoError(t, err)
					}
				})
			}
			close(start)
			wg.Wait()
			require.Len(t, successes, 1)
			assert.Equal(t, tt.writers-1, conflicts)
			content, ok := e.read(t, "race.txt")
			assert.True(t, ok)
			assert.Equal(t, successes[0], content)
			assert.Empty(t, e.tempFiles(t))
		})
	}
}

func TestSortEntries(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   []storage.Entry
		want []string
	}{
		{
			name: "case tie broken by byte order",
			in:   []storage.Entry{{Name: "b", Path: "b"}, {Name: "B", Path: "B"}, {Name: "a", Path: "a"}},
			want: []string{"a", "B", "b"},
		},
		{
			name: "dirs before files",
			in:   []storage.Entry{{Name: "z", Path: "z", IsDir: true}, {Name: "a", Path: "a"}, {Name: "m", Path: "m", IsDir: true}},
			want: []string{"m", "z", "a"},
		},
		{name: "empty", in: []storage.Entry{}, want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			storage.SortEntries(tt.in)
			assert.Equal(t, tt.want, names(tt.in))
		})
	}
}
func TestSpecialFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		op   func(st *storage.Storage) error
		want error
	}{
		{name: "open fifo does not block", op: func(st *storage.Storage) error {
			_, _, err := st.OpenFile("fifo")
			return err
		}, want: storage.ErrNotFound},
		{name: "stat fifo", op: func(st *storage.Storage) error {
			_, err := st.Stat("fifo")
			return err
		}, want: storage.ErrNotFound},
		{name: "list hides fifo", op: func(st *storage.Storage) error {
			entries, err := st.List("")
			if err == nil && len(entries) != 1 {
				return assert.AnError
			}
			return err
		}},
		{name: "remove fifo", op: func(st *storage.Storage) error { return st.Remove("fifo") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fixture{files: map[string]string{"f.txt": "x"}})
			require.NoError(t, mkfifo(t, filepath.Join(e.data, "fifo")))
			err := tt.op(e.st)
			if tt.want != nil {
				assert.ErrorIs(t, err, tt.want)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestUsageLow(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		u    storage.Usage
		want bool
	}{
		{name: "unknown capacity", u: storage.Usage{}},
		{name: "empty", u: storage.Usage{Total: 100, Free: 100}},
		{name: "exactly at the limit", u: storage.Usage{Total: 100, Used: 90, Free: 10}},
		{name: "above the limit", u: storage.Usage{Total: 100, Used: 91, Free: 9}, want: true},
		{name: "full", u: storage.Usage{Total: 100, Used: 100}, want: true},
		{name: "large disk", u: storage.Usage{Total: 1 << 62, Used: 1<<62 - 1<<40}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.u.Low())
		})
	}
}
