package storage_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

var trashFixture = fixture{
	dirs: []string{"empty"},
	files: map[string]string{
		"file.txt":          "hello",
		"dir/a.txt":         "aaa",
		"dir/sub/b.txt":     "bbbb",
		"other/keep.txt":    "keep",
		"other/nested.json": "{}",
	},
	links: map[string]string{"link": "dir", "dir/sub/up": "../a.txt"},
}

// trashEntries returns the names in the trash directory.
func (e env) trashEntries(t *testing.T) []string {
	t.Helper()
	des, err := os.ReadDir(filepath.Join(e.data, storage.TrashDir))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	out := make([]string, 0, len(des))
	for _, de := range des {
		out = append(out, de.Name())
	}
	return out
}

func TestTrash(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.FixedZone("JST", 9*3600))
	tests := []struct {
		name    string
		path    string
		want    storage.TrashItem
		wantErr error
	}{
		{name: "file", path: "/file.txt", want: storage.TrashItem{Name: "file.txt", Path: "file.txt", Size: 5}},
		{name: "directory counts its files", path: "dir", want: storage.TrashItem{Name: "dir", Path: "dir", IsDir: true, Size: 7}},
		{name: "empty directory", path: "empty", want: storage.TrashItem{Name: "empty", Path: "empty", IsDir: true}},
		{name: "nested file", path: "other/keep.txt", want: storage.TrashItem{Name: "keep.txt", Path: "other/keep.txt", Size: 4}},
		{name: "symlink is not followed", path: "link", want: storage.TrashItem{Name: "link", Path: "link"}},
		{name: "root", path: "/", wantErr: storage.ErrIsRoot},
		{name: "missing", path: "missing.txt", wantErr: storage.ErrNotFound},
		{name: "escaping", path: "../x", wantErr: storage.ErrInvalidPath},
		{name: "the trash itself", path: storage.TrashDir, wantErr: storage.ErrInvalidPath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, trashFixture)
			item, err := e.st.Trash(tt.path, now)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				assert.Empty(t, e.trashEntries(t))
				return
			}
			require.NoError(t, err)
			assert.Len(t, item.ID, 24)
			assert.True(t, item.DeletedAt.Equal(now))
			tt.want.ID = item.ID
			tt.want.DeletedAt = item.DeletedAt
			assert.Equal(t, tt.want, item)
			assert.False(t, e.exists(tt.want.Path), "original still exists")
			assert.True(t, e.exists(filepath.Join(storage.TrashDir, item.ID, "item")))

			list, err := e.st.TrashList()
			require.NoError(t, err)
			assert.Equal(t, []storage.TrashItem{item}, list)
		})
	}
}

func TestTrashHidden(t *testing.T) {
	t.Parallel()
	e := newEnv(t, trashFixture)
	_, err := e.st.Trash("dir", time.Now())
	require.NoError(t, err)
	// A leftover upload inside a trashed folder is kept with it.
	tmp := filepath.Join(e.data, storage.TrashDir, e.trashEntries(t)[0], "item", storage.TempPrefix+"x")
	require.NoError(t, os.WriteFile(tmp, []byte("partial"), 0o644))
	old := time.Now().Add(-2 * storage.StaleTempAge)
	require.NoError(t, os.Chtimes(tmp, old, old))

	tests := []struct {
		name string
		run  func(t *testing.T)
	}{
		{name: "list", run: func(t *testing.T) {
			entries, err := e.st.List("/")
			require.NoError(t, err)
			assert.NotContains(t, names(entries), storage.TrashDir)
		}},
		{name: "search", run: func(t *testing.T) {
			entries, err := e.st.Search(t.Context(), "/", "a", 0)
			require.NoError(t, err)
			for _, p := range names(entries) {
				assert.NotContains(t, p, storage.TrashDir)
			}
			assert.NotContains(t, names(entries), "dir/a.txt")
		}},
		{name: "stat", run: func(t *testing.T) {
			_, err := e.st.Stat(storage.TrashDir)
			assert.ErrorIs(t, err, storage.ErrInvalidPath)
		}},
		{name: "zip", run: func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, e.st.WriteZip(&buf, "/"))
			for name := range readZip(t, buf.Bytes()) {
				assert.NotContains(t, name, storage.TrashDir)
			}
		}},
		{name: "stale temp files", run: func(t *testing.T) {
			_, err := e.st.RemoveStaleTemp(t.Context(), time.Now().Add(-storage.StaleTempAge))
			require.NoError(t, err)
			_, err = os.Lstat(tmp)
			assert.NoError(t, err)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t)
		})
	}
}

func TestTrashList(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		// trash maps paths to the minutes after base they are trashed at.
		trash map[string]int
		// broken adds incomplete entries.
		broken bool
		want   []string
	}{
		{name: "no trash yet", want: []string{}},
		{
			name:  "most recent first",
			trash: map[string]int{"file.txt": 1, "dir": 3, "other/keep.txt": 2},
			want:  []string{"dir", "other/keep.txt", "file.txt"},
		},
		{
			name:   "incomplete entries are skipped",
			trash:  map[string]int{"file.txt": 1},
			broken: true,
			want:   []string{"file.txt"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, trashFixture)
			for p, m := range tt.trash {
				_, err := e.st.Trash(p, base.Add(time.Duration(m)*time.Minute))
				require.NoError(t, err)
			}
			if tt.broken {
				addBrokenTrash(t, e, time.Now())
			}
			list, err := e.st.TrashList()
			require.NoError(t, err)
			got := make([]string, 0, len(list))
			for _, it := range list {
				got = append(got, it.Path)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

// brokenIDs are the IDs of the entries added by addBrokenTrash.
var brokenIDs = []string{
	"000000000000000000000001", // item without info
	"000000000000000000000002", // info without item
	"000000000000000000000003", // unreadable info
}

// addBrokenTrash adds incomplete trash entries last modified at mtime, plus
// an unrelated file that is not a trash entry.
func addBrokenTrash(t *testing.T, e env, mtime time.Time) {
	t.Helper()
	dir := filepath.Join(e.data, storage.TrashDir)
	entries := map[string]map[string]string{
		brokenIDs[0]: {"item": "x"},
		brokenIDs[1]: {"info.json": `{"path":"gone.txt","deletedAt":"2026-01-01T00:00:00Z"}`},
		brokenIDs[2]: {"item": "x", "info.json": `{"path":"../escape"}`},
	}
	for id, files := range entries {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, id), 0o755))
		for name, content := range files {
			require.NoError(t, os.WriteFile(filepath.Join(dir, id, name), []byte(content), 0o644))
		}
		require.NoError(t, os.Chtimes(filepath.Join(dir, id), mtime, mtime))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README"), []byte("not an entry"), 0o644))
}

func TestRestore(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		path string
		// prepare runs after the item was trashed.
		prepare func(t *testing.T, e env)
		// id replaces the ID of the trashed item.
		id      string
		wantErr error
		content string
	}{
		{name: "file", path: "file.txt", content: "hello"},
		{name: "directory", path: "dir"},
		{name: "symlink", path: "link"},
		{
			name: "missing parents are created",
			path: "other/keep.txt",
			prepare: func(t *testing.T, e env) {
				require.NoError(t, e.st.Remove("other"))
			},
			content: "keep",
		},
		{
			name: "something exists at the path",
			path: "file.txt",
			prepare: func(t *testing.T, e env) {
				require.NoError(t, os.WriteFile(filepath.Join(e.data, "file.txt"), []byte("new"), 0o644))
			},
			wantErr: storage.ErrExist,
			content: "new",
		},
		{
			name: "directory exists at the path",
			path: "dir",
			prepare: func(t *testing.T, e env) {
				require.NoError(t, e.st.Mkdir("dir"))
			},
			wantErr: storage.ErrExist,
		},
		{
			name: "parent is a file now",
			path: "other/keep.txt",
			prepare: func(t *testing.T, e env) {
				require.NoError(t, e.st.Remove("other"))
				require.NoError(t, os.WriteFile(filepath.Join(e.data, "other"), nil, 0o644))
			},
			wantErr: storage.ErrNotDir,
		},
		{name: "unknown id", path: "file.txt", id: "0123456789abcdef01234567", wantErr: storage.ErrNotFound},
		{name: "malformed id", path: "file.txt", id: "../file.txt", wantErr: storage.ErrNotFound},
		{name: "uppercase id", path: "file.txt", id: "0123456789ABCDEF01234567", wantErr: storage.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, trashFixture)
			item, err := e.st.Trash(tt.path, time.Now())
			require.NoError(t, err)
			if tt.prepare != nil {
				tt.prepare(t, e)
			}
			id := item.ID
			if tt.id != "" {
				id = tt.id
			}
			restored, err := e.st.Restore(id)
			list, lerr := e.st.TrashList()
			require.NoError(t, lerr)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				assert.Equal(t, []storage.TrashItem{item}, list, "the item stays in the trash")
			} else {
				require.NoError(t, err)
				assert.Equal(t, item, restored)
				assert.Empty(t, list)
				assert.Empty(t, e.trashEntries(t))
				assert.True(t, e.exists(tt.path))
			}
			if tt.content != "" {
				got, ok := e.read(t, tt.path)
				assert.True(t, ok)
				assert.Equal(t, tt.content, got)
			}
		})
	}
}

func TestDeleteTrash(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		id      string
		wantErr error
	}{
		{name: "item"},
		{name: "unknown id", id: "0123456789abcdef01234567", wantErr: storage.ErrNotFound},
		{name: "malformed id", id: "..", wantErr: storage.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, trashFixture)
			item, err := e.st.Trash("dir", time.Now())
			require.NoError(t, err)
			id := item.ID
			if tt.id != "" {
				id = tt.id
			}
			err = e.st.DeleteTrash(id)
			list, lerr := e.st.TrashList()
			require.NoError(t, lerr)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				assert.Len(t, list, 1)
				return
			}
			assert.NoError(t, err)
			assert.Empty(t, list)
			assert.Empty(t, e.trashEntries(t))
			assert.False(t, e.exists("dir"))
		})
	}
}

func TestPurgeTrash(t *testing.T) {
	t.Parallel()
	now := time.Now()
	cutoff := now.Add(-30 * 24 * time.Hour)
	tests := []struct {
		name string
		// trash maps paths to their deletion time.
		trash map[string]time.Time
		// brokenAt adds incomplete entries modified then (if set).
		brokenAt time.Time
		empty    bool
		cancel   bool
		want     int
		wantErr  error
		kept     []string
	}{
		{name: "no trash yet"},
		{
			name: "only old items",
			trash: map[string]time.Time{
				"file.txt":       cutoff.Add(-time.Second),
				"dir":            cutoff.Add(time.Second),
				"other/keep.txt": now,
			},
			want: 1,
			kept: []string{"dir", "other/keep.txt"},
		},
		{
			name:     "old incomplete entries are cleaned up",
			trash:    map[string]time.Time{"file.txt": now},
			brokenAt: now.Add(-2 * storage.BrokenTrashAge),
			kept:     []string{"file.txt"},
		},
		{
			name:     "recent incomplete entries may still be in progress",
			brokenAt: now,
		},
		{
			name:  "empty deletes everything",
			trash: map[string]time.Time{"file.txt": now, "dir": cutoff},
			empty: true,
			want:  2,
		},
		{
			name:    "canceled",
			trash:   map[string]time.Time{"file.txt": cutoff.Add(-time.Hour)},
			cancel:  true,
			wantErr: context.Canceled,
			kept:    []string{"file.txt"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, trashFixture)
			for p, at := range tt.trash {
				_, err := e.st.Trash(p, at)
				require.NoError(t, err)
			}
			if !tt.brokenAt.IsZero() {
				addBrokenTrash(t, e, tt.brokenAt)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.cancel {
				cancel()
			}
			var n int
			var err error
			if tt.empty {
				n, err = e.st.EmptyTrash(ctx)
			} else {
				n, err = e.st.PurgeTrash(ctx, cutoff)
			}
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tt.want, n)
			list, err := e.st.TrashList()
			require.NoError(t, err)
			kept := make([]string, 0, len(list))
			for _, it := range list {
				kept = append(kept, it.Path)
			}
			assert.ElementsMatch(t, tt.kept, kept)

			entries := e.trashEntries(t)
			for _, id := range brokenIDs {
				wantBroken := !tt.brokenAt.IsZero() && time.Since(tt.brokenAt) < storage.BrokenTrashAge
				assert.Equal(t, wantBroken, slices.Contains(entries, id), id)
			}
		})
	}
}
