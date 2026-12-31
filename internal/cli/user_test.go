package cli_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/aethiopicuschan/homefs/internal/cli"
	"github.com/aethiopicuschan/homefs/internal/config"
)

// countingReader returns a password reader that records its calls.
func countingReader(calls *atomic.Int32, prompts *atomic.Value, pw string, err error) cli.PasswordReader {
	return func(prompt string, confirm bool) (string, error) {
		calls.Add(1)
		prompts.Store(prompt)
		if !confirm {
			return "", errors.New("confirm not requested")
		}
		return pw, err
	}
}

func TestUserAdd(t *testing.T) {
	t.Parallel()
	const comment = "# my precious comment\n"
	tests := []struct {
		name     string
		mode     os.FileMode
		symlink  bool
		args     func(path string) []string
		vars     func(home, path string) map[string]string
		wantUser config.User
	}{
		{
			name:     "default search path",
			mode:     0o600,
			args:     func(string) []string { return []string{"bob"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "bob"},
		},
		{
			name:     "read only",
			mode:     0o600,
			args:     func(string) []string { return []string{"-read-only", "carol"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "carol", ReadOnly: true},
		},
		{
			name:     "config flag",
			mode:     0o600,
			args:     func(path string) []string { return []string{"-config", path, "dave"} },
			vars:     func(string, string) map[string]string { return map[string]string{} },
			wantUser: config.User{Name: "dave"},
		},
		{
			name:     "HOMEFS_CONFIG",
			mode:     0o600,
			args:     func(string) []string { return []string{"erin"} },
			vars:     func(_, path string) map[string]string { return map[string]string{"HOMEFS_CONFIG": path} },
			wantUser: config.User{Name: "erin"},
		},
		{
			name:     "group readable mode kept",
			mode:     0o640,
			args:     func(path string) []string { return []string{"-config", path, "-read-only", "frank"} },
			vars:     func(string, string) map[string]string { return map[string]string{} },
			wantUser: config.User{Name: "frank", ReadOnly: true},
		},
		{
			name:     "symlinked config",
			mode:     0o640,
			symlink:  true,
			args:     func(string) []string { return []string{"grace"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "grace"},
		},
		{
			name:     "special characters",
			mode:     0o600,
			args:     func(string) []string { return []string{"-home", "花子", `花子 "the" \ admin`} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: `花子 "the" \ admin`, Home: "花子"},
		},
		{
			name:     "unicode name as home",
			mode:     0o600,
			args:     func(string) []string { return []string{`太郎 "t"`} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: `太郎 "t"`},
		},
		{
			name:     "shared home",
			mode:     0o600,
			args:     func(string) []string { return []string{"-read-only", "-home", "alice", "viewer"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "viewer", ReadOnly: true, Home: "alice"},
		},
		{
			name:     "admin",
			mode:     0o600,
			args:     func(string) []string { return []string{"-admin", "root"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "root", Admin: true},
		},
		{
			name:     "read-only admin",
			mode:     0o600,
			args:     func(string) []string { return []string{"-read-only", "-admin=true", "ops"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "ops", ReadOnly: true, Admin: true},
		},
		{
			name:     "admin false",
			mode:     0o600,
			args:     func(string) []string { return []string{"-admin=false", "erin"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "erin"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			path := filepath.Join(home, ".config", "homefs", "config.toml")
			content := comment + validConfig(filepath.Join(home, "data"), "")
			target := path
			if tt.symlink {
				target = writeFile(t, home, "real/config.toml", content)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.Symlink(target, path))
			} else {
				writeFile(t, home, ".config/homefs/config.toml", content)
			}
			require.NoError(t, os.Chmod(target, tt.mode))
			before, err := os.Stat(target)
			require.NoError(t, err)

			var calls atomic.Int32
			var prompts atomic.Value
			vars := tt.vars(home, path)
			res := run(t, append([]string{"user", "add"}, tt.args(path)...), "", env(vars),
				cli.Hooks{ReadPassword: countingReader(&calls, &prompts, testPassword, nil)})
			require.Equal(t, 0, res.code, res.stderr)
			assert.Equal(t, int32(1), calls.Load())
			assert.Equal(t, "Password for "+tt.wantUser.Name+": ", prompts.Load())
			assert.Equal(t, "Added user "+tt.wantUser.Name+" to "+path+"\nFiles: "+
				filepath.Join(home, "data", tt.wantUser.HomeDir())+"\nRestart homefs to apply the change.\n", res.stdout)
			assert.NotContains(t, res.stdout+res.stderr, testPassword)

			// The link (if any) is kept, and the file keeps mode and owner.
			li, err := os.Lstat(path)
			require.NoError(t, err)
			assert.Equal(t, tt.symlink, li.Mode()&os.ModeSymlink != 0)
			after, err := os.Stat(target)
			require.NoError(t, err)
			assert.Equal(t, tt.mode, after.Mode().Perm())
			assert.Equal(t, before.Sys().(*syscall.Stat_t).Uid, after.Sys().(*syscall.Stat_t).Uid)
			assert.Equal(t, before.Sys().(*syscall.Stat_t).Gid, after.Sys().(*syscall.Stat_t).Gid)

			// No temporary files are left behind.
			entries, err := os.ReadDir(filepath.Dir(target))
			require.NoError(t, err)
			assert.Len(t, entries, 1)

			data, err := os.ReadFile(target)
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(string(data), content), "existing content and comments must be kept")

			cfg, err := config.Load(path, env(vars))
			require.NoError(t, err)
			require.Len(t, cfg.Users, 3)
			assert.Equal(t, "alice", cfg.Users[0].Name)
			got := cfg.Users[2]
			assert.Equal(t, tt.wantUser.Name, got.Name)
			assert.Equal(t, tt.wantUser.ReadOnly, got.ReadOnly)
			assert.Equal(t, tt.wantUser.Home, got.Home)
			assert.Equal(t, tt.wantUser.Admin, got.Admin)
			if !tt.wantUser.Admin {
				assert.NotContains(t, string(data)[len(content):], "admin =", "admin is written only when set")
			}
			if tt.wantUser.Home == "" {
				assert.NotContains(t, string(data)[len(content):], "home =", "home is written only when set")
			}
			assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(got.PasswordHash), []byte(testPassword)))

			// The result passes check-config.
			check := run(t, []string{"check-config", "-config", path}, "", env(vars), cli.Hooks{})
			assert.Equal(t, 0, check.code, check.stderr)
			assert.Contains(t, check.stdout, "users:           3")
			mode := "read-write"
			if tt.wantUser.ReadOnly {
				mode = "read-only"
			}
			if tt.wantUser.Admin {
				mode += ", admin"
			}
			assert.Contains(t, check.stdout, "- "+tt.wantUser.Name+" ("+mode+", home: "+tt.wantUser.HomeDir()+")\n")
		})
	}
}

func TestUserAddStdinPassword(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		stdin string
	}{
		{name: "line", stdin: testPassword + "\n"},
		{name: "no newline", stdin: testPassword},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := writeFile(t, dir, "config.toml", validConfig(dir, ""))
			res := run(t, []string{"user", "add", "-config", path, "bob"}, tt.stdin, env(nil), cli.Hooks{})
			require.Equal(t, 0, res.code, res.stderr)
			cfg, err := config.Load(path, env(nil))
			require.NoError(t, err)
			u, ok := cfg.User("bob")
			require.True(t, ok)
			assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(testPassword)))
		})
	}
}

// Placeholders in TestUserAddErrors arguments.
const (
	configArg  = "<config>"
	missingArg = "<missing>"
)

func TestUserAddErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		content    string   // written to <dir>/config.toml unless empty
		args       []string // configArg and missingArg are replaced by paths in the test directory
		vars       func(dir string) map[string]string
		readErr    error
		wantCode   int
		wantStderr []string
		wantStdout string
		wantCalls  int32
	}{
		{
			name:       "duplicate user",
			content:    validConfig("/srv", ""),
			args:       []string{"user", "add", "-config", configArg, "alice"},
			wantCode:   1,
			wantStderr: []string{`homefs user add: user "alice" already exists in `},
		},
		{
			name:       "missing config",
			args:       []string{"user", "add", "bob"},
			vars:       func(dir string) map[string]string { return map[string]string{"HOME": dir} },
			wantCode:   1,
			wantStderr: []string{"config file not found", `Run "homefs init"`},
		},
		{
			name:       "missing config flag file",
			args:       []string{"user", "add", "-config", missingArg, "bob"},
			wantCode:   1,
			wantStderr: []string{"read config:", "nope.toml"},
		},
		{
			name:       "invalid existing config",
			content:    "data_dir = \"/srv\"\n",
			args:       []string{"user", "add", "-config", configArg, "bob"},
			wantCode:   1,
			wantStderr: []string{"config.toml: invalid config", "at least one [[users]] entry is required"},
		},
		{
			name:       "unknown key in existing config",
			content:    validConfig("/srv", "colour = 1"),
			args:       []string{"user", "add", "-config", configArg, "bob"},
			wantCode:   1,
			wantStderr: []string{"unknown config key(s): colour"},
		},
		{
			name:       "password reader error",
			content:    validConfig("/srv", ""),
			args:       []string{"user", "add", "-config", configArg, "bob"},
			readErr:    errors.New("passwords do not match"),
			wantCode:   1,
			wantStderr: []string{"homefs user add: passwords do not match"},
			wantCalls:  1,
		},
		{
			name:       "invalid name",
			content:    validConfig("/srv", ""),
			args:       []string{"user", "add", "-config", configArg, "a\tb"},
			wantCode:   1,
			wantStderr: []string{"invalid user name", "control characters"},
		},
		{
			name:       "invalid utf-8 name",
			content:    validConfig("/srv", ""),
			args:       []string{"user", "add", "-config", configArg, "b\xff"},
			wantCode:   1,
			wantStderr: []string{"invalid user name", "valid UTF-8"},
		},
		{
			name:       "inline users array",
			content:    "data_dir = \"/srv\"\nusers = [{name = \"alice\", password_hash = \"$2a$10$abcdefghijklmnopqrstuv\"}]\n",
			args:       []string{"user", "add", "-config", configArg, "bob"},
			wantCode:   1,
			wantStderr: []string{"users is defined as an inline array", "convert it to [[users]] tables"},
		},
		{
			name:       "invalid home",
			content:    validConfig("/srv", ""),
			args:       []string{"user", "add", "-config", configArg, "-home", "../x", "bob"},
			wantCode:   1,
			wantStderr: []string{`invalid -home "../x"`, "single directory name"},
		},
		{
			name:       "reserved home",
			content:    validConfig("/srv", ""),
			args:       []string{"user", "add", "-config", configArg, "-home", ".homefs-tmp-x", "bob"},
			wantCode:   1,
			wantStderr: []string{`invalid -home ".homefs-tmp-x"`, `must not start with ".homefs-"`},
		},
		{
			name:       "dot dot home",
			content:    validConfig("/srv", ""),
			args:       []string{"user", "add", "-config", configArg, "-home", "..", "bob"},
			wantCode:   1,
			wantStderr: []string{`invalid -home ".."`},
		},
		{
			name:       "name unusable as home",
			content:    validConfig("/srv", ""),
			args:       []string{"user", "add", "-config", configArg, "a/b"},
			wantCode:   1,
			wantStderr: []string{`user name "a/b" cannot be used as a directory name`, "-home"},
		},
		{
			name:       "dot name without home",
			content:    validConfig("/srv", ""),
			args:       []string{"user", "add", "-config", configArg, "."},
			wantCode:   1,
			wantStderr: []string{`user name "." cannot be used as a directory name`, "-home"},
		},
		{
			name:       "empty name",
			content:    validConfig("/srv", ""),
			args:       []string{"user", "add", "-config", configArg, ""},
			wantCode:   1,
			wantStderr: []string{"must not be empty"},
		},
		{
			name:       "missing name",
			args:       []string{"user", "add", "-read-only"},
			wantCode:   2,
			wantStderr: []string{"missing user name", "Usage: homefs user add [flags] <name>"},
		},
		{
			name:       "extra argument",
			args:       []string{"user", "add", "bob", "carol"},
			wantCode:   2,
			wantStderr: []string{`unexpected argument "carol" (only one user can be added at a time)`, "Usage: homefs user add"},
		},
		{
			name:       "flag after name",
			args:       []string{"user", "add", "bob", "-read-only"},
			wantCode:   2,
			wantStderr: []string{`unexpected argument "-read-only" (flags must come before the name)`},
		},
		{
			name:       "unknown flag",
			args:       []string{"user", "add", "-superuser", "bob"},
			wantCode:   2,
			wantStderr: []string{"flag provided but not defined: -superuser"},
		},
		{
			name:       "add help",
			args:       []string{"user", "add", "-h"},
			wantCode:   0,
			wantStderr: []string{"Usage: homefs user add [flags] <name>", "-read-only", "-admin", "-config", "-home"},
		},
		{
			name:       "missing subcommand",
			args:       []string{"user"},
			wantCode:   2,
			wantStderr: []string{"missing subcommand", "Usage: homefs user <subcommand>", "  add "},
		},
		{
			name:       "unknown subcommand",
			args:       []string{"user", "remove", "bob"},
			wantCode:   2,
			wantStderr: []string{`unknown subcommand "remove"`, "  add "},
		},
		{
			name:       "group help",
			args:       []string{"user", "help"},
			wantCode:   0,
			wantStdout: "Usage: homefs user <subcommand>",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			var path string
			if tt.content != "" {
				path = writeFile(t, dir, "config.toml", tt.content)
			}
			vars := map[string]string{}
			if tt.vars != nil {
				vars = tt.vars(dir)
			}
			var calls atomic.Int32
			var prompts atomic.Value
			args := make([]string, len(tt.args))
			for i, a := range tt.args {
				switch a {
				case configArg:
					a = filepath.Join(dir, "config.toml")
				case missingArg:
					a = filepath.Join(dir, "nope.toml")
				}
				args[i] = a
			}
			res := run(t, args, "", env(vars),
				cli.Hooks{ReadPassword: countingReader(&calls, &prompts, testPassword, tt.readErr)})
			assert.Equal(t, tt.wantCode, res.code)
			for _, s := range tt.wantStderr {
				assert.Contains(t, res.stderr, s)
			}
			if tt.wantStdout != "" {
				assert.Contains(t, res.stdout, tt.wantStdout)
			} else {
				assert.Empty(t, res.stdout)
			}
			assert.Equal(t, tt.wantCalls, calls.Load(), "password reader calls")
			if path != "" {
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				assert.Equal(t, tt.content, string(data), "config must not change")
				entries, err := os.ReadDir(dir)
				require.NoError(t, err)
				assert.Len(t, entries, 1, "no temporary files are left behind")
			}
		})
	}
}

func TestReplaceFile(t *testing.T) {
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
			err := cli.ReplaceFile(path, []byte("new\n"))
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
			assert.Len(t, entries, 1)
		})
	}
}
