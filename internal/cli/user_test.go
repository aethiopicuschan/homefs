package cli_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/aethiopicuschan/homefs/internal/cli"
	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/userdb"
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
	tests := []struct {
		name     string
		args     func(path string) []string
		vars     func(home, path string) map[string]string
		wantUser config.User
	}{
		{
			name:     "default search path",
			args:     func(string) []string { return []string{"bob"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "bob"},
		},
		{
			name:     "read only",
			args:     func(string) []string { return []string{"-read-only", "carol"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "carol", ReadOnly: true},
		},
		{
			name:     "config flag",
			args:     func(path string) []string { return []string{"-config", path, "dave"} },
			vars:     func(string, string) map[string]string { return map[string]string{} },
			wantUser: config.User{Name: "dave"},
		},
		{
			name:     "HOMEFS_CONFIG",
			args:     func(string) []string { return []string{"erin"} },
			vars:     func(_, path string) map[string]string { return map[string]string{"HOMEFS_CONFIG": path} },
			wantUser: config.User{Name: "erin"},
		},
		{
			name:     "special characters",
			args:     func(string) []string { return []string{"-home", "花子", `花子 "the" \ admin`} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: `花子 "the" \ admin`, Home: "花子"},
		},
		{
			name:     "unicode name as home",
			args:     func(string) []string { return []string{`太郎 "t"`} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: `太郎 "t"`},
		},
		{
			name:     "shared home",
			args:     func(string) []string { return []string{"-read-only", "-home", "alice", "viewer"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "viewer", ReadOnly: true, Home: "alice"},
		},
		{
			name:     "admin",
			args:     func(string) []string { return []string{"-admin", "root"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "root", Admin: true},
		},
		{
			name:     "read-only admin",
			args:     func(string) []string { return []string{"-read-only", "-admin=true", "ops"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "ops", ReadOnly: true, Admin: true},
		},
		{
			name:     "admin false",
			args:     func(string) []string { return []string{"-admin=false", "erin"} },
			vars:     func(home, _ string) map[string]string { return map[string]string{"HOME": home} },
			wantUser: config.User{Name: "erin"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			data := filepath.Join(home, "data")
			content := newConfig(data, "")
			path := writeFile(t, home, ".config/homefs/config.toml", content)
			usersPath := writeUsers(t, data, testUsers()...)
			require.NoError(t, os.Chmod(usersPath, 0o640))

			var calls atomic.Int32
			var prompts atomic.Value
			vars := tt.vars(home, path)
			res := run(t, append([]string{"user", "add"}, tt.args(path)...), "", env(vars),
				cli.Hooks{ReadPassword: countingReader(&calls, &prompts, testPassword, nil)})
			require.Equal(t, 0, res.code, res.stderr)
			assert.Equal(t, int32(1), calls.Load())
			assert.Equal(t, "Password for "+tt.wantUser.Name+": ", prompts.Load())
			assert.Equal(t, "Added user "+tt.wantUser.Name+" to "+usersPath+"\nFiles: "+
				filepath.Join(data, tt.wantUser.HomeDir())+"\nRestart homefs to let "+tt.wantUser.Name+" log in.\n", res.stdout)
			assert.Empty(t, res.stderr)
			assert.NotContains(t, res.stdout+res.stderr, testPassword)

			// The configuration is not touched; the users file keeps its mode.
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, content, string(got))
			fi, err := os.Stat(usersPath)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o640), fi.Mode().Perm())
			entries, err := os.ReadDir(data)
			require.NoError(t, err)
			assert.Len(t, entries, 1, "no temporary files are left behind")

			users := readUsers(t, data)
			require.Len(t, users, 3)
			assert.Equal(t, testUsers(), users[:2])
			added := users[2]
			assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(added.PasswordHash), []byte(testPassword)))
			added.PasswordHash = ""
			assert.Equal(t, tt.wantUser, added)

			// The result passes check-config.
			check := run(t, []string{"check-config", "-config", path}, "", env(vars), cli.Hooks{})
			assert.Equal(t, 0, check.code, check.stderr)
			assert.Contains(t, check.stdout, "users:           3 ("+usersPath+")")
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

func TestUserAddMigrates(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// config returns the configuration file for data.
		config func(data string) string
		// readOnly makes the directory of the configuration read-only.
		readOnly bool
		// wantUsers are the names in the users file afterwards.
		wantUsers  []string
		wantStderr []string
		// wantCleaned reports whether the [[users]] leave the
		// configuration.
		wantCleaned bool
	}{
		{
			name:        "users of the configuration move",
			config:      func(data string) string { return "# my precious comment\n" + validConfig(data, "") },
			wantUsers:   []string{"alice", "guest", "bob"},
			wantStderr:  []string{"Moved 2 user(s) from ", "Removed the [[users]] entries from "},
			wantCleaned: true,
		},
		{
			name:       "read-only configuration keeps them",
			config:     func(data string) string { return validConfig(data, "") },
			readOnly:   true,
			wantUsers:  []string{"alice", "guest", "bob"},
			wantStderr: []string{"Moved 2 user(s) from ", "still has [[users]] entries, which are ignored; delete them"},
		},
		{
			name: "inline array",
			config: func(data string) string {
				return newConfig(data, `users = [{name = "alice", password_hash = "`+testHash()+`"}]`+"\n")
			},
			wantUsers:  []string{"alice", "bob"},
			wantStderr: []string{"Moved 1 user(s) from ", "delete them by hand"},
		},
		{
			name:        "no users yet",
			config:      func(data string) string { return newConfig(data, "") },
			wantUsers:   []string{"bob"},
			wantCleaned: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.readOnly && os.Geteuid() == 0 {
				t.Skip("root can write read-only directories")
			}
			dir := t.TempDir()
			data := filepath.Join(dir, "data")
			cfgDir := filepath.Join(dir, "etc")
			content := tt.config(data)
			path := writeFile(t, cfgDir, "config.toml", content)
			if tt.readOnly {
				require.NoError(t, os.Chmod(cfgDir, 0o500))
				t.Cleanup(func() { _ = os.Chmod(cfgDir, 0o700) })
			}
			res := run(t, []string{"user", "add", "-config", path, "bob"}, testPassword, env(nil), cli.Hooks{})
			require.Equal(t, 0, res.code, res.stderr)
			for _, s := range tt.wantStderr {
				assert.Contains(t, res.stderr, s)
			}
			var names []string
			for _, u := range readUsers(t, data) {
				names = append(names, u.Name)
			}
			assert.Equal(t, tt.wantUsers, names)

			got, err := os.ReadFile(path)
			require.NoError(t, err)
			cfg, err := config.Parse(got, env(nil))
			require.NoError(t, err)
			if tt.wantCleaned {
				assert.Empty(t, cfg.Users)
				assert.NotContains(t, string(got), "[[users]]")
				rest := strings.TrimRight(strings.Split(content, "[[users]]")[0], "\n") + "\n"
				assert.Equal(t, rest, string(got), "the rest and its comments are kept")
			} else {
				assert.Equal(t, content, string(got))
			}

			// The next command finds the users in the users file.
			again := run(t, []string{"user", "add", "-config", path, "carol"}, testPassword, env(nil), cli.Hooks{})
			require.Equal(t, 0, again.code, again.stderr)
			assert.NotContains(t, again.stderr, "Moved")
			assert.Len(t, readUsers(t, data), len(tt.wantUsers)+1)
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
			path := writeFile(t, dir, "config.toml", newConfig(dir, ""))
			writeUsers(t, dir, testUsers()...)
			res := run(t, []string{"user", "add", "-config", path, "bob"}, tt.stdin, env(nil), cli.Hooks{})
			require.Equal(t, 0, res.code, res.stderr)
			users := readUsers(t, dir)
			require.Len(t, users, 3)
			assert.Equal(t, "bob", users[2].Name)
			assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(users[2].PasswordHash), []byte(testPassword)))
		})
	}
}

// Placeholders in the arguments of TestUserErrors.
const (
	configArg  = "<config>"
	missingArg = "<missing>"
)

func TestUserErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// content returns the configuration for data, written to
		// <dir>/config.toml unless nil.
		content func(data string) string
		// users are written to the users file in data, unless nil; an
		// empty list writes a broken file.
		users      []config.User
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
			content:    func(data string) string { return newConfig(data, "") },
			users:      testUsers(),
			args:       []string{"user", "add", "-config", configArg, "alice"},
			wantCode:   1,
			wantStderr: []string{`homefs user add: user "alice" already exists in `, userdb.FileName},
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
			content:    func(data string) string { return newConfig(data, "max_upload_size = -1") },
			args:       []string{"user", "add", "-config", configArg, "bob"},
			wantCode:   1,
			wantStderr: []string{"config.toml: invalid config", "max_upload_size must not be negative"},
		},
		{
			name:       "unknown key in existing config",
			content:    func(data string) string { return newConfig(data, "colour = 1") },
			args:       []string{"user", "add", "-config", configArg, "bob"},
			wantCode:   1,
			wantStderr: []string{"unknown config key(s): colour"},
		},
		{
			name:       "broken users file",
			content:    func(data string) string { return newConfig(data, "") },
			users:      []config.User{},
			args:       []string{"user", "add", "-config", configArg, "bob"},
			wantCode:   1,
			wantStderr: []string{"parse users"},
		},
		{
			name:       "password reader error",
			content:    func(data string) string { return newConfig(data, "") },
			users:      testUsers(),
			args:       []string{"user", "add", "-config", configArg, "bob"},
			readErr:    errors.New("passwords do not match"),
			wantCode:   1,
			wantStderr: []string{"homefs user add: passwords do not match"},
			wantCalls:  1,
		},
		{
			name:       "invalid name",
			args:       []string{"user", "add", "-config", configArg, "a\tb"},
			wantCode:   1,
			wantStderr: []string{"invalid user name", "control characters"},
		},
		{
			name:       "invalid utf-8 name",
			args:       []string{"user", "add", "-config", configArg, "b\xff"},
			wantCode:   1,
			wantStderr: []string{"invalid user name", "valid UTF-8"},
		},
		{
			name:       "invalid home",
			args:       []string{"user", "add", "-config", configArg, "-home", "../x", "bob"},
			wantCode:   1,
			wantStderr: []string{`invalid -home "../x"`, "single directory name"},
		},
		{
			name:       "reserved home",
			args:       []string{"user", "add", "-config", configArg, "-home", ".homefs-tmp-x", "bob"},
			wantCode:   1,
			wantStderr: []string{`invalid -home ".homefs-tmp-x"`, `must not start with ".homefs-"`},
		},
		{
			name:       "dot dot home",
			args:       []string{"user", "add", "-config", configArg, "-home", "..", "bob"},
			wantCode:   1,
			wantStderr: []string{`invalid -home ".."`},
		},
		{
			name:       "name unusable as home",
			args:       []string{"user", "add", "-config", configArg, "a/b"},
			wantCode:   1,
			wantStderr: []string{`user name "a/b" cannot be used as a directory name`, "-home"},
		},
		{
			name:       "dot name without home",
			args:       []string{"user", "add", "-config", configArg, "."},
			wantCode:   1,
			wantStderr: []string{`user name "." cannot be used as a directory name`, "-home"},
		},
		{
			name:       "empty name",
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
			wantStderr: []string{`unexpected argument "carol" (only one user at a time)`, "Usage: homefs user add"},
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
			name:       "passwd of unknown user",
			content:    func(data string) string { return newConfig(data, "") },
			users:      testUsers(),
			args:       []string{"user", "passwd", "-config", configArg, "carol"},
			wantCode:   1,
			wantStderr: []string{`homefs user passwd: no user "carol" in `},
		},
		{
			name:       "passwd without users file",
			content:    func(data string) string { return newConfig(data, "") },
			args:       []string{"user", "passwd", "-config", configArg, "alice"},
			wantCode:   1,
			wantStderr: []string{"no users yet", `add one with "homefs user add"`},
		},
		{
			name:       "passwd reader error",
			content:    func(data string) string { return newConfig(data, "") },
			users:      testUsers(),
			args:       []string{"user", "passwd", "-config", configArg, "alice"},
			readErr:    errors.New("passwords do not match"),
			wantCode:   1,
			wantStderr: []string{"homefs user passwd: passwords do not match"},
			wantCalls:  1,
		},
		{
			name:       "passwd missing name",
			args:       []string{"user", "passwd"},
			wantCode:   2,
			wantStderr: []string{"missing user name", "Usage: homefs user passwd [flags] <name>"},
		},
		{
			name:       "passwd extra argument",
			args:       []string{"user", "passwd", "alice", "bob"},
			wantCode:   2,
			wantStderr: []string{`unexpected argument "bob" (only one user at a time)`},
		},
		{
			name:       "passwd help",
			args:       []string{"user", "passwd", "-h"},
			wantCode:   0,
			wantStderr: []string{"Usage: homefs user passwd [flags] <name>", "-config", "signs the user out everywhere"},
		},
		{
			name:       "missing subcommand",
			args:       []string{"user"},
			wantCode:   2,
			wantStderr: []string{"missing subcommand", "Usage: homefs user <subcommand>", "  add ", "  passwd "},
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
			data := filepath.Join(dir, "data")
			var path, content string
			if tt.content != nil {
				content = tt.content(data)
				path = writeFile(t, dir, "config.toml", content)
			}
			var usersData []byte
			switch {
			case tt.users != nil && len(tt.users) == 0:
				usersData = []byte("[[users]\n")
				writeFile(t, data, userdb.FileName, string(usersData))
			case tt.users != nil:
				writeUsers(t, data, tt.users...)
				var err error
				usersData, err = os.ReadFile(userdb.Path(data))
				require.NoError(t, err)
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
				got, err := os.ReadFile(path)
				require.NoError(t, err)
				assert.Equal(t, content, string(got), "config must not change")
			}
			got, err := os.ReadFile(userdb.Path(data))
			if usersData == nil {
				assert.ErrorIs(t, err, os.ErrNotExist, "no users file is created")
			} else {
				require.NoError(t, err)
				assert.Equal(t, string(usersData), string(got), "the users file must not change")
			}
		})
	}
}

func TestUserPasswd(t *testing.T) {
	t.Parallel()
	const newPassword = "n3w-password"
	tests := []struct {
		name string
		// legacy puts the users into the configuration file instead of the
		// users file.
		legacy bool
		user   string
		stdin  string
	}{
		{name: "users file", user: "alice", stdin: newPassword + "\n"},
		{name: "read-only user", user: "guest", stdin: newPassword},
		{name: "users still in the configuration", legacy: true, user: "alice", stdin: newPassword},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			data := filepath.Join(dir, "data")
			var path string
			if tt.legacy {
				path = writeFile(t, dir, "config.toml", validConfig(data, ""))
			} else {
				path = writeFile(t, dir, "config.toml", newConfig(data, ""))
				writeUsers(t, data, testUsers()...)
			}
			res := run(t, []string{"user", "passwd", "-config", path, tt.user}, tt.stdin, env(nil), cli.Hooks{})
			require.Equal(t, 0, res.code, res.stderr)
			usersPath := userdb.Path(data)
			assert.Equal(t, "Changed the password of "+tt.user+" in "+usersPath+
				"\nA running homefs applies it at once; "+tt.user+" is signed out everywhere.\n", res.stdout)
			if tt.legacy {
				assert.Contains(t, res.stderr, "Moved 2 user(s)")
			}
			assert.NotContains(t, res.stdout+res.stderr, newPassword)
			for _, u := range readUsers(t, data) {
				pw := testPassword
				if u.Name == tt.user {
					pw = newPassword
				}
				assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(pw)), u.Name)
			}
		})
	}
}
