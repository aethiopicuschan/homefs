package server_test

import (
	"bytes"
	"crypto/rand"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/storage"
)

func TestUpload(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		target     string
		parts      []part
		wantStatus int
		wantPaths  []string
		wantFiles  map[string]string
	}{
		{
			name:       "single file",
			target:     "/api/upload?path=",
			parts:      []part{{field: "file", filename: "a.txt", content: "hello"}},
			wantStatus: http.StatusOK,
			wantPaths:  []string{"a.txt"},
			wantFiles:  map[string]string{"a.txt": "hello"},
		},
		{
			name:       "into subdirectory",
			target:     "/api/upload?path=/docs/",
			parts:      []part{{field: "file", filename: "b.txt", content: "b"}},
			wantStatus: http.StatusOK,
			wantPaths:  []string{"docs/b.txt"},
			wantFiles:  map[string]string{"docs/b.txt": "b"},
		},
		{
			name:   "folder upload with path parts",
			target: "/api/upload?path=docs",
			parts: []part{
				{field: "path", content: "photos/2025/cat.jpg"},
				{field: "file", filename: "cat.jpg", content: "cat"},
				{field: "path", content: "photos/dog.jpg"},
				{field: "file", filename: "dog.jpg", content: "dog"},
			},
			wantStatus: http.StatusOK,
			wantPaths:  []string{"docs/photos/2025/cat.jpg", "docs/photos/dog.jpg"},
			wantFiles:  map[string]string{"docs/photos/2025/cat.jpg": "cat", "docs/photos/dog.jpg": "dog"},
		},
		{
			name:   "path part applies only to the next file",
			target: "/api/upload?path=",
			parts: []part{
				{field: "path", content: "x/one.txt"},
				{field: "file", filename: "one.txt", content: "1"},
				{field: "file", filename: "two.txt", content: "2"},
			},
			wantStatus: http.StatusOK,
			wantPaths:  []string{"x/one.txt", "two.txt"},
			wantFiles:  map[string]string{"x/one.txt": "1", "two.txt": "2"},
		},
		{
			name:       "client file name directories are stripped",
			target:     "/api/upload?path=",
			parts:      []part{{field: "file", filename: "../../evil.txt", content: "e"}},
			wantStatus: http.StatusOK,
			wantPaths:  []string{"evil.txt"},
			wantFiles:  map[string]string{"evil.txt": "e"},
		},
		{
			name:       "unicode name",
			target:     "/api/upload?path=",
			parts:      []part{{field: "path", content: "写真/猫.jpg"}, {field: "file", filename: "猫.jpg", content: "neko"}},
			wantStatus: http.StatusOK,
			wantPaths:  []string{"写真/猫.jpg"},
			wantFiles:  map[string]string{"写真/猫.jpg": "neko"},
		},
		{
			name:       "empty file",
			target:     "/api/upload?path=",
			parts:      []part{{field: "file", filename: "empty", content: ""}},
			wantStatus: http.StatusOK,
			wantPaths:  []string{"empty"},
			wantFiles:  map[string]string{"empty": ""},
		},
		{
			name:       "other fields are ignored",
			target:     "/api/upload?path=",
			parts:      []part{{field: "note", content: "ignored"}, {field: "file", filename: "a.txt", content: "a"}},
			wantStatus: http.StatusOK,
			wantPaths:  []string{"a.txt"},
			wantFiles:  map[string]string{"a.txt": "a"},
		},
		{
			name:       "escaping path part",
			target:     "/api/upload?path=",
			parts:      []part{{field: "path", content: "../evil.txt"}, {field: "file", filename: "evil.txt", content: "e"}},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "backslash path part",
			target:     "/api/upload?path=docs",
			parts:      []part{{field: "path", content: `..\..\evil.bat`}, {field: "file", filename: "evil.bat", content: "e"}},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "temp prefix path part",
			target:     "/api/upload?path=",
			parts:      []part{{field: "path", content: ".homefs-tmp-x"}, {field: "file", filename: "x", content: "e"}},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "overlong path part",
			target:     "/api/upload?path=",
			parts:      []part{{field: "path", content: strings.Repeat("a/", 5000)}, {field: "file", filename: "x", content: "e"}},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "missing target directory",
			target:     "/api/upload?path=nope",
			parts:      []part{{field: "file", filename: "a.txt", content: "a"}},
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "target is a file",
			target:     "/api/upload?path=existing.txt",
			parts:      []part{{field: "file", filename: "a.txt", content: "a"}},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "target is a directory",
			target:     "/api/upload?path=",
			parts:      []part{{field: "file", filename: "docs", content: "a"}},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "no files",
			target:     "/api/upload?path=",
			parts:      []part{{field: "path", content: "a.txt"}},
			wantStatus: http.StatusBadRequest,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.mkdir("docs")
			e.write("existing.txt", "old")
			resp := e.writer().upload(tt.target, tt.parts...)
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantStatus != http.StatusOK {
				assert.NotEmpty(t, resp.errorMessage())
				_, err := os.Stat(filepath.Join(filepath.Dir(e.dir), "evil.txt"))
				assert.ErrorIs(t, err, os.ErrNotExist)
				return
			}
			var got struct {
				Entries []storage.Entry `json:"entries"`
			}
			require.NoError(t, resp.json(&got))
			assert.Equal(t, tt.wantPaths, names(got.Entries))
			for p, want := range tt.wantFiles {
				content, err := e.read(p)
				assert.NoError(t, err, p)
				assert.Equal(t, want, content, p)
			}
		})
	}
}

func TestUploadConflict(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		query      string
		wantStatus int
		wantData   string
	}{
		{name: "conflict without overwrite", query: "", wantStatus: http.StatusConflict, wantData: "old"},
		{name: "overwrite", query: "&overwrite=1", wantStatus: http.StatusOK, wantData: "new"},
		{name: "overwrite must be 1", query: "&overwrite=true", wantStatus: http.StatusConflict, wantData: "old"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("docs/a.txt", "old")
			resp := e.writer().upload("/api/upload?path=docs"+tt.query, part{field: "file", filename: "a.txt", content: "new"})
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			got, err := e.read("docs/a.txt")
			assert.NoError(t, err)
			assert.Equal(t, tt.wantData, got)
			entries, err := e.st.List("docs")
			assert.NoError(t, err)
			assert.Len(t, entries, 1, "no temporary files must be left")
			raw, err := os.ReadDir(filepath.Join(e.dir, "docs"))
			assert.NoError(t, err)
			assert.Len(t, raw, 1)
		})
	}
}

func TestUploadSizeLimit(t *testing.T) {
	t.Parallel()
	const limit = 1024
	tests := []struct {
		name       string
		size       int
		chunked    bool
		wantStatus int
	}{
		{name: "below limit", size: 100, wantStatus: http.StatusOK},
		{name: "content length above limit", size: 4 * limit, wantStatus: http.StatusRequestEntityTooLarge},
		{name: "chunked below limit", size: 100, chunked: true, wantStatus: http.StatusOK},
		{name: "chunked above limit", size: 64 * limit, chunked: true, wantStatus: http.StatusRequestEntityTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(c *config.Config) { c.MaxUploadSize = limit })
			body, ctype := multipartBody(t, part{field: "file", filename: "big.bin", content: strings.Repeat("x", tt.size)})
			var r io.Reader = body
			if tt.chunked {
				// Hide the length so that the request is sent chunked.
				r = io.MultiReader(body)
			}
			resp := e.writer().do(http.MethodPost, "/api/upload?path=", r, map[string]string{"Content-Type": ctype})
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			raw, err := os.ReadDir(e.dir)
			require.NoError(t, err)
			if tt.wantStatus == http.StatusOK {
				assert.Len(t, raw, 1)
				return
			}
			assert.Equal(t, "request body too large", resp.errorMessage())
			assert.Empty(t, raw, "neither the file nor a temporary file must remain")
		})
	}
}

func TestUploadStreaming(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		size int
	}{
		{name: "large file", size: 8 << 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			data := make([]byte, tt.size)
			_, _ = rand.Read(data)
			pr, pw := io.Pipe()
			mw := multipart.NewWriter(pw)
			go func() {
				fw, err := mw.CreateFormField("path")
				if err == nil {
					_, err = fw.Write([]byte("big/data.bin"))
				}
				if err == nil {
					fw, err = mw.CreateFormFile("file", "data.bin")
				}
				// Write in small chunks, as a slow client would.
				for off := 0; err == nil && off < len(data); off += 64 << 10 {
					_, err = fw.Write(data[off:min(off+64<<10, len(data))])
				}
				if err == nil {
					err = mw.Close()
				}
				pw.CloseWithError(err)
			}()
			resp := e.writer().do(http.MethodPost, "/api/upload?path=", pr, map[string]string{"Content-Type": mw.FormDataContentType()})
			require.Equal(t, http.StatusOK, resp.StatusCode, string(resp.body))
			got, err := os.ReadFile(filepath.Join(e.dir, "big", "data.bin"))
			require.NoError(t, err)
			assert.True(t, bytes.Equal(data, got))
		})
	}
}

func TestUploadMalformed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		ctype      string
		body       string
		wantStatus int
	}{
		{name: "not multipart", ctype: "application/json", body: "{}", wantStatus: http.StatusBadRequest},
		{name: "missing boundary", ctype: "multipart/form-data", body: "", wantStatus: http.StatusBadRequest},
		{name: "truncated body", ctype: "multipart/form-data; boundary=xyz", body: "--xyz\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.txt\"\r\n\r\npartial", wantStatus: http.StatusBadRequest},
		{name: "garbage", ctype: "multipart/form-data; boundary=xyz", body: "garbage", wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			resp := e.writer().do(http.MethodPost, "/api/upload?path=", strings.NewReader(tt.body), map[string]string{"Content-Type": tt.ctype})
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			raw, err := os.ReadDir(e.dir)
			require.NoError(t, err)
			assert.Empty(t, raw)
		})
	}
}
