package userdb_test

import (
	"bytes"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/userdb"
)

const (
	hashA = "$2a$10$aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashB = "$2a$10$bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

var (
	alice = config.User{Name: "alice", PasswordHash: hashA, Admin: true}
	bob   = config.User{Name: "bob", PasswordHash: hashB, ReadOnly: true, Home: "alice"}
)

// syncBuffer is a bytes.Buffer safe for concurrent writers.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// replace writes data to path the way an editor does: a new file takes the
// place of the old one.
func replace(t *testing.T, path string, data []byte) {
	t.Helper()
	tmp := path + ".new"
	require.NoError(t, os.WriteFile(tmp, data, 0o600))
	require.NoError(t, os.Rename(tmp, path))
}

// open creates a users file holding users in a new data directory and
// opens it, logging to the returned buffer.
func open(t *testing.T, users ...config.User) (*userdb.File, *syncBuffer) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, userdb.Create(dir, users))
	logs := &syncBuffer{}
	f, err := userdb.Open(dir, slog.New(slog.NewTextHandler(logs, nil)))
	require.NoError(t, err)
	return f, logs
}

func TestCreate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   func(t *testing.T, dir string) string
		users   []config.User
		wantErr string
		wantIs  error
	}{
		{name: "new file", setup: func(_ *testing.T, dir string) string { return dir }, users: []config.User{alice, bob}},
		{name: "missing data directory is created", setup: func(_ *testing.T, dir string) string { return filepath.Join(dir, "data") }, users: []config.User{alice}},
		{name: "no users", setup: func(_ *testing.T, dir string) string { return dir }},
		{
			name: "file exists",
			setup: func(t *testing.T, dir string) string {
				require.NoError(t, os.WriteFile(userdb.Path(dir), nil, 0o600))
				return dir
			},
			users:  []config.User{alice},
			wantIs: fs.ErrExist,
		},
		{name: "invalid user", setup: func(_ *testing.T, dir string) string { return dir }, users: []config.User{{Name: "eve", PasswordHash: "plain"}}, wantErr: "bcrypt"},
		{name: "duplicate user", setup: func(_ *testing.T, dir string) string { return dir }, users: []config.User{alice, alice}, wantErr: "duplicate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := tt.setup(t, t.TempDir())
			err := userdb.Create(dir, tt.users)
			switch {
			case tt.wantIs != nil:
				assert.ErrorIs(t, err, tt.wantIs)
				return
			case tt.wantErr != "":
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), tt.wantErr)
				}
				_, statErr := os.Stat(userdb.Path(dir))
				assert.ErrorIs(t, statErr, fs.ErrNotExist)
				return
			}
			require.NoError(t, err)
			fi, err := os.Stat(userdb.Path(dir))
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
			got, err := userdb.Read(userdb.Path(dir))
			require.NoError(t, err)
			if len(tt.users) == 0 {
				assert.Empty(t, got)
			} else {
				assert.Equal(t, tt.users, got)
			}
		})
	}
}

func TestParse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		input   string
		want    []config.User
		wantErr string
	}{
		{name: "formatted", input: string(userdb.Format([]config.User{alice, bob})), want: []config.User{alice, bob}},
		{name: "empty"},
		{name: "by hand", input: "[[users]]\nname = \"alice\"\npassword_hash = \"" + hashA + "\"\nadmin = true\n", want: []config.User{alice}},
		{name: "unknown key", input: "[[users]]\nname = \"alice\"\npassword_hash = \"" + hashA + "\"\nsuperuser = true\n", wantErr: "unknown key(s): users.superuser"},
		{name: "other settings", input: "listen = \":1\"\n", wantErr: "unknown key(s): listen"},
		{name: "invalid toml", input: "[[users]\n", wantErr: "parse users"},
		{name: "invalid user", input: "[[users]]\nname = \"alice\"\npassword_hash = \"plain\"\n", wantErr: "bcrypt"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := userdb.Parse([]byte(tt.input))
			if tt.wantErr != "" {
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), tt.wantErr)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFormat(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		users []config.User
	}{
		{name: "none"},
		{name: "two", users: []config.User{alice, bob}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out := string(userdb.Format(tt.users))
			assert.Contains(t, out, "homefs user passwd", "the header tells how to manage the file")
			for _, u := range tt.users {
				assert.Contains(t, out, config.FormatUser(u))
			}
		})
	}
}

func TestOpen(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content *string
		wantErr string
		wantIs  error
	}{
		{name: "valid", content: new(string(userdb.Format([]config.User{alice})))},
		{name: "missing", wantIs: fs.ErrNotExist},
		{name: "invalid", content: new("[[users]]\nname = 1\n"), wantErr: userdb.FileName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if tt.content != nil {
				require.NoError(t, os.WriteFile(userdb.Path(dir), []byte(*tt.content), 0o600))
			}
			f, err := userdb.Open(dir, nil)
			switch {
			case tt.wantIs != nil:
				assert.ErrorIs(t, err, tt.wantIs)
				return
			case tt.wantErr != "":
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), tt.wantErr)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, userdb.Path(dir), f.Path())
			assert.Equal(t, []config.User{alice}, f.All())
		})
	}
}

func TestFileUser(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		lookup string
		want   config.User
		wantOK bool
	}{
		{name: "known", lookup: "bob", want: bob, wantOK: true},
		{name: "unknown", lookup: "carol"},
		{name: "case matters", lookup: "Alice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, _ := open(t, alice, bob)
			got, ok := f.User(tt.lookup)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFileReload(t *testing.T) {
	t.Parallel()
	carol := config.User{Name: "carol", PasswordHash: hashA}
	tests := []struct {
		name string
		// change modifies the file at path.
		change func(t *testing.T, path string)
		want   []config.User
		// wantLog is logged once, however often the users are looked up.
		wantLog string
	}{
		{
			name:   "user added by hand",
			change: func(t *testing.T, path string) { replace(t, path, userdb.Format([]config.User{alice, bob, carol})) },
			want:   []config.User{alice, bob, carol},
		},
		{
			name:   "user removed by hand",
			change: func(t *testing.T, path string) { replace(t, path, userdb.Format([]config.User{bob})) },
			want:   []config.User{bob},
		},
		{
			name:    "broken file keeps the users",
			change:  func(t *testing.T, path string) { replace(t, path, []byte("[[users]\n")) },
			want:    []config.User{alice, bob},
			wantLog: "reading the users file failed",
		},
		{
			name:    "removed file keeps the users",
			change:  func(t *testing.T, path string) { require.NoError(t, os.Remove(path)) },
			want:    []config.User{alice, bob},
			wantLog: "reading the users file failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, logs := open(t, alice, bob)
			tt.change(t, f.Path())
			assert.Equal(t, tt.want, f.All())
			assert.Equal(t, tt.want, f.All())
			_, ok := f.User("bob")
			assert.True(t, ok)
			if tt.wantLog == "" {
				assert.Empty(t, logs.String())
				return
			}
			assert.Equal(t, 1, bytes.Count([]byte(logs.String()), []byte(tt.wantLog)), logs.String())
			// A fixed file is read again.
			replace(t, f.Path(), userdb.Format([]config.User{carol}))
			assert.Equal(t, []config.User{carol}, f.All())
		})
	}
}

func TestSetPassword(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		user    string
		oldHash string
		wantErr error
	}{
		{name: "expected old hash", user: "alice", oldHash: hashA},
		{name: "without old hash", user: "alice"},
		{name: "changed meanwhile", user: "alice", oldHash: hashB, wantErr: userdb.ErrChanged},
		{name: "unknown user", user: "carol", wantErr: userdb.ErrNotFound},
	}
	const newHash = "$2a$10$cccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	dbs := []struct {
		name string
		open func(t *testing.T) userdb.DB
	}{
		{name: "file", open: func(t *testing.T) userdb.DB { f, _ := open(t, alice, bob); return f }},
		{name: "memory", open: func(*testing.T) userdb.DB { return userdb.NewMemory([]config.User{alice, bob}) }},
	}
	for _, db := range dbs {
		for _, tt := range tests {
			t.Run(db.name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				d := db.open(t)
				err := d.SetPassword(tt.user, tt.oldHash, newHash)
				want := []config.User{alice, bob}
				if tt.wantErr != nil {
					assert.ErrorIs(t, err, tt.wantErr)
				} else {
					require.NoError(t, err)
					want[0].PasswordHash = newHash
				}
				assert.Equal(t, want, d.All())
				if f, ok := d.(*userdb.File); ok {
					got, err := userdb.Read(f.Path())
					require.NoError(t, err)
					assert.Equal(t, want, got, "the file is written")
				}
			})
		}
	}
}

func TestSetPasswordKeepsChanges(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
	}{
		{name: "user added to the file meanwhile"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, _ := open(t, alice)
			// Written in the same instant as the cache: SetPassword must not
			// rely on the cache.
			require.NoError(t, os.WriteFile(f.Path(), userdb.Format([]config.User{alice, bob}), 0o600))
			require.NoError(t, f.SetPassword("alice", "", hashB), tt.name)
			got, err := userdb.Read(f.Path())
			require.NoError(t, err)
			want := alice
			want.PasswordHash = hashB
			assert.Equal(t, []config.User{want, bob}, got)
		})
	}
}

func TestAdd(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		user    config.User
		want    []config.User
		wantErr error
	}{
		{name: "new user", user: bob, want: []config.User{alice, bob}},
		{name: "taken name", user: config.User{Name: "alice", PasswordHash: hashB}, want: []config.User{alice}, wantErr: userdb.ErrExists},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, _ := open(t, alice)
			err := f.Add(tt.user)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tt.want, f.All())
			got, err := userdb.Read(f.Path())
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestMemory(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		lookup string
		wantOK bool
	}{
		{name: "known", lookup: "alice", wantOK: true},
		{name: "unknown", lookup: "carol"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			users := []config.User{alice, bob}
			m := userdb.NewMemory(users)
			users[0].Name = "changed"
			_, ok := m.User(tt.lookup)
			assert.Equal(t, tt.wantOK, ok, "the users are copied")
			all := m.All()
			all[0].Name = "changed"
			assert.Equal(t, []config.User{alice, bob}, m.All(), "All returns a copy")
		})
	}
}
