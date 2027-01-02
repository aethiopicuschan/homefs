package cli_test

import (
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/cli"
	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/userdb"
)

// rootUser is a [[users]] entry of an admin with testPassword.
const rootUser = "\n[[users]]\nname = \"root\"\npassword_hash = \"%s\"\nadmin = true\n"

// tryLogin signs in to base as user with password and returns the client
// and the status code.
func tryLogin(t *testing.T, base, user, password string) (*http.Client, int) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	hc := &http.Client{Timeout: 5 * time.Second, Jar: jar}
	resp := post(t, hc, base+"/api/login", fmt.Sprintf(`{"username":%q,"password":%q}`, user, password))
	return hc, resp
}

// post sends a JSON body to target and returns the status code.
func post(t *testing.T, hc *http.Client, target, body string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, target, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-HomeFS-Request", "1")
	resp, err := hc.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}

// status returns the status code of a GET request.
func status(t *testing.T, hc *http.Client, target string) int {
	t.Helper()
	resp, err := hc.Get(target)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestServeMigratesUsers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// readOnly makes the directory of the configuration read-only.
		readOnly bool
		// existing are the users in the users file before (none if nil).
		existing []config.User
		// wantUsers are the names in the users file afterwards.
		wantUsers []string
		wantLogs  []string
		// wantCleaned reports whether the [[users]] leave the configuration.
		wantCleaned bool
	}{
		{
			name:        "moved and removed",
			wantUsers:   []string{"alice", "guest", "root"},
			wantLogs:    []string{"moved the users from the configuration file to the users file", "count=3", "removed the [[users]] entries"},
			wantCleaned: true,
		},
		{
			name:      "read-only configuration",
			readOnly:  true,
			wantUsers: []string{"alice", "guest", "root"},
			wantLogs:  []string{"moved the users", "still has [[users]] entries, which are ignored"},
		},
		{
			name:        "users file exists",
			existing:    []config.User{{Name: "root", PasswordHash: testHash(), Admin: true}},
			wantUsers:   []string{"root"},
			wantLogs:    []string{"removed the [[users]] entries"},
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
			content := validConfig(data, "") + fmt.Sprintf(rootUser, testHash())
			p := writeFile(t, cfgDir, "config.toml", content)
			if tt.readOnly {
				require.NoError(t, os.Chmod(cfgDir, 0o500))
				t.Cleanup(func() { _ = os.Chmod(cfgDir, 0o700) })
			}
			if tt.existing != nil {
				writeUsers(t, data, tt.existing...)
			}
			addr, stop := startServe(t, []string{"serve", "-config", p}, nil)
			base := "http://" + addr.String()
			hc := login(t, base, "root")
			me := getJSON(t, hc, base+"/api/me")
			wantConfigUsers := ""
			if !tt.wantCleaned {
				wantConfigUsers = p
			}
			assert.Equal(t, wantConfigUsers, me["configUsers"], "admins are told about the entries left")
			code, logs := stop()
			assert.Equal(t, 0, code, logs)
			for _, s := range tt.wantLogs {
				assert.Contains(t, logs, s)
			}

			var names []string
			for _, u := range readUsers(t, data) {
				names = append(names, u.Name)
			}
			assert.Equal(t, tt.wantUsers, names)
			got, err := os.ReadFile(p)
			require.NoError(t, err)
			if tt.wantCleaned {
				assert.NotContains(t, string(got), "[[users]]")
			} else {
				assert.Equal(t, content, string(got))
			}
		})
	}
}

func TestServePasswordChanges(t *testing.T) {
	t.Parallel()
	const newPassword = "n3w-password"
	tests := []struct {
		name string
		// change changes the password of alice while serve runs.
		change func(t *testing.T, base string, hc *http.Client, cfgPath string)
	}{
		{
			name: "in the web UI",
			change: func(t *testing.T, base string, hc *http.Client, _ string) {
				code := post(t, hc, base+"/api/password", fmt.Sprintf(`{"current":%q,"new":%q}`, testPassword, newPassword))
				require.Equal(t, http.StatusNoContent, code)
			},
		},
		{
			name: "with user passwd",
			change: func(t *testing.T, _ string, _ *http.Client, cfgPath string) {
				res := run(t, []string{"user", "passwd", "-config", cfgPath, "alice"}, newPassword, env(nil), cli.Hooks{})
				require.Equal(t, 0, res.code, res.stderr)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			data := filepath.Join(dir, "data")
			writeUsers(t, data, testUsers()...)
			p := writeFile(t, dir, "config.toml", newConfig(data, ""))
			args := []string{"serve", "-config", p}
			addr, stop := startServe(t, args, nil)
			base := "http://" + addr.String()
			hc := login(t, base, "alice")
			other := login(t, base, "alice")
			guest := login(t, base, "guest")

			tt.change(t, base, hc, p)
			// Other sessions of alice end at once; guest is not affected.
			assert.Equal(t, http.StatusUnauthorized, status(t, other, base+"/api/me"))
			assert.Equal(t, http.StatusOK, status(t, guest, base+"/api/me"))
			_, code := tryLogin(t, base, "alice", testPassword)
			assert.Equal(t, http.StatusUnauthorized, code)
			_, code = tryLogin(t, base, "alice", newPassword)
			assert.Equal(t, http.StatusNoContent, code)
			exit, logs := stop()
			assert.Equal(t, 0, exit, logs)
			assert.NotContains(t, logs, newPassword)

			// The new password survives a restart.
			addr, stop = startServe(t, args, nil)
			_, code = tryLogin(t, "http://"+addr.String(), "alice", newPassword)
			assert.Equal(t, http.StatusNoContent, code)
			exit, logs = stop()
			assert.Equal(t, 0, exit, logs)
		})
	}
}

func TestCheckConfigUsers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup writes the files for data and returns the configuration.
		setup      func(t *testing.T, data string) string
		wantCode   int
		wantStdout []string
		wantStderr string
	}{
		{
			name: "users file",
			setup: func(t *testing.T, data string) string {
				writeUsers(t, data, testUsers()...)
				return newConfig(data, "")
			},
			wantStdout: []string{"users:           2 (", userdb.FileName + ")\n", "- alice (read-write, home: alice)\n", "- guest (read-only, home: guest)\n"},
		},
		{
			name: "users still in the configuration",
			setup: func(_ *testing.T, data string) string {
				return validConfig(data, "")
			},
			wantStdout: []string{"users:           2 (in ", "moved to ", "- alice (read-write, home: alice)\n"},
		},
		{
			name: "both",
			setup: func(t *testing.T, data string) string {
				writeUsers(t, data, testUsers()[0])
				return validConfig(data, "")
			},
			wantStdout: []string{"users:           1 (", "the [[users]] entries of ", "are ignored; delete them", "- alice (read-write"},
		},
		{
			name:       "no users",
			setup:      func(_ *testing.T, data string) string { return newConfig(data, "") },
			wantCode:   1,
			wantStdout: []string{"users:           none"},
			wantStderr: `no users yet`,
		},
		{
			name: "empty users file",
			setup: func(t *testing.T, data string) string {
				writeUsers(t, data)
				return newConfig(data, "")
			},
			wantCode:   1,
			wantStdout: []string{"users:           0 ("},
			wantStderr: "has no users",
		},
		{
			name: "broken users file",
			setup: func(t *testing.T, data string) string {
				writeFile(t, data, userdb.FileName, "[[users]]\nname = \"alice\"\npassword_hash = \"plain\"\n")
				return newConfig(data, "")
			},
			wantCode:   1,
			wantStderr: "password_hash must be a bcrypt hash",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			data := filepath.Join(dir, "data")
			content := tt.setup(t, data)
			p := writeFile(t, dir, "config.toml", content)
			res := run(t, []string{"check-config", "-config", p}, "", env(nil), cli.Hooks{})
			assert.Equal(t, tt.wantCode, res.code, res.stderr)
			for _, s := range tt.wantStdout {
				assert.Contains(t, res.stdout, s)
			}
			if tt.wantStderr != "" {
				assert.Contains(t, res.stderr, tt.wantStderr)
			}
			// check-config changes nothing.
			got, err := os.ReadFile(p)
			require.NoError(t, err)
			assert.Equal(t, content, string(got))
		})
	}
}
