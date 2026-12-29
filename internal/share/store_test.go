package share_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/share"
)

// openStore opens a store persisted below a temporary directory.
func openStore(t *testing.T, c *clock) (*share.Store, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), share.FileName)
	st, err := share.Open(p, c.Now)
	require.NoError(t, err)
	return st, p
}

func mustCreate(t *testing.T, st *share.Store, n share.NewShare) share.Share {
	t.Helper()
	sh, err := st.Create(n)
	require.NoError(t, err)
	return sh
}

// fileShares returns the shares stored in the file at p.
func fileShares(t *testing.T, p string) []share.Share {
	t.Helper()
	data, err := os.ReadFile(p)
	require.NoError(t, err)
	var fd struct {
		Version int           `json:"version"`
		Shares  []share.Share `json:"shares"`
	}
	require.NoError(t, json.Unmarshal(data, &fd))
	assert.Equal(t, 1, fd.Version)
	return fd.Shares
}

func TestOpen(t *testing.T) {
	t.Parallel()
	validShare := `{"id":"919108f7-52d1-4320-9bac-f847db4148a8","home":"alice","path":"a.txt","owner":"alice","createdAt":"2026-01-01T00:00:00Z"}`
	tests := []struct {
		name    string
		content *string
		mode    os.FileMode
		wantErr string
		wantIDs []string
	}{
		{name: "missing file"},
		{name: "empty list", content: new(`{"version":1,"shares":[]}`)},
		{name: "one share", content: new(`{"version":1,"shares":[` + validShare + `]}`), wantIDs: []string{"919108f7-52d1-4320-9bac-f847db4148a8"}},
		{name: "loose mode is tightened", content: new(`{"version":1,"shares":[` + validShare + `]}`), mode: 0o644, wantIDs: []string{"919108f7-52d1-4320-9bac-f847db4148a8"}},
		{name: "corrupt", content: new(`{"version":1,"shares":[`), wantErr: "parse"},
		{name: "empty file", content: new(``), wantErr: "parse"},
		{name: "unknown version", content: new(`{"version":2,"shares":[]}`), wantErr: "unsupported version 2"},
		{name: "unknown field", content: new(`{"version":1,"shares":[],"extra":1}`), wantErr: "unknown field"},
		{name: "invalid id", content: new(`{"version":1,"shares":[{"id":"x","home":"alice","path":"a.txt"}]}`), wantErr: "shares[0]: invalid id"},
		{name: "uppercase id", content: new(`{"version":1,"shares":[{"id":"919108F7-52D1-4320-9BAC-F847DB4148A8","home":"alice","path":"a.txt"}]}`), wantErr: "invalid id"},
		{name: "traversal path", content: new(`{"version":1,"shares":[{"id":"919108f7-52d1-4320-9bac-f847db4148a8","home":"alice","path":"../bob/x"}]}`), wantErr: "invalid home or path"},
		{name: "empty home", content: new(`{"version":1,"shares":[{"id":"919108f7-52d1-4320-9bac-f847db4148a8","home":"","path":"a"}]}`), wantErr: "invalid home or path"},
		{name: "duplicate", content: new(`{"version":1,"shares":[` + validShare + `,` + validShare + `]}`), wantErr: "shares[1]: duplicate id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(t.TempDir(), share.FileName)
			if tt.content != nil {
				mode := tt.mode
				if mode == 0 {
					mode = 0o600
				}
				require.NoError(t, os.WriteFile(p, []byte(*tt.content), mode))
				require.NoError(t, os.Chmod(p, mode))
			}
			st, err := share.Open(p, newClock().Now)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				assert.Nil(t, st)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, p, st.Path())
			var ids []string
			for _, sh := range st.ListHome("alice") {
				ids = append(ids, sh.ID)
			}
			assert.Equal(t, tt.wantIDs, ids)
			if tt.content != nil {
				fi, err := os.Stat(p)
				require.NoError(t, err)
				assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
			} else {
				_, err := os.Stat(p)
				assert.True(t, os.IsNotExist(err), "opening must not create the file")
			}
		})
	}
}

func TestOpenErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   func(t *testing.T, dir string) string
		wantErr string
	}{
		{
			name: "path is a directory",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, share.FileName)
				require.NoError(t, os.Mkdir(p, 0o700))
				return p
			},
			wantErr: "read shares",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := share.Open(tt.setup(t, t.TempDir()), nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestCreate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		in      share.NewShare
		wantErr error
		check   func(t *testing.T, now time.Time, sh share.Share)
	}{
		{
			name: "defaults",
			in:   share.NewShare{Home: "alice", Path: "docs/a.txt", Owner: "alice"},
			check: func(t *testing.T, now time.Time, sh share.Share) {
				assert.True(t, share.ValidID(sh.ID))
				assert.Equal(t, "alice", sh.Home)
				assert.Equal(t, "docs/a.txt", sh.Path)
				assert.Equal(t, "alice", sh.Owner)
				assert.Equal(t, now, sh.CreatedAt)
				assert.Nil(t, sh.ExpiresAt)
				assert.False(t, sh.HasPassword())
				assert.Zero(t, sh.MaxDownloads)
				assert.Zero(t, sh.Downloads)
				assert.Nil(t, sh.LastDownloadAt)
			},
		},
		{
			name: "all options",
			in:   share.NewShare{Home: "alice", Path: "a.txt", Owner: "carol", TTL: time.Hour, PasswordHash: testHash, MaxDownloads: 3},
			check: func(t *testing.T, now time.Time, sh share.Share) {
				require.NotNil(t, sh.ExpiresAt)
				assert.Equal(t, now.Add(time.Hour), *sh.ExpiresAt)
				assert.Equal(t, testHash, sh.PasswordHash)
				assert.Equal(t, 3, sh.MaxDownloads)
				assert.Equal(t, "carol", sh.Owner)
			},
		},
		{name: "max ttl", in: share.NewShare{Home: "a", Path: "a", TTL: share.MaxTTL}},
		{name: "max downloads", in: share.NewShare{Home: "a", Path: "a", MaxDownloads: share.MaxDownloadsLimit}},
		{name: "no home", in: share.NewShare{Path: "a"}, wantErr: share.ErrInvalid},
		{name: "no path", in: share.NewShare{Home: "a"}, wantErr: share.ErrInvalid},
		{name: "root path", in: share.NewShare{Home: "a", Path: "."}, wantErr: share.ErrInvalid},
		{name: "leading slash", in: share.NewShare{Home: "a", Path: "/a"}, wantErr: share.ErrInvalid},
		{name: "trailing slash", in: share.NewShare{Home: "a", Path: "a/"}, wantErr: share.ErrInvalid},
		{name: "double slash", in: share.NewShare{Home: "a", Path: "a//b"}, wantErr: share.ErrInvalid},
		{name: "dot dot", in: share.NewShare{Home: "a", Path: "a/../b"}, wantErr: share.ErrInvalid},
		{name: "nul byte", in: share.NewShare{Home: "a", Path: "a\x00b"}, wantErr: share.ErrInvalid},
		{name: "negative ttl", in: share.NewShare{Home: "a", Path: "a", TTL: -time.Second}, wantErr: share.ErrInvalid},
		{name: "ttl too long", in: share.NewShare{Home: "a", Path: "a", TTL: share.MaxTTL + time.Second}, wantErr: share.ErrInvalid},
		{name: "negative downloads", in: share.NewShare{Home: "a", Path: "a", MaxDownloads: -1}, wantErr: share.ErrInvalid},
		{name: "too many downloads", in: share.NewShare{Home: "a", Path: "a", MaxDownloads: share.MaxDownloadsLimit + 1}, wantErr: share.ErrInvalid},
		{name: "plain password", in: share.NewShare{Home: "a", Path: "a", PasswordHash: "secret"}, wantErr: share.ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			st, p := openStore(t, c)
			sh, err := st.Create(tt.in)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				_, err := os.Stat(p)
				assert.True(t, os.IsNotExist(err), "nothing must be written")
				return
			}
			require.NoError(t, err)
			if tt.check != nil {
				tt.check(t, c.Now(), sh)
			}
			got, ok := st.Get(sh.ID)
			require.True(t, ok)
			assert.Equal(t, sh, got)

			// The share survives a restart and the file is private.
			fi, err := os.Stat(p)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
			reopened, err := share.Open(p, c.Now)
			require.NoError(t, err)
			got, ok = reopened.Get(sh.ID)
			require.True(t, ok)
			assert.Equal(t, sh.ID, got.ID)
			assert.Equal(t, sh.Path, got.Path)
			assert.True(t, sh.CreatedAt.Equal(got.CreatedAt))
			assert.Equal(t, sh.PasswordHash, got.PasswordHash)
		})
	}
}

func TestCreateLimitPerHome(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		otherHome string
		wantErr   error
	}{
		{name: "same home", otherHome: "alice", wantErr: share.ErrTooMany},
		{name: "other home", otherHome: "bob"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// A memory-only store keeps this fast.
			st, err := share.Open("", nil)
			require.NoError(t, err)
			assert.Empty(t, st.Path())
			st.SetMaxPerHome(50)
			for range 50 {
				mustCreate(t, st, share.NewShare{Home: "alice", Path: "a"})
			}
			_, err = st.Create(share.NewShare{Home: tt.otherHome, Path: "a"})
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestGet(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// id derives the looked up ID from a share created with in.
		in            share.NewShare
		id            func(id string) string
		advance       time.Duration
		downloads     int
		wantOK        bool
		wantResumable bool
	}{
		{name: "active", in: share.NewShare{Home: "a", Path: "f"}, wantOK: true, wantResumable: true},
		{name: "before expiry", in: share.NewShare{Home: "a", Path: "f", TTL: time.Hour}, advance: time.Hour - time.Second, wantOK: true, wantResumable: true},
		{name: "at expiry", in: share.NewShare{Home: "a", Path: "f", TTL: time.Hour}, advance: time.Hour},
		{name: "unknown", in: share.NewShare{Home: "a", Path: "f"}, id: func(string) string { return share.NewID() }},
		{name: "uppercase", in: share.NewShare{Home: "a", Path: "f"}, id: strings.ToUpper},
		{name: "with suffix", in: share.NewShare{Home: "a", Path: "f"}, id: func(id string) string { return id + "/" }},
		{name: "empty", in: share.NewShare{Home: "a", Path: "f"}, id: func(string) string { return "" }},
		{name: "downloads left", in: share.NewShare{Home: "a", Path: "f", MaxDownloads: 2}, downloads: 1, wantOK: true, wantResumable: true},
		{name: "exhausted", in: share.NewShare{Home: "a", Path: "f", MaxDownloads: 2}, downloads: 2, wantResumable: true},
		{name: "exhausted beyond resume window", in: share.NewShare{Home: "a", Path: "f", MaxDownloads: 1}, downloads: 1, advance: share.ResumeWindow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			st, _ := openStore(t, c)
			sh := mustCreate(t, st, tt.in)
			for range tt.downloads {
				_, err := st.CountDownload(sh.ID)
				require.NoError(t, err)
			}
			c.Advance(tt.advance)
			id := sh.ID
			if tt.id != nil {
				id = tt.id(id)
			}
			got, ok := st.Get(id)
			assert.Equal(t, tt.wantOK, ok)
			if ok {
				assert.Equal(t, sh.ID, got.ID)
				assert.Equal(t, tt.downloads, got.Downloads)
			} else {
				assert.Equal(t, share.Share{}, got)
			}
			got, ok = st.GetResumable(id)
			assert.Equal(t, tt.wantResumable, ok)
			if ok {
				assert.Equal(t, sh.ID, got.ID)
			}
		})
	}
}

func TestGetReturnsCopy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(sh *share.Share)
	}{
		{name: "expiry", mutate: func(sh *share.Share) { *sh.ExpiresAt = sh.ExpiresAt.Add(time.Hour) }},
		{name: "last download", mutate: func(sh *share.Share) { *sh.LastDownloadAt = time.Time{} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, _ := openStore(t, newClock())
			sh := mustCreate(t, st, share.NewShare{Home: "a", Path: "f", TTL: time.Hour, MaxDownloads: 5})
			_, err := st.CountDownload(sh.ID)
			require.NoError(t, err)
			before, ok := st.Get(sh.ID)
			require.True(t, ok)
			tt.mutate(&before)
			after, ok := st.Get(sh.ID)
			require.True(t, ok)
			assert.NotEqual(t, before, after)
		})
	}
}

func TestListHome(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		home string
		// advance is the time that passes after the shares are created.
		advance time.Duration
		want    []string
	}{
		{name: "newest first without expired, with resumable", home: "alice", want: []string{"third", "used", "second", "first"}},
		{name: "exhausted after the resume window", home: "alice", advance: share.ResumeWindow, want: []string{"third", "first"}},
		{name: "other home", home: "bob", want: []string{"bob"}},
		{name: "unknown home", home: "carol", want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			st, _ := openStore(t, c)
			mustCreate(t, st, share.NewShare{Home: "alice", Path: "first"})
			c.Advance(time.Minute)
			mustCreate(t, st, share.NewShare{Home: "alice", Path: "expired", TTL: time.Minute})
			mustCreate(t, st, share.NewShare{Home: "bob", Path: "bob"})
			c.Advance(time.Minute)
			mustCreate(t, st, share.NewShare{Home: "alice", Path: "second", TTL: time.Hour})
			c.Advance(time.Minute)
			used := mustCreate(t, st, share.NewShare{Home: "alice", Path: "used", MaxDownloads: 1})
			_, err := st.CountDownload(used.ID)
			require.NoError(t, err)
			c.Advance(time.Minute)
			mustCreate(t, st, share.NewShare{Home: "alice", Path: "third"})
			c.Advance(tt.advance)

			got := st.ListHome(tt.home)
			require.NotNil(t, got)
			paths := []string{}
			for _, sh := range got {
				assert.Equal(t, tt.home, sh.Home)
				paths = append(paths, sh.Path)
			}
			assert.Equal(t, tt.want, paths)
		})
	}
}

func TestRevoke(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		home    string
		id      func(id string) string
		wantErr error
	}{
		{name: "own home", home: "alice"},
		{name: "other home", home: "bob", wantErr: share.ErrNotFound},
		{name: "unknown", home: "alice", id: func(string) string { return share.NewID() }, wantErr: share.ErrNotFound},
		{name: "malformed", home: "alice", id: strings.ToUpper, wantErr: share.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			st, p := openStore(t, c)
			sh := mustCreate(t, st, share.NewShare{Home: "alice", Path: "f"})
			other := mustCreate(t, st, share.NewShare{Home: "alice", Path: "g"})
			id := sh.ID
			if tt.id != nil {
				id = tt.id(id)
			}
			err := st.Revoke(tt.home, id)
			_, stillThere := st.Get(sh.ID)
			_, otherThere := st.Get(other.ID)
			assert.True(t, otherThere)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				assert.True(t, stillThere)
				assert.Len(t, fileShares(t, p), 2)
				return
			}
			require.NoError(t, err)
			assert.False(t, stillThere)
			stored := fileShares(t, p)
			require.Len(t, stored, 1)
			assert.Equal(t, other.ID, stored[0].ID)
			assert.ErrorIs(t, st.Revoke(tt.home, id), share.ErrNotFound, "revoking twice")
		})
	}
}

func TestCountDownload(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		in        share.NewShare
		advance   time.Duration
		attempts  int
		wantOK    int
		wantLast  error
		wantCount int
	}{
		{name: "unlimited", in: share.NewShare{Home: "a", Path: "f"}, attempts: 5, wantOK: 5, wantCount: 5},
		{name: "limited", in: share.NewShare{Home: "a", Path: "f", MaxDownloads: 3}, attempts: 5, wantOK: 3, wantLast: share.ErrExhausted, wantCount: 3},
		{name: "single", in: share.NewShare{Home: "a", Path: "f", MaxDownloads: 1}, attempts: 2, wantOK: 1, wantLast: share.ErrExhausted, wantCount: 1},
		{name: "expired", in: share.NewShare{Home: "a", Path: "f", TTL: time.Minute}, advance: time.Minute, attempts: 1, wantLast: share.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			st, p := openStore(t, c)
			sh := mustCreate(t, st, tt.in)
			c.Advance(tt.advance)
			ok := 0
			var last error
			for i := range tt.attempts {
				got, err := st.CountDownload(sh.ID)
				last = err
				if err == nil {
					ok++
					assert.Equal(t, i+1, got.Downloads)
					require.NotNil(t, got.LastDownloadAt)
					assert.Equal(t, c.Now(), *got.LastDownloadAt)
				}
			}
			assert.Equal(t, tt.wantOK, ok)
			if tt.wantLast != nil {
				assert.ErrorIs(t, last, tt.wantLast)
			} else {
				assert.NoError(t, last)
			}
			if tt.wantCount > 0 {
				require.NoError(t, st.Flush())
				stored := fileShares(t, p)
				require.Len(t, stored, 1)
				assert.Equal(t, tt.wantCount, stored[0].Downloads)
				reopened, err := share.Open(p, c.Now)
				require.NoError(t, err)
				got, found := reopened.GetResumable(sh.ID)
				require.True(t, found)
				assert.Equal(t, tt.wantCount, got.Downloads)
			}
		})
	}
}

func TestCountDownloadUnknown(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		id   string
	}{
		{name: "unknown", id: share.NewID()},
		{name: "malformed", id: "nope"},
		{name: "empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, _ := openStore(t, newClock())
			_, err := st.CountDownload(tt.id)
			assert.ErrorIs(t, err, share.ErrNotFound)
		})
	}
}

func TestCountDownloadConcurrent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		max     int
		workers int
	}{
		{name: "limit below workers", max: 7, workers: 40},
		{name: "limit equals workers", max: 10, workers: 10},
		{name: "unlimited", max: 0, workers: 25},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			st, p := openStore(t, c)
			sh := mustCreate(t, st, share.NewShare{Home: "a", Path: "f", MaxDownloads: tt.max})
			var ok, exhausted atomic.Int32
			var wg sync.WaitGroup
			start := make(chan struct{})
			for range tt.workers {
				wg.Go(func() {
					<-start
					switch _, err := st.CountDownload(sh.ID); {
					case err == nil:
						ok.Add(1)
					case assert.ErrorIs(t, err, share.ErrExhausted):
						exhausted.Add(1)
					}
				})
			}
			close(start)
			wg.Wait()
			want := tt.workers
			if tt.max > 0 {
				want = min(tt.max, tt.workers)
			}
			assert.Equal(t, int32(want), ok.Load())
			assert.Equal(t, int32(tt.workers-want), exhausted.Load())
			require.NoError(t, st.Flush())
			stored := fileShares(t, p)
			require.Len(t, stored, 1)
			assert.Equal(t, want, stored[0].Downloads)
			entries, err := os.ReadDir(filepath.Dir(p))
			require.NoError(t, err)
			assert.Len(t, entries, 1, "no temporary files are left behind")
		})
	}
}

func TestCountDownloadPersistence(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		max  int
		// before runs before the download is counted.
		before func(t *testing.T, st *share.Store)
		// after runs after it is counted and before the file is checked
		// again.
		after func(t *testing.T, st *share.Store, p string)
		// wantImmediate is the count in the file right after the download.
		wantImmediate int
	}{
		{
			name:          "limited share is written immediately",
			max:           5,
			wantImmediate: 1,
		},
		{
			name:  "unlimited share is written by Flush",
			after: func(t *testing.T, st *share.Store, _ string) { require.NoError(t, st.Flush()) },
		},
		{
			name:  "unlimited share is written by Close",
			after: func(t *testing.T, st *share.Store, _ string) { require.NoError(t, st.Close()) },
		},
		{
			name:          "unlimited share after Close is written immediately",
			before:        func(t *testing.T, st *share.Store) { require.NoError(t, st.Close()) },
			wantImmediate: 1,
		},
		{
			name:   "unlimited share is written after the flush delay",
			before: func(_ *testing.T, st *share.Store) { st.SetFlushDelay(time.Millisecond) },
			after: func(t *testing.T, _ *share.Store, p string) {
				assert.Eventually(t, func() bool {
					stored := fileShares(t, p)
					return len(stored) == 1 && stored[0].Downloads == 1
				}, 5*time.Second, time.Millisecond)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, p := openStore(t, newClock())
			sh := mustCreate(t, st, share.NewShare{Home: "a", Path: "f", MaxDownloads: tt.max})
			if tt.before != nil {
				tt.before(t, st)
			}
			got, err := st.CountDownload(sh.ID)
			require.NoError(t, err)
			assert.Equal(t, 1, got.Downloads)
			mem, ok := st.Get(sh.ID)
			require.True(t, ok)
			assert.Equal(t, 1, mem.Downloads, "the count applies in memory at once")
			stored := fileShares(t, p)
			require.Len(t, stored, 1)
			assert.Equal(t, tt.wantImmediate, stored[0].Downloads)
			if tt.after == nil {
				return
			}
			tt.after(t, st, p)
			stored = fileShares(t, p)
			require.Len(t, stored, 1)
			assert.Equal(t, 1, stored[0].Downloads)
		})
	}
}

func TestMoved(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		home     string
		from, to string
		want     map[string]string // original path -> path after the move
	}{
		{
			name: "file", home: "alice", from: "docs/a.txt", to: "b.txt",
			want: map[string]string{"docs/a.txt": "b.txt", "docs/a.txt.bak": "docs/a.txt.bak", "docs/sub/c.txt": "docs/sub/c.txt", "docs-old/x": "docs-old/x", "top": "top"},
		},
		{
			name: "directory", home: "alice", from: "docs", to: "archive/2026",
			want: map[string]string{"docs/a.txt": "archive/2026/a.txt", "docs/a.txt.bak": "archive/2026/a.txt.bak", "docs/sub/c.txt": "archive/2026/sub/c.txt", "docs-old/x": "docs-old/x", "top": "top"},
		},
		{
			name: "nested directory", home: "alice", from: "docs/sub", to: "sub",
			want: map[string]string{"docs/a.txt": "docs/a.txt", "docs/a.txt.bak": "docs/a.txt.bak", "docs/sub/c.txt": "sub/c.txt", "docs-old/x": "docs-old/x", "top": "top"},
		},
		{
			name: "other home", home: "bob", from: "docs", to: "x",
			want: map[string]string{"docs/a.txt": "docs/a.txt", "docs/a.txt.bak": "docs/a.txt.bak", "docs/sub/c.txt": "docs/sub/c.txt", "docs-old/x": "docs-old/x", "top": "top"},
		},
		{
			name: "invalid path ignored", home: "alice", from: ".", to: "x",
			want: map[string]string{"docs/a.txt": "docs/a.txt", "docs/a.txt.bak": "docs/a.txt.bak", "docs/sub/c.txt": "docs/sub/c.txt", "docs-old/x": "docs-old/x", "top": "top"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			st, p := openStore(t, c)
			ids := map[string]string{}
			for orig := range tt.want {
				ids[orig] = mustCreate(t, st, share.NewShare{Home: "alice", Path: orig}).ID
			}
			bob := mustCreate(t, st, share.NewShare{Home: "bob", Path: "docs/a.txt"})
			require.NoError(t, st.Moved(tt.home, tt.from, tt.to))
			reopened, err := share.Open(p, c.Now)
			require.NoError(t, err)
			for _, s := range []*share.Store{st, reopened} {
				for orig, want := range tt.want {
					sh, ok := s.Get(ids[orig])
					require.True(t, ok)
					assert.Equal(t, want, sh.Path, orig)
				}
				sh, ok := s.Get(bob.ID)
				require.True(t, ok)
				if tt.home == "bob" {
					assert.Equal(t, "x/a.txt", sh.Path)
				} else {
					assert.Equal(t, "docs/a.txt", sh.Path, "shares of other homes never move")
				}
			}
		})
	}
}

func TestRemoved(t *testing.T) {
	t.Parallel()
	all := []string{"docs/a.txt", "docs/a.txt.bak", "docs/sub/c.txt", "docs-old/x", "top"}
	tests := []struct {
		name string
		home string
		p    string
		gone []string
	}{
		{name: "file", home: "alice", p: "docs/a.txt", gone: []string{"docs/a.txt"}},
		{name: "directory", home: "alice", p: "docs", gone: []string{"docs/a.txt", "docs/a.txt.bak", "docs/sub/c.txt"}},
		{name: "unshared", home: "alice", p: "other"},
		{name: "other home", home: "bob", p: "docs"},
		{name: "root ignored", home: "alice", p: "."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			st, p := openStore(t, c)
			ids := map[string]string{}
			for _, path := range all {
				ids[path] = mustCreate(t, st, share.NewShare{Home: "alice", Path: path}).ID
			}
			require.NoError(t, st.Removed(tt.home, tt.p))
			assert.Len(t, fileShares(t, p), len(all)-len(tt.gone))
			for _, path := range all {
				_, ok := st.Get(ids[path])
				gone := false
				for _, g := range tt.gone {
					gone = gone || g == path
				}
				assert.Equal(t, !gone, ok, path)
			}
		})
	}
}

func TestPrune(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// write is the mutation after which the file is checked.
		write     func(t *testing.T, st *share.Store)
		wantPaths []string
	}{
		{
			name:      "create",
			write:     func(t *testing.T, st *share.Store) { mustCreate(t, st, share.NewShare{Home: "a", Path: "new"}) },
			wantPaths: []string{"keep", "resumable", "new"},
		},
		{
			name:      "removed",
			write:     func(t *testing.T, st *share.Store) { require.NoError(t, st.Removed("a", "keep")) },
			wantPaths: []string{"resumable"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			st, p := openStore(t, c)
			mustCreate(t, st, share.NewShare{Home: "a", Path: "keep"})
			mustCreate(t, st, share.NewShare{Home: "a", Path: "expired", TTL: time.Hour})
			old := mustCreate(t, st, share.NewShare{Home: "a", Path: "exhausted", MaxDownloads: 1})
			_, err := st.CountDownload(old.ID)
			require.NoError(t, err)
			c.Advance(share.ResumeWindow)
			recent := mustCreate(t, st, share.NewShare{Home: "a", Path: "resumable", MaxDownloads: 1})
			_, err = st.CountDownload(recent.ID)
			require.NoError(t, err)
			c.Advance(time.Second)

			// Stale shares are dropped on load and from the file with the
			// next write.
			reopened, err := share.Open(p, c.Now)
			require.NoError(t, err)
			_, ok := reopened.GetResumable(old.ID)
			assert.False(t, ok)
			_, ok = reopened.GetResumable(recent.ID)
			assert.True(t, ok)
			tt.write(t, reopened)
			var paths []string
			for _, sh := range fileShares(t, p) {
				paths = append(paths, sh.Path)
			}
			assert.Equal(t, tt.wantPaths, paths)
		})
	}
}

func TestPersistFailure(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// op runs against a store whose directory has disappeared.
		op func(t *testing.T, st *share.Store, sh share.Share)
	}{
		{
			name: "create is rolled back",
			op: func(t *testing.T, st *share.Store, _ share.Share) {
				_, err := st.Create(share.NewShare{Home: "a", Path: "g"})
				require.Error(t, err)
				assert.Contains(t, err.Error(), "save shares")
				assert.Len(t, st.ListHome("a"), 1)
			},
		},
		{
			name: "revoke is rolled back",
			op: func(t *testing.T, st *share.Store, sh share.Share) {
				require.Error(t, st.Revoke("a", sh.ID))
				_, ok := st.Get(sh.ID)
				assert.True(t, ok)
			},
		},
		{
			name: "download count is rolled back",
			op: func(t *testing.T, st *share.Store, sh share.Share) {
				_, err := st.CountDownload(sh.ID)
				require.Error(t, err)
				got, ok := st.Get(sh.ID)
				require.True(t, ok)
				assert.Zero(t, got.Downloads)
			},
		},
		{
			name: "removal applies in memory",
			op: func(t *testing.T, st *share.Store, sh share.Share) {
				require.Error(t, st.Removed("a", "f"))
				_, ok := st.Get(sh.ID)
				assert.False(t, ok)
			},
		},
		{
			name: "move applies in memory",
			op: func(t *testing.T, st *share.Store, sh share.Share) {
				require.Error(t, st.Moved("a", "f", "moved"))
				got, ok := st.Get(sh.ID)
				require.True(t, ok)
				assert.Equal(t, "moved", got.Path)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "sub")
			require.NoError(t, os.Mkdir(dir, 0o700))
			st, err := share.Open(filepath.Join(dir, share.FileName), newClock().Now)
			require.NoError(t, err)
			sh := mustCreate(t, st, share.NewShare{Home: "a", Path: "f", MaxDownloads: 2})
			require.NoError(t, os.RemoveAll(dir))
			tt.op(t, st, sh)
		})
	}
}

func TestFileFormat(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		in       share.NewShare
		want     []string
		wantNot  []string
		download bool
	}{
		{
			name:    "minimal",
			in:      share.NewShare{Home: "alice", Path: "a.txt", Owner: "alice"},
			want:    []string{`"version": 1`, `"home": "alice"`, `"path": "a.txt"`, `"owner": "alice"`, `"createdAt": "2026-01-01T00:00:00Z"`},
			wantNot: []string{"expiresAt", "passwordHash", "maxDownloads", "downloads", "lastDownloadAt"},
		},
		{
			name:     "full",
			in:       share.NewShare{Home: "alice", Path: "a.txt", TTL: time.Hour, PasswordHash: testHash, MaxDownloads: 2},
			download: true,
			want:     []string{`"expiresAt": "2026-01-01T01:00:00Z"`, `"passwordHash": "` + testHash + `"`, `"maxDownloads": 2`, `"downloads": 1`, `"lastDownloadAt": "2026-01-01T00:00:00Z"`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, p := openStore(t, newClock())
			sh := mustCreate(t, st, tt.in)
			if tt.download {
				_, err := st.CountDownload(sh.ID)
				require.NoError(t, err)
			}
			data, err := os.ReadFile(p)
			require.NoError(t, err)
			assert.Contains(t, string(data), fmt.Sprintf(`"id": %q`, sh.ID))
			for _, w := range tt.want {
				assert.Contains(t, string(data), w)
			}
			for _, w := range tt.wantNot {
				assert.NotContains(t, string(data), w)
			}
		})
	}
}
