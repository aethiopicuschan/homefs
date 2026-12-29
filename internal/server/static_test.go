package server_test

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/web"
)

func TestStatic(t *testing.T) {
	t.Parallel()
	index, err := fs.ReadFile(web.FS(), "index.html")
	require.NoError(t, err)
	tests := []struct {
		name       string
		target     string
		wantStatus int
		wantType   string
		wantBody   string
	}{
		{name: "root serves index", target: "/", wantStatus: http.StatusOK, wantType: "text/html; charset=utf-8", wantBody: string(index)},
		{name: "index by name", target: "/index.html", wantStatus: http.StatusOK, wantType: "text/html; charset=utf-8", wantBody: string(index)},
		{name: "script", target: "/app.js", wantStatus: http.StatusOK, wantType: "text/javascript; charset=utf-8"},
		{name: "module", target: "/api.js", wantStatus: http.StatusOK, wantType: "text/javascript; charset=utf-8"},
		{name: "style", target: "/style.css", wantStatus: http.StatusOK, wantType: "text/css; charset=utf-8"},
		{name: "icon", target: "/favicon.svg", wantStatus: http.StatusOK, wantType: "image/svg+xml"},
		{name: "missing", target: "/missing.js", wantStatus: http.StatusNotFound},
		{name: "traversal", target: "/../go.mod", wantStatus: http.StatusNotFound},
		{name: "directory", target: "/static/", wantStatus: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			resp := e.client().get(tt.target)
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
			if tt.wantStatus != http.StatusOK {
				return
			}
			assert.Equal(t, tt.wantType, resp.Header.Get("Content-Type"))
			assert.Equal(t, "no-cache", resp.Header.Get("Cache-Control"))
			assert.NotEmpty(t, resp.Header.Get("ETag"))
			assert.NotEmpty(t, resp.body)
			if tt.wantBody != "" {
				assert.Equal(t, tt.wantBody, string(resp.body))
			}
		})
	}
}

func TestStaticETag(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		ifNoneHdr  func(etag string) string
		wantStatus int
	}{
		{name: "matching etag", ifNoneHdr: func(etag string) string { return etag }, wantStatus: http.StatusNotModified},
		{name: "other etag", ifNoneHdr: func(string) string { return `"other"` }, wantStatus: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			c := e.client()
			first := c.get("/app.js")
			etag := first.Header.Get("ETag")
			require.NotEmpty(t, etag)
			resp := c.do(http.MethodGet, "/app.js", nil, map[string]string{"If-None-Match": tt.ifNoneHdr(etag)})
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
		})
	}
}

func TestWithStatic(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"index.html":   {Data: []byte("<!doctype html><title>x</title>")},
		"sub/data.bin": {Data: []byte{0, 1, 2, 3}},
		"sub/file.txt": {Data: []byte("plain text")},
	}
	tests := []struct {
		name     string
		target   string
		wantType string
	}{
		{name: "index", target: "/", wantType: "text/html; charset=utf-8"},
		{name: "nested", target: "/sub/file.txt", wantType: "text/plain; charset=utf-8"},
		{name: "binary", target: "/sub/data.bin", wantType: "application/octet-stream"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &config.Config{SessionTTL: config.Duration{Duration: config.DefaultSessionTTL}}
			h := server.New(cfg, nil, server.WithStatic(fsys), server.WithLogger(discardLogger()))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.target, nil))
			assert.Equal(t, http.StatusOK, rec.Code)
			assert.True(t, strings.HasPrefix(rec.Header().Get("Content-Type"), strings.Split(tt.wantType, ";")[0]), rec.Header().Get("Content-Type"))
		})
	}
}
