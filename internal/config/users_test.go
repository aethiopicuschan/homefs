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

func TestValidateUsers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		users   []config.User
		wantErr []string
	}{
		{name: "none"},
		{name: "valid", users: []config.User{{Name: "alice", PasswordHash: testHash}, {Name: "bob", PasswordHash: testHash, Home: "alice", ReadOnly: true}}},
		{name: "duplicate", users: []config.User{{Name: "alice", PasswordHash: testHash}, {Name: "alice", PasswordHash: testHash}}, wantErr: []string{`users[1]: duplicate user name "alice"`}},
		{name: "not a bcrypt hash", users: []config.User{{Name: "alice", PasswordHash: "secret"}}, wantErr: []string{"users[0]: password_hash must be a bcrypt hash"}},
		{name: "empty name", users: []config.User{{PasswordHash: testHash}}, wantErr: []string{"users[0]: name must not be empty"}},
		{name: "name needs a home", users: []config.User{{Name: "a/b", PasswordHash: testHash}}, wantErr: []string{"set home"}},
		{name: "invalid home", users: []config.User{{Name: "alice", PasswordHash: testHash, Home: ".."}}, wantErr: []string{`home ".." must not be ".."`}},
		{name: "several errors", users: []config.User{{Name: "alice"}, {Name: "alice", PasswordHash: testHash}}, wantErr: []string{"users[0]: password_hash", "users[1]: duplicate"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := config.ValidateUsers(tt.users)
			if len(tt.wantErr) == 0 {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			for _, want := range tt.wantErr {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
}

func TestFormatUser(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		user config.User
		want string
	}{
		{
			name: "simple",
			user: config.User{Name: "alice", PasswordHash: testHash},
			want: "[[users]]\nname = \"alice\"\npassword_hash = \"" + testHash + "\"\nread_only = false\n",
		},
		{
			name: "every field",
			user: config.User{Name: "bob", PasswordHash: testHash, ReadOnly: true, Home: "alice", Admin: true},
			want: "[[users]]\nname = \"bob\"\npassword_hash = \"" + testHash + "\"\nread_only = true\nhome = \"alice\"\nadmin = true\n",
		},
		{name: "quotes", user: config.User{Name: `a"b'c`, PasswordHash: testHash}},
		{name: "unicode", user: config.User{Name: "ユーザー", PasswordHash: testHash}},
		{name: "backslash", user: config.User{Name: `a\b`, PasswordHash: testHash, Home: "ab"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out := config.FormatUser(tt.user)
			if tt.want != "" {
				assert.Equal(t, tt.want, out)
			}
			c, err := config.Parse([]byte("data_dir = \"/d\"\n"+out), env(nil))
			require.NoError(t, err)
			assert.Equal(t, []config.User{tt.user}, c.Users)
		})
	}
}

// oldExample is what "homefs init" wrote before the users moved to the
// users file, shortened.
const oldExample = `# homefs configuration file.
listen = ":8080"
data_dir = "/d"

# Deleted files go to the trash.
# [trash]
# enabled = true
# retention_days = 30

# Users allowed to log in. Generate hashes with ` + "`homefs hash-password`" + `.
[[users]]
name = "alice"
password_hash = "` + testHash + `"
read_only = false
# Admins can update HomeFS from the web UI (see the README).
admin = true

# Each user's files live in data_dir/<home>, where home defaults to the user
# name. Users with the same home share their files; e.g. a read-only guest
# that can browse (but not change) the files of the user above:
# [[users]]
# name = "guest"
# password_hash = "$2a$10$..."
# read_only = true
# home = "alice"
`

func TestRemoveUsers(t *testing.T) {
	t.Parallel()
	alice := "[[users]]\nname = \"alice\"\npassword_hash = \"" + testHash + "\"\n"
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr string
	}{
		{
			name:  "old example",
			input: oldExample,
			want: `# homefs configuration file.
listen = ":8080"
data_dir = "/d"

# Deleted files go to the trash.
# [trash]
# enabled = true
# retention_days = 30
`,
		},
		{
			name:  "comments of the next table are kept",
			input: "data_dir = \"/d\"\n\n" + alice + "read_only = true\n\n# Serve HTTPS directly.\n[tls]\ncert_file = \"/c\"\nkey_file = \"/k\"\n",
			want:  "data_dir = \"/d\"\n\n# Serve HTTPS directly.\n[tls]\ncert_file = \"/c\"\nkey_file = \"/k\"\n",
		},
		{
			name:  "several users between tables",
			input: "data_dir = \"/d\"\n[tls]\ncert_file = \"/c\"\nkey_file = \"/k\"\n\n" + alice + "\n[[users]]\nname = \"bob\"\npassword_hash = \"" + testHash + "\"\n[trash]\nretention_days = 7\n",
			want:  "data_dir = \"/d\"\n[tls]\ncert_file = \"/c\"\nkey_file = \"/k\"\n\n[trash]\nretention_days = 7\n",
		},
		{
			name:  "header with spaces and a comment",
			input: "data_dir = \"/d\"\n\n  [[ users ]] # the admin\nname = \"alice\"\npassword_hash = \"" + testHash + "\"\n",
			want:  "data_dir = \"/d\"\n",
		},
		{
			name:  "crlf",
			input: "data_dir = \"/d\"\r\n\r\n[[users]]\r\nname = \"alice\"\r\npassword_hash = \"" + testHash + "\"\r\n\r\n# TLS\r\n[tls]\r\ncert_file = \"/c\"\r\nkey_file = \"/k\"\r\n",
			want:  "data_dir = \"/d\"\r\n\r\n# TLS\r\n[tls]\r\ncert_file = \"/c\"\r\nkey_file = \"/k\"\r\n",
		},
		{
			name:  "no users",
			input: "data_dir = \"/d\"\n",
			want:  "data_dir = \"/d\"\n",
		},
		{
			name:    "inline array",
			input:   "data_dir = \"/d\"\nusers = [{name = \"alice\", password_hash = \"" + testHash + "\"}]\n",
			wantErr: "delete them by hand",
		},
		{
			name:    "invalid configuration",
			input:   "data_dir = \"/d\"\nnope = 1\n" + alice,
			wantErr: "unknown config key(s): nope",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out, err := config.RemoveUsers([]byte(tt.input), env(nil))
			if tt.wantErr != "" {
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), tt.wantErr)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(out))
		})
	}
}
