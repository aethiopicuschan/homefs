package server_test

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/storage"
	"github.com/aethiopicuschan/homefs/internal/update"
	"github.com/aethiopicuschan/homefs/internal/userdb"
)

func sessionCookie(resp *response) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == server.SessionCookie {
			return c
		}
	}
	return nil
}

func TestLogin(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		username   string
		password   string
		wantStatus int
	}{
		{name: "writer", username: writerName, password: writerPass, wantStatus: http.StatusNoContent},
		{name: "reader", username: readerName, password: readerPass, wantStatus: http.StatusNoContent},
		{name: "wrong password", username: writerName, password: "wrong", wantStatus: http.StatusUnauthorized},
		{name: "other user's password", username: writerName, password: readerPass, wantStatus: http.StatusUnauthorized},
		{name: "unknown user", username: "mallory", password: writerPass, wantStatus: http.StatusUnauthorized},
		{name: "empty credentials", username: "", password: "", wantStatus: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			c := e.client()
			resp := c.postJSON("/api/login", map[string]string{"username": tt.username, "password": tt.password})
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
			cookie := sessionCookie(resp)
			if tt.wantStatus != http.StatusNoContent {
				assert.Nil(t, cookie)
				assert.Equal(t, "invalid username or password", resp.errorMessage())
				assert.Equal(t, http.StatusUnauthorized, c.get("/api/me").StatusCode)
				return
			}
			require.NotNil(t, cookie)
			assert.True(t, cookie.HttpOnly)
			assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
			assert.Equal(t, "/", cookie.Path)
			assert.Equal(t, int(time.Hour.Seconds()), cookie.MaxAge)
			assert.False(t, cookie.Secure)
			assert.Len(t, cookie.Value, 43)

			me := c.get("/api/me")
			assert.Equal(t, http.StatusOK, me.StatusCode)
			var got struct {
				Username      string `json:"username"`
				ReadOnly      bool   `json:"readOnly"`
				MaxUploadSize *int64 `json:"maxUploadSize"`
			}
			require.NoError(t, me.json(&got))
			assert.Equal(t, tt.username, got.Username)
			assert.Equal(t, tt.username == readerName, got.ReadOnly)
			if assert.NotNil(t, got.MaxUploadSize) {
				assert.Zero(t, *got.MaxUploadSize)
			}
		})
	}
}

func TestLoginBadRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		ctype      string
		body       string
		wantStatus int
	}{
		{name: "not json", ctype: "text/plain", body: "x", wantStatus: http.StatusUnsupportedMediaType},
		{name: "malformed", ctype: "application/json", body: "{", wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			resp := e.client().do(http.MethodPost, "/api/login", stringReader(tt.body), map[string]string{"Content-Type": tt.ctype})
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
		})
	}
}

func TestSecureCookie(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		trustProxy bool
		proto      string
		want       bool
	}{
		{name: "plain http", want: false},
		{name: "forwarded https without trust", proto: "https", want: false},
		{name: "forwarded https with trust", trustProxy: true, proto: "https", want: true},
		{name: "forwarded https uppercase", trustProxy: true, proto: "HTTPS", want: true},
		{name: "forwarded http with trust", trustProxy: true, proto: "http", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(c *config.Config) { c.TrustProxy = tt.trustProxy })
			c := e.client()
			c.headers["X-Forwarded-Proto"] = tt.proto
			resp := c.postJSON("/api/login", map[string]string{"username": writerName, "password": writerPass})
			require.Equal(t, http.StatusNoContent, resp.StatusCode)
			cookie := sessionCookie(resp)
			require.NotNil(t, cookie)
			assert.Equal(t, tt.want, cookie.Secure)

			out := c.do(http.MethodPost, "/api/logout", nil, nil)
			cookie = sessionCookie(out)
			require.NotNil(t, cookie)
			assert.Equal(t, tt.want, cookie.Secure)
			assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
		})
	}
}

func TestSecureCookieTLS(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
	}{
		{name: "direct tls"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.srv.Close()
			srv := newTLSServer(t, e)
			req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/login",
				stringReader(`{"username":"`+writerName+`","password":"`+writerPass+`"}`))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(server.CSRFHeader, "1")
			resp, err := srv.Client().Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, http.StatusNoContent, resp.StatusCode, tt.name)
			var secure bool
			for _, c := range resp.Cookies() {
				if c.Name == server.SessionCookie {
					secure = c.Secure
				}
			}
			assert.True(t, secure)
		})
	}
}

func TestLoginRateLimit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		run  func(t *testing.T, e *testEnv)
	}{
		{
			name: "per ip limit blocks even correct password",
			run: func(t *testing.T, e *testEnv) {
				c := e.client()
				for i := range server.LoginMaxFailures {
					resp := c.postJSON("/api/login", map[string]string{"username": "user" + strconv.Itoa(i), "password": "x"})
					assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
				}
				resp := c.postJSON("/api/login", map[string]string{"username": writerName, "password": writerPass})
				assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
				assert.Equal(t, strconv.Itoa(int(server.LoginWindow.Seconds())), resp.Header.Get("Retry-After"))
				assert.NotEmpty(t, resp.errorMessage())
				assert.Nil(t, sessionCookie(resp))

				e.clock.Advance(server.LoginWindow)
				resp = c.postJSON("/api/login", map[string]string{"username": writerName, "password": writerPass})
				assert.Equal(t, http.StatusNoContent, resp.StatusCode)
			},
		},
		{
			name: "per user and address limit",
			run: func(t *testing.T, e *testEnv) {
				c := e.client()
				c.headers["X-Forwarded-For"] = "192.0.2.1"
				for range server.LoginMaxFailures - 1 {
					resp := c.postJSON("/api/login", map[string]string{"username": writerName, "password": "wrong"})
					assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
				}
				// The pair is still allowed one more attempt.
				resp := c.postJSON("/api/login", map[string]string{"username": writerName, "password": writerPass})
				assert.Equal(t, http.StatusNoContent, resp.StatusCode)
			},
		},
		{
			name: "failures from other addresses do not lock a user out",
			run: func(t *testing.T, e *testEnv) {
				c := e.client()
				for i := range server.LoginMaxFailures * 2 {
					c.headers["X-Forwarded-For"] = "192.0.2." + strconv.Itoa(i+1)
					resp := c.postJSON("/api/login", map[string]string{"username": writerName, "password": "wrong"})
					assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
				}
				c.headers["X-Forwarded-For"] = "198.51.100.1"
				resp := c.postJSON("/api/login", map[string]string{"username": writerName, "password": writerPass})
				assert.Equal(t, http.StatusNoContent, resp.StatusCode)
			},
		},
		{
			name: "rightmost forwarded address identifies the client",
			run: func(t *testing.T, e *testEnv) {
				c := e.client()
				// The client forges the leftmost entries; the proxy appends
				// the real address 192.0.2.1.
				for i := range server.LoginMaxFailures {
					c.headers["X-Forwarded-For"] = "203.0.113." + strconv.Itoa(i+1) + ", 192.0.2.1"
					c.postJSON("/api/login", map[string]string{"username": "user" + strconv.Itoa(i), "password": "x"})
				}
				resp := c.postJSON("/api/login", map[string]string{"username": writerName, "password": writerPass})
				assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
				c.headers["X-Forwarded-For"] = "192.0.2.1, 192.0.2.2"
				resp = c.postJSON("/api/login", map[string]string{"username": writerName, "password": writerPass})
				assert.Equal(t, http.StatusNoContent, resp.StatusCode)
				assert.Contains(t, e.logs.String(), "remote=192.0.2.2")
				assert.NotContains(t, e.logs.String(), "remote=203.0.113.")
			},
		},
		{
			name: "invalid rightmost entry falls back to remote address",
			run: func(t *testing.T, e *testEnv) {
				c := e.client()
				c.headers["X-Forwarded-For"] = "192.0.2.1, garbage"
				resp := c.postJSON("/api/login", map[string]string{"username": "nobody", "password": "x"})
				assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
				assert.Contains(t, e.logs.String(), "remote=127.0.0.1")
				assert.NotContains(t, e.logs.String(), "remote=192.0.2.1")
			},
		},
		{
			name: "successful login resets pair failures",
			run: func(t *testing.T, e *testEnv) {
				c := e.client()
				c.headers["X-Forwarded-For"] = "198.51.100.1"
				for range server.LoginMaxFailures - 1 {
					c.postJSON("/api/login", map[string]string{"username": writerName, "password": "wrong"})
				}
				assert.Equal(t, http.StatusNoContent, c.postJSON("/api/login", map[string]string{"username": writerName, "password": writerPass}).StatusCode)
				// The per-IP limiter still remembers 4 failures; use a fresh
				// address for the pair test.
				c.headers["X-Forwarded-For"] = "198.51.100.2"
				for range server.LoginMaxFailures - 1 {
					c.postJSON("/api/login", map[string]string{"username": writerName, "password": "wrong"})
				}
				assert.Equal(t, http.StatusNoContent, c.postJSON("/api/login", map[string]string{"username": writerName, "password": writerPass}).StatusCode)
			},
		},
		{
			name: "overlong user name is rejected without being logged",
			run: func(t *testing.T, e *testEnv) {
				c := e.client()
				long := strings.Repeat("x", config.MaxUserNameLength+1)
				resp := c.postJSON("/api/login", map[string]string{"username": long, "password": "x"})
				assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
				assert.NotContains(t, e.logs.String(), long)
				assert.Contains(t, e.logs.String(), "user_length=256")
			},
		},
		{
			name: "oversized login body is rejected",
			run: func(t *testing.T, e *testEnv) {
				c := e.client()
				resp := c.postJSON("/api/login", map[string]string{"username": strings.Repeat("x", 8<<10), "password": "x"})
				assert.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
			},
		},
		{
			name: "concurrent attempts cannot exceed the limit",
			run: func(t *testing.T, e *testEnv) {
				var wg sync.WaitGroup
				var mu sync.Mutex
				counts := map[int]int{}
				for i := range 40 {
					wg.Go(func() {
						c := e.client()
						c.headers["X-Forwarded-For"] = "192.0.2.1"
						resp := c.postJSON("/api/login", map[string]string{"username": writerName, "password": "wrong" + strconv.Itoa(i)})
						mu.Lock()
						counts[resp.StatusCode]++
						mu.Unlock()
					})
				}
				wg.Wait()
				assert.Equal(t, server.LoginMaxFailures, counts[http.StatusUnauthorized])
				assert.Equal(t, 40-server.LoginMaxFailures, counts[http.StatusTooManyRequests])
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(c *config.Config) { c.TrustProxy = true })
			tt.run(t, e)
		})
	}
}

func TestForwardedForIgnoredWithoutTrust(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		xff  []string
	}{
		{name: "spoofed addresses share the limit", xff: []string{"192.0.2.1", "192.0.2.2", "192.0.2.3", "192.0.2.4", "192.0.2.5"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			c := e.client()
			for i, ip := range tt.xff {
				c.headers["X-Forwarded-For"] = ip
				c.postJSON("/api/login", map[string]string{"username": "user" + strconv.Itoa(i), "password": "x"})
			}
			c.headers["X-Forwarded-For"] = "198.51.100.1"
			resp := c.postJSON("/api/login", map[string]string{"username": writerName, "password": writerPass})
			assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
			e.srv.Close()
			assert.NotContains(t, e.logs.String(), "remote=198.51.100.1")
		})
	}
}

func TestSessionLifecycle(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		run  func(t *testing.T, e *testEnv)
	}{
		{
			name: "logout invalidates session",
			run: func(t *testing.T, e *testEnv) {
				c := e.writer()
				// Keep a copy of the cookie to replay after logout.
				u := mustURL(t, e.srv.URL)
				cookies := c.hc.Jar.Cookies(u)
				require.Len(t, cookies, 1)
				resp := c.do(http.MethodPost, "/api/logout", nil, nil)
				assert.Equal(t, http.StatusNoContent, resp.StatusCode)
				cookie := sessionCookie(resp)
				require.NotNil(t, cookie)
				assert.Equal(t, -1, cookie.MaxAge)
				assert.Equal(t, http.StatusUnauthorized, c.get("/api/me").StatusCode)

				replay := e.client()
				replay.hc.Jar.SetCookies(u, cookies)
				assert.Equal(t, http.StatusUnauthorized, replay.get("/api/me").StatusCode)
			},
		},
		{
			name: "logout without session",
			run: func(t *testing.T, e *testEnv) {
				resp := e.client().do(http.MethodPost, "/api/logout", nil, nil)
				assert.Equal(t, http.StatusNoContent, resp.StatusCode)
			},
		},
		{
			name: "session expires",
			run: func(t *testing.T, e *testEnv) {
				c := e.writer()
				e.clock.Advance(time.Hour - time.Second)
				assert.Equal(t, http.StatusOK, c.get("/api/me").StatusCode)
				e.clock.Advance(time.Second)
				resp := c.get("/api/me")
				assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
				assert.Equal(t, "session expired", resp.errorMessage())
			},
		},
		{
			name: "forged cookie",
			run: func(t *testing.T, e *testEnv) {
				c := e.client()
				c.hc.Jar.SetCookies(mustURL(t, e.srv.URL), []*http.Cookie{{Name: server.SessionCookie, Value: "forged"}})
				assert.Equal(t, http.StatusUnauthorized, c.get("/api/me").StatusCode)
			},
		},
		{
			name: "sessions are independent",
			run: func(t *testing.T, e *testEnv) {
				a := e.writer()
				b := e.writer()
				a.do(http.MethodPost, "/api/logout", nil, nil)
				assert.Equal(t, http.StatusUnauthorized, a.get("/api/me").StatusCode)
				assert.Equal(t, http.StatusOK, b.get("/api/me").StatusCode)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t, newEnv(t))
		})
	}
}

func TestRemovedUserSession(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
	}{
		{name: "user removed from the users file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			c := e.writer()
			// Drop the writer.
			require.NoError(t, os.WriteFile(e.users.Path(), userdb.Format(e.cfg.Users[1:]), 0o600))
			resp := c.get("/api/me")
			assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, tt.name)
		})
	}
}

func TestAuthRequired(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		method string
		target string
	}{
		{name: "me", method: http.MethodGet, target: "/api/me"},
		{name: "list", method: http.MethodGet, target: "/api/list?path="},
		{name: "search", method: http.MethodGet, target: "/api/search?q=a"},
		{name: "download", method: http.MethodGet, target: "/api/download?path=a.txt"},
		{name: "usage", method: http.MethodGet, target: "/api/usage"},
		{name: "upload", method: http.MethodPost, target: "/api/upload?path="},
		{name: "mkdir", method: http.MethodPost, target: "/api/mkdir"},
		{name: "move", method: http.MethodPost, target: "/api/move"},
		{name: "delete", method: http.MethodPost, target: "/api/delete"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("a.txt", "secret")
			resp := e.client().do(tt.method, tt.target, stringReader(`{"path":"x","paths":["a.txt"]}`), map[string]string{"Content-Type": "application/json"})
			assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
			assert.Equal(t, "not logged in", resp.errorMessage())
			got, err := e.read("a.txt")
			assert.NoError(t, err)
			assert.Equal(t, "secret", got)
		})
	}
}

func TestReadOnlyUser(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		method     string
		target     string
		body       string
		ctype      string
		wantStatus int
	}{
		{name: "list allowed", method: http.MethodGet, target: "/api/list", wantStatus: http.StatusOK},
		{name: "search allowed", method: http.MethodGet, target: "/api/search?q=a", wantStatus: http.StatusOK},
		{name: "download allowed", method: http.MethodGet, target: "/api/download?path=a.txt", wantStatus: http.StatusOK},
		{name: "upload forbidden", method: http.MethodPost, target: "/api/upload?path=", body: "--x--", ctype: "multipart/form-data; boundary=x", wantStatus: http.StatusForbidden},
		{name: "mkdir forbidden", method: http.MethodPost, target: "/api/mkdir", body: `{"path":"new"}`, ctype: "application/json", wantStatus: http.StatusForbidden},
		{name: "move forbidden", method: http.MethodPost, target: "/api/move", body: `{"from":"a.txt","to":"b.txt"}`, ctype: "application/json", wantStatus: http.StatusForbidden},
		{name: "delete forbidden", method: http.MethodPost, target: "/api/delete", body: `{"paths":["a.txt"]}`, ctype: "application/json", wantStatus: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("a.txt", "a")
			resp := e.reader().do(tt.method, tt.target, stringReader(tt.body), map[string]string{"Content-Type": tt.ctype})
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
			got, err := e.read("a.txt")
			assert.NoError(t, err)
			assert.Equal(t, "a", got)
			_, err = e.read("new")
			assert.Error(t, err)
		})
	}
}

// Users of the home isolation tests. alice (the writer) and bob have homes of
// their own; carol shares alice's home with write access and dave shares it
// read-only.
const (
	ownerName  = "bob"
	sharerName = "carol"
	viewerName = "dave"
)

// homesEnv starts a server with the users above. alice's home contains
// symbolic links pointing into bob's home.
func homesEnv(t *testing.T) *testEnv {
	t.Helper()
	e := newEnv(t, func(c *config.Config) {
		c.Users = []config.User{
			{Name: writerName, PasswordHash: hashes()[writerPass]},
			{Name: ownerName, PasswordHash: hashes()[readerPass]},
			{Name: sharerName, PasswordHash: hashes()[readerPass], Home: writerName},
			{Name: viewerName, PasswordHash: hashes()[readerPass], ReadOnly: true, Home: writerName},
		}
	})
	require.Len(t, e.homes, 2)
	e.writeData("alice/a.txt", "alice-data")
	e.writeData("alice/docs/b.txt", "alice-docs")
	e.writeData("bob/bob.txt", "bob-secret")
	e.writeData("bob/dir/inner.txt", "bob-inner")
	for name, target := range map[string]string{
		"to-bob":      "../bob",
		"to-bob-file": "../bob/bob.txt",
		"to-bob-abs":  filepath.Join(e.dataDir, "bob"),
		"to-data":     "..",
	} {
		require.NoError(t, os.Symlink(target, filepath.Join(e.dataDir, "alice", name)))
	}
	return e
}

// bobFiles returns every file below bob's home with its content.
func bobFiles(t *testing.T, e *testEnv) map[string]string {
	t.Helper()
	files := map[string]string{}
	root := filepath.Join(e.dataDir, "bob")
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		files[filepath.ToSlash(rel)] = string(b)
		return err
	}))
	return files
}

func TestHomeIsolation(t *testing.T) {
	t.Parallel()
	upload := func(dir, relPath string) func(c *client) *response {
		return func(c *client) *response {
			parts := []part{{field: "file", filename: "x.txt", content: "evil"}}
			if relPath != "" {
				parts = append([]part{{field: "path", content: relPath}}, parts...)
			}
			return c.upload("/api/upload?path="+url.QueryEscape(dir), parts...)
		}
	}
	get := func(target string) func(c *client) *response {
		return func(c *client) *response { return c.get(target) }
	}
	post := func(target string, body any) func(c *client) *response {
		return func(c *client) *response { return c.postJSON(target, body) }
	}
	tests := []struct {
		name       string
		req        func(c *client) *response
		wantStatus int
	}{
		{name: "list parent", req: get("/api/list?path=" + url.QueryEscape("../bob")), wantStatus: http.StatusBadRequest},
		{name: "list through symlink", req: get("/api/list?path=to-bob"), wantStatus: http.StatusBadRequest},
		{name: "list through absolute symlink", req: get("/api/list?path=to-bob-abs"), wantStatus: http.StatusBadRequest},
		{name: "list data dir through symlink", req: get("/api/list?path=to-data"), wantStatus: http.StatusBadRequest},
		{name: "stat parent", req: get("/api/stat?path=" + url.QueryEscape("../bob/bob.txt")), wantStatus: http.StatusBadRequest},
		{name: "download parent", req: get("/api/download?path=" + url.QueryEscape("../bob/bob.txt")), wantStatus: http.StatusBadRequest},
		{name: "download absolute", req: get("/api/download?path=" + url.QueryEscape("/../bob/bob.txt")), wantStatus: http.StatusBadRequest},
		{name: "download through symlink", req: get("/api/download?path=" + url.QueryEscape("to-bob/bob.txt")), wantStatus: http.StatusBadRequest},
		{name: "download file symlink", req: get("/api/download?path=to-bob-file"), wantStatus: http.StatusBadRequest},
		{name: "zip parent", req: get("/api/download?path=" + url.QueryEscape("../bob")), wantStatus: http.StatusBadRequest},
		{name: "zip through symlink", req: get("/api/download?path=to-bob"), wantStatus: http.StatusBadRequest},
		{name: "search parent", req: get("/api/search?q=bob&path=" + url.QueryEscape("../bob")), wantStatus: http.StatusBadRequest},
		{name: "search through symlink", req: get("/api/search?q=bob&path=to-bob"), wantStatus: http.StatusBadRequest},
		{name: "upload into parent", req: upload("../bob", ""), wantStatus: http.StatusBadRequest},
		{name: "upload relative path into parent", req: upload("", "../bob/x.txt"), wantStatus: http.StatusBadRequest},
		{name: "upload through symlink", req: upload("to-bob", ""), wantStatus: http.StatusBadRequest},
		{name: "upload relative path through symlink", req: upload("", "to-bob/x.txt"), wantStatus: http.StatusBadRequest},
		{name: "mkdir in parent", req: post("/api/mkdir", map[string]string{"path": "../bob/new"}), wantStatus: http.StatusBadRequest},
		{name: "mkdir through symlink", req: post("/api/mkdir", map[string]string{"path": "to-bob/new"}), wantStatus: http.StatusBadRequest},
		{name: "move out to parent", req: post("/api/move", map[string]string{"from": "a.txt", "to": "../bob/a.txt"}), wantStatus: http.StatusBadRequest},
		{name: "move in from parent", req: post("/api/move", map[string]string{"from": "../bob/bob.txt", "to": "stolen.txt"}), wantStatus: http.StatusBadRequest},
		{name: "move in through symlink", req: post("/api/move", map[string]string{"from": "to-bob/bob.txt", "to": "stolen.txt"}), wantStatus: http.StatusBadRequest},
		{name: "move out through symlink", req: post("/api/move", map[string]string{"from": "a.txt", "to": "to-bob/a.txt"}), wantStatus: http.StatusBadRequest},
		{name: "delete in parent", req: post("/api/delete", map[string]any{"paths": []string{"../bob/bob.txt"}}), wantStatus: http.StatusBadRequest},
		{name: "delete through symlink", req: post("/api/delete", map[string]any{"paths": []string{"to-bob/bob.txt"}}), wantStatus: http.StatusBadRequest},
		// Removing the links themselves is allowed and leaves the targets alone.
		{name: "delete symlinks", req: post("/api/delete", map[string]any{"paths": []string{"to-bob", "to-bob-abs", "to-data"}}), wantStatus: http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := homesEnv(t)
			want := bobFiles(t, e)
			resp := tt.req(e.writer())
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			assert.NotContains(t, string(resp.body), "bob-secret")
			assert.NotContains(t, string(resp.body), "bob.txt")
			assert.Equal(t, want, bobFiles(t, e), "bob's files must not change")
			_, err := e.readData("stolen.txt")
			assert.Error(t, err)
			_, err = e.readData("alice/stolen.txt")
			assert.Error(t, err)
		})
	}
}

func TestHomeViews(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		user     string
		pass     string
		wantList []string
		// wantZip are the files of a zip of the root (below its top-level
		// "homefs/" directory), with their contents.
		wantZip map[string]string
		// wantSearch are the paths found when searching for "t".
		wantSearch []string
	}{
		{
			name:       "alice sees only her home",
			user:       writerName,
			pass:       writerPass,
			wantList:   []string{"docs", "a.txt"},
			wantZip:    map[string]string{"a.txt": "alice-data", "docs/b.txt": "alice-docs"},
			wantSearch: []string{"a.txt", "docs/b.txt"},
		},
		{
			name:       "bob sees only his home",
			user:       ownerName,
			pass:       readerPass,
			wantList:   []string{"dir", "bob.txt"},
			wantZip:    map[string]string{"bob.txt": "bob-secret", "dir/inner.txt": "bob-inner"},
			wantSearch: []string{"bob.txt", "dir/inner.txt"},
		},
		{
			name:       "carol shares alice's home",
			user:       sharerName,
			pass:       readerPass,
			wantList:   []string{"docs", "a.txt"},
			wantZip:    map[string]string{"a.txt": "alice-data", "docs/b.txt": "alice-docs"},
			wantSearch: []string{"a.txt", "docs/b.txt"},
		},
		{
			name:       "read-only dave shares alice's home",
			user:       viewerName,
			pass:       readerPass,
			wantList:   []string{"docs", "a.txt"},
			wantZip:    map[string]string{"a.txt": "alice-data", "docs/b.txt": "alice-docs"},
			wantSearch: []string{"a.txt", "docs/b.txt"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := homesEnv(t)
			c := e.loggedIn(tt.user, tt.pass)

			resp := c.get("/api/list")
			require.Equal(t, http.StatusOK, resp.StatusCode)
			var list struct {
				Entries []storage.Entry `json:"entries"`
			}
			require.NoError(t, resp.json(&list))
			var names []string
			for _, en := range list.Entries {
				names = append(names, en.Name)
			}
			// Escaping symbolic links are never listed.
			assert.Equal(t, tt.wantList, names)

			resp = c.get("/api/search?q=t")
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.NoError(t, resp.json(&list))
			var found []string
			for _, en := range list.Entries {
				if !en.IsDir {
					found = append(found, en.Path)
				}
			}
			slices.Sort(found)
			assert.Equal(t, tt.wantSearch, found)

			resp = c.get("/api/download?path=")
			require.Equal(t, http.StatusOK, resp.StatusCode)
			zr, err := zip.NewReader(bytes.NewReader(resp.body), int64(len(resp.body)))
			require.NoError(t, err)
			got := map[string]string{}
			for _, f := range zr.File {
				if strings.HasSuffix(f.Name, "/") {
					continue
				}
				rc, err := f.Open()
				require.NoError(t, err)
				b, err := io.ReadAll(rc)
				require.NoError(t, err)
				_ = rc.Close()
				got[strings.TrimPrefix(f.Name, "homefs/")] = string(b)
			}
			assert.Equal(t, tt.wantZip, got)
		})
	}
}

func TestSharedHome(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// do runs as carol, who shares alice's home with write access.
		do       func(c *client) *response
		wantCode int
		// check verifies the result as seen by alice.
		check func(t *testing.T, e *testEnv, alice *client)
	}{
		{
			name: "upload is visible to the owner",
			do: func(c *client) *response {
				return c.upload("/api/upload?path=", part{field: "file", filename: "new.txt", content: "from carol"})
			},
			wantCode: http.StatusOK,
			check: func(t *testing.T, e *testEnv, alice *client) {
				resp := alice.get("/api/download?path=new.txt")
				assert.Equal(t, http.StatusOK, resp.StatusCode)
				assert.Equal(t, "from carol", string(resp.body))
				_, err := e.readData("bob/new.txt")
				assert.Error(t, err)
			},
		},
		{
			name: "delete removes the owner's file",
			do: func(c *client) *response {
				return c.postJSON("/api/delete", map[string]any{"paths": []string{"a.txt"}})
			},
			wantCode: http.StatusNoContent,
			check: func(t *testing.T, _ *testEnv, alice *client) {
				assert.Equal(t, http.StatusNotFound, alice.get("/api/stat?path=a.txt").StatusCode)
			},
		},
		{
			name: "move is visible to the owner",
			do: func(c *client) *response {
				return c.postJSON("/api/move", map[string]string{"from": "a.txt", "to": "docs/a.txt"})
			},
			wantCode: http.StatusOK,
			check: func(t *testing.T, _ *testEnv, alice *client) {
				assert.Equal(t, http.StatusOK, alice.get("/api/stat?path=docs/a.txt").StatusCode)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := homesEnv(t)
			want := bobFiles(t, e)
			resp := tt.do(e.loggedIn(sharerName, readerPass))
			require.Equal(t, tt.wantCode, resp.StatusCode, string(resp.body))
			tt.check(t, e, e.writer())
			assert.Equal(t, want, bobFiles(t, e))
		})
	}
}

func TestSharedHomeReadOnly(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		method string
		target string
		body   string
		ctype  string
	}{
		{name: "upload", method: http.MethodPost, target: "/api/upload?path=", body: "--x--", ctype: "multipart/form-data; boundary=x"},
		{name: "mkdir", method: http.MethodPost, target: "/api/mkdir", body: `{"path":"new"}`, ctype: "application/json"},
		{name: "move", method: http.MethodPost, target: "/api/move", body: `{"from":"a.txt","to":"new"}`, ctype: "application/json"},
		{name: "delete", method: http.MethodPost, target: "/api/delete", body: `{"paths":["a.txt"]}`, ctype: "application/json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := homesEnv(t)
			c := e.loggedIn(viewerName, readerPass)
			resp := c.do(tt.method, tt.target, stringReader(tt.body), map[string]string{"Content-Type": tt.ctype})
			assert.Equal(t, http.StatusForbidden, resp.StatusCode)
			got, err := e.readData("alice/a.txt")
			assert.NoError(t, err)
			assert.Equal(t, "alice-data", got)
			_, err = e.readData("alice/new")
			assert.Error(t, err)
			// Reading the shared home is allowed.
			resp = c.get("/api/download?path=a.txt")
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, "alice-data", string(resp.body))
		})
	}
}

func TestMissingHomeStorage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		password string
		wantLog  string
	}{
		{name: "right password", password: readerPass, wantLog: "restart homefs to let the user log in"},
		{name: "wrong password", password: "wrong", wantLog: "login failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := homesEnv(t)
			// A user added after the start has no storage yet; logging in
			// must neither succeed nor fall back to another home.
			cfg := *e.cfg
			cfg.Users = append(slices.Clone(cfg.Users), config.User{Name: "eve", PasswordHash: hashes()[readerPass]})
			logs := &syncBuffer{}
			h := server.New(&cfg, e.homes, server.WithLogger(slog.New(slog.NewTextHandler(logs, nil))))
			srv := httptest.NewServer(h)
			t.Cleanup(srv.Close)
			e2 := *e
			e2.srv = srv
			c := e2.client()
			resp := c.postJSON("/api/login", map[string]string{"username": "eve", "password": tt.password})
			assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
			assert.Contains(t, logs.String(), tt.wantLog)
			assert.Equal(t, http.StatusUnauthorized, c.get("/api/me").StatusCode)
		})
	}
}

func TestMeAdmin(t *testing.T) {
	t.Parallel()
	unsupported := fmt.Errorf("%w: only Linux binaries are published (this is darwin)", update.ErrUnsupported)
	tests := []struct {
		name string
		// updater is nil for a server without WithUpdater.
		updater         *fakeUpdater
		modify          func(*config.Config)
		login           func(e *testEnv) *client
		wantAdmin       bool
		wantSelfUpdate  bool
		wantUnavailable string
	}{
		{name: "not an admin", updater: &fakeUpdater{}, login: (*testEnv).writer},
		{name: "not an admin, unsupported", updater: &fakeUpdater{supported: unsupported}, login: (*testEnv).writer},
		{name: "admin", updater: &fakeUpdater{}, modify: makeAdmin, login: (*testEnv).writer, wantAdmin: true, wantSelfUpdate: true},
		{name: "read-only admin", updater: &fakeUpdater{}, modify: makeReaderAdmin, login: (*testEnv).reader, wantAdmin: true, wantSelfUpdate: true},
		{
			name: "admin, unsupported", updater: &fakeUpdater{supported: unsupported}, modify: makeAdmin, login: (*testEnv).writer,
			wantAdmin: true, wantUnavailable: unsupported.Error(),
		},
		{
			name: "admin without updater", modify: makeAdmin, login: (*testEnv).writer,
			wantAdmin: true, wantUnavailable: "self-update is not supported: not enabled on this server",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := []server.Option{server.WithVersion("v1.2.3")}
			if tt.updater != nil {
				opts = append(opts, server.WithUpdater(tt.updater, nil))
			}
			var modify []func(*config.Config)
			if tt.modify != nil {
				modify = append(modify, tt.modify)
			}
			e := newEnvWithOptions(t, opts, modify...)
			resp := tt.login(e).get("/api/me")
			require.Equal(t, http.StatusOK, resp.StatusCode)
			var me map[string]any
			require.NoError(t, resp.json(&me))
			assert.NotContains(t, me, "version", "the version moved to /api/version")
			assert.Equal(t, tt.wantAdmin, me["admin"])
			assert.Equal(t, tt.wantSelfUpdate, me["selfUpdate"])
			assert.Equal(t, tt.wantUnavailable, me["selfUpdateUnavailable"])
			if tt.updater != nil {
				assert.Zero(t, tt.updater.updateCalls())
			}
		})
	}
}

func TestStateStoreDown(t *testing.T) {
	t.Parallel()
	login := map[string]string{"username": writerName, "password": writerPass}
	tests := []struct {
		name string
		run  func(t *testing.T, e *testEnv, st *downState)
	}{
		{
			name: "login fails with 503",
			run: func(t *testing.T, e *testEnv, st *downState) {
				st.down.Store(true)
				c := e.client()
				resp := c.postJSON("/api/login", login)
				assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
				assert.Equal(t, "session store unavailable, try again later", resp.errorMessage())
				assert.NotEmpty(t, resp.Header.Get("Retry-After"))
				assert.Nil(t, sessionCookie(resp))
				assert.Contains(t, e.logs.String(), errStateDown.Error())

				st.down.Store(false)
				assert.Equal(t, http.StatusNoContent, c.postJSON("/api/login", login).StatusCode)
			},
		},
		{
			name: "requests fail with 503 and the session survives",
			run: func(t *testing.T, e *testEnv, st *downState) {
				c := e.writer()
				st.down.Store(true)
				assert.Equal(t, http.StatusServiceUnavailable, c.get("/api/me").StatusCode)
				assert.Equal(t, http.StatusServiceUnavailable, c.get("/api/list?path=/").StatusCode)
				st.down.Store(false)
				assert.Equal(t, http.StatusOK, c.get("/api/me").StatusCode)
			},
		},
		{
			name: "logout fails with 503 and keeps the cookie",
			run: func(t *testing.T, e *testEnv, st *downState) {
				c := e.writer()
				st.down.Store(true)
				resp := c.postJSON("/api/logout", nil)
				assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
				assert.Nil(t, sessionCookie(resp))
				st.down.Store(false)
				assert.Equal(t, http.StatusOK, c.get("/api/me").StatusCode)
				assert.Equal(t, http.StatusNoContent, c.postJSON("/api/logout", nil).StatusCode)
				assert.Equal(t, http.StatusUnauthorized, c.get("/api/me").StatusCode)
			},
		},
		{
			name: "failed logins are limited by the store",
			run: func(t *testing.T, e *testEnv, _ *downState) {
				c := e.client()
				for range server.LoginMaxFailures {
					resp := c.postJSON("/api/login", map[string]string{"username": writerName, "password": "wrong"})
					assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
				}
				resp := c.postJSON("/api/login", login)
				assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
				assert.Equal(t, strconv.Itoa(int(server.LoginWindow.Seconds())), resp.Header.Get("Retry-After"))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st := &downState{}
			e := newEnvWithOptions(t, []server.Option{server.WithState(st)})
			tt.run(t, e, st)
		})
	}
}

func TestMeSessionsPersist(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		opts []server.Option
		want bool
	}{
		{name: "in memory", want: false},
		{name: "state store", opts: []server.Option{server.WithState(&downState{})}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnvWithOptions(t, tt.opts)
			var me struct {
				SessionsPersist bool `json:"sessionsPersist"`
			}
			require.NoError(t, e.writer().get("/api/me").json(&me))
			assert.Equal(t, tt.want, me.SessionsPersist)
		})
	}
}

func TestMeTrash(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		modify        func(*config.Config)
		wantEnabled   bool
		wantRetention int
	}{
		{name: "disabled"},
		{name: "enabled", modify: withTrash(14), wantEnabled: true, wantRetention: 14},
		{name: "kept until emptied", modify: withTrash(0), wantEnabled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var mods []func(*config.Config)
			if tt.modify != nil {
				mods = append(mods, tt.modify)
			}
			e := newEnv(t, mods...)
			var me struct {
				TrashEnabled       bool `json:"trashEnabled"`
				TrashRetentionDays int  `json:"trashRetentionDays"`
			}
			require.NoError(t, e.reader().get("/api/me").json(&me))
			assert.Equal(t, tt.wantEnabled, me.TrashEnabled)
			assert.Equal(t, tt.wantRetention, me.TrashRetentionDays)
		})
	}
}
