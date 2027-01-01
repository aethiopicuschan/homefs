package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/config"
)

const testHash = "$2a$10$abcdefghijklmnopqrstuuJ4d1G2Q0p6VxXk2yL5zj7JfLhK9Z0i."

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaultPaths(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  map[string]string
		want []string
	}{
		{
			name: "HOMEFS_CONFIG only",
			env:  map[string]string{"HOMEFS_CONFIG": "/srv/homefs.toml", "HOME": "/home/a", "XDG_CONFIG_HOME": "/x"},
			want: []string{"/srv/homefs.toml"},
		},
		{
			name: "XDG and HOME",
			env:  map[string]string{"HOME": "/home/a", "XDG_CONFIG_HOME": "/xdg"},
			want: []string{"/xdg/homefs/config.toml", "/home/a/.config/homefs/config.toml", "/etc/homefs/config.toml"},
		},
		{
			name: "XDG equal to default is not duplicated",
			env:  map[string]string{"HOME": "/home/a", "XDG_CONFIG_HOME": "/home/a/.config"},
			want: []string{"/home/a/.config/homefs/config.toml", "/etc/homefs/config.toml"},
		},
		{
			name: "relative XDG ignored",
			env:  map[string]string{"HOME": "/home/a", "XDG_CONFIG_HOME": "rel"},
			want: []string{"/home/a/.config/homefs/config.toml", "/etc/homefs/config.toml"},
		},
		{
			name: "HOME only",
			env:  map[string]string{"HOME": "/home/a"},
			want: []string{"/home/a/.config/homefs/config.toml", "/etc/homefs/config.toml"},
		},
		{
			name: "nothing set",
			env:  map[string]string{},
			want: []string{"/etc/homefs/config.toml"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, config.DefaultPaths(env(tt.env)))
		})
	}
}

func TestUserConfigPath(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		env     map[string]string
		want    string
		wantErr bool
	}{
		{name: "HOMEFS_CONFIG", env: map[string]string{"HOMEFS_CONFIG": "/c.toml", "HOME": "/h"}, want: "/c.toml"},
		{name: "XDG", env: map[string]string{"XDG_CONFIG_HOME": "/xdg", "HOME": "/h"}, want: "/xdg/homefs/config.toml"},
		{name: "relative XDG falls back to HOME", env: map[string]string{"XDG_CONFIG_HOME": "rel", "HOME": "/h"}, want: "/h/.config/homefs/config.toml"},
		{name: "HOME", env: map[string]string{"HOME": "/h"}, want: "/h/.config/homefs/config.toml"},
		{name: "nothing", env: map[string]string{}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := config.UserConfigPath(env(tt.env))
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFind(t *testing.T) {
	t.Parallel()
	home := map[string]string{"HOME": "/home/a", "XDG_CONFIG_HOME": "/xdg"}
	tests := []struct {
		name     string
		env      map[string]string
		existing []string
		want     string
		wantErr  bool
	}{
		{name: "xdg first", env: home, existing: []string{"/xdg/homefs/config.toml", "/etc/homefs/config.toml"}, want: "/xdg/homefs/config.toml"},
		{name: "home config", env: home, existing: []string{"/home/a/.config/homefs/config.toml", "/etc/homefs/config.toml"}, want: "/home/a/.config/homefs/config.toml"},
		{name: "system config", env: home, existing: []string{"/etc/homefs/config.toml"}, want: "/etc/homefs/config.toml"},
		{name: "none", env: home, wantErr: true},
		{name: "HOMEFS_CONFIG missing does not fall back", env: map[string]string{"HOMEFS_CONFIG": "/c.toml"}, existing: []string{"/etc/homefs/config.toml"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			exists := func(p string) bool {
				return slices.Contains(tt.existing, p)
			}
			got, err := config.Find(env(tt.env), exists)
			if tt.wantErr {
				assert.ErrorIs(t, err, config.ErrNotFound)
				for _, p := range config.DefaultPaths(env(tt.env)) {
					assert.Contains(t, err.Error(), p)
				}
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFindRealFS(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		create  bool
		wantErr bool
	}{
		{name: "exists", create: true},
		{name: "missing", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(t.TempDir(), "config.toml")
			if tt.create {
				require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
			}
			got, err := config.Find(env(map[string]string{"HOMEFS_CONFIG": p}), nil)
			if tt.wantErr {
				assert.ErrorIs(t, err, config.ErrNotFound)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, p, got)
		})
	}
}

func users(extra string) string {
	return "[[users]]\nname = \"alice\"\npassword_hash = \"" + testHash + "\"\n" + extra
}

func TestParse(t *testing.T) {
	t.Parallel()
	getenv := env(map[string]string{"HOME": "/home/a"})
	cwd, err := os.Getwd()
	require.NoError(t, err)
	tests := []struct {
		name    string
		input   string
		check   func(t *testing.T, c *config.Config)
		wantErr string
	}{
		{
			name:  "defaults",
			input: "data_dir = \"/srv/data\"\n" + users(""),
			check: func(t *testing.T, c *config.Config) {
				assert.Equal(t, ":8080", c.Listen)
				assert.Equal(t, "/srv/data", c.DataDir)
				assert.Equal(t, int64(0), c.MaxUploadSize)
				assert.Equal(t, 168*time.Hour, c.SessionTTL.Duration)
				assert.False(t, c.TrustProxy)
				assert.False(t, c.TLS.Enabled())
				assert.True(t, c.CheckUpdates)
				assert.Equal(t, config.TrashConfig{Enabled: true, RetentionDays: 30}, c.Trash)
				require.Len(t, c.Users, 1)
				assert.Equal(t, config.User{Name: "alice", PasswordHash: testHash}, c.Users[0])
				assert.False(t, c.Users[0].Admin)
			},
		},
		{
			name: "all fields",
			input: `listen = "127.0.0.1:9000"
data_dir = "~/files"
max_upload_size = 1048576
session_ttl = "24h"
trust_proxy = true
check_updates = false
[tls]
cert_file = "~/cert.pem"
key_file = "/etc/key.pem"
` + users("read_only = true\nadmin = true\n[[users]]\nname = \"bob\"\npassword_hash = \"$2b$10$x\"\nadmin = false\n"),
			check: func(t *testing.T, c *config.Config) {
				assert.Equal(t, "127.0.0.1:9000", c.Listen)
				assert.Equal(t, "/home/a/files", c.DataDir)
				assert.Equal(t, int64(1<<20), c.MaxUploadSize)
				assert.Equal(t, 24*time.Hour, c.SessionTTL.Duration)
				assert.True(t, c.TrustProxy)
				assert.True(t, c.TLS.Enabled())
				assert.Equal(t, "/home/a/cert.pem", c.TLS.CertFile)
				assert.Equal(t, "/etc/key.pem", c.TLS.KeyFile)
				require.Len(t, c.Users, 2)
				assert.False(t, c.CheckUpdates)
				assert.True(t, c.Users[0].ReadOnly)
				assert.True(t, c.Users[0].Admin)
				assert.False(t, c.Users[1].ReadOnly)
				assert.False(t, c.Users[1].Admin)
				u, ok := c.User("bob")
				assert.True(t, ok)
				assert.Equal(t, "bob", u.Name)
				_, ok = c.User("carol")
				assert.False(t, ok)
			},
		},
		{
			name:  "tilde only",
			input: "data_dir = \"~\"\n" + users(""),
			check: func(t *testing.T, c *config.Config) {
				assert.Equal(t, "/home/a", c.DataDir)
			},
		},
		{
			name:  "relative data dir made absolute",
			input: "data_dir = \"data/../files\"\n" + users(""),
			check: func(t *testing.T, c *config.Config) {
				assert.Equal(t, filepath.Join(cwd, "files"), c.DataDir)
			},
		},
		{
			name:  "public listener",
			input: "data_dir = \"/d\"\n[public]\nlisten = \"127.0.0.1:8081\"\nurl = \"https://share.example.com//\"\ntrust_proxy = true\n" + users(""),
			check: func(t *testing.T, c *config.Config) {
				assert.Equal(t, config.PublicConfig{Listen: "127.0.0.1:8081", URL: "https://share.example.com", TrustProxy: true}, c.Public)
				assert.True(t, c.Public.Enabled())
				assert.False(t, c.TrustProxy)
			},
		},
		{
			name:  "public url without listener",
			input: "data_dir = \"/d\"\n[public]\nurl = \"http://nas.local:8080\"\n" + users(""),
			check: func(t *testing.T, c *config.Config) {
				assert.False(t, c.Public.Enabled())
				assert.Equal(t, "http://nas.local:8080", c.Public.URL)
			},
		},
		{name: "public listen equals listen", input: "listen = \":9000\"\ndata_dir = \"/d\"\n[public]\nlisten = \"127.0.0.1:9000\"\n" + users(""), wantErr: "must differ from listen"},
		{name: "public bad url", input: "data_dir = \"/d\"\n[public]\nurl = \"share.example.com\"\n" + users(""), wantErr: "must start with http"},
		{name: "public unknown key", input: "data_dir = \"/d\"\n[public]\nport = 1\n" + users(""), wantErr: "public.port"},
		{name: "missing data dir", input: users(""), wantErr: "data_dir is required"},
		{name: "no users", input: "data_dir = \"/d\"\n", wantErr: "at least one"},
		{name: "unknown key", input: "data_dir = \"/d\"\nfoo = 1\n" + users(""), wantErr: "unknown config key(s): foo"},
		{
			name:  "check updates explicitly on",
			input: "data_dir = \"/d\"\ncheck_updates = true\n" + users(""),
			check: func(t *testing.T, c *config.Config) {
				assert.True(t, c.CheckUpdates)
			},
		},
		{
			name:  "trash disabled",
			input: "data_dir = \"/d\"\n[trash]\nenabled = false\n" + users(""),
			check: func(t *testing.T, c *config.Config) {
				assert.Equal(t, config.TrashConfig{Enabled: false, RetentionDays: 30}, c.Trash)
			},
		},
		{
			name:  "trash kept forever",
			input: "data_dir = \"/d\"\n[trash]\nretention_days = 0\n" + users(""),
			check: func(t *testing.T, c *config.Config) {
				assert.Equal(t, config.TrashConfig{Enabled: true, RetentionDays: 0}, c.Trash)
			},
		},
		{
			name:  "trash retention",
			input: "data_dir = \"/d\"\n[trash]\nenabled = true\nretention_days = 7\n" + users(""),
			check: func(t *testing.T, c *config.Config) {
				assert.Equal(t, config.TrashConfig{Enabled: true, RetentionDays: 7}, c.Trash)
			},
		},
		{name: "trash negative retention", input: "data_dir = \"/d\"\n[trash]\nretention_days = -1\n" + users(""), wantErr: "trash.retention_days must be between 0"},
		{name: "trash retention as duration", input: "data_dir = \"/d\"\n[trash]\nretention_days = \"30d\"\n" + users(""), wantErr: "parse config"},
		{name: "trash unknown key", input: "data_dir = \"/d\"\n[trash]\ndays = 1\n" + users(""), wantErr: "trash.days"},
		{name: "unknown nested key", input: "data_dir = \"/d\"\n" + users("superuser = true\n"), wantErr: "users.superuser"},
		{name: "check updates wrong type", input: "data_dir = \"/d\"\ncheck_updates = \"no\"\n" + users(""), wantErr: "parse config"},
		{name: "admin wrong type", input: "data_dir = \"/d\"\n" + users("admin = 1\n"), wantErr: "parse config"},
		{name: "syntax error", input: "data_dir = ", wantErr: "parse config"},
		{name: "bad duration", input: "data_dir = \"/d\"\nsession_ttl = \"1 day\"\n" + users(""), wantErr: "invalid duration"},
		{name: "zero duration", input: "data_dir = \"/d\"\nsession_ttl = \"0s\"\n" + users(""), wantErr: "session_ttl must be positive"},
		{name: "negative upload size", input: "data_dir = \"/d\"\nmax_upload_size = -1\n" + users(""), wantErr: "max_upload_size"},
		{name: "tls cert only", input: "data_dir = \"/d\"\n[tls]\ncert_file = \"/c\"\n" + users(""), wantErr: "set together"},
		{name: "tls key only", input: "data_dir = \"/d\"\n[tls]\nkey_file = \"/k\"\n" + users(""), wantErr: "set together"},
		{name: "empty user name", input: "data_dir = \"/d\"\n[[users]]\nname = \"\"\npassword_hash = \"$2a$x\"\n", wantErr: "name must not be empty"},
		{name: "overlong user name", input: "data_dir = \"/d\"\n[[users]]\nname = \"" + strings.Repeat("a", config.MaxUserNameLength+1) + "\"\npassword_hash = \"$2a$x\"\n", wantErr: "at most 255 bytes"},
		{name: "control char in name", input: "data_dir = \"/d\"\n[[users]]\nname = \"a\\nb\"\npassword_hash = \"$2a$x\"\n", wantErr: "control characters"},
		{name: "duplicate user", input: "data_dir = \"/d\"\n" + users(users("")), wantErr: "duplicate user name"},
		{name: "plain password", input: "data_dir = \"/d\"\n[[users]]\nname = \"a\"\npassword_hash = \"secret\"\n", wantErr: "bcrypt hash"},
		{name: "tilde user unsupported", input: "data_dir = \"~bob/x\"\n" + users(""), wantErr: "only ~ and ~/"},
		{name: "wrong type", input: "data_dir = 5\n" + users(""), wantErr: "parse config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, err := config.Parse([]byte(tt.input), getenv)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				assert.Nil(t, c)
				return
			}
			require.NoError(t, err)
			tt.check(t, c)
		})
	}
}

func TestParseTildeWithoutHome(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		field string
	}{
		{name: "data dir", field: "data_dir = \"~/x\"\n"},
		{name: "tls", field: "data_dir = \"/d\"\n[tls]\ncert_file = \"~/c\"\nkey_file = \"/k\"\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := config.Parse([]byte(tt.field+users("")), env(nil))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "HOME is not set")
		})
	}
}

func TestLoad(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content *string
		wantErr string
	}{
		{name: "valid", content: new("data_dir = \"/d\"\n" + users(""))},
		{name: "missing file", wantErr: "read config"},
		{name: "invalid includes path", content: new("data_dir = \"/d\"\n"), wantErr: "config.toml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(t.TempDir(), "config.toml")
			if tt.content != nil {
				require.NoError(t, os.WriteFile(p, []byte(*tt.content), 0o600))
			}
			c, err := config.Load(p, env(nil))
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "/d", c.DataDir)
		})
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	valid := func() config.Config {
		return config.Config{
			Listen:     ":8080",
			DataDir:    "/d",
			SessionTTL: config.Duration{Duration: time.Hour},
			Users:      []config.User{{Name: "a", PasswordHash: testHash}},
		}
	}
	tests := []struct {
		name    string
		mutate  func(c *config.Config)
		wantErr []string
	}{
		{name: "valid", mutate: func(*config.Config) {}},
		{name: "empty listen", mutate: func(c *config.Config) { c.Listen = "" }, wantErr: []string{"listen"}},
		{
			name: "shared home",
			mutate: func(c *config.Config) {
				c.Users = append(c.Users, config.User{Name: "guest", PasswordHash: testHash, ReadOnly: true, Home: "a"})
			},
		},
		{
			name: "explicit home for unusable name",
			mutate: func(c *config.Config) {
				c.Users = append(c.Users, config.User{Name: "a/b", PasswordHash: testHash, Home: "ab"})
			},
		},
		{
			name: "name with slash requires home",
			mutate: func(c *config.Config) {
				c.Users = append(c.Users, config.User{Name: "a/b", PasswordHash: testHash})
			},
			wantErr: []string{`users[1]: name "a/b" cannot be used as the home directory name`, "set home"},
		},
		{
			name:    "name dot dot requires home",
			mutate:  func(c *config.Config) { c.Users[0].Name = ".." },
			wantErr: []string{`users[0]: name ".."`, "set home"},
		},
		{
			name:    "invalid home",
			mutate:  func(c *config.Config) { c.Users[0].Home = "../x" },
			wantErr: []string{`users[0]: home "../x" must be a single directory name`},
		},
		{
			name:    "reserved home",
			mutate:  func(c *config.Config) { c.Users[0].Home = ".homefs-x" },
			wantErr: []string{`users[0]: home ".homefs-x" must not start with ".homefs-"`},
		},
		{
			name:    "invalid name is reported once",
			mutate:  func(c *config.Config) { c.Users[0].Name = "" },
			wantErr: []string{"users[0]: name must not be empty"},
		},
		{
			name: "public listener",
			mutate: func(c *config.Config) {
				c.Public = config.PublicConfig{Listen: "127.0.0.1:8081", URL: "https://share.example.com/"}
			},
		},
		{name: "public same address", mutate: func(c *config.Config) { c.Public.Listen = ":8080" }, wantErr: []string{`public.listen ":8080" must differ from listen ":8080"`}},
		{name: "public same port on wildcard", mutate: func(c *config.Config) { c.Public.Listen = "127.0.0.1:8080" }, wantErr: []string{"must differ from listen"}},
		{name: "public same port other host", mutate: func(c *config.Config) { c.Listen = "192.168.1.10:8080"; c.Public.Listen = "127.0.0.1:8080" }},
		{name: "public ipv6 wildcard", mutate: func(c *config.Config) { c.Listen = "[::]:8080"; c.Public.Listen = "127.0.0.1:8080" }, wantErr: []string{"must differ from listen"}},
		{name: "public and main on random ports", mutate: func(c *config.Config) { c.Listen = "127.0.0.1:0"; c.Public.Listen = "127.0.0.1:0" }},
		{name: "public same unparsable address", mutate: func(c *config.Config) { c.Listen = "x"; c.Public.Listen = "x" }, wantErr: []string{"must differ from listen"}},
		{name: "public same host and port", mutate: func(c *config.Config) { c.Listen = "localhost:9000"; c.Public.Listen = "localhost:9000" }, wantErr: []string{"must differ from listen"}},
		{name: "public url scheme", mutate: func(c *config.Config) { c.Public.URL = "ftp://example.com" }, wantErr: []string{"must start with http:// or https://"}},
		{name: "public url relative", mutate: func(c *config.Config) { c.Public.URL = "/share" }, wantErr: []string{"must start with http"}},
		{name: "public url no host", mutate: func(c *config.Config) { c.Public.URL = "https://" }, wantErr: []string{"must contain a host"}},
		{name: "public url port only", mutate: func(c *config.Config) { c.Public.URL = "https://:443" }, wantErr: []string{"must contain a host"}},
		{name: "public url user info", mutate: func(c *config.Config) { c.Public.URL = "https://u:p@example.com" }, wantErr: []string{"user information"}},
		{name: "public url query", mutate: func(c *config.Config) { c.Public.URL = "https://example.com/?a=1" }, wantErr: []string{"query or fragment"}},
		{name: "public url empty query", mutate: func(c *config.Config) { c.Public.URL = "https://example.com?" }, wantErr: []string{"query or fragment"}},
		{name: "public url fragment", mutate: func(c *config.Config) { c.Public.URL = "https://example.com#x" }, wantErr: []string{"query or fragment"}},
		{name: "public url path", mutate: func(c *config.Config) { c.Public.URL = "https://example.com/files" }, wantErr: []string{"must not contain a path"}},
		{name: "public url unparsable", mutate: func(c *config.Config) { c.Public.URL = "https://exa mple.com" }, wantErr: []string{"public.url"}},
		{name: "trash retention too long", mutate: func(c *config.Config) { c.Trash.RetentionDays = 36501 }, wantErr: []string{"trash.retention_days must be between 0 (keep until emptied) and 36500"}},
		{name: "trash retention maximum", mutate: func(c *config.Config) { c.Trash.RetentionDays = 36500 }},
		{name: "redis", mutate: func(c *config.Config) {
			c.Redis = config.RedisConfig{URL: "redis://:pw@localhost:6379/2", KeyPrefix: "home:"}
		}},
		{name: "redis tls", mutate: func(c *config.Config) { c.Redis.URL = "rediss://redis.example.com" }},
		{name: "redis unix socket", mutate: func(c *config.Config) { c.Redis.URL = "unix:///run/redis/redis.sock?db=1" }},
		{name: "redis scheme", mutate: func(c *config.Config) { c.Redis.URL = "http://u:secret-pw@localhost" }, wantErr: []string{`redis.url "http://u:xxxxx@localhost" must start with redis://, rediss:// or unix://`}},
		{name: "redis without scheme", mutate: func(c *config.Config) { c.Redis.URL = "localhost:6379" }, wantErr: []string{"must start with redis://"}},
		{name: "redis no host", mutate: func(c *config.Config) { c.Redis.URL = "redis://:secret-pw@:6379" }, wantErr: []string{`redis.url "redis://:xxxxx@:6379" must contain a host`}},
		{name: "redis socket without path", mutate: func(c *config.Config) { c.Redis.URL = "unix://" }, wantErr: []string{"path of the socket"}},
		{name: "redis unparsable", mutate: func(c *config.Config) { c.Redis.URL = "redis://u:secret-pw@exa mple.com" }, wantErr: []string{"redis.url is not a valid URL"}},
		{name: "redis prefix without url", mutate: func(c *config.Config) { c.Redis.KeyPrefix = "x:" }, wantErr: []string{"redis.key_prefix requires redis.url"}},
		{name: "redis prefix with space", mutate: func(c *config.Config) { c.Redis = config.RedisConfig{URL: "redis://localhost", KeyPrefix: "a b"} }, wantErr: []string{"redis.key_prefix must not contain spaces"}},
		{
			name: "multiple errors joined",
			mutate: func(c *config.Config) {
				c.DataDir = ""
				c.SessionTTL.Duration = 0
				c.Users = nil
			},
			wantErr: []string{"data_dir", "session_ttl", "at least one"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := valid()
			tt.mutate(&c)
			err := c.Validate()
			if len(tt.wantErr) == 0 {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			for _, w := range tt.wantErr {
				assert.Contains(t, err.Error(), w)
			}
			assert.NotContains(t, err.Error(), "secret-pw")
		})
	}
}

func TestTrashConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		days int
		want time.Duration
	}{
		{name: "keep until emptied", days: 0, want: 0},
		{name: "one day", days: 1, want: 24 * time.Hour},
		{name: "default", days: config.DefaultTrashRetentionDays, want: 720 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, config.TrashConfig{Enabled: true, RetentionDays: tt.days}.Retention())
		})
	}
}

func TestRedisConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		cfg          config.RedisConfig
		wantEnabled  bool
		wantRedacted string
	}{
		{name: "empty", wantRedacted: ""},
		{name: "without password", cfg: config.RedisConfig{URL: "redis://localhost:6379/0"}, wantEnabled: true, wantRedacted: "redis://localhost:6379/0"},
		{name: "with password", cfg: config.RedisConfig{URL: "rediss://user:secret@redis.example.com"}, wantEnabled: true, wantRedacted: "rediss://user:xxxxx@redis.example.com"},
		{name: "unparsable", cfg: config.RedisConfig{URL: "redis://u:secret@exa mple"}, wantEnabled: true, wantRedacted: "(invalid url)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.wantEnabled, tt.cfg.Enabled())
			assert.Equal(t, tt.wantRedacted, tt.cfg.RedactedURL())
		})
	}
}

func TestDuration(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		text    string
		want    time.Duration
		wantErr bool
	}{
		{name: "hours", text: "24h", want: 24 * time.Hour},
		{name: "mixed", text: "1h30m", want: 90 * time.Minute},
		{name: "invalid", text: "soon", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var d config.Duration
			err := d.UnmarshalText([]byte(tt.text))
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, d.Duration)
			out, err := d.MarshalText()
			require.NoError(t, err)
			var back config.Duration
			require.NoError(t, back.UnmarshalText(out))
			assert.Equal(t, d, back)
		})
	}
}

func TestExpandPath(t *testing.T) {
	t.Parallel()
	getenv := env(map[string]string{"HOME": "/home/a"})
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "absolute", in: "/srv//data/", want: "/srv/data"},
		{name: "tilde", in: "~", want: "/home/a"},
		{name: "tilde slash", in: "~/x/y", want: "/home/a/x/y"},
		{name: "tilde in middle untouched", in: "/a/~/b", want: "/a/~/b"},
		{name: "empty", in: "", wantErr: true},
		{name: "tilde user", in: "~root", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := config.ExpandPath(tt.in, getenv)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestExample(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		dataDir string
		user    string
		wantDir string
	}{
		{name: "simple", dataDir: "/home/a/HomeFS", user: "admin", wantDir: "/home/a/HomeFS"},
		{name: "tilde", dataDir: "~/HomeFS", user: "admin", wantDir: "/home/a/HomeFS"},
		{name: "needs escaping", dataDir: `/srv/"quoted"\dir`, user: "名前\t\x01", wantDir: `/srv/"quoted"\dir`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out := config.Example(tt.dataDir, tt.user, testHash)
			assert.True(t, strings.HasPrefix(out, "#"))
			c, err := config.Parse([]byte(out), env(map[string]string{"HOME": "/home/a"}))
			if strings.ContainsFunc(tt.user, func(r rune) bool { return r < 0x20 }) {
				// Control characters survive quoting but fail validation.
				require.Error(t, err)
				assert.Contains(t, err.Error(), "control characters")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantDir, c.DataDir)
			assert.Equal(t, ":8080", c.Listen)
			assert.Equal(t, 168*time.Hour, c.SessionTTL.Duration)
			require.Len(t, c.Users, 1)
			assert.Equal(t, tt.user, c.Users[0].Name)
			assert.Equal(t, testHash, c.Users[0].PasswordHash)
			assert.True(t, c.Users[0].Admin, "the first user is an admin")
			assert.True(t, c.CheckUpdates)
			assert.Contains(t, out, "\ncheck_updates = true\n")
			assert.Equal(t, config.TrashConfig{Enabled: true, RetentionDays: config.DefaultTrashRetentionDays}, c.Trash)
			assert.Contains(t, out, "\n# [trash]\n# enabled = true\n# retention_days = 30\n")
		})
	}
}

func TestExamplePublic(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		uncomment bool
		want      config.PublicConfig
	}{
		{name: "commented out by default"},
		{name: "uncommented", uncomment: true, want: config.PublicConfig{Listen: "127.0.0.1:8081", URL: "https://share.example.com", TrustProxy: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out := config.Example("/d", "admin", testHash)
			if tt.uncomment {
				lines := strings.Split(out, "\n")
				in := false
				for i, l := range lines {
					switch {
					case l == "# [public]":
						in = true
					case in && l == "":
						in = false
					}
					if in && !strings.HasPrefix(l, "# # ") {
						lines[i] = strings.TrimPrefix(l, "# ")
					}
				}
				out = strings.Join(lines, "\n")
			}
			c, err := config.Parse([]byte(out), env(nil))
			require.NoError(t, err)
			assert.Equal(t, tt.want, c.Public)
		})
	}
}

func TestPublicConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		cfg         config.PublicConfig
		wantEnabled bool
		wantBase    string
	}{
		{name: "empty"},
		{name: "url only", cfg: config.PublicConfig{URL: "https://a.example/"}, wantBase: "https://a.example"},
		{name: "listener", cfg: config.PublicConfig{Listen: "127.0.0.1:8081", URL: "http://a.example:81"}, wantEnabled: true, wantBase: "http://a.example:81"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.wantEnabled, tt.cfg.Enabled())
			assert.Equal(t, tt.wantBase, tt.cfg.BaseURL())
		})
	}
}

func TestExampleQuoting(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		user    string
		wantErr string
	}{
		{name: "quotes", user: `a"b'c`},
		{name: "unicode", user: "ユーザー"},
		// A backslash survives quoting, but the name cannot be a home
		// directory; `homefs init` rejects such names up front.
		{name: "backslash", user: `a\b`, wantErr: "set home"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out := config.Example("/d", tt.user, testHash)
			c, err := config.Parse([]byte(out), env(nil))
			if tt.wantErr != "" {
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), tt.wantErr)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.user, c.Users[0].Name)
			assert.Empty(t, c.Users[0].Home)
			assert.Contains(t, out, "# home = "+strconv.Quote(tt.user)+"\n")
		})
	}
}

func TestUserHomeDir(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		user config.User
		want string
	}{
		{name: "defaults to name", user: config.User{Name: "alice"}, want: "alice"},
		{name: "explicit home", user: config.User{Name: "guest", Home: "alice"}, want: "alice"},
		{name: "home equal to name", user: config.User{Name: "bob", Home: "bob"}, want: "bob"},
		{name: "unicode", user: config.User{Name: "花子"}, want: "花子"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.user.HomeDir())
		})
	}
}
