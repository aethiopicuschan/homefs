package server_test

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/auth"
	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/userdb"
)

// changePassword asks to change the password of the client's user.
func (c *client) changePassword(current, next string) *response {
	return c.postJSON("/api/password", map[string]string{"current": current, "new": next})
}

// hashOf returns the password hash of name in the users file of e.
func (e *testEnv) hashOf(name string) string {
	e.t.Helper()
	users, err := userdb.Read(e.users.Path())
	require.NoError(e.t, err)
	for _, u := range users {
		if u.Name == name {
			return u.PasswordHash
		}
	}
	e.t.Fatalf("no user %q", name)
	return ""
}

func TestChangePassword(t *testing.T) {
	t.Parallel()
	const newPass = "a-new-password"
	tests := []struct {
		name     string
		user     string
		pass     string
		current  string
		next     string
		want     int
		wantErr  string
		changed  bool
		wantLogs string
	}{
		{name: "changed", user: writerName, pass: writerPass, current: writerPass, next: newPass, want: http.StatusNoContent, changed: true, wantLogs: "password changed"},
		{name: "read-only user", user: readerName, pass: readerPass, current: readerPass, next: newPass, want: http.StatusNoContent, changed: true},
		{name: "wrong current password", user: writerName, pass: writerPass, current: "wrong", next: newPass, want: http.StatusForbidden, wantErr: "the current password is incorrect", wantLogs: "wrong current password"},
		{name: "empty current password", user: writerName, pass: writerPass, current: "", next: newPass, want: http.StatusForbidden, wantErr: "the current password is incorrect"},
		{name: "empty new password", user: writerName, pass: writerPass, current: writerPass, next: "", want: http.StatusBadRequest, wantErr: "the new password must not be empty"},
		{name: "new password too long", user: writerName, pass: writerPass, current: writerPass, next: strings.Repeat("x", auth.MaxPasswordLength+1), want: http.StatusBadRequest, wantErr: "at most 72 bytes"},
		{name: "new password at the limit", user: writerName, pass: writerPass, current: writerPass, next: strings.Repeat("x", auth.MaxPasswordLength), want: http.StatusNoContent, changed: true},
		{name: "same password", user: writerName, pass: writerPass, current: writerPass, next: writerPass, want: http.StatusBadRequest, wantErr: "must differ from the current one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			before := e.hashOf(tt.user)
			c := e.loggedIn(tt.user, tt.pass)
			other := e.loggedIn(tt.user, tt.pass)
			resp := c.changePassword(tt.current, tt.next)
			require.Equal(t, tt.want, resp.StatusCode, string(resp.body))
			if tt.wantErr != "" {
				assert.Contains(t, resp.errorMessage(), tt.wantErr)
			}
			if tt.wantLogs != "" {
				assert.Contains(t, e.logs.String(), tt.wantLogs)
			}
			if tt.next != "" {
				assert.NotContains(t, e.logs.String(), tt.next, "the password is never logged")
			}
			// The client that changed the password stays signed in.
			assert.Equal(t, http.StatusOK, c.get("/api/me").StatusCode)
			if !tt.changed {
				assert.Equal(t, before, e.hashOf(tt.user))
				assert.Equal(t, http.StatusOK, other.get("/api/me").StatusCode)
				return
			}
			assert.True(t, auth.CheckPassword(e.hashOf(tt.user), tt.next))
			// Every other session ends.
			assert.Equal(t, http.StatusUnauthorized, other.get("/api/me").StatusCode)
			assert.Equal(t, http.StatusUnauthorized,
				e.client().postJSON("/api/login", map[string]string{"username": tt.user, "password": tt.pass}).StatusCode)
			assert.Equal(t, http.StatusNoContent,
				e.client().postJSON("/api/login", map[string]string{"username": tt.user, "password": tt.next}).StatusCode)
		})
	}
}

func TestChangePasswordRejected(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		headers map[string]string
		login   bool
		want    int
	}{
		{name: "not logged in", headers: map[string]string{server.CSRFHeader: "1"}, want: http.StatusUnauthorized},
		{name: "missing CSRF header", headers: map[string]string{}, login: true, want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			c := e.client()
			if tt.login {
				c = e.writer()
			}
			c.headers = tt.headers
			resp := c.changePassword(writerPass, "a-new-password")
			assert.Equal(t, tt.want, resp.StatusCode)
			assert.True(t, auth.CheckPassword(e.hashOf(writerName), writerPass))
		})
	}
}

func TestChangePasswordLimit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
	}{
		{name: "wrong current passwords count as failed logins"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			c := e.writer()
			for range server.LoginMaxFailures {
				require.Equal(t, http.StatusForbidden, c.changePassword("wrong", "a-new-password").StatusCode, tt.name)
			}
			resp := c.changePassword(writerPass, "a-new-password")
			assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
			assert.NotEmpty(t, resp.Header.Get("Retry-After"))
			assert.True(t, auth.CheckPassword(e.hashOf(writerName), writerPass))
			// Logging in from the same address is limited too.
			assert.Equal(t, http.StatusTooManyRequests,
				e.client().postJSON("/api/login", map[string]string{"username": writerName, "password": writerPass}).StatusCode)
		})
	}
}

func TestPasswordChangedInFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(t *testing.T, e *testEnv)
		// signedOut reports whether the writer's sessions end.
		signedOut bool
	}{
		{
			name: "password reset in the file",
			change: func(t *testing.T, e *testEnv) {
				require.NoError(t, e.users.SetPassword(writerName, "", hashes()[readerPass]))
			},
			signedOut: true,
		},
		{
			name: "password of another user reset",
			change: func(t *testing.T, e *testEnv) {
				require.NoError(t, e.users.SetPassword(readerName, "", hashes()[writerPass]))
			},
		},
		{
			name: "file edited by hand",
			change: func(t *testing.T, e *testEnv) {
				users := e.cfg.Users
				users[0].PasswordHash = hashes()[readerPass]
				// Like an editor: a new file replaces the old one.
				tmp := e.users.Path() + ".new"
				require.NoError(t, os.WriteFile(tmp, userdb.Format(users), 0o600))
				require.NoError(t, os.Rename(tmp, e.users.Path()))
			},
			signedOut: true,
		},
		{
			name: "broken file keeps the users",
			change: func(t *testing.T, e *testEnv) {
				require.NoError(t, os.WriteFile(e.users.Path(), []byte("[[users]\n"), 0o600))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			c := e.writer()
			tt.change(t, e)
			want := http.StatusOK
			if tt.signedOut {
				want = http.StatusUnauthorized
			}
			assert.Equal(t, want, c.get("/api/me").StatusCode)
		})
	}
}

func TestMeConfigUsers(t *testing.T) {
	t.Parallel()
	const path = "/etc/homefs/config.toml"
	tests := []struct {
		name string
		opts []server.Option
		user string
		pass string
		want string
	}{
		{name: "admin is told", opts: []server.Option{server.WithConfigUsers(path)}, user: writerName, pass: writerPass, want: path},
		{name: "other users are not", opts: []server.Option{server.WithConfigUsers(path)}, user: readerName, pass: readerPass},
		{name: "nothing left in the configuration", user: writerName, pass: writerPass},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnvWithOptions(t, tt.opts, makeAdmin)
			var me struct {
				ConfigUsers string `json:"configUsers"`
			}
			resp := e.loggedIn(tt.user, tt.pass).get("/api/me")
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.NoError(t, resp.json(&me))
			assert.Equal(t, tt.want, me.ConfigUsers)
		})
	}
}
