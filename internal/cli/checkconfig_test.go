package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/homefs/internal/cli"
)

func TestCheckConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		content    string // written to <tmp>/config.toml unless empty
		args       func(dir string) []string
		vars       func(dir string) map[string]string
		wantCode   int
		wantStdout []string
		wantStderr string
	}{
		{
			name:     "explicit path",
			content:  validConfig("/srv/data", "max_upload_size = 1048576\ntrust_proxy = true"),
			args:     func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:     func(string) map[string]string { return nil },
			wantCode: 0,
			wantStdout: []string{
				"Configuration OK: ", "listen:          127.0.0.1:0", "data_dir:        " + filepath.FromSlash("/srv/data"),
				"max_upload_size: 1048576 bytes", "session_ttl:     168h0m0s", "trust_proxy:     true", "check_updates:   true", "tls:             disabled",
				"users:           2", "- alice (read-write, home: alice)\n", "- guest (read-only, home: guest)\n",
				"redis:           disabled (sessions are kept in memory)",
				"trash:           enabled (items are deleted after 30 days)",
			},
		},
		{
			name:       "trash disabled",
			content:    validConfig("/srv/data", "[trash]\nenabled = false\n"),
			args:       func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:       func(string) map[string]string { return nil },
			wantCode:   0,
			wantStdout: []string{"trash:           disabled (deleted files are removed immediately)"},
		},
		{
			name:       "trash kept until emptied",
			content:    validConfig("/srv/data", "[trash]\nretention_days = 0\n"),
			args:       func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:       func(string) map[string]string { return nil },
			wantCode:   0,
			wantStdout: []string{"trash:           enabled (items are kept until the trash is emptied)"},
		},
		{
			name:     "redis",
			content:  validConfig("/srv/data", "[redis]\nurl = \"redis://homefs:secret-pw@127.0.0.1:1/3\"\n"),
			args:     func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:     func(string) map[string]string { return nil },
			wantCode: 0,
			wantStdout: []string{
				"redis:           redis://homefs:xxxxx@127.0.0.1:1/3 (key_prefix: homefs:)",
			},
		},
		{
			name: "explicit and shared homes",
			content: validConfig("/srv/data", "check_updates = false") + "\n[[users]]\nname = \"viewer\"\npassword_hash = \"" + testHash() +
				"\"\nread_only = true\nhome = \"alice\"\nadmin = true\n\n[[users]]\nname = \"a/b\"\npassword_hash = \"" + testHash() + "\"\nhome = \"ab\"\n",
			args:     func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:     func(string) map[string]string { return nil },
			wantCode: 0,
			wantStdout: []string{
				"check_updates:   false", "users:           4", "- alice (read-write, home: alice)\n", "- viewer (read-only, admin, home: alice)\n", "- a/b (read-write, home: ab)\n",
			},
		},
		{
			name:       "name unusable as home",
			content:    validConfig("/srv/data", "") + "\n[[users]]\nname = \"a/b\"\npassword_hash = \"" + testHash() + "\"\n",
			args:       func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:       func(string) map[string]string { return nil },
			wantCode:   1,
			wantStderr: "set home",
		},
		{
			name:    "found via HOMEFS_CONFIG",
			content: validConfig("/srv/data", ""),
			args:    func(string) []string { return nil },
			vars: func(dir string) map[string]string {
				return map[string]string{"HOMEFS_CONFIG": filepath.Join(dir, "config.toml")}
			},
			wantCode:   0,
			wantStdout: []string{"max_upload_size: unlimited"},
		},
		{
			name:       "tls summary",
			content:    validConfig("/srv/data", "[tls]\ncert_file = \"/c.pem\"\nkey_file = \"/k.pem\"\n"),
			args:       func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:       func(string) map[string]string { return nil },
			wantCode:   0,
			wantStdout: []string{"tls:             " + filepath.FromSlash("/c.pem") + ", " + filepath.FromSlash("/k.pem")},
		},
		{
			name:     "public listener",
			content:  validConfig("/srv/data", "[public]\nlisten = \"127.0.0.1:8081\"\nurl = \"https://share.example.com/\"\ntrust_proxy = true\n"),
			args:     func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:     func(string) map[string]string { return nil },
			wantCode: 0,
			wantStdout: []string{
				"public:          127.0.0.1:8081 (url: https://share.example.com, trust_proxy: true)\n",
				"shares:          " + filepath.Join(filepath.FromSlash("/srv/data"), ".homefs-shares.json") + "\n",
			},
		},
		{
			name:       "public listener without url",
			content:    validConfig("/srv/data", "[public]\nlisten = \"127.0.0.1:8081\"\n"),
			args:       func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:       func(string) map[string]string { return nil },
			wantCode:   0,
			wantStdout: []string{"public:          127.0.0.1:8081 (url: not set, trust_proxy: false)\n"},
		},
		{
			name:       "public url only",
			content:    validConfig("/srv/data", "[public]\nurl = \"http://nas.local:8080\"\n"),
			args:       func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:       func(string) map[string]string { return nil },
			wantCode:   0,
			wantStdout: []string{"public:          no listener (url: http://nas.local:8080)\n"},
		},
		{
			name:       "public disabled",
			content:    validConfig("/srv/data", ""),
			args:       func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:       func(string) map[string]string { return nil },
			wantCode:   0,
			wantStdout: []string{"public:          disabled"},
		},
		{
			name:       "public listener clashes with listen",
			content:    strings.Replace(validConfig("/srv/data", "[public]\nlisten = \"127.0.0.1:8080\"\n"), `listen = "127.0.0.1:0"`, `listen = ":8080"`, 1),
			args:       func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:       func(string) map[string]string { return nil },
			wantCode:   1,
			wantStderr: "must differ from listen",
		},
		{
			name:       "invalid config",
			content:    "listen = \":1\"\n",
			args:       func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:       func(string) map[string]string { return nil },
			wantCode:   1,
			wantStderr: "data_dir is required",
		},
		{
			name:       "unknown key",
			content:    validConfig("/srv", "colour = \"blue\""),
			args:       func(dir string) []string { return []string{"-config", filepath.Join(dir, "config.toml")} },
			vars:       func(string) map[string]string { return nil },
			wantCode:   1,
			wantStderr: "unknown config key(s): colour",
		},
		{
			name:       "missing explicit file",
			args:       func(dir string) []string { return []string{"-config", filepath.Join(dir, "nope.toml")} },
			vars:       func(string) map[string]string { return nil },
			wantCode:   1,
			wantStderr: "read config",
		},
		{
			name: "nothing found",
			args: func(string) []string { return nil },
			vars: func(dir string) map[string]string {
				return map[string]string{"HOMEFS_CONFIG": filepath.Join(dir, "nope.toml")}
			},
			wantCode:   1,
			wantStderr: `Run "homefs init"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if tt.content != "" {
				writeFile(t, dir, "config.toml", tt.content)
			}
			res := run(t, append([]string{"check-config"}, tt.args(dir)...), "", env(tt.vars(dir)), cli.Hooks{})
			assert.Equal(t, tt.wantCode, res.code, res.stderr)
			for _, s := range tt.wantStdout {
				assert.Contains(t, res.stdout, s)
			}
			assert.NotContains(t, res.stdout, testHash())
			if tt.wantStderr != "" {
				assert.Contains(t, res.stderr, tt.wantStderr)
			}
		})
	}
}
