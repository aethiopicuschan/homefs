package server_test

import (
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/share"
	"github.com/aethiopicuschan/homefs/web"
)

const sharePassword = "share-password"

// shared writes rel with content to the writer's home and shares it with
// the given options.
func (e *testEnv) shared(rel, content string, opts map[string]any) shareView {
	e.t.Helper()
	e.write(rel, content)
	body := map[string]any{"path": rel}
	maps.Copy(body, opts)
	return e.writer().createShare(body)
}

// bothClients returns a client of the main and one of the public handler.
func bothClients(e *testEnv) map[string]func() *client {
	return map[string]func() *client{"main": e.client, "public": e.publicClient}
}

func TestPublicHandlerExposesNothingElse(t *testing.T) {
	t.Parallel()
	upper := strings.ToUpper(share.NewID())
	tests := []struct {
		name   string
		method string
		// target is the request target; {id} is replaced with the ID of an
		// active share.
		target string
		body   string
	}{
		{name: "root", method: http.MethodGet, target: "/"},
		{name: "index", method: http.MethodGet, target: "/index.html"},
		{name: "app script", method: http.MethodGet, target: "/app.js"},
		{name: "api module", method: http.MethodGet, target: "/api.js"},
		{name: "ui module", method: http.MethodGet, target: "/ui.js"},
		{name: "uploads module", method: http.MethodGet, target: "/uploads.js"},
		{name: "manifest", method: http.MethodGet, target: "/manifest.json"},
		{name: "icon", method: http.MethodGet, target: "/icons/icon-192.png"},
		{name: "share page file", method: http.MethodGet, target: "/share.html"},
		{name: "me", method: http.MethodGet, target: "/api/me"},
		{name: "list", method: http.MethodGet, target: "/api/list"},
		{name: "download api", method: http.MethodGet, target: "/api/download?path=a.txt"},
		{name: "shares api", method: http.MethodGet, target: "/api/shares"},
		{name: "login", method: http.MethodPost, target: "/api/login", body: `{"username":"alice","password":"alice-password"}`},
		{name: "upload", method: http.MethodPost, target: "/api/upload"},
		{name: "unknown api", method: http.MethodGet, target: "/api/nope"},
		{name: "licenses api", method: http.MethodGet, target: "/api/licenses"},
		{name: "share prefix", method: http.MethodGet, target: "/share/"},
		{name: "share without slash", method: http.MethodGet, target: "/share"},
		{name: "not a uuid", method: http.MethodGet, target: "/share/not-a-uuid"},
		{name: "uppercase uuid", method: http.MethodGet, target: "/share/" + upper},
		{name: "unknown uuid", method: http.MethodGet, target: "/share/" + share.NewID()},
		{name: "unknown uuid info", method: http.MethodGet, target: "/share/" + share.NewID() + "/info"},
		{name: "unknown uuid download", method: http.MethodGet, target: "/share/" + share.NewID() + "/download"},
		{name: "valid share trailing slash", method: http.MethodGet, target: "/share/{id}/"},
		{name: "valid share unknown action", method: http.MethodGet, target: "/share/{id}/delete"},
		{name: "valid share nested action", method: http.MethodGet, target: "/share/{id}/download/x"},
		{name: "valid share info via post", method: http.MethodPost, target: "/share/{id}/info"},
		{name: "valid share unlock via get", method: http.MethodGet, target: "/share/{id}/unlock"},
		{name: "valid share download via put", method: http.MethodPut, target: "/share/{id}/download"},
		{name: "valid share page via delete", method: http.MethodDelete, target: "/share/{id}"},
		{name: "dot dot", method: http.MethodGet, target: "/../"},
		{name: "dot dot to api", method: http.MethodGet, target: "/share/../api/me"},
		{name: "dot dot after id", method: http.MethodGet, target: "/share/{id}/../../index.html"},
		{name: "encoded dot dot", method: http.MethodGet, target: "/share/%2e%2e/api/me"},
		{name: "encoded dot dot root", method: http.MethodGet, target: "/%2e%2e/index.html"},
		{name: "encoded slash", method: http.MethodGet, target: "/share%2F{id}"},
		{name: "encoded id", method: http.MethodGet, target: "/share/%7Bid%7D"},
		{name: "encoded asset", method: http.MethodGet, target: "/%73hare.js"},
		{name: "percent in path", method: http.MethodGet, target: "/share/%25"},
		{name: "double slash", method: http.MethodGet, target: "//share/{id}"},
		{name: "dot segment", method: http.MethodGet, target: "/./share.js"},
		{name: "asset with dot dot", method: http.MethodGet, target: "/share/../share.js"},
		{name: "asset post", method: http.MethodPost, target: "/share.js"},
		{name: "asset in subdirectory", method: http.MethodGet, target: "/share/share.js"},
		{name: "go source", method: http.MethodGet, target: "/../../go.mod"},
		{name: "share data file", method: http.MethodGet, target: "/.homefs-shares.json"},
		{name: "home file", method: http.MethodGet, target: "/alice/a.txt"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			v := e.shared("a.txt", "secret-data", nil)
			c := e.publicClient()
			target := strings.ReplaceAll(tt.target, "{id}", v.ID)
			var resp *response
			if tt.body != "" {
				resp = c.do(tt.method, target, stringReader(tt.body), map[string]string{"Content-Type": "application/json"})
			} else {
				resp = c.do(tt.method, target, nil, nil)
			}
			assert.Equal(t, http.StatusNotFound, resp.StatusCode, string(resp.body))
			body := string(resp.body)
			assert.NotContains(t, body, "secret-data")
			assert.NotContains(t, body, "app.js")
			assert.NotContains(t, body, writerName)
			assert.Empty(t, resp.Header.Get("Location"), "no redirects")
			assert.Empty(t, sessionCookie(resp))
			assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
			assert.Contains(t, resp.Header.Get("Content-Security-Policy"), "default-src")
		})
	}
}

func TestPublicHandlerServes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		method   string
		target   string
		wantType string
	}{
		{name: "share page", method: http.MethodGet, target: "/share/{id}", wantType: "text/html; charset=utf-8"},
		{name: "share page head", method: http.MethodHead, target: "/share/{id}", wantType: "text/html; charset=utf-8"},
		{name: "info", method: http.MethodGet, target: "/share/{id}/info", wantType: "application/json; charset=utf-8"},
		{name: "download", method: http.MethodGet, target: "/share/{id}/download", wantType: "text/plain; charset=utf-8"},
		{name: "download head", method: http.MethodHead, target: "/share/{id}/download", wantType: "text/plain; charset=utf-8"},
	}
	for _, name := range web.SharePageAssets() {
		tests = append(tests, struct {
			name     string
			method   string
			target   string
			wantType string
		}{name: "asset " + name, method: http.MethodGet, target: "/" + name})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			v := e.shared("a.txt", "data", nil)
			resp := e.publicClient().do(tt.method, strings.ReplaceAll(tt.target, "{id}", v.ID), nil, nil)
			assert.Equal(t, http.StatusOK, resp.StatusCode, string(resp.body))
			if tt.wantType != "" {
				assert.Equal(t, tt.wantType, resp.Header.Get("Content-Type"))
			}
			if tt.method == http.MethodGet {
				assert.NotEmpty(t, resp.body)
			}
		})
	}
}

func TestSharePage(t *testing.T) {
	t.Parallel()
	page, err := fs.ReadFile(web.FS(), web.SharePage)
	require.NoError(t, err)
	tests := []struct {
		name       string
		target     func(id string) string
		advance    time.Duration
		wantStatus int
	}{
		{name: "active", target: func(id string) string { return "/share/" + id }, wantStatus: http.StatusOK},
		{name: "unknown", target: func(string) string { return "/share/" + share.NewID() }, wantStatus: http.StatusNotFound},
		{name: "malformed", target: func(string) string { return "/share/x" }, wantStatus: http.StatusNotFound},
		{name: "expired", target: func(id string) string { return "/share/" + id }, advance: time.Hour, wantStatus: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			v := e.shared("a.txt", "data", map[string]any{"expiresIn": 3600})
			e.clock.Advance(tt.advance)
			for listener, newClient := range bothClients(e) {
				resp := newClient().get(tt.target(v.ID))
				assert.Equal(t, tt.wantStatus, resp.StatusCode, listener)
				// The page itself shows why a link is not available.
				assert.Equal(t, string(page), string(resp.body), listener)
				h := resp.Header
				assert.Equal(t, "text/html; charset=utf-8", h.Get("Content-Type"), listener)
				assert.Equal(t, "noindex, nofollow", h.Get("X-Robots-Tag"), listener)
				assert.Equal(t, "no-store", h.Get("Cache-Control"), listener)
				assert.Equal(t, "no-referrer", h.Get("Referrer-Policy"), listener)
				assert.Equal(t, "DENY", h.Get("X-Frame-Options"), listener)
				assert.True(t, strings.HasPrefix(h.Get("Content-Security-Policy"), "default-src 'self'"), listener)
			}
		})
	}
}

func TestShareInfo(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		path   string
		opts   map[string]any
		unlock bool
		check  func(t *testing.T, info shareInfo)
	}{
		{
			name: "unlimited without password",
			path: "docs/photo.JPG",
			check: func(t *testing.T, info shareInfo) {
				assert.Equal(t, "photo.JPG", info.Name)
				assert.Equal(t, int64(4), info.Size)
				assert.NotNil(t, info.ModTime)
				assert.False(t, info.HasPassword)
				assert.True(t, info.Unlocked)
				assert.Nil(t, info.ExpiresAt)
				assert.Nil(t, info.RemainingDownloads)
				assert.Equal(t, "image", info.Previewable)
			},
		},
		{
			name: "limited and expiring",
			path: "notes.md",
			opts: map[string]any{"maxDownloads": 4, "expiresIn": 60},
			check: func(t *testing.T, info shareInfo) {
				require.NotNil(t, info.RemainingDownloads)
				assert.Equal(t, 4, *info.RemainingDownloads)
				require.NotNil(t, info.ExpiresAt)
				assert.Equal(t, time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC), info.ExpiresAt.UTC())
				assert.Equal(t, "text", info.Previewable)
			},
		},
		{
			name: "locked hides the file",
			path: "secret-name.pdf",
			opts: map[string]any{"password": sharePassword},
			check: func(t *testing.T, info shareInfo) {
				assert.True(t, info.HasPassword)
				assert.False(t, info.Unlocked)
				assert.Empty(t, info.Name)
				assert.Zero(t, info.Size)
				assert.Nil(t, info.ModTime)
				assert.Empty(t, info.Previewable)
			},
		},
		{
			name:   "unlocked shows the file",
			path:   "secret-name.pdf",
			opts:   map[string]any{"password": sharePassword},
			unlock: true,
			check: func(t *testing.T, info shareInfo) {
				assert.True(t, info.HasPassword)
				assert.True(t, info.Unlocked)
				assert.Equal(t, "secret-name.pdf", info.Name)
				assert.Equal(t, "pdf", info.Previewable)
			},
		},
		{
			name: "not previewable",
			path: "archive.bin",
			check: func(t *testing.T, info shareInfo) {
				assert.Empty(t, info.Previewable)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			v := e.shared(tt.path, "data", tt.opts)
			for listener, newClient := range bothClients(e) {
				c := newClient()
				if tt.unlock {
					require.Equal(t, http.StatusNoContent, c.unlock(v.ID, sharePassword).StatusCode)
				}
				resp := c.get("/share/" + v.ID + "/info")
				require.Equal(t, http.StatusOK, resp.StatusCode, listener)
				assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
				assert.NotContains(t, string(resp.body), "$2")
				assert.NotContains(t, string(resp.body), writerName)
				var info shareInfo
				require.NoError(t, resp.json(&info))
				tt.check(t, info)
				if !tt.unlock && tt.opts["password"] != nil {
					assert.NotContains(t, string(resp.body), "secret-name")
				}
			}
		})
	}
}

func TestShareNotAvailable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// break makes the share created for "a.txt" unavailable and returns
		// the ID to request.
		breakShare func(t *testing.T, e *testEnv, id string) string
	}{
		{name: "unknown", breakShare: func(*testing.T, *testEnv, string) string { return share.NewID() }},
		{name: "malformed", breakShare: func(*testing.T, *testEnv, string) string { return "not-a-share" }},
		{name: "uppercase", breakShare: func(_ *testing.T, _ *testEnv, id string) string { return strings.ToUpper(id) }},
		{name: "expired", breakShare: func(_ *testing.T, e *testEnv, id string) string { e.clock.Advance(time.Hour); return id }},
		{
			name: "revoked",
			breakShare: func(t *testing.T, e *testEnv, id string) string {
				require.Equal(t, http.StatusNoContent, e.writer().postJSON("/api/shares/revoke", map[string]string{"id": id}).StatusCode)
				return id
			},
		},
		{
			name: "exhausted",
			breakShare: func(t *testing.T, e *testEnv, id string) string {
				for range 2 {
					require.Equal(t, http.StatusOK, e.publicClient().get("/share/"+id+"/download").StatusCode)
				}
				return id
			},
		},
		{
			name: "file removed on disk",
			breakShare: func(t *testing.T, e *testEnv, id string) string {
				require.NoError(t, e.st.Remove("a.txt"))
				return id
			},
		},
		{
			name: "file replaced by a directory",
			breakShare: func(t *testing.T, e *testEnv, id string) string {
				require.NoError(t, e.st.Remove("a.txt"))
				e.mkdir("a.txt")
				e.write("a.txt/inner", "inner")
				return id
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			v := e.shared("a.txt", "secret-data", map[string]any{"expiresIn": 3600, "maxDownloads": 2})
			id := tt.breakShare(t, e, v.ID)
			for listener, newClient := range bothClients(e) {
				c := newClient()
				for _, req := range []struct {
					method, target string
				}{
					{http.MethodGet, "/share/" + id + "/info"},
					{http.MethodGet, "/share/" + id + "/download"},
					{http.MethodGet, "/share/" + id + "/download?inline=1"},
				} {
					resp := c.do(req.method, req.target, nil, nil)
					assert.Equal(t, http.StatusNotFound, resp.StatusCode, listener+" "+req.target)
					assert.Equal(t, "{\"error\":\"link not available\"}\n", string(resp.body), listener+" "+req.target)
					assert.Equal(t, "application/json; charset=utf-8", resp.Header.Get("Content-Type"))
				}
				resp := c.do(http.MethodHead, "/share/"+id+"/download", nil, nil)
				assert.Equal(t, http.StatusNotFound, resp.StatusCode)
				resp = c.unlock(id, "x")
				if share.ValidID(id) {
					assert.Equal(t, http.StatusNotFound, resp.StatusCode)
					assert.Equal(t, "{\"error\":\"link not available\"}\n", string(resp.body))
				} else {
					assert.Equal(t, http.StatusNotFound, resp.StatusCode)
				}
			}
		})
	}
}

func TestShareUnlock(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// noPassword creates the share without a password.
		noPassword bool
		body       string
		headers    map[string]string
		wantStatus int
		wantCookie bool
	}{
		{name: "correct password", body: `{"password":"share-password"}`, wantStatus: http.StatusNoContent, wantCookie: true},
		{name: "wrong password", body: `{"password":"nope"}`, wantStatus: http.StatusUnauthorized},
		{name: "empty password", body: `{"password":""}`, wantStatus: http.StatusUnauthorized},
		{name: "overlong password", body: `{"password":"` + sharePassword + strings.Repeat("x", 80) + `"}`, wantStatus: http.StatusUnauthorized},
		{name: "no password needed", noPassword: true, body: `{"password":""}`, wantStatus: http.StatusNoContent},
		{name: "missing csrf header", body: `{"password":"share-password"}`, headers: map[string]string{server.CSRFHeader: ""}, wantStatus: http.StatusForbidden},
		{name: "wrong content type", body: `{"password":"share-password"}`, headers: map[string]string{"Content-Type": "text/plain"}, wantStatus: http.StatusUnsupportedMediaType},
		{name: "form body", body: `password=share-password`, headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, wantStatus: http.StatusUnsupportedMediaType},
		{name: "body too large", body: `{"password":"` + strings.Repeat("x", 5000) + `"}`, wantStatus: http.StatusRequestEntityTooLarge},
		{name: "malformed json", body: `{"password":`, wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			opts := map[string]any{"password": sharePassword}
			if tt.noPassword {
				opts = nil
			}
			v := e.shared("a.txt", "secret-data", opts)
			other := e.shared("b.txt", "other-data", map[string]any{"password": sharePassword})
			for listener, newClient := range bothClients(e) {
				c := newClient()
				headers := map[string]string{"Content-Type": "application/json"}
				maps.Copy(headers, tt.headers)
				resp := c.do(http.MethodPost, "/share/"+v.ID+"/unlock", stringReader(tt.body), headers)
				assert.Equal(t, tt.wantStatus, resp.StatusCode, listener+": "+string(resp.body))
				ck := shareCookie(resp)
				download := c.get("/share/" + v.ID + "/download")
				if !tt.wantCookie {
					assert.Nil(t, ck, listener)
					if tt.noPassword {
						assert.Equal(t, http.StatusOK, download.StatusCode)
					} else {
						assert.Equal(t, http.StatusUnauthorized, download.StatusCode, listener)
						assert.NotContains(t, string(download.body), "secret-data")
					}
					continue
				}
				require.NotNil(t, ck, listener)
				// No Path attribute: browsers scope the cookie to the
				// directory of the unlock URL, which works below a prefix.
				assert.Empty(t, ck.Path)
				assert.NotContains(t, resp.Header.Get("Set-Cookie"), "Path=")
				assert.True(t, ck.HttpOnly)
				assert.Equal(t, http.SameSiteStrictMode, ck.SameSite)
				assert.Equal(t, 3600, ck.MaxAge)
				assert.False(t, ck.Secure)
				assert.GreaterOrEqual(t, len(ck.Value), 40)
				assert.Equal(t, http.StatusOK, download.StatusCode)
				assert.Equal(t, "secret-data", string(download.body))
				// The grant is bound to its share: sent explicitly to another
				// share, it does not unlock it.
				resp = c.do(http.MethodGet, "/share/"+other.ID+"/download", nil, map[string]string{"Cookie": server.ShareCookie + "=" + ck.Value})
				assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
				// It expires after an hour.
				e.clock.Advance(time.Hour)
				assert.Equal(t, http.StatusUnauthorized, c.get("/share/"+v.ID+"/download").StatusCode)
				var info shareInfo
				require.NoError(t, c.get("/share/"+v.ID+"/info").json(&info))
				assert.False(t, info.Unlocked)
				e.clock.Advance(-time.Hour)
			}
		})
	}
}

func TestShareUnlockGrantRevoked(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// recreate creates a new share of the same file after revoking.
		recreate bool
	}{
		{name: "revoked"},
		{name: "revoked and shared again", recreate: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			v := e.shared("a.txt", "data", map[string]any{"password": sharePassword})
			c := e.publicClient()
			resp := c.unlock(v.ID, sharePassword)
			require.Equal(t, http.StatusNoContent, resp.StatusCode)
			grant := shareCookie(resp).Value
			require.Equal(t, http.StatusNoContent, e.writer().postJSON("/api/shares/revoke", map[string]string{"id": v.ID}).StatusCode)
			assert.Equal(t, http.StatusNotFound, c.get("/share/"+v.ID+"/download").StatusCode)
			if tt.recreate {
				nv := e.writer().createShare(map[string]any{"path": "a.txt", "password": sharePassword})
				resp := c.do(http.MethodGet, "/share/"+nv.ID+"/download", nil, map[string]string{"Cookie": server.ShareCookie + "=" + grant})
				assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
			}
		})
	}
}

func TestShareUnlockRateLimit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// ips are the X-Forwarded-For values of the failed attempts (the
		// public handler trusts the proxy).
		ips []string
		// shareIdx picks the share of each failed attempt (0 or 1).
		shareIdx []int
		// finalIP and finalShare make the last, correct attempt.
		finalIP    string
		finalShare int
		advance    time.Duration
		wantStatus int
	}{
		{
			name: "per client", ips: []string{"10.0.0.1", "10.0.0.1", "10.0.0.1", "10.0.0.1", "10.0.0.1"}, shareIdx: []int{0, 1, 0, 1, 0},
			finalIP: "10.0.0.1", finalShare: 1, wantStatus: http.StatusTooManyRequests,
		},
		{
			name: "per share", ips: []string{"10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4", "10.0.0.5"}, shareIdx: []int{0, 0, 0, 0, 0},
			finalIP: "10.0.0.6", finalShare: 0, wantStatus: http.StatusTooManyRequests,
		},
		{
			name: "other share from another client", ips: []string{"10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4", "10.0.0.5"}, shareIdx: []int{0, 0, 0, 0, 0},
			finalIP: "10.0.0.6", finalShare: 1, wantStatus: http.StatusNoContent,
		},
		{
			name: "below the limit", ips: []string{"10.0.0.1", "10.0.0.1", "10.0.0.1", "10.0.0.1"}, shareIdx: []int{0, 0, 0, 0},
			finalIP: "10.0.0.1", finalShare: 0, wantStatus: http.StatusNoContent,
		},
		{
			name: "window passed", ips: []string{"10.0.0.1", "10.0.0.1", "10.0.0.1", "10.0.0.1", "10.0.0.1"}, shareIdx: []int{0, 0, 0, 0, 0},
			finalIP: "10.0.0.1", finalShare: 0, advance: server.ShareUnlockWindow, wantStatus: http.StatusNoContent,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(c *config.Config) { c.Public.TrustProxy = true })
			shares := []shareView{
				e.shared("a.txt", "a", map[string]any{"password": sharePassword}),
				e.shared("b.txt", "b", map[string]any{"password": sharePassword}),
			}
			attempt := func(ip string, idx int, pw string) *response {
				c := e.publicClient()
				c.headers["X-Forwarded-For"] = "203.0.113.9, " + ip
				return c.unlock(shares[idx].ID, pw)
			}
			for i, ip := range tt.ips {
				require.Equal(t, http.StatusUnauthorized, attempt(ip, tt.shareIdx[i], "wrong").StatusCode)
			}
			e.clock.Advance(tt.advance)
			resp := attempt(tt.finalIP, tt.finalShare, sharePassword)
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantStatus == http.StatusTooManyRequests {
				assert.NotEmpty(t, resp.Header.Get("Retry-After"))
				assert.Nil(t, shareCookie(resp))
			}
			assert.Contains(t, e.logs.String(), "share unlock failed")
			for _, sh := range shares {
				assert.NotContains(t, e.logs.String(), sh.ID)
			}
		})
	}
}

func TestShareUnlockClientIP(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// mainTrust and publicTrust are trust_proxy and public.trust_proxy.
		mainTrust, publicTrust bool
		// public selects the handler used.
		public bool
		// remote is the address the requests come from.
		remote string
		// sameShare makes all attempts against one share instead of one
		// share per attempt.
		sameShare bool
		// wantLimited reports whether the last of the attempts, each with
		// another X-Forwarded-For, is rate limited.
		wantLimited bool
	}{
		{name: "public trusts proxy", publicTrust: true, public: true, remote: "127.0.0.1:1234"},
		{name: "public ignores header", mainTrust: true, public: true, remote: "192.0.2.1:1234", wantLimited: true},
		{name: "public tunnel on loopback is not one client", public: true, remote: "127.0.0.1:1234"},
		{name: "public tunnel on ipv6 loopback is not one client", public: true, remote: "[::1]:1234"},
		{name: "public tunnel on loopback still limited per share", public: true, remote: "127.0.0.1:1234", sameShare: true, wantLimited: true},
		{name: "main trusts proxy", mainTrust: true, remote: "127.0.0.1:1234"},
		{name: "main ignores header", publicTrust: true, remote: "127.0.0.1:1234", wantLimited: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(c *config.Config) { c.TrustProxy = tt.mainTrust; c.Public.TrustProxy = tt.publicTrust })
			var ids []string
			for i := range server.ShareUnlockMaxFailures + 1 {
				if i > 0 && tt.sameShare {
					ids = append(ids, ids[0])
					continue
				}
				ids = append(ids, e.shared("f"+string(rune('a'+i)), "x", map[string]any{"password": sharePassword}).ID)
			}
			var h http.Handler = e.h
			if tt.public {
				h = e.h.PublicHandler()
			}
			var status int
			for i, id := range ids {
				req := httptest.NewRequest(http.MethodPost, "/share/"+id+"/unlock", stringReader(`{"password":"wrong"}`))
				req.RemoteAddr = tt.remote
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set(server.CSRFHeader, "1")
				req.Header.Set("X-Forwarded-For", "10.0.0."+string(rune('1'+i)))
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				status = rec.Code
			}
			if tt.wantLimited {
				assert.Equal(t, http.StatusTooManyRequests, status)
			} else {
				assert.Equal(t, http.StatusUnauthorized, status)
			}
		})
	}
}

func TestShareSecureCookie(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name                   string
		mainTrust, publicTrust bool
		public                 bool
		proto                  string
		want                   bool
	}{
		{name: "plain http"},
		{name: "public behind https proxy", publicTrust: true, public: true, proto: "https", want: true},
		{name: "public untrusted proxy", mainTrust: true, public: true, proto: "https"},
		{name: "main behind https proxy", mainTrust: true, proto: "https", want: true},
		{name: "main untrusted proxy", publicTrust: true, proto: "https"},
		{name: "http proxy", publicTrust: true, public: true, proto: "http"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(c *config.Config) { c.TrustProxy = tt.mainTrust; c.Public.TrustProxy = tt.publicTrust })
			v := e.shared("a.txt", "x", map[string]any{"password": sharePassword})
			c := e.client()
			if tt.public {
				c = e.publicClient()
			}
			if tt.proto != "" {
				c.headers["X-Forwarded-Proto"] = tt.proto
			}
			resp := c.unlock(v.ID, sharePassword)
			require.Equal(t, http.StatusNoContent, resp.StatusCode)
			ck := shareCookie(resp)
			require.NotNil(t, ck)
			assert.Equal(t, tt.want, ck.Secure)
		})
	}
}

func TestShareSecureCookieTLS(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		public bool
	}{
		{name: "main"},
		{name: "public", public: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			v := e.shared("a.txt", "x", map[string]any{"password": sharePassword})
			var h http.Handler = e.h
			if tt.public {
				h = e.h.PublicHandler()
			}
			srv := httptest.NewTLSServer(h)
			t.Cleanup(srv.Close)
			req, err := http.NewRequest(http.MethodPost, srv.URL+"/share/"+v.ID+"/unlock", stringReader(`{"password":"`+sharePassword+`"}`))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(server.CSRFHeader, "1")
			resp, err := srv.Client().Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusNoContent, resp.StatusCode)
			require.NotEmpty(t, resp.Cookies())
			assert.True(t, resp.Cookies()[0].Secure)
		})
	}
}

func TestShareDownloadCounting(t *testing.T) {
	t.Parallel()
	const content = "0123456789"
	modTime := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	type step struct {
		method string
		query  string
		// fresh sends the request from a new client without cookies.
		fresh      bool
		headers    map[string]string
		advance    time.Duration
		wantStatus int
		wantBody   string
	}
	get := func(status int, body string, headers ...string) step {
		h := map[string]string{}
		for i := 0; i+1 < len(headers); i += 2 {
			h[headers[i]] = headers[i+1]
		}
		return step{method: http.MethodGet, headers: h, wantStatus: status, wantBody: body}
	}
	fresh := func(s step) step {
		s.fresh = true
		return s
	}
	tests := []struct {
		name          string
		max           int
		expiresIn     int
		steps         []step
		wantDownloads int
	}{
		{
			name: "resumes without a counted download count", max: 1,
			steps: []step{
				fresh(get(206, "123456789", "Range", "bytes=1-")),
				fresh(get(404, "", "Range", "bytes=1-")),
				fresh(get(404, "", "Range", "bytes=5-")),
			},
			wantDownloads: 1,
		},
		{
			name: "resumes need the token of a counted download", max: 2,
			steps: []step{
				get(200, content),
				fresh(get(206, "56789", "Range", "bytes=5-")),
				get(206, "56789", "Range", "bytes=5-"),
				get(206, "56789", "Range", "bytes=5-"),
				fresh(get(404, "", "Range", "bytes=5-")),
				get(206, "89", "Range", "bytes=8-"),
			},
			wantDownloads: 2,
		},
		{
			name: "only token holders resume after the limit", max: 1,
			steps: []step{
				get(200, content),
				fresh(get(404, "", "Range", "bytes=1-")),
				fresh(step{method: http.MethodHead, headers: map[string]string{"Range": "bytes=1-"}, wantStatus: 404}),
				get(206, "123456789", "Range", "bytes=1-"),
			},
			wantDownloads: 1,
		},
		{
			name: "unsatisfiable range without token does not count", max: 1,
			steps: []step{
				fresh(get(http.StatusRequestedRangeNotSatisfiable, "", "Range", "bytes=50-")),
				fresh(get(200, content)),
			},
			wantDownloads: 1,
		},
		{
			name: "unlimited shares resume without token",
			steps: []step{
				fresh(get(206, "56789", "Range", "bytes=5-")),
				fresh(get(200, content)),
			},
			wantDownloads: 1,
		},
		{
			name: "plain downloads count", max: 2,
			steps:         []step{get(200, content), get(200, content), get(404, "")},
			wantDownloads: 2,
		},
		{
			name: "range from zero counts", max: 1,
			steps:         []step{get(206, "0123", "Range", "bytes=0-3"), get(404, "", "Range", "bytes=0-")},
			wantDownloads: 1,
		},
		{
			name: "resumed ranges do not count", max: 1,
			steps: []step{
				get(206, "0123", "Range", "bytes=0-3"),
				get(206, "456789", "Range", "bytes=4-"),
				get(206, "56", "Range", "bytes=5-6"),
				get(206, "9", "Range", " bytes=9-"),
			},
			wantDownloads: 1,
		},
		{
			name: "resume after the limit within the window", max: 1,
			steps: []step{
				get(200, content),
				get(404, ""),
				{method: http.MethodGet, headers: map[string]string{"Range": "bytes=5-"}, advance: share.ResumeWindow - time.Minute, wantStatus: 206, wantBody: "56789"},
				{method: http.MethodGet, headers: map[string]string{"Range": "bytes=5-"}, advance: time.Minute, wantStatus: 404},
			},
			wantDownloads: 1,
		},
		{
			name: "resume of an expired share", expiresIn: 60,
			steps: []step{
				get(206, "01", "Range", "bytes=0-1"),
				{method: http.MethodGet, headers: map[string]string{"Range": "bytes=2-"}, advance: time.Minute, wantStatus: 404},
			},
			wantDownloads: 1,
		},
		{
			name: "suffix and multiple ranges count", max: 3,
			steps: []step{
				get(206, "789", "Range", "bytes=-3"),
				{method: http.MethodGet, headers: map[string]string{"Range": "bytes=1-2,4-5"}, wantStatus: 206},
				get(http.StatusRequestedRangeNotSatisfiable, "", "Range", "bytes=x-"),
				get(404, "", "Range", "bytes=-3"),
			},
			wantDownloads: 3,
		},
		{
			name: "mismatching if-range counts", max: 2,
			steps: []step{
				get(200, content, "Range", "bytes=5-", "If-Range", `"some-etag"`),
				get(200, content, "Range", "bytes=5-", "If-Range", "Mon, 02 Jan 2006 15:04:05 GMT"),
				get(404, "", "Range", "bytes=5-", "If-Range", "garbage"),
			},
			wantDownloads: 2,
		},
		{
			name: "matching if-range does not count", max: 1,
			steps: []step{
				get(200, content),
				get(206, "56789", "Range", "bytes=5-", "If-Range", modTime.Format(http.TimeFormat)),
			},
			wantDownloads: 1,
		},
		{
			name: "head does not count", max: 1,
			steps: []step{
				{method: http.MethodHead, wantStatus: 200},
				{method: http.MethodHead, wantStatus: 200},
				get(200, content),
				// Like the GET it stands for, HEAD fails once the limit is reached.
				{method: http.MethodHead, wantStatus: 404},
				{method: http.MethodHead, headers: map[string]string{"Range": "bytes=3-"}, wantStatus: 206},
			},
			wantDownloads: 1,
		},
		{
			name: "conditional requests always send the file", max: 3,
			steps: []step{
				get(200, content, "If-Modified-Since", modTime.Add(time.Hour).Format(http.TimeFormat)),
				get(200, content, "If-None-Match", "*"),
				get(200, content, "If-Unmodified-Since", modTime.Add(-time.Hour).Format(http.TimeFormat)),
			},
			wantDownloads: 3,
		},
		{
			name: "unsatisfiable resume", max: 1,
			steps: []step{
				get(http.StatusRequestedRangeNotSatisfiable, "", "Range", "bytes=50-"),
				get(200, content),
			},
			wantDownloads: 1,
		},
		{
			name: "inline counts", max: 1,
			steps: []step{
				{method: http.MethodGet, query: "?inline=1", wantStatus: 200, wantBody: content},
				{method: http.MethodGet, query: "?inline=1", wantStatus: 404},
			},
			wantDownloads: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			opts := map[string]any{"maxDownloads": tt.max}
			if tt.expiresIn > 0 {
				opts["expiresIn"] = tt.expiresIn
			}
			v := e.shared("file.txt", content, opts)
			require.NoError(t, chtimes(e, "file.txt", modTime))
			c := e.publicClient()
			for i, s := range tt.steps {
				e.clock.Advance(s.advance)
				c := c
				if s.fresh {
					c = e.publicClient()
				}
				resp := c.do(s.method, "/share/"+v.ID+"/download"+s.query, nil, s.headers)
				assert.Equal(t, s.wantStatus, resp.StatusCode, "step %d", i)
				if s.wantBody != "" {
					assert.Equal(t, s.wantBody, string(resp.body), "step %d", i)
				}
			}
			// Shares that can no longer be used at all are not checked.
			if sh, ok := e.shares.GetResumable(v.ID); ok {
				assert.Equal(t, tt.wantDownloads, sh.Downloads)
			}
		})
	}
}

func TestShareResumeToken(t *testing.T) {
	t.Parallel()
	const content = "0123456789"
	tests := []struct {
		name string
		// cookie returns the Cookie header of the resume request from the
		// resume token issued for the share and for another share.
		cookie func(own, other string) string
		// advance is the time between the download and the resumption.
		advance    time.Duration
		wantStatus int
	}{
		{name: "own token", cookie: func(own, _ string) string { return own }, wantStatus: http.StatusPartialContent},
		{name: "own token among others", cookie: func(own, other string) string { return other + "; " + own }, wantStatus: http.StatusPartialContent},
		{name: "token of another share", cookie: func(_, other string) string { return other }, wantStatus: http.StatusNotFound},
		{name: "tampered expiry", cookie: func(own, _ string) string {
			return server.ShareResumeCookie + "=9" + strings.TrimPrefix(own, server.ShareResumeCookie+"=")
		}, wantStatus: http.StatusNotFound},
		{name: "tampered mac", cookie: func(own, _ string) string { return own[:len(own)-2] + "AA" }, wantStatus: http.StatusNotFound},
		{name: "garbage", cookie: func(string, string) string { return server.ShareResumeCookie + "=nope" }, wantStatus: http.StatusNotFound},
		{name: "none", cookie: func(string, string) string { return "" }, wantStatus: http.StatusNotFound},
		{name: "expired token", cookie: func(own, _ string) string { return own }, advance: share.ResumeWindow, wantStatus: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			// The single download is used up when the token is issued, so a
			// resumption without a valid token fails instead of counting.
			v := e.shared("a.txt", content, map[string]any{"maxDownloads": 1})
			other := e.shared("b.txt", content, map[string]any{"maxDownloads": 1})
			token := func(id string) string {
				resp := e.publicClient().get("/share/" + id + "/download")
				require.Equal(t, http.StatusOK, resp.StatusCode)
				for _, ck := range resp.Cookies() {
					if ck.Name == server.ShareResumeCookie {
						assert.Empty(t, ck.Path)
						assert.True(t, ck.HttpOnly)
						assert.Equal(t, http.SameSiteLaxMode, ck.SameSite)
						assert.Equal(t, int(share.ResumeWindow.Seconds()), ck.MaxAge)
						return ck.Name + "=" + ck.Value
					}
				}
				require.Fail(t, "no resume token")
				return ""
			}
			own, otherToken := token(v.ID), token(other.ID)
			e.clock.Advance(tt.advance)
			c := e.publicClient()
			headers := map[string]string{"Range": "bytes=5-"}
			if ck := tt.cookie(own, otherToken); ck != "" {
				headers["Cookie"] = ck
			}
			resp := c.do(http.MethodGet, "/share/"+v.ID+"/download", nil, headers)
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
			if tt.wantStatus == http.StatusPartialContent {
				assert.Equal(t, "56789", string(resp.body))
			} else {
				assert.NotContains(t, string(resp.body), "56789")
			}
		})
	}
}

func TestSharePathPrefix(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		prefix string
	}{
		{name: "no prefix"},
		{name: "prefix stripped by a proxy", prefix: "/files"},
		{name: "nested prefix", prefix: "/apps/homefs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			v := e.shared("a.txt", "0123456789", map[string]any{"password": sharePassword, "maxDownloads": 1})
			var h http.Handler = e.h.PublicHandler()
			if tt.prefix != "" {
				h = http.StripPrefix(tt.prefix, h)
			}
			srv := httptest.NewServer(h)
			t.Cleanup(srv.Close)
			c := e.client()
			c.base = srv.URL + tt.prefix
			base := "/share/" + v.ID
			require.Equal(t, http.StatusNoContent, c.unlock(v.ID, sharePassword).StatusCode)
			// The cookie jar applies the browser rules for cookies without
			// a Path attribute.
			var info shareInfo
			require.NoError(t, c.get(base+"/info").json(&info))
			assert.True(t, info.Unlocked, "the grant is sent to the info URL")
			resp := c.do(http.MethodGet, base+"/download", nil, map[string]string{"Range": "bytes=0-3"})
			require.Equal(t, http.StatusPartialContent, resp.StatusCode, "the grant is sent to the download URL")
			assert.Equal(t, "0123", string(resp.body))
			resp = c.do(http.MethodGet, base+"/download", nil, map[string]string{"Range": "bytes=4-"})
			require.Equal(t, http.StatusPartialContent, resp.StatusCode, "the resume token is sent too")
			assert.Equal(t, "456789", string(resp.body))
			sh, ok := e.shares.GetResumable(v.ID)
			require.True(t, ok)
			assert.Equal(t, 1, sh.Downloads)
		})
	}
}

func TestShareDownloadConcurrent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		max     int
		workers int
	}{
		{name: "limit below requests", max: 3, workers: 20},
		{name: "single download", max: 1, workers: 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			v := e.shared("a.txt", "data", map[string]any{"maxDownloads": tt.max})
			var ok, notFound atomic.Int32
			var wg sync.WaitGroup
			for range tt.workers {
				wg.Go(func() {
					resp, err := http.Get(e.public.URL + "/share/" + v.ID + "/download")
					if !assert.NoError(t, err) {
						return
					}
					_ = resp.Body.Close()
					switch resp.StatusCode {
					case http.StatusOK:
						ok.Add(1)
					case http.StatusNotFound:
						notFound.Add(1)
					}
				})
			}
			wg.Wait()
			assert.Equal(t, int32(tt.max), ok.Load())
			assert.Equal(t, int32(tt.workers-tt.max), notFound.Load())
		})
	}
}

func TestShareDownloadHeaders(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		file            string
		query           string
		wantType        string
		wantDisposition string
	}{
		{name: "attachment", file: "report.pdf", wantType: "application/pdf", wantDisposition: `attachment; filename="report.pdf"; filename*=UTF-8''report.pdf`},
		{name: "inline pdf", file: "report.pdf", query: "?inline=1", wantType: "application/pdf", wantDisposition: "inline; "},
		{name: "inline image", file: "写真.png", query: "?inline=1", wantType: "image/png", wantDisposition: `inline; filename="__.png"; filename*=UTF-8''%E5%86%99%E7%9C%9F.png`},
		{name: "html is never rendered", file: "page.html", query: "?inline=1", wantType: "text/plain; charset=utf-8", wantDisposition: "inline; "},
		{name: "html attachment", file: "page.html", wantType: "text/html; charset=utf-8", wantDisposition: "attachment; "},
		{name: "svg is never rendered", file: "logo.svg", query: "?inline=1", wantType: "text/plain; charset=utf-8", wantDisposition: "inline; "},
		{name: "unknown type stays an attachment", file: "blob.bin", query: "?inline=1", wantType: "application/octet-stream", wantDisposition: "attachment; "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			v := e.shared(tt.file, "<script>alert(1)</script>", nil)
			resp := e.publicClient().get("/share/" + v.ID + "/download" + tt.query)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			h := resp.Header
			assert.Equal(t, tt.wantType, h.Get("Content-Type"))
			assert.True(t, strings.HasPrefix(h.Get("Content-Disposition"), tt.wantDisposition), h.Get("Content-Disposition"))
			assert.True(t, strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox; default-src 'none'"), h.Get("Content-Security-Policy"))
			assert.Equal(t, "nosniff", h.Get("X-Content-Type-Options"))
			assert.Equal(t, "no-store", h.Get("Cache-Control"))
			assert.Equal(t, "noindex, nofollow", h.Get("X-Robots-Tag"))
			assert.Equal(t, "bytes", h.Get("Accept-Ranges"))
			assert.Empty(t, h.Get("Set-Cookie"))
		})
	}
}

func TestShareRequestLog(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		target   string
		wantPath string
		public   bool
	}{
		{name: "page", target: "/share/{id}", wantPath: "path=/share/[redacted] ", public: true},
		{name: "info", target: "/share/{id}/info", wantPath: "path=/share/[redacted]/info ", public: true},
		{name: "download on main", target: "/share/{id}/download?inline=1", wantPath: "path=/share/[redacted]/download "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			v := e.shared("a.txt", "x", nil)
			c := e.client()
			if tt.public {
				c = e.publicClient()
			}
			require.Equal(t, http.StatusOK, c.get(strings.ReplaceAll(tt.target, "{id}", v.ID)).StatusCode)
			require.Eventually(t, func() bool { return strings.Contains(e.logs.String(), tt.wantPath) }, time.Second, time.Millisecond)
			logs := e.logs.String()
			assert.NotContains(t, logs, v.ID)
			assert.NotContains(t, logs, v.ID[:8])
			if tt.public {
				assert.Contains(t, logs, "public=true")
			}
		})
	}
}

func TestCountsAsDownload(t *testing.T) {
	t.Parallel()
	mod := time.Date(2025, 6, 1, 12, 0, 0, 500, time.UTC)
	tests := []struct {
		name    string
		rng     string
		ifRange string
		want    bool
	}{
		{name: "no range", want: true},
		{name: "from zero", rng: "bytes=0-", want: true},
		{name: "from zero bounded", rng: "bytes=0-99", want: true},
		{name: "resume", rng: "bytes=100-"},
		{name: "resume bounded", rng: "bytes=100-199"},
		{name: "resume with spaces", rng: "bytes= 100 - 199 "},
		{name: "suffix", rng: "bytes=-100", want: true},
		{name: "multiple", rng: "bytes=100-199,300-", want: true},
		{name: "other unit", rng: "items=100-", want: true},
		{name: "garbage", rng: "bytes=abc-", want: true},
		{name: "inverted", rng: "bytes=200-100", want: true},
		{name: "negative", rng: "bytes=--5", want: true},
		{name: "no dash", rng: "bytes=100", want: true},
		{name: "matching if-range date", rng: "bytes=100-", ifRange: mod.Format(http.TimeFormat)},
		{name: "other if-range date", rng: "bytes=100-", ifRange: mod.Add(time.Second).Format(http.TimeFormat), want: true},
		{name: "if-range etag", rng: "bytes=100-", ifRange: `"abc"`, want: true},
		{name: "if-range weak etag", rng: "bytes=100-", ifRange: `W/"abc"`, want: true},
		{name: "if-range garbage", rng: "bytes=100-", ifRange: "yesterday", want: true},
		{name: "if-range without resume", ifRange: `"abc"`, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.rng != "" {
				r.Header.Set("Range", tt.rng)
			}
			if tt.ifRange != "" {
				r.Header.Set("If-Range", tt.ifRange)
			}
			assert.Equal(t, tt.want, server.CountsAsDownload(r, mod))
		})
	}
}

func TestRangeStart(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		header string
		want   int64
		wantOK bool
	}{
		{name: "open", header: "bytes=5-", want: 5, wantOK: true},
		{name: "bounded", header: "bytes=5-10", want: 5, wantOK: true},
		{name: "zero", header: "bytes=0-", want: 0, wantOK: true},
		{name: "single byte", header: "bytes=7-7", want: 7, wantOK: true},
		{name: "suffix", header: "bytes=-5"},
		{name: "multiple", header: "bytes=0-1,5-"},
		{name: "no prefix", header: "5-"},
		{name: "overflow", header: "bytes=99999999999999999999-"},
		{name: "bad end", header: "bytes=5-x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := server.RangeStart(tt.header)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestIfRangeMatches(t *testing.T) {
	t.Parallel()
	mod := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		ir   string
		mod  time.Time
		want bool
	}{
		{name: "same second", ir: mod.Format(http.TimeFormat), mod: mod.Add(999 * time.Millisecond), want: true},
		{name: "other second", ir: mod.Format(http.TimeFormat), mod: mod.Add(time.Second)},
		{name: "zero mod time", ir: time.Time{}.Format(http.TimeFormat), mod: time.Time{}},
		{name: "unix epoch", ir: time.Unix(0, 0).UTC().Format(http.TimeFormat), mod: time.Unix(0, 0)},
		{name: "etag", ir: `"x"`, mod: mod},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, server.IfRangeMatches(tt.ir, tt.mod))
		})
	}
}

func TestRedactPath(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "page", in: "/share/919108f7-52d1-4320-9bac-f847db4148a8", want: "/share/[redacted]"},
		{name: "action", in: "/share/919108f7-52d1-4320-9bac-f847db4148a8/download", want: "/share/[redacted]/download"},
		{name: "garbage id", in: "/share/whatever/x/y", want: "/share/[redacted]/x/y"},
		{name: "prefix only", in: "/share/", want: "/share/"},
		{name: "api", in: "/api/shares", want: "/api/shares"},
		{name: "asset", in: "/share.js", want: "/share.js"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, server.RedactPath(tt.in))
		})
	}
}

func TestPreviewKind(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		file string
		want string
	}{
		{name: "image", file: "a.webp", want: "image"},
		{name: "video", file: "a.mp4", want: "video"},
		{name: "audio", file: "a.flac", want: "audio"},
		{name: "pdf", file: "a.PDF", want: "pdf"},
		{name: "text", file: "main.go", want: "text"},
		{name: "readme", file: "README", want: "text"},
		{name: "svg as text", file: "a.svg", want: "text"},
		{name: "binary", file: "a.exe"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, server.PreviewKind(tt.file))
		})
	}
}

func TestShareUnlockStateStoreDown(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// unlockFirst unlocks the share before the store goes down.
		unlockFirst bool
		wantUnlock  int
	}{
		{name: "unlock fails with 503", wantUnlock: http.StatusServiceUnavailable},
		{name: "an earlier unlock does not open the share", unlockFirst: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st := &downState{}
			e := newEnvWithOptions(t, []server.Option{server.WithState(st)})
			v := e.shared("a.txt", "secret-data", map[string]any{"password": sharePassword})
			c := e.publicClient()
			if tt.unlockFirst {
				require.Equal(t, http.StatusNoContent, c.unlock(v.ID, sharePassword).StatusCode)
				require.Equal(t, http.StatusOK, c.get("/share/"+v.ID+"/download").StatusCode)
			}
			st.down.Store(true)
			if tt.wantUnlock != 0 {
				resp := c.unlock(v.ID, sharePassword)
				assert.Equal(t, tt.wantUnlock, resp.StatusCode)
				assert.Nil(t, shareCookie(resp))
			}
			assert.NotEqual(t, http.StatusOK, c.get("/share/"+v.ID+"/download").StatusCode)
			st.down.Store(false)
			if tt.unlockFirst {
				assert.Equal(t, http.StatusOK, c.get("/share/"+v.ID+"/download").StatusCode)
			}
		})
	}
}
