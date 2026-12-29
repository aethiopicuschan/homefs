package server_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/storage"
)

func TestNewDefaults(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		opts []server.Option
	}{
		{name: "no options"},
		{name: "nil options", opts: []server.Option{server.WithLogger(nil), server.WithClock(nil), server.WithStatic(nil), server.WithShares(nil)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, err := storage.Open(t.TempDir())
			assert.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			cfg := &config.Config{SessionTTL: config.Duration{Duration: config.DefaultSessionTTL}}
			h := server.New(cfg, map[string]*storage.Storage{"alice": st}, tt.opts...)
			assert.NotNil(t, h)
		})
	}
}

func TestSecurityHeaders(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		method     string
		target     string
		login      bool
		wantStatus int
		wantCSP    string
		wantCache  string
		noCSRF     bool
	}{
		{name: "index", method: http.MethodGet, target: "/", wantStatus: http.StatusOK, wantCSP: "default-src 'self'", wantCache: "no-cache"},
		{name: "static asset", method: http.MethodGet, target: "/app.js", wantStatus: http.StatusOK, wantCSP: "default-src 'self'", wantCache: "no-cache"},
		{name: "static not found", method: http.MethodGet, target: "/nope.js", wantStatus: http.StatusNotFound, wantCSP: "default-src 'self'"},
		{name: "api unauthorized", method: http.MethodGet, target: "/api/me", wantStatus: http.StatusUnauthorized, wantCSP: "default-src 'self'", wantCache: "no-store"},
		{name: "api json", method: http.MethodGet, target: "/api/list", login: true, wantStatus: http.StatusOK, wantCSP: "default-src 'self'", wantCache: "no-store"},
		{name: "download", method: http.MethodGet, target: "/api/download?path=a.txt", login: true, wantStatus: http.StatusOK, wantCSP: "sandbox; default-src 'none'", wantCache: "private, no-cache"},
		{name: "csrf rejection", method: http.MethodPost, target: "/api/logout", noCSRF: true, wantStatus: http.StatusForbidden, wantCSP: "default-src 'self'", wantCache: "no-store"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("a.txt", "hello")
			c := e.client()
			if tt.login {
				c = e.writer()
			}
			headers := map[string]string{}
			if tt.noCSRF {
				headers[server.CSRFHeader] = ""
			}
			resp := c.do(tt.method, tt.target, nil, headers)
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
			assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
			assert.Equal(t, "no-referrer", resp.Header.Get("Referrer-Policy"))
			assert.Equal(t, "DENY", resp.Header.Get("X-Frame-Options"))
			assert.True(t, strings.HasPrefix(resp.Header.Get("Content-Security-Policy"), tt.wantCSP), resp.Header.Get("Content-Security-Policy"))
			if tt.wantCache != "" {
				assert.Equal(t, tt.wantCache, resp.Header.Get("Cache-Control"))
			}
		})
	}
}

func TestUICSP(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		target string
	}{
		{name: "root", target: "/"},
		{name: "index", target: "/index.html"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			resp := e.client().get(tt.target)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t,
				"default-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
				resp.Header.Get("Content-Security-Policy"))
		})
	}
}

func TestCSRFHeader(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		method     string
		target     string
		header     string
		wantStatus int
	}{
		{name: "login without header", method: http.MethodPost, target: "/api/login", header: "", wantStatus: http.StatusForbidden},
		{name: "login with wrong value", method: http.MethodPost, target: "/api/login", header: "0", wantStatus: http.StatusForbidden},
		{name: "logout without header", method: http.MethodPost, target: "/api/logout", header: "", wantStatus: http.StatusForbidden},
		{name: "mkdir without header", method: http.MethodPost, target: "/api/mkdir", header: "", wantStatus: http.StatusForbidden},
		{name: "upload without header", method: http.MethodPost, target: "/api/upload?path=", header: "", wantStatus: http.StatusForbidden},
		{name: "delete without header", method: http.MethodPost, target: "/api/delete", header: "", wantStatus: http.StatusForbidden},
		{name: "move without header", method: http.MethodPost, target: "/api/move", header: "", wantStatus: http.StatusForbidden},
		{name: "unknown post without header", method: http.MethodPost, target: "/api/unknown", header: "", wantStatus: http.StatusForbidden},
		{name: "get without header is allowed", method: http.MethodGet, target: "/api/list", header: "", wantStatus: http.StatusOK},
		{name: "download without header is allowed", method: http.MethodGet, target: "/api/download?path=a.txt", header: "", wantStatus: http.StatusOK},
		{name: "mkdir with header", method: http.MethodPost, target: "/api/mkdir", header: "1", wantStatus: http.StatusCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("a.txt", "hello")
			c := e.writer()
			resp := c.do(tt.method, tt.target, strings.NewReader(`{"path":"new"}`), map[string]string{
				server.CSRFHeader: tt.header,
				"Content-Type":    "application/json",
			})
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantStatus == http.StatusForbidden {
				assert.Contains(t, resp.errorMessage(), server.CSRFHeader)
				_, err := e.read("new")
				assert.Error(t, err, "no directory must be created")
			}
		})
	}
}

func TestRouting(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		method     string
		target     string
		login      bool
		wantStatus int
		wantJSON   bool
	}{
		{name: "unknown api path", method: http.MethodGet, target: "/api/nope", login: true, wantStatus: http.StatusNotFound, wantJSON: true},
		{name: "unknown api path without login", method: http.MethodGet, target: "/api/nope", wantStatus: http.StatusNotFound, wantJSON: true},
		{name: "wrong method on list", method: http.MethodPost, target: "/api/list", login: true, wantStatus: http.StatusMethodNotAllowed},
		{name: "get on post-only endpoint", method: http.MethodGet, target: "/api/login", wantStatus: http.StatusNotFound, wantJSON: true},
		{name: "wrong method on static", method: http.MethodPost, target: "/", wantStatus: http.StatusMethodNotAllowed},
		{name: "head on index", method: http.MethodHead, target: "/", wantStatus: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			c := e.client()
			if tt.login {
				c = e.writer()
			}
			resp := c.do(tt.method, tt.target, nil, nil)
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
			if tt.wantJSON {
				assert.Equal(t, "application/json; charset=utf-8", resp.Header.Get("Content-Type"))
				assert.NotEmpty(t, resp.errorMessage())
			}
		})
	}
}

func TestRequestLog(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		target string
		want   []string
	}{
		{name: "static", target: "/app.js", want: []string{"msg=request", "method=GET", "path=/app.js", "status=200", "remote=127.0.0.1"}},
		{name: "not found", target: "/missing", want: []string{"path=/missing", "status=404"}},
		{name: "query string is not logged", target: "/api/list?path=secret-name", want: []string{"path=/api/list", "status=401"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.client().get(tt.target)
			e.srv.Close() // waits for handlers, and thus their log lines, to finish
			logs := e.logs.String()
			for _, w := range tt.want {
				assert.Contains(t, logs, w)
			}
			assert.NotContains(t, logs, "secret-name")
		})
	}
}
