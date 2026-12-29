package server_test

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/server"
)

func TestContentDisposition(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		disposition string
		file        string
		want        string
	}{
		{name: "ascii", disposition: "attachment", file: "report.pdf", want: `attachment; filename="report.pdf"; filename*=UTF-8''report.pdf`},
		{name: "space", disposition: "inline", file: "my file.txt", want: `inline; filename="my file.txt"; filename*=UTF-8''my%20file.txt`},
		{name: "unicode", disposition: "attachment", file: "写真.jpg", want: `attachment; filename="__.jpg"; filename*=UTF-8''%E5%86%99%E7%9C%9F.jpg`},
		{name: "quotes and backslash", disposition: "attachment", file: `a"b\c.txt`, want: `attachment; filename="a_b_c.txt"; filename*=UTF-8''a%22b%5Cc.txt`},
		{name: "control characters", disposition: "attachment", file: "a\r\nb", want: `attachment; filename="a__b"; filename*=UTF-8''a%0D%0Ab`},
		{name: "special attr chars", disposition: "attachment", file: "a!#$&+-.^_`|~b;c", want: "attachment; filename=\"a!#$&+-.^_`|~b;c\"; filename*=UTF-8''a!#$&+-.^_`|~b%3Bc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, server.ContentDisposition(tt.disposition, tt.file))
		})
	}
}

func TestInlineType(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		file           string
		wantInline     string
		wantAttachment string
	}{
		{name: "png", file: "a.PNG", wantInline: "image/png", wantAttachment: "image/png"},
		{name: "jpeg", file: "a.jpeg", wantInline: "image/jpeg", wantAttachment: "image/jpeg"},
		{name: "video", file: "a.webm", wantInline: "video/webm", wantAttachment: "video/webm"},
		{name: "audio", file: "a.mp3", wantInline: "audio/mpeg", wantAttachment: "audio/mpeg"},
		{name: "pdf", file: "a.pdf", wantInline: "application/pdf", wantAttachment: "application/pdf"},
		{name: "text", file: "a.txt", wantInline: "text/plain; charset=utf-8", wantAttachment: "text/plain; charset=utf-8"},
		{name: "go source", file: "main.go", wantInline: "text/plain; charset=utf-8"},
		{name: "html as text", file: "index.html", wantInline: "text/plain; charset=utf-8", wantAttachment: "text/html; charset=utf-8"},
		{name: "svg as text", file: "logo.svg", wantInline: "text/plain; charset=utf-8", wantAttachment: "image/svg+xml"},
		{name: "readme", file: "README", wantInline: "text/plain; charset=utf-8", wantAttachment: "application/octet-stream"},
		{name: "dotfile", file: ".gitignore", wantInline: "text/plain; charset=utf-8"},
		{name: "unknown", file: "data.bin", wantInline: "", wantAttachment: "application/octet-stream"},
		{name: "no extension", file: "blob", wantInline: "", wantAttachment: "application/octet-stream"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.wantInline, server.InlineType(tt.file))
			if tt.wantAttachment != "" {
				assert.Equal(t, tt.wantAttachment, server.AttachmentType(tt.file))
			}
			assert.NotEmpty(t, server.AttachmentType(tt.file))
		})
	}
}

func TestDownloadFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		file            string
		query           string
		wantStatus      int
		wantType        string
		wantDisposition string
	}{
		{name: "attachment", file: "a.txt", query: "", wantStatus: http.StatusOK, wantType: "text/plain; charset=utf-8", wantDisposition: "attachment"},
		{name: "inline text", file: "a.txt", query: "&inline=1", wantStatus: http.StatusOK, wantType: "text/plain; charset=utf-8", wantDisposition: "inline"},
		{name: "inline image", file: "p.png", query: "&inline=1", wantStatus: http.StatusOK, wantType: "image/png", wantDisposition: "inline"},
		{name: "inline html is plain text", file: "x.html", query: "&inline=1", wantStatus: http.StatusOK, wantType: "text/plain; charset=utf-8", wantDisposition: "inline"},
		{name: "html attachment", file: "x.html", query: "", wantStatus: http.StatusOK, wantType: "text/html; charset=utf-8", wantDisposition: "attachment"},
		{name: "inline svg is plain text", file: "x.svg", query: "&inline=1", wantStatus: http.StatusOK, wantType: "text/plain; charset=utf-8", wantDisposition: "inline"},
		{name: "inline unknown is attachment", file: "x.bin", query: "&inline=1", wantStatus: http.StatusOK, wantType: "application/octet-stream", wantDisposition: "attachment"},
		{name: "inline other value ignored", file: "p.png", query: "&inline=true", wantStatus: http.StatusOK, wantType: "image/png", wantDisposition: "attachment"},
		{name: "unicode name", file: "日本語 ファイル.txt", query: "", wantStatus: http.StatusOK, wantType: "text/plain; charset=utf-8", wantDisposition: "attachment"},
		{name: "missing", file: "missing.txt", query: "", wantStatus: http.StatusNotFound},
		{name: "escape", file: "../etc/passwd", query: "", wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			content := "content of " + tt.file
			if tt.wantStatus == http.StatusOK {
				e.write(tt.file, content)
			}
			resp := e.writer().get("/api/download?path=" + url.QueryEscape(tt.file) + tt.query)
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
			if tt.wantStatus != http.StatusOK {
				assert.NotEmpty(t, resp.errorMessage())
				return
			}
			assert.Equal(t, "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; media-src 'self'",
				resp.Header.Get("Content-Security-Policy"))
			assert.Equal(t, content, string(resp.body))
			assert.Equal(t, tt.wantType, resp.Header.Get("Content-Type"))
			assert.Equal(t, server.ContentDisposition(tt.wantDisposition, filepath.Base(tt.file)), resp.Header.Get("Content-Disposition"))
			assert.Equal(t, "bytes", resp.Header.Get("Accept-Ranges"))
			assert.NotEmpty(t, resp.Header.Get("Last-Modified"))
		})
	}
}

func TestDownloadConditional(t *testing.T) {
	t.Parallel()
	modTime := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		headers    map[string]string
		wantStatus int
		wantBody   string
		wantRange  string
	}{
		{name: "range", headers: map[string]string{"Range": "bytes=2-5"}, wantStatus: http.StatusPartialContent, wantBody: "2345", wantRange: "bytes 2-5/10"},
		{name: "suffix range", headers: map[string]string{"Range": "bytes=-3"}, wantStatus: http.StatusPartialContent, wantBody: "789", wantRange: "bytes 7-9/10"},
		{name: "open range", headers: map[string]string{"Range": "bytes=8-"}, wantStatus: http.StatusPartialContent, wantBody: "89", wantRange: "bytes 8-9/10"},
		{name: "unsatisfiable range", headers: map[string]string{"Range": "bytes=100-"}, wantStatus: http.StatusRequestedRangeNotSatisfiable},
		{name: "not modified", headers: map[string]string{"If-Modified-Since": modTime.Format(http.TimeFormat)}, wantStatus: http.StatusNotModified},
		{name: "modified", headers: map[string]string{"If-Modified-Since": modTime.Add(-time.Hour).Format(http.TimeFormat)}, wantStatus: http.StatusOK, wantBody: "0123456789"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("digits.txt", "0123456789")
			require.NoError(t, os.Chtimes(filepath.Join(e.dir, "digits.txt"), modTime, modTime))
			resp := e.writer().do(http.MethodGet, "/api/download?path=digits.txt&inline=1", nil, tt.headers)
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
			if tt.wantBody != "" {
				assert.Equal(t, tt.wantBody, string(resp.body))
			}
			if tt.wantRange != "" {
				assert.Equal(t, tt.wantRange, resp.Header.Get("Content-Range"))
			}
		})
	}
}

func readZip(t *testing.T, body []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	require.NoError(t, err)
	out := map[string]string{}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			out[f.Name] = ""
			continue
		}
		rc, err := f.Open()
		require.NoError(t, err)
		b, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		out[f.Name] = string(b)
	}
	return out
}

func TestDownloadZip(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		path     string
		wantName string
		want     map[string]string
	}{
		{name: "directory", path: "docs", wantName: "docs.zip", want: map[string]string{
			"docs/": "", "docs/a.txt": "a", "docs/sub/": "", "docs/sub/b.txt": "b",
		}},
		{name: "root", path: "", wantName: "homefs.zip", want: map[string]string{
			"homefs/": "", "homefs/top.txt": "t", "homefs/docs/": "", "homefs/docs/a.txt": "a", "homefs/docs/sub/": "", "homefs/docs/sub/b.txt": "b",
		}},
		{name: "unicode directory", path: "写真", wantName: "写真.zip", want: map[string]string{
			"写真/": "", "写真/猫.jpg": "cat",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("top.txt", "t")
			e.write("docs/a.txt", "a")
			e.write("docs/sub/b.txt", "b")
			if tt.name == "unicode directory" {
				e.write("写真/猫.jpg", "cat")
			}
			resp := e.reader().get("/api/download?path=" + url.QueryEscape(tt.path))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, "application/zip", resp.Header.Get("Content-Type"))
			assert.Equal(t, server.ContentDisposition("attachment", tt.wantName), resp.Header.Get("Content-Disposition"))
			assert.True(t, strings.HasPrefix(resp.Header.Get("Content-Security-Policy"), "sandbox"))
			got := readZip(t, resp.body)
			for name, content := range tt.want {
				assert.Contains(t, got, name)
				assert.Equal(t, content, got[name], name)
			}
			if tt.path != "" {
				assert.Len(t, got, len(tt.want))
			}
		})
	}
}

func TestDownloadHead(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		path     string
		wantType string
	}{
		{name: "file", path: "docs/a.txt", wantType: "text/plain; charset=utf-8"},
		{name: "directory", path: "docs", wantType: "application/zip"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("docs/a.txt", "a")
			resp := e.writer().do(http.MethodHead, "/api/download?path="+url.QueryEscape(tt.path), nil, nil)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, tt.wantType, resp.Header.Get("Content-Type"))
			assert.Empty(t, resp.body)
		})
	}
}

func TestDownloadSkipsTempFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		path string
	}{
		{name: "temp file directly", path: ".homefs-tmp-abc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write(tt.path, "partial")
			e.write("ok.txt", "ok")
			resp := e.writer().get("/api/download?path=" + url.QueryEscape(tt.path))
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

			zipResp := e.writer().get("/api/download?path=")
			require.Equal(t, http.StatusOK, zipResp.StatusCode)
			got := readZip(t, zipResp.body)
			assert.Contains(t, got, "homefs/ok.txt")
			assert.False(t, slices.ContainsFunc(mapKeys(got), func(k string) bool { return strings.Contains(k, ".homefs-tmp-") }))
		})
	}
}

func mapKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
