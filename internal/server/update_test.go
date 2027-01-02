package server_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/update"
)

func TestVersion(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		version string
		// apiStatus and apiBody are the GitHub answer; apiStatus 0 means
		// no checker.
		apiStatus    int
		apiBody      string
		checksOff    bool
		wantCurrent  string
		wantLatest   string
		wantRequests int64
	}{
		{name: "no checker", wantCurrent: "dev"},
		{name: "dev build", version: "dev", apiStatus: http.StatusOK, apiBody: `{"tag_name":"v1.3.0"}`, wantCurrent: "dev", wantLatest: "v1.3.0", wantRequests: 1},
		{name: "newer release", version: "v1.2.3", apiStatus: http.StatusOK, apiBody: `{"tag_name":"v1.3.0"}`, wantCurrent: "v1.2.3", wantLatest: "v1.3.0", wantRequests: 1},
		{name: "same release", version: "v1.3.0", apiStatus: http.StatusOK, apiBody: `{"tag_name":"v1.3.0"}`, wantCurrent: "v1.3.0", wantLatest: "v1.3.0", wantRequests: 1},
		{name: "checks disabled", version: "v1.2.3", apiStatus: http.StatusOK, apiBody: `{"tag_name":"v1.3.0"}`, checksOff: true, wantCurrent: "v1.2.3"},
		{name: "GitHub fails", version: "v1.2.3", apiStatus: http.StatusInternalServerError, wantCurrent: "v1.2.3", wantRequests: 1},
		{name: "invalid tag", version: "v1.2.3", apiStatus: http.StatusOK, apiBody: `{"tag_name":"<script>"}`, wantCurrent: "v1.2.3", wantRequests: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := []server.Option{server.WithVersion(tt.version)}
			var requests func() int64
			if tt.apiStatus != 0 {
				api, n := releaseAPI(t, tt.apiStatus, tt.apiBody)
				requests = n.Load
				opts = append(opts, server.WithUpdateChecker(update.NewChecker(tt.version, !tt.checksOff,
					update.WithLatestURL(api.URL),
					update.WithCheckerLogger(discardLogger()),
				)))
			}
			e := newEnvWithOptions(t, opts)
			assert.Equal(t, http.StatusUnauthorized, e.client().get("/api/version").StatusCode)

			c := e.reader()
			for range 2 {
				resp := c.get("/api/version")
				require.Equal(t, http.StatusOK, resp.StatusCode, string(resp.body))
				assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
				var got map[string]any
				require.NoError(t, resp.json(&got))
				assert.Equal(t, map[string]any{"current": tt.wantCurrent, "latest": tt.wantLatest}, withoutInstance(t, got))
			}
			if requests != nil {
				// The second request was answered from the cache.
				assert.Equal(t, tt.wantRequests, requests())
			}
		})
	}
}

func TestVersionCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// apiStatus and apiBody are the GitHub answer; apiStatus 0 means
		// no checker.
		apiStatus    int
		apiBody      string
		checksOff    bool
		login        func(e *testEnv) *client
		noCSRF       bool
		wantStatus   int
		wantError    string
		wantLatest   string
		wantRequests int64
	}{
		{
			name: "not logged in", apiStatus: http.StatusOK, apiBody: `{"tag_name":"v1.3.0"}`,
			login: func(e *testEnv) *client { return e.client() }, wantStatus: http.StatusUnauthorized, wantError: "not logged in",
		},
		{
			name: "missing CSRF header", apiStatus: http.StatusOK, apiBody: `{"tag_name":"v1.3.0"}`,
			login: (*testEnv).reader, noCSRF: true, wantStatus: http.StatusForbidden, wantError: "missing X-HomeFS-Request header",
		},
		{
			name: "any user", apiStatus: http.StatusOK, apiBody: `{"tag_name":"v1.3.0"}`,
			login: (*testEnv).reader, wantStatus: http.StatusOK, wantLatest: "v1.3.0", wantRequests: 1,
		},
		{
			name: "no checker", login: (*testEnv).writer,
			wantStatus: http.StatusConflict, wantError: "update checks are disabled (check_updates = false)",
		},
		{
			name: "checks disabled", apiStatus: http.StatusOK, apiBody: `{"tag_name":"v1.3.0"}`, checksOff: true,
			login: (*testEnv).writer, wantStatus: http.StatusConflict, wantError: "update checks are disabled (check_updates = false)",
		},
		{
			name: "GitHub fails", apiStatus: http.StatusInternalServerError,
			login: (*testEnv).writer, wantStatus: http.StatusBadGateway, wantError: "cannot check for the latest version: GET ", wantRequests: 1,
		},
		{
			name: "invalid tag", apiStatus: http.StatusOK, apiBody: `{"tag_name":"<script>"}`,
			login: (*testEnv).writer, wantStatus: http.StatusBadGateway, wantError: `latest release has an unexpected tag "<script>"`, wantRequests: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := []server.Option{server.WithVersion("v1.2.3")}
			var requests func() int64
			if tt.apiStatus != 0 {
				api, n := releaseAPI(t, tt.apiStatus, tt.apiBody)
				requests = n.Load
				opts = append(opts, server.WithUpdateChecker(update.NewChecker("v1.2.3", !tt.checksOff,
					update.WithLatestURL(api.URL),
					update.WithCheckerLogger(discardLogger()),
				)))
			}
			e := newEnvWithOptions(t, opts)
			c := tt.login(e)
			headers := map[string]string{}
			if tt.noCSRF {
				headers[server.CSRFHeader] = ""
			}
			resp := c.do(http.MethodPost, "/api/version/check", nil, headers)
			require.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantError != "" {
				assert.Contains(t, resp.errorMessage(), tt.wantError)
			} else {
				var got map[string]any
				require.NoError(t, resp.json(&got))
				assert.Equal(t, map[string]any{"current": "v1.2.3", "latest": tt.wantLatest}, withoutInstance(t, got))
			}
			if requests != nil {
				assert.Equal(t, tt.wantRequests, requests())
			}
		})
	}
}

func TestVersionCheckCache(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// advance is the time between the first GET /api/version and the
		// check.
		advance      time.Duration
		wantLatest   string
		wantRequests int64
	}{
		{name: "bypasses the cache", advance: update.RefreshInterval, wantLatest: "v1.4.0", wantRequests: 2},
		{name: "at most once a minute", advance: update.RefreshInterval - time.Second, wantLatest: "v1.3.0", wantRequests: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			api := newTagAPI(t, "v1.3.0")
			clk := &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
			e := newEnvWithOptions(t, []server.Option{
				server.WithVersion("v1.2.3"),
				server.WithUpdateChecker(update.NewChecker("v1.2.3", true,
					update.WithLatestURL(api.URL),
					update.WithCheckerClock(clk.Now),
					update.WithCheckerLogger(discardLogger()),
				)),
			})
			c := e.reader()
			var got map[string]any
			require.NoError(t, c.get("/api/version").json(&got))
			assert.Equal(t, "v1.3.0", got["latest"])

			api.set("v1.4.0")
			clk.Advance(tt.advance)
			want := map[string]any{"current": "v1.2.3", "latest": tt.wantLatest}
			for range 2 {
				resp := c.do(http.MethodPost, "/api/version/check", nil, nil)
				require.Equal(t, http.StatusOK, resp.StatusCode, string(resp.body))
				assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
				require.NoError(t, resp.json(&got))
				assert.Equal(t, want, withoutInstance(t, got))
			}
			// GET /api/version answers with the new result from the cache.
			require.NoError(t, c.get("/api/version").json(&got))
			assert.Equal(t, want, withoutInstance(t, got))
			assert.Equal(t, tt.wantRequests, api.requests.Load())
		})
	}
}

func TestUpdate(t *testing.T) {
	t.Parallel()
	installed := update.Result{Version: "v1.3.0", Path: "/usr/local/bin/homefs"}
	tests := []struct {
		name string
		// updater is nil for a server without WithUpdater.
		updater    *fakeUpdater
		modify     func(*config.Config)
		login      func(e *testEnv) *client
		noCSRF     bool
		wantStatus int
		wantError  string
		wantCalls  int
	}{
		{
			name: "not logged in", updater: &fakeUpdater{result: installed}, modify: makeAdmin,
			login:      func(e *testEnv) *client { return e.client() },
			wantStatus: http.StatusUnauthorized, wantError: "not logged in",
		},
		{
			name: "missing CSRF header", updater: &fakeUpdater{result: installed}, modify: makeAdmin,
			login: (*testEnv).writer, noCSRF: true,
			wantStatus: http.StatusForbidden, wantError: "missing X-HomeFS-Request header",
		},
		{
			name: "not an admin", updater: &fakeUpdater{result: installed},
			login:      (*testEnv).writer,
			wantStatus: http.StatusForbidden, wantError: "admin only",
		},
		{
			name: "read-only user that is not an admin", updater: &fakeUpdater{result: installed}, modify: makeAdmin,
			login:      (*testEnv).reader,
			wantStatus: http.StatusForbidden, wantError: "admin only",
		},
		{
			name: "no updater", modify: makeAdmin,
			login:      (*testEnv).writer,
			wantStatus: http.StatusNotImplemented, wantError: "self-update is not supported: not enabled on this server",
		},
		{
			name:    "unsupported",
			updater: &fakeUpdater{supported: fmt.Errorf("%w: only Linux binaries are published", update.ErrUnsupported)},
			modify:  makeAdmin, login: (*testEnv).writer,
			wantStatus: http.StatusNotImplemented, wantError: "self-update is not supported: only Linux binaries are published",
		},
		{
			name:    "not newer",
			updater: &fakeUpdater{err: fmt.Errorf("%w (running v1.3.0, latest v1.3.0)", update.ErrNotNewer)},
			modify:  makeAdmin, login: (*testEnv).writer,
			wantStatus: http.StatusConflict, wantError: "no newer version is available (running v1.3.0, latest v1.3.0)", wantCalls: 1,
		},
		{
			name:    "busy",
			updater: &fakeUpdater{err: update.ErrBusy},
			modify:  makeAdmin, login: (*testEnv).writer,
			wantStatus: http.StatusConflict, wantError: "an update is already in progress", wantCalls: 1,
		},
		{
			name:    "check failed",
			updater: &fakeUpdater{err: fmt.Errorf("%w: %w", update.ErrCheck, errors.New("unexpected status 403"))},
			modify:  makeAdmin, login: (*testEnv).writer,
			wantStatus: http.StatusBadGateway, wantError: "cannot check for the latest version: unexpected status 403", wantCalls: 1,
		},
		{
			name:    "download failed",
			updater: &fakeUpdater{err: errors.New("checksum mismatch")},
			modify:  makeAdmin, login: (*testEnv).writer,
			wantStatus: http.StatusInternalServerError, wantError: "update failed: checksum mismatch", wantCalls: 1,
		},
		{
			name:    "unsupported during update",
			updater: &fakeUpdater{err: fmt.Errorf("%w: gone", update.ErrUnsupported)},
			modify:  makeAdmin, login: (*testEnv).writer,
			wantStatus: http.StatusNotImplemented, wantError: "self-update is not supported: gone", wantCalls: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var opts []server.Option
			restarts := make(chan update.Result, 1)
			if tt.updater != nil {
				opts = append(opts, server.WithUpdater(tt.updater, func(r update.Result) { restarts <- r }))
			}
			var modify []func(*config.Config)
			if tt.modify != nil {
				modify = append(modify, tt.modify)
			}
			e := newEnvWithOptions(t, opts, modify...)
			c := tt.login(e)
			headers := map[string]string{}
			if tt.noCSRF {
				headers[server.CSRFHeader] = ""
			}
			resp := c.do(http.MethodPost, "/api/update", nil, headers)
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			assert.Equal(t, tt.wantError, resp.errorMessage())
			if tt.updater != nil {
				assert.Equal(t, tt.wantCalls, tt.updater.updateCalls())
			}
			assert.Empty(t, restarts, "no restart after a failed update")
		})
	}
}

func TestUpdateSuccess(t *testing.T) {
	t.Parallel()
	installed := update.Result{Version: "v1.3.0", Path: "/usr/local/bin/homefs"}
	tests := []struct {
		name   string
		modify func(*config.Config)
		login  func(e *testEnv) *client
	}{
		{name: "admin", modify: makeAdmin, login: (*testEnv).writer},
		{name: "read-only admin", modify: makeReaderAdmin, login: (*testEnv).reader},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			up := &fakeUpdater{result: installed}
			// The restart waits until the client has the response, which
			// only works if it was flushed before.
			received := make(chan struct{})
			restarted := make(chan bool, 1)
			restart := func(r update.Result) {
				assert.Equal(t, installed, r)
				select {
				case <-received:
					restarted <- true
				case <-time.After(10 * time.Second):
					restarted <- false
				}
			}
			e := newEnvWithOptions(t, []server.Option{server.WithUpdater(up, restart)}, tt.modify)
			c := tt.login(e)
			req, err := http.NewRequest(http.MethodPost, c.base+"/api/update", nil)
			require.NoError(t, err)
			req.Header.Set(server.CSRFHeader, "1")
			resp, err := c.hc.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, http.StatusAccepted, resp.StatusCode)
			var got map[string]any
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&got))
			assert.Equal(t, map[string]any{"version": "v1.3.0"}, got)
			close(received)
			assert.True(t, <-restarted, "the response reached the client before the restart")
			assert.Equal(t, 1, up.updateCalls())
			assert.Contains(t, e.logs.String(), "self-update installed, restarting")
		})
	}
}

func TestUpdateRequested(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		modify func(*config.Config)
		login  func(e *testEnv) *client
	}{
		{name: "admin", modify: makeAdmin, login: (*testEnv).writer},
		{name: "read-only admin", modify: makeReaderAdmin, login: (*testEnv).reader},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			up := &fakeUpdater{result: update.Result{Version: "v1.3.0", Requested: true}}
			restarts := make(chan update.Result, 1)
			e := newEnvWithOptions(t, []server.Option{server.WithUpdater(up, func(r update.Result) { restarts <- r })}, tt.modify)
			resp := tt.login(e).do(http.MethodPost, "/api/update", nil, nil)
			assert.Equal(t, http.StatusAccepted, resp.StatusCode, string(resp.body))
			var got map[string]any
			require.NoError(t, resp.json(&got))
			assert.Equal(t, map[string]any{"version": "v1.3.0"}, got)
			assert.Empty(t, restarts, "the update helper restarts the server")
			assert.Equal(t, 1, up.updateCalls())
			assert.Contains(t, e.logs.String(), "self-update requested from the update helper")
		})
	}
}

func TestUpdateRequestMode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// pending writes a request before the update.
		pending bool
		// readOnly makes the directory of the request file read-only.
		readOnly       bool
		wantSelfUpdate bool
		wantStatus     int
		wantError      string
		wantFile       string
	}{
		{name: "request written", wantSelfUpdate: true, wantStatus: http.StatusAccepted, wantFile: "v1.4.0\n"},
		{name: "request pending", pending: true, wantSelfUpdate: true, wantStatus: http.StatusConflict, wantError: "an update is already in progress", wantFile: "v1.3.9\n"},
		{name: "directory read-only", readOnly: true, wantStatus: http.StatusNotImplemented, wantError: "update request file is not writable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.readOnly && os.Geteuid() == 0 {
				t.Skip("root can write to any directory")
			}
			dir := t.TempDir()
			reqFile := filepath.Join(dir, ".homefs-update-request")
			if tt.pending {
				require.NoError(t, os.WriteFile(reqFile, []byte("v1.3.9\n"), 0o644))
			}
			if tt.readOnly {
				require.NoError(t, os.Chmod(dir, 0o555))
				t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
			}
			api, apiRequests := releaseAPI(t, http.StatusOK, `{"tag_name":"v1.4.0"}`)
			downloads, downloadRequests := releaseAPI(t, http.StatusNotFound, "")
			checker := update.NewChecker("v1.3.0", true,
				update.WithLatestURL(api.URL),
				update.WithCheckerLogger(discardLogger()),
			)
			up := update.NewUpdater("v1.3.0", checker,
				update.WithDownloadURL(downloads.URL),
				update.WithPlatform("linux", "amd64"),
				update.WithGetenv(func(string) string { return "" }),
				update.WithExecutable(func() (string, error) { return "", errors.New("not needed") }),
				update.WithLogger(discardLogger()),
				update.WithRequestFile(reqFile),
			)
			restarts := make(chan update.Result, 1)
			e := newEnvWithOptions(t, []server.Option{server.WithUpdater(up, func(r update.Result) { restarts <- r })}, makeAdmin)
			c := e.writer()

			resp := c.get("/api/me")
			require.Equal(t, http.StatusOK, resp.StatusCode)
			var me map[string]any
			require.NoError(t, resp.json(&me))
			assert.Equal(t, tt.wantSelfUpdate, me["selfUpdate"])
			if tt.readOnly {
				assert.Contains(t, me["selfUpdateUnavailable"], "update request file is not writable")
			}

			resp = c.do(http.MethodPost, "/api/update", nil, nil)
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantError == "" {
				assert.Empty(t, resp.errorMessage())
			} else {
				assert.Contains(t, resp.errorMessage(), tt.wantError)
			}
			assert.Empty(t, restarts)
			assert.Zero(t, downloadRequests.Load(), "nothing is downloaded in request mode")
			if tt.readOnly {
				assert.Zero(t, apiRequests.Load())
			}
			if tt.wantFile == "" {
				_, err := os.Lstat(reqFile)
				require.ErrorIs(t, err, os.ErrNotExist)
				return
			}
			b, err := os.ReadFile(reqFile)
			require.NoError(t, err)
			assert.Equal(t, tt.wantFile, string(b))
			fi, err := os.Stat(reqFile)
			require.NoError(t, err)
			assert.True(t, fi.Mode().IsRegular())
			des, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Len(t, des, 1, "no temporary files are left")
		})
	}
}

// withoutInstance checks that a /api/version answer identifies the process
// and returns it without that field.
func withoutInstance(t *testing.T, v map[string]any) map[string]any {
	t.Helper()
	assert.Len(t, v["instance"], 16)
	out := maps.Clone(v)
	delete(out, "instance")
	return out
}
