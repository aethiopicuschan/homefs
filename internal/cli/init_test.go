package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/aethiopicuschan/homefs/internal/cli"
	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/userdb"
)

func TestInit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		args     func(home string) []string
		vars     func(home string) map[string]string
		wantPath func(home string) string
		wantData func(home string) string
		wantUser string
		wantCmd  string
	}{
		{
			name:     "defaults",
			args:     func(string) []string { return nil },
			vars:     func(home string) map[string]string { return map[string]string{"HOME": home} },
			wantPath: func(home string) string { return filepath.Join(home, ".config", "homefs", "config.toml") },
			wantData: func(home string) string { return filepath.Join(home, "HomeFS") },
			wantUser: "admin",
			wantCmd:  "  homefs\n",
		},
		{
			name:     "user from environment",
			args:     func(string) []string { return nil },
			vars:     func(home string) map[string]string { return map[string]string{"HOME": home, "USER": "carol"} },
			wantPath: func(home string) string { return filepath.Join(home, ".config", "homefs", "config.toml") },
			wantData: func(home string) string { return filepath.Join(home, "HomeFS") },
			wantUser: "carol",
			wantCmd:  "  homefs\n",
		},
		{
			name: "xdg config home",
			args: func(string) []string { return nil },
			vars: func(home string) map[string]string {
				return map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "xdg")}
			},
			wantPath: func(home string) string { return filepath.Join(home, "xdg", "homefs", "config.toml") },
			wantData: func(home string) string { return filepath.Join(home, "HomeFS") },
			wantUser: "admin",
			wantCmd:  "  homefs\n",
		},
		{
			name: "HOMEFS_CONFIG",
			args: func(string) []string { return nil },
			vars: func(home string) map[string]string {
				return map[string]string{"HOME": home, "HOMEFS_CONFIG": filepath.Join(home, "etc", "homefs.toml")}
			},
			wantPath: func(home string) string { return filepath.Join(home, "etc", "homefs.toml") },
			wantData: func(home string) string { return filepath.Join(home, "HomeFS") },
			wantUser: "admin",
			wantCmd:  "  homefs\n",
		},
		{
			name: "explicit flags",
			args: func(home string) []string {
				return []string{"-config", filepath.Join(home, "custom", "c.toml"), "-data", "~/files", "-user", "dave"}
			},
			vars:     func(home string) map[string]string { return map[string]string{"HOME": home, "USER": "carol"} },
			wantPath: func(home string) string { return filepath.Join(home, "custom", "c.toml") },
			wantData: func(home string) string { return filepath.Join(home, "files") },
			wantUser: "dave",
			wantCmd:  "  homefs serve -config ",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			vars := tt.vars(home)
			args := append([]string{"init"}, tt.args(home)...)
			res := run(t, args, testPassword+"\n", env(vars), cli.Hooks{})
			require.Equal(t, 0, res.code, res.stderr)

			path := tt.wantPath(home)
			assert.Contains(t, res.stdout, "Wrote "+path)
			assert.Contains(t, res.stdout, tt.wantCmd)
			assert.Contains(t, res.stdout, tt.wantUser)
			assert.NotContains(t, res.stdout, testPassword)
			assert.Contains(t, res.stdout, `Add more users with "homefs user add <name>".`)
			assert.Contains(t, res.stdout, "  data directory: "+tt.wantData(home)+
				" (each user's files live in "+filepath.Join(tt.wantData(home), "<user>")+")\n")

			fi, err := os.Stat(path)
			require.NoError(t, err)
			dir, err := os.Stat(filepath.Dir(path))
			require.NoError(t, err)
			if runtime.GOOS != "windows" {
				assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
				assert.Equal(t, os.FileMode(0o700), dir.Mode().Perm())
			}

			cfg, err := config.Load(path, env(vars))
			require.NoError(t, err)
			assert.Equal(t, tt.wantData(home), cfg.DataDir)
			assert.Empty(t, cfg.Users, "the users are kept in the users file")

			usersPath := userdb.Path(tt.wantData(home))
			assert.Contains(t, res.stdout, "  user:           "+tt.wantUser+" (admin, in "+usersPath+")\n")
			fi, err = os.Stat(usersPath)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
			users := readUsers(t, tt.wantData(home))
			require.Len(t, users, 1)
			assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(users[0].PasswordHash), []byte(testPassword)))
			users[0].PasswordHash = ""
			assert.Equal(t, config.User{Name: tt.wantUser, Admin: true}, users[0], "the first user is an admin")

			// The result passes check-config.
			check := run(t, []string{"check-config", "-config", path}, "", env(vars), cli.Hooks{})
			assert.Equal(t, 0, check.code, check.stderr)
			assert.Contains(t, check.stdout, "- "+tt.wantUser+" (read-write, admin, home: "+tt.wantUser+")\n")
		})
	}
}

func TestInitErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		args     func(home string) []string
		vars     func(home string) map[string]string
		stdin    string
		existing bool
		// users is written to the users file in ~/HomeFS unless empty.
		users      string
		wantStderr string
	}{
		{
			name:       "existing config without force",
			args:       func(string) []string { return nil },
			vars:       func(home string) map[string]string { return map[string]string{"HOME": home} },
			stdin:      testPassword + "\n",
			existing:   true,
			wantStderr: "already exists (use -force to overwrite)",
		},
		{
			name:       "user exists in the data directory",
			args:       func(string) []string { return []string{"-user", "alice"} },
			vars:       func(home string) map[string]string { return map[string]string{"HOME": home} },
			stdin:      testPassword + "\n",
			users:      string(userdb.Format(testUsers())),
			wantStderr: `user "alice" already exists in `,
		},
		{
			name:       "broken users file",
			args:       func(string) []string { return []string{"-user", "bob"} },
			vars:       func(home string) map[string]string { return map[string]string{"HOME": home} },
			stdin:      testPassword + "\n",
			users:      "[[users]\n",
			wantStderr: "parse users",
		},
		{
			name:       "no home",
			args:       func(string) []string { return nil },
			vars:       func(string) map[string]string { return map[string]string{} },
			stdin:      testPassword + "\n",
			wantStderr: "cannot determine config path",
		},
		{
			name:       "no home for default data dir",
			args:       func(home string) []string { return []string{"-config", filepath.Join(home, "c.toml")} },
			vars:       func(string) map[string]string { return map[string]string{} },
			stdin:      testPassword + "\n",
			wantStderr: "-data: cannot expand",
		},
		{
			name:       "empty password",
			args:       func(string) []string { return nil },
			vars:       func(home string) map[string]string { return map[string]string{"HOME": home} },
			stdin:      "\n",
			wantStderr: "password must not be empty",
		},
		{
			name:       "no password",
			args:       func(string) []string { return nil },
			vars:       func(home string) map[string]string { return map[string]string{"HOME": home} },
			stdin:      "",
			wantStderr: "no password given",
		},
		{
			name:       "invalid user name",
			args:       func(string) []string { return []string{"-user", "bad\x01name"} },
			vars:       func(home string) map[string]string { return map[string]string{"HOME": home} },
			stdin:      testPassword + "\n",
			wantStderr: "control characters",
		},
		{
			// stdin is empty: the name must be rejected before the prompt.
			name:       "user name unusable as directory",
			args:       func(string) []string { return []string{"-user", "a/b"} },
			vars:       func(home string) map[string]string { return map[string]string{"HOME": home} },
			wantStderr: `user name "a/b" cannot be used as a directory name`,
		},
		{
			name:       "USER unusable as directory",
			args:       func(string) []string { return nil },
			vars:       func(home string) map[string]string { return map[string]string{"HOME": home, "USER": ".."} },
			wantStderr: `user name ".." cannot be used as a directory name`,
		},
		{
			name:       "invalid config path",
			args:       func(string) []string { return []string{"-config", "~other/c.toml"} },
			vars:       func(home string) map[string]string { return map[string]string{"HOME": home} },
			stdin:      testPassword + "\n",
			wantStderr: "-config:",
		},
		{
			name: "config parent is a file",
			args: func(home string) []string {
				return []string{"-config", filepath.Join(home, "file", "c.toml")}
			},
			vars:       func(home string) map[string]string { return map[string]string{"HOME": home} },
			stdin:      testPassword + "\n",
			wantStderr: "homefs init:",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeFile(t, home, "file", "not a directory")
			defaultPath := filepath.Join(home, ".config", "homefs", "config.toml")
			if tt.existing {
				writeFile(t, filepath.Dir(defaultPath), "config.toml", "original")
			}
			usersPath := userdb.Path(filepath.Join(home, "HomeFS"))
			if tt.users != "" {
				writeFile(t, filepath.Dir(usersPath), userdb.FileName, tt.users)
			}
			res := run(t, append([]string{"init"}, tt.args(home)...), tt.stdin, env(tt.vars(home)), cli.Hooks{})
			assert.Equal(t, 1, res.code)
			assert.Contains(t, res.stderr, tt.wantStderr)
			assert.Empty(t, res.stdout)
			b, err := os.ReadFile(defaultPath)
			if tt.existing {
				assert.NoError(t, err)
				assert.Equal(t, "original", string(b))
			} else {
				assert.ErrorIs(t, err, os.ErrNotExist)
			}
			b, err = os.ReadFile(usersPath)
			if tt.users != "" {
				assert.NoError(t, err)
				assert.Equal(t, tt.users, string(b), "the users file must not change")
			} else {
				assert.ErrorIs(t, err, os.ErrNotExist, "no users file is created")
			}
		})
	}
}

func TestInitForce(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		mode     os.FileMode
		password string
		// existing are the users in the data directory before.
		existing []config.User
	}{
		{name: "overwrite private file", mode: 0o600, password: "new-password-1"},
		{name: "overwrite tightens mode", mode: 0o644, password: "new-password-2"},
		{name: "users kept", mode: 0o600, password: "new-password-3", existing: testUsers()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			path := writeFile(t, home, "c.toml", "original")
			require.NoError(t, os.Chmod(path, tt.mode))
			data := filepath.Join(home, "HomeFS")
			if tt.existing != nil {
				writeUsers(t, data, tt.existing...)
			}
			var prompts []string
			reader := func(prompt string, confirm bool) (string, error) {
				prompts = append(prompts, prompt)
				assert.True(t, confirm)
				return tt.password, nil
			}
			res := run(t, []string{"init", "-config", path, "-force", "-user", "erin"}, "", env(map[string]string{"HOME": home}), cli.Hooks{ReadPassword: reader})
			require.Equal(t, 0, res.code, res.stderr)
			assert.Equal(t, []string{"Password for erin: "}, prompts)
			_, err := config.Load(path, env(map[string]string{"HOME": home}))
			require.NoError(t, err)
			users := readUsers(t, data)
			require.Len(t, users, len(tt.existing)+1)
			if tt.existing != nil {
				assert.Equal(t, tt.existing, users[:len(tt.existing)])
			}
			assert.Equal(t, "erin", users[len(tt.existing)].Name)
			assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(users[len(tt.existing)].PasswordHash), []byte(tt.password)))
			fi, err := os.Stat(path)
			require.NoError(t, err)
			if runtime.GOOS != "windows" {
				assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
			}
		})
	}
}

func TestWriteConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		existing bool
		force    bool
		wantErr  string
		want     string
	}{
		{name: "new file", want: "data"},
		{name: "existing without force", existing: true, wantErr: "already exists", want: "old"},
		{name: "existing with force", existing: true, force: true, want: "data"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "sub", "c.toml")
			if tt.existing {
				writeFile(t, filepath.Dir(path), "c.toml", "old")
			}
			err := cli.WriteConfig(path, []byte("data"), tt.force)
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
			b, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(b))
		})
	}
}
