package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

func TestRemoveStaleTemp(t *testing.T) {
	t.Parallel()
	now := time.Now()
	old := now.Add(-2 * storage.StaleTempAge)
	tests := []struct {
		name    string
		files   map[string]time.Time // path -> modification time
		dirs    []string
		links   map[string]string
		cancel  bool
		want    int
		wantErr error
		kept    []string
		gone    []string
	}{
		{
			name: "stale files removed at every depth",
			files: map[string]time.Time{
				storage.TempPrefix + "a":            old,
				"x/y/" + storage.TempPrefix + "b":   old,
				"x/" + storage.TempPrefix + "c":     now,
				"x/regular.txt":                     old,
				"x/" + storage.TempPrefix[1:] + "d": old,
			},
			want: 2,
			gone: []string{storage.TempPrefix + "a", "x/y/" + storage.TempPrefix + "b"},
			kept: []string{"x/" + storage.TempPrefix + "c", "x/regular.txt", "x/" + storage.TempPrefix[1:] + "d"},
		},
		{
			name: "directories with the prefix are left alone",
			dirs: []string{storage.TempPrefix + "dir"},
			want: 0,
			kept: []string{storage.TempPrefix + "dir"},
		},
		{
			name:  "symlinks are not followed",
			files: map[string]time.Time{"real/" + storage.TempPrefix + "e": now},
			links: map[string]string{"link": "real", storage.TempPrefix + "link": "real/" + storage.TempPrefix + "e"},
			want:  0,
			kept:  []string{"real/" + storage.TempPrefix + "e", storage.TempPrefix + "link"},
		},
		{
			name:    "canceled",
			files:   map[string]time.Time{storage.TempPrefix + "f": old},
			cancel:  true,
			wantErr: context.Canceled,
			kept:    []string{storage.TempPrefix + "f"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fixture{dirs: tt.dirs, links: tt.links})
			for p, mtime := range tt.files {
				full := filepath.Join(e.data, filepath.FromSlash(p))
				require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
				require.NoError(t, os.WriteFile(full, []byte("partial"), 0o644))
				require.NoError(t, os.Chtimes(full, mtime, mtime))
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.cancel {
				cancel()
			}
			n, err := e.st.RemoveStaleTemp(ctx, now.Add(-storage.StaleTempAge))
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tt.want, n)
			for _, p := range tt.gone {
				assert.False(t, e.exists(p), p)
			}
			for _, p := range tt.kept {
				assert.True(t, e.exists(p), p)
			}
		})
	}
}
