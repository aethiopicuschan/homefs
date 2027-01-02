package atomicfile_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/atomicfile"
)

// writeFile writes content to dir/name with mode 0600 and returns its path.
func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

// owner returns the owner and group of the file at path.
func owner(t *testing.T, path string) (uint32, uint32) {
	t.Helper()
	fi, err := os.Stat(path)
	require.NoError(t, err)
	st := fi.Sys().(*syscall.Stat_t)
	return st.Uid, st.Gid
}

func TestReplace(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   func(t *testing.T, dir string) string
		wantErr string
	}{
		{
			name:  "regular file",
			setup: func(t *testing.T, dir string) string { return writeFile(t, dir, "c.toml", "old") },
		},
		{
			name: "mode kept",
			setup: func(t *testing.T, dir string) string {
				p := writeFile(t, dir, "c.toml", "old")
				require.NoError(t, os.Chmod(p, 0o640))
				return p
			},
		},
		{
			name: "owner kept",
			setup: func(t *testing.T, dir string) string {
				p := writeFile(t, dir, "c.toml", "old")
				if os.Geteuid() == 0 {
					require.NoError(t, os.Chown(p, 4242, 4343))
				}
				return p
			},
		},
		{
			name:    "missing file",
			setup:   func(_ *testing.T, dir string) string { return filepath.Join(dir, "nope.toml") },
			wantErr: "no such file or directory",
		},
		{
			name: "dangling symlink",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "link.toml")
				require.NoError(t, os.Symlink(filepath.Join(dir, "nope.toml"), p))
				return p
			},
			wantErr: "no such file or directory",
		},
		{
			name:    "directory",
			setup:   func(_ *testing.T, dir string) string { return dir },
			wantErr: "is not a regular file",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := tt.setup(t, dir)
			before, statErr := os.Stat(path)
			err := atomicfile.Replace(path, []byte("new\n"))
			if tt.wantErr != "" {
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), tt.wantErr)
				}
				return
			}
			require.NoError(t, statErr)
			require.NoError(t, err)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, "new\n", string(data))
			after, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, before.Mode(), after.Mode())
			assert.Equal(t, before.Sys().(*syscall.Stat_t).Uid, after.Sys().(*syscall.Stat_t).Uid)
			assert.Equal(t, before.Sys().(*syscall.Stat_t).Gid, after.Sys().(*syscall.Stat_t).Gid)
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Len(t, entries, 1, "no temporary files are left behind")
		})
	}
}

func TestReplaceKeepsSymlink(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
	}{
		{name: "link to a file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			target := writeFile(t, dir, "real.toml", "old")
			link := filepath.Join(dir, "link.toml")
			require.NoError(t, os.Symlink(target, link))
			require.NoError(t, atomicfile.Replace(link, []byte("new")), tt.name)
			fi, err := os.Lstat(link)
			require.NoError(t, err)
			assert.Equal(t, os.ModeSymlink, fi.Mode().Type())
			data, err := os.ReadFile(target)
			require.NoError(t, err)
			assert.Equal(t, "new", string(data))
		})
	}
}

func TestWrite(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		setup    func(t *testing.T, dir string) string
		wantMode os.FileMode
		wantErr  string
	}{
		{
			name:     "new file gets the mode",
			setup:    func(_ *testing.T, dir string) string { return filepath.Join(dir, "users.toml") },
			wantMode: 0o600,
		},
		{
			name: "existing file keeps its mode",
			setup: func(t *testing.T, dir string) string {
				p := writeFile(t, dir, "users.toml", "old")
				require.NoError(t, os.Chmod(p, 0o640))
				return p
			},
			wantMode: 0o640,
		},
		{
			name:    "missing directory",
			setup:   func(_ *testing.T, dir string) string { return filepath.Join(dir, "nope", "users.toml") },
			wantErr: "no such file or directory",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := tt.setup(t, dir)
			err := atomicfile.Write(path, []byte("new\n"), 0o600)
			if tt.wantErr != "" {
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), tt.wantErr)
				}
				return
			}
			require.NoError(t, err)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, "new\n", string(data))
			fi, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, tt.wantMode, fi.Mode().Perm())
			// Without root, the file belongs to the process; as root, to the
			// owner of the directory (the same here).
			uid, gid := owner(t, path)
			duid, dgid := owner(t, dir)
			assert.Equal(t, duid, uid)
			assert.Equal(t, dgid, gid)
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Len(t, entries, 1, "no temporary files are left behind")
		})
	}
}

func TestWriteAsRoot(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
	}{
		{name: "new file gets the owner of the directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if os.Geteuid() != 0 {
				t.Skip("needs root")
			}
			dir := t.TempDir()
			require.NoError(t, os.Chown(dir, 4242, 4343))
			path := filepath.Join(dir, "users.toml")
			require.NoError(t, atomicfile.Write(path, []byte("new"), 0o600), tt.name)
			uid, gid := owner(t, path)
			assert.Equal(t, uint32(4242), uid)
			assert.Equal(t, uint32(4343), gid)
		})
	}
}
