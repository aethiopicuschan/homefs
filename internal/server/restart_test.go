package server_test

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/server"
)

// fakeRestarter is a server.Restarter counting the restarts.
type fakeRestarter struct {
	supported error
	check     error
	calls     atomic.Int32
}

func (r *fakeRestarter) Supported() error { return r.supported }
func (r *fakeRestarter) Check() error     { return r.check }
func (r *fakeRestarter) Restart()         { r.calls.Add(1) }

func TestRestart(t *testing.T) {
	t.Parallel()
	unsupported := errors.New("restarting is not supported on darwin")
	broken := errors.New("unknown config key(s): bogus")
	tests := []struct {
		name string
		// enabled passes WithRestart with supported and check.
		enabled   bool
		supported error
		check     error
		user      string
		pass      string
		want      int
		wantErr   string
		wantCalls int32
	}{
		{name: "admin", enabled: true, user: writerName, pass: writerPass, want: http.StatusAccepted, wantCalls: 1},
		{name: "not an admin", enabled: true, user: readerName, pass: readerPass, want: http.StatusForbidden, wantErr: "admin only"},
		{name: "unsupported", enabled: true, supported: unsupported, user: writerName, pass: writerPass, want: http.StatusNotImplemented, wantErr: "cannot restart: restarting is not supported on darwin"},
		{name: "the server would not start again", enabled: true, check: broken, user: writerName, pass: writerPass, want: http.StatusConflict, wantErr: "not restarting, the server would not start again: unknown config key(s): bogus"},
		{name: "not enabled", user: writerName, pass: writerPass, want: http.StatusNotImplemented, wantErr: "cannot restart: restarting is not enabled on this server"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &fakeRestarter{supported: tt.supported, check: tt.check}
			var opts []server.Option
			if tt.enabled {
				opts = append(opts, server.WithRestart(r))
			}
			e := newEnvWithOptions(t, opts, makeAdmin)
			c := e.loggedIn(tt.user, tt.pass)
			var version struct {
				Instance string `json:"instance"`
			}
			require.NoError(t, c.get("/api/version").json(&version))
			assert.Len(t, version.Instance, 16)

			resp := c.postJSON("/api/restart", map[string]any{})
			assert.Equal(t, tt.want, resp.StatusCode, string(resp.body))
			assert.Equal(t, tt.wantCalls, r.calls.Load())
			if tt.check != nil {
				assert.Contains(t, e.logs.String(), "restart refused")
			}
			if tt.wantErr != "" {
				assert.Equal(t, tt.wantErr, resp.errorMessage())
				return
			}
			var got struct {
				Instance string `json:"instance"`
			}
			require.NoError(t, resp.json(&got))
			assert.Equal(t, version.Instance, got.Instance)
			assert.Contains(t, e.logs.String(), "restart requested")
		})
	}
}

func TestRestartCSRF(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{name: "missing CSRF header", headers: map[string]string{}, want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &fakeRestarter{}
			e := newEnvWithOptions(t, []server.Option{server.WithRestart(r)}, makeAdmin)
			c := e.writer()
			c.headers = tt.headers
			assert.Equal(t, tt.want, c.postJSON("/api/restart", map[string]any{}).StatusCode)
			assert.Zero(t, r.calls.Load())
		})
	}
}

func TestMeRestart(t *testing.T) {
	t.Parallel()
	unsupported := errors.New("restarting is not supported on darwin")
	tests := []struct {
		name            string
		opts            []server.Option
		user            string
		pass            string
		wantRestart     bool
		wantUnavailable string
	}{
		{name: "admin", opts: []server.Option{server.WithRestart(&fakeRestarter{})}, user: writerName, pass: writerPass, wantRestart: true},
		{name: "admin, unsupported", opts: []server.Option{server.WithRestart(&fakeRestarter{supported: unsupported})}, user: writerName, pass: writerPass, wantUnavailable: unsupported.Error()},
		{name: "admin, not enabled", user: writerName, pass: writerPass, wantUnavailable: "restarting is not enabled on this server"},
		{name: "not an admin", opts: []server.Option{server.WithRestart(&fakeRestarter{})}, user: readerName, pass: readerPass},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnvWithOptions(t, tt.opts, makeAdmin)
			var me struct {
				Restart            bool   `json:"restart"`
				RestartUnavailable string `json:"restartUnavailable"`
			}
			require.NoError(t, e.loggedIn(tt.user, tt.pass).get("/api/me").json(&me))
			assert.Equal(t, tt.wantRestart, me.Restart)
			assert.Equal(t, tt.wantUnavailable, me.RestartUnavailable)
		})
	}
}
