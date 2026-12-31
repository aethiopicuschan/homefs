package config_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/config"
)

func TestValidateUserName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{name: "ascii", input: "alice"},
		{name: "unicode", input: "花子"},
		{name: "spaces and quotes", input: `o'neil "x"`},
		{name: "max length", input: strings.Repeat("a", config.MaxUserNameLength)},
		{name: "empty", input: "", wantErr: "must not be empty"},
		{name: "too long", input: strings.Repeat("a", config.MaxUserNameLength+1), wantErr: "at most 255 bytes"},
		{name: "newline", input: "a\nb", wantErr: "control characters"},
		{name: "delete", input: "a\x7fb", wantErr: "control characters"},
		{name: "invalid utf-8", input: "b\xff", wantErr: "valid UTF-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := config.ValidateUserName(tt.input)
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			if assert.Error(t, err) {
				assert.Contains(t, err.Error(), tt.wantErr)
			}
		})
	}
}

func TestValidateHome(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{name: "ascii", input: "alice"},
		{name: "unicode", input: "花子"},
		{name: "spaces and quotes", input: `o'neil "x"`},
		{name: "dot inside", input: "a.b"},
		{name: "leading dot", input: ".hidden"},
		{name: "similar to reserved prefix", input: ".homefsx"},
		{name: "max length", input: strings.Repeat("a", config.MaxUserNameLength)},
		{name: "empty", input: "", wantErr: "must not be empty"},
		{name: "too long", input: strings.Repeat("a", config.MaxUserNameLength+1), wantErr: "at most 255 bytes"},
		{name: "invalid utf-8", input: "b\xff", wantErr: "valid UTF-8"},
		{name: "nul", input: "a\x00b", wantErr: "control characters"},
		{name: "newline", input: "a\nb", wantErr: "control characters"},
		{name: "slash", input: "a/b", wantErr: "single directory name"},
		{name: "leading slash", input: "/a", wantErr: "single directory name"},
		{name: "parent escape", input: "../x", wantErr: "single directory name"},
		{name: "backslash", input: `a\b`, wantErr: "single directory name"},
		{name: "dot", input: ".", wantErr: `must not be "."`},
		{name: "dot dot", input: "..", wantErr: `must not be ".."`},
		{name: "temp prefix", input: ".homefs-tmp-x", wantErr: `must not start with ".homefs-"`},
		{name: "reserved prefix", input: ".homefs-", wantErr: `must not start with ".homefs-"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := config.ValidateHome(tt.input)
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			if assert.Error(t, err) {
				assert.Contains(t, err.Error(), tt.wantErr)
			}
		})
	}
}

func TestAppendUser(t *testing.T) {
	t.Parallel()
	const base = "data_dir = \"/d\"\n\n[[users]]\nname = \"alice\"\npassword_hash = \"" + testHash + "\"\n"
	tests := []struct {
		name     string
		input    string
		user     config.User
		wantErr  string
		wantIs   error
		wantTail string // expected suffix of the output
	}{
		{
			name:     "example output",
			input:    config.Example("/srv/data", "alice", testHash),
			user:     config.User{Name: "bob", PasswordHash: testHash},
			wantTail: "# home = \"alice\"\n\n[[users]]\nname = \"bob\"\npassword_hash = \"" + testHash + "\"\nread_only = false\n",
		},
		{
			name:     "read only",
			input:    base,
			user:     config.User{Name: "guest", PasswordHash: testHash, ReadOnly: true},
			wantTail: "\n\n[[users]]\nname = \"guest\"\npassword_hash = \"" + testHash + "\"\nread_only = true\n",
		},
		{
			name:     "file ending with tls table",
			input:    base + "\n[tls]\ncert_file = \"/c.pem\"\nkey_file = \"/k.pem\"\n",
			user:     config.User{Name: "bob", PasswordHash: testHash},
			wantTail: "key_file = \"/k.pem\"\n\n[[users]]\nname = \"bob\"\n",
		},
		{
			name:     "missing trailing newline",
			input:    strings.TrimSuffix(base, "\n"),
			user:     config.User{Name: "bob", PasswordHash: testHash},
			wantTail: testHash + "\"\n\n[[users]]\nname = \"bob\"\npassword_hash = \"" + testHash + "\"\nread_only = false\n",
		},
		{
			name:     "trailing comment without newline",
			input:    base + "# last",
			user:     config.User{Name: "bob", PasswordHash: testHash},
			wantTail: "# last\n\n[[users]]\nname = \"bob\"\n",
		},
		{
			name:     "crlf",
			input:    strings.ReplaceAll(base, "\n", "\r\n"),
			user:     config.User{Name: "bob", PasswordHash: testHash},
			wantTail: testHash + "\"\r\n\r\n[[users]]\r\nname = \"bob\"\r\npassword_hash = \"" + testHash + "\"\r\nread_only = false\r\n",
		},
		{
			name:     "special characters",
			input:    base,
			user:     config.User{Name: `a "quoted" \ name 花子 #[x]`, PasswordHash: testHash, Home: `"q" 花子 #[x]`},
			wantTail: "name = \"a \\\"quoted\\\" \\\\ name 花子 #[x]\"\n",
		},
		{
			name:     "with home",
			input:    base,
			user:     config.User{Name: "guest", PasswordHash: testHash, ReadOnly: true, Home: "alice"},
			wantTail: "\n\n[[users]]\nname = \"guest\"\npassword_hash = \"" + testHash + "\"\nread_only = true\nhome = \"alice\"\n",
		},
		{
			name:     "admin",
			input:    base,
			user:     config.User{Name: "root", PasswordHash: testHash, Admin: true},
			wantTail: "\n\n[[users]]\nname = \"root\"\npassword_hash = \"" + testHash + "\"\nread_only = false\nadmin = true\n",
		},
		{
			name:     "read-only admin with home",
			input:    base,
			user:     config.User{Name: "ops", PasswordHash: testHash, ReadOnly: true, Home: "alice", Admin: true},
			wantTail: "read_only = true\nhome = \"alice\"\nadmin = true\n",
		},
		{
			name:     "without home",
			input:    base,
			user:     config.User{Name: "bob", PasswordHash: testHash},
			wantTail: "name = \"bob\"\npassword_hash = \"" + testHash + "\"\nread_only = false\n",
		},
		{
			name:    "unusable name without home",
			input:   base,
			user:    config.User{Name: "a/b", PasswordHash: testHash},
			wantErr: `users[1]: name "a/b" cannot be used as the home directory name`,
		},
		{
			name:    "invalid home",
			input:   base,
			user:    config.User{Name: "bob", PasswordHash: testHash, Home: ".."},
			wantErr: `users[1]: home ".." must not be ".."`,
		},
		{
			name:    "duplicate",
			input:   base,
			user:    config.User{Name: "alice", PasswordHash: testHash},
			wantErr: `user already exists: "alice"`,
			wantIs:  config.ErrUserExists,
		},
		{
			name:    "invalid input",
			input:   "data_dir = \"/d\"\n",
			user:    config.User{Name: "bob", PasswordHash: testHash},
			wantErr: "at least one [[users]] entry is required",
		},
		{
			name:    "syntax error",
			input:   "data_dir = \n",
			user:    config.User{Name: "bob", PasswordHash: testHash},
			wantErr: "parse config",
		},
		{
			name:    "inline users array",
			input:   "data_dir = \"/d\"\nusers = [{name = \"alice\", password_hash = \"" + testHash + "\"}]\n",
			user:    config.User{Name: "bob", PasswordHash: testHash},
			wantErr: "users is defined as an inline array",
		},

		{
			name:    "invalid new hash",
			input:   base,
			user:    config.User{Name: "bob", PasswordHash: "plain"},
			wantErr: "users[1]: password_hash must be a bcrypt hash",
		},
		{
			name:    "invalid new name",
			input:   base,
			user:    config.User{Name: "", PasswordHash: testHash},
			wantErr: "users[1]: name must not be empty",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out, err := config.AppendUser([]byte(tt.input), tt.user, env(nil))
			if tt.wantErr != "" {
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), tt.wantErr)
				}
				if tt.wantIs != nil {
					assert.ErrorIs(t, err, tt.wantIs)
				}
				assert.Nil(t, out)
				return
			}
			require.NoError(t, err)
			got := string(out)
			assert.True(t, strings.HasPrefix(got, tt.input), "original content must be kept unchanged")
			assert.Contains(t, got, tt.wantTail)
			if !tt.user.Admin {
				assert.NotContains(t, got[len(tt.input):], "admin =")
			}
			if strings.Contains(tt.wantTail, "read_only") || strings.Contains(tt.wantTail, "admin") {
				assert.True(t, strings.HasSuffix(got, tt.wantTail))
			}
			cfg, err := config.Parse(out, env(nil))
			require.NoError(t, err)
			before, err := config.Parse([]byte(tt.input), env(nil))
			require.NoError(t, err)
			assert.Equal(t, append(before.Users, tt.user), cfg.Users)
		})
	}
}
