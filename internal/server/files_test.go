package server_test

import (
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/storage"
)

type listResult struct {
	Path    string          `json:"path"`
	Entries []storage.Entry `json:"entries"`
}

func names(entries []storage.Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Path
	}
	return out
}

func TestList(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		path       string
		wantStatus int
		wantPath   string
		wantNames  []string
	}{
		{name: "root", path: "", wantStatus: http.StatusOK, wantPath: "", wantNames: []string{"docs", "a.txt", "B.txt"}},
		{name: "slash root", path: "/", wantStatus: http.StatusOK, wantPath: "", wantNames: []string{"docs", "a.txt", "B.txt"}},
		{name: "subdir", path: "/docs/", wantStatus: http.StatusOK, wantPath: "docs", wantNames: []string{"docs/empty", "docs/note.md"}},
		{name: "empty dir", path: "docs/empty", wantStatus: http.StatusOK, wantPath: "docs/empty", wantNames: []string{}},
		{name: "missing", path: "nope", wantStatus: http.StatusNotFound},
		{name: "file", path: "a.txt", wantStatus: http.StatusBadRequest},
		{name: "escape", path: "../", wantStatus: http.StatusBadRequest},
		{name: "nul byte", path: "a\x00b", wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("a.txt", "a")
			e.write("B.txt", "bb")
			e.write("docs/note.md", "# note")
			e.mkdir("docs/empty")
			resp := e.writer().get("/api/list?path=" + url.QueryEscape(tt.path))
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantStatus != http.StatusOK {
				assert.NotEmpty(t, resp.errorMessage())
				return
			}
			var got listResult
			require.NoError(t, resp.json(&got))
			assert.Equal(t, tt.wantPath, got.Path)
			assert.NotNil(t, got.Entries)
			assert.Equal(t, tt.wantNames, names(got.Entries))
		})
	}
}

func TestListEntryFields(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		path string
		want map[string]any
	}{
		{name: "file", path: "a.txt", want: map[string]any{"name": "a.txt", "path": "a.txt", "isDir": false, "size": float64(5)}},
		{name: "dir", path: "docs", want: map[string]any{"name": "docs", "path": "docs", "isDir": true, "size": float64(0)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("a.txt", "hello")
			e.mkdir("docs")
			resp := e.writer().get("/api/list")
			var got struct {
				Entries []map[string]any `json:"entries"`
			}
			require.NoError(t, resp.json(&got))
			var found map[string]any
			for _, entry := range got.Entries {
				if entry["path"] == tt.path {
					found = entry
				}
			}
			require.NotNil(t, found)
			for k, v := range tt.want {
				assert.Equal(t, v, found[k], k)
			}
			assert.NotEmpty(t, found["modTime"])
		})
	}
}

func TestStat(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		path       string
		reader     bool
		wantStatus int
		want       storage.Entry
	}{
		{name: "file", path: "/docs/note.md", wantStatus: http.StatusOK, want: storage.Entry{Name: "note.md", Path: "docs/note.md", Size: 6}},
		{name: "dir", path: "docs", wantStatus: http.StatusOK, want: storage.Entry{Name: "docs", Path: "docs", IsDir: true}},
		{name: "root", path: "", wantStatus: http.StatusOK, want: storage.Entry{IsDir: true}},
		{name: "read-only user", path: "docs", reader: true, wantStatus: http.StatusOK, want: storage.Entry{Name: "docs", Path: "docs", IsDir: true}},
		{name: "missing", path: "docs/nope", wantStatus: http.StatusNotFound},
		{name: "escape", path: "../x", wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("docs/note.md", "# note")
			c := e.writer()
			if tt.reader {
				c = e.reader()
			}
			resp := c.get("/api/stat?path=" + url.QueryEscape(tt.path))
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantStatus != http.StatusOK {
				assert.NotEmpty(t, resp.errorMessage())
				return
			}
			var got struct {
				Entry storage.Entry `json:"entry"`
			}
			require.NoError(t, resp.json(&got))
			assert.False(t, got.Entry.ModTime.IsZero())
			got.Entry.ModTime = tt.want.ModTime
			assert.Equal(t, tt.want, got.Entry)
		})
	}
}

func TestSearch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		query         string
		files         int
		wantStatus    int
		wantNames     []string
		wantCount     int
		wantTruncated bool
	}{
		{name: "case insensitive", query: "path=&q=REPORT", wantStatus: http.StatusOK, wantNames: []string{"docs/report.txt", "old/Report-2025.pdf"}},
		{name: "scoped", query: "path=docs&q=report", wantStatus: http.StatusOK, wantNames: []string{"docs/report.txt"}},
		{name: "no match", query: "q=zzz", wantStatus: http.StatusOK, wantNames: []string{}},
		{name: "missing query", query: "path=", wantStatus: http.StatusBadRequest},
		{name: "blank query", query: "q=%20%20", wantStatus: http.StatusBadRequest},
		{name: "missing dir", query: "path=nope&q=a", wantStatus: http.StatusNotFound},
		{name: "file as dir", query: "path=docs/report.txt&q=a", wantStatus: http.StatusBadRequest},
		{name: "limit", query: "path=many&q=file", files: server.SearchLimit + 5, wantStatus: http.StatusOK, wantCount: server.SearchLimit, wantTruncated: true},
		{name: "exactly limit", query: "path=many&q=file", files: server.SearchLimit, wantStatus: http.StatusOK, wantCount: server.SearchLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("docs/report.txt", "r")
			e.write("old/Report-2025.pdf", "r")
			e.write("other.txt", "o")
			for i := range tt.files {
				e.write(fmt.Sprintf("many/file%03d", i), "")
			}
			resp := e.reader().get("/api/search?" + tt.query)
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantStatus != http.StatusOK {
				return
			}
			var got struct {
				Entries   []storage.Entry `json:"entries"`
				Truncated bool            `json:"truncated"`
			}
			require.NoError(t, resp.json(&got))
			assert.NotNil(t, got.Entries)
			assert.Equal(t, tt.wantTruncated, got.Truncated)
			if tt.wantNames != nil {
				assert.ElementsMatch(t, tt.wantNames, names(got.Entries))
			} else {
				assert.Len(t, got.Entries, tt.wantCount)
			}
		})
	}
}

func TestMkdir(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		path       string
		wantStatus int
		wantEntry  storage.Entry
	}{
		{name: "simple", path: "new", wantStatus: http.StatusCreated, wantEntry: storage.Entry{Name: "new", Path: "new", IsDir: true}},
		{name: "with parents", path: "/a/b/c/", wantStatus: http.StatusCreated, wantEntry: storage.Entry{Name: "c", Path: "a/b/c", IsDir: true}},
		{name: "unicode", path: "写真", wantStatus: http.StatusCreated, wantEntry: storage.Entry{Name: "写真", Path: "写真", IsDir: true}},
		{name: "exists", path: "docs", wantStatus: http.StatusConflict},
		{name: "file exists", path: "a.txt", wantStatus: http.StatusConflict},
		{name: "root", path: "/", wantStatus: http.StatusConflict},
		{name: "parent is file", path: "a.txt/x", wantStatus: http.StatusBadRequest},
		{name: "escape", path: "../x", wantStatus: http.StatusBadRequest},
		{name: "temp prefix", path: ".homefs-tmp-x", wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("a.txt", "a")
			e.mkdir("docs")
			resp := e.writer().postJSON("/api/mkdir", map[string]string{"path": tt.path})
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantStatus != http.StatusCreated {
				assert.NotEmpty(t, resp.errorMessage())
				return
			}
			var got struct {
				Entry storage.Entry `json:"entry"`
			}
			require.NoError(t, resp.json(&got))
			got.Entry.ModTime = tt.wantEntry.ModTime
			assert.Equal(t, tt.wantEntry, got.Entry)
			e2, err := e.st.Stat(tt.wantEntry.Path)
			assert.NoError(t, err)
			assert.True(t, e2.IsDir)
		})
	}
}

func TestMove(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		from, to   string
		wantStatus int
		wantGone   string
		wantFile   string
	}{
		{name: "rename", from: "a.txt", to: "b.txt", wantStatus: http.StatusOK, wantGone: "a.txt", wantFile: "b.txt"},
		{name: "into dir", from: "a.txt", to: "docs/a.txt", wantStatus: http.StatusOK, wantGone: "a.txt", wantFile: "docs/a.txt"},
		{name: "move dir", from: "docs", to: "archive", wantStatus: http.StatusOK, wantGone: "docs/x.txt", wantFile: "archive/x.txt"},
		{name: "destination exists", from: "a.txt", to: "docs/x.txt", wantStatus: http.StatusConflict},
		{name: "into itself", from: "docs", to: "docs/sub", wantStatus: http.StatusBadRequest},
		{name: "missing source", from: "nope", to: "x", wantStatus: http.StatusNotFound},
		{name: "missing destination parent", from: "a.txt", to: "nope/a.txt", wantStatus: http.StatusNotFound},
		{name: "root source", from: "/", to: "x", wantStatus: http.StatusBadRequest},
		{name: "root destination", from: "a.txt", to: "", wantStatus: http.StatusBadRequest},
		{name: "escape", from: "a.txt", to: "../a.txt", wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("a.txt", "a")
			e.write("docs/x.txt", "x")
			resp := e.writer().postJSON("/api/move", map[string]string{"from": tt.from, "to": tt.to})
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantStatus != http.StatusOK {
				got, err := e.read("a.txt")
				assert.NoError(t, err)
				assert.Equal(t, "a", got)
				return
			}
			var got struct {
				Entry storage.Entry `json:"entry"`
			}
			require.NoError(t, resp.json(&got))
			assert.Equal(t, tt.to, got.Entry.Path)
			_, err := e.read(tt.wantGone)
			assert.Error(t, err)
			_, err = e.read(tt.wantFile)
			assert.NoError(t, err)
		})
	}
}

func TestDelete(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		body       any
		wantStatus int
		wantGone   []string
		wantKept   []string
	}{
		{name: "single file", body: map[string]any{"paths": []string{"a.txt"}}, wantStatus: http.StatusNoContent, wantGone: []string{"a.txt"}, wantKept: []string{"docs/x.txt"}},
		{name: "multiple", body: map[string]any{"paths": []string{"a.txt", "/docs/"}}, wantStatus: http.StatusNoContent, wantGone: []string{"a.txt", "docs/x.txt"}, wantKept: []string{"docs-b/y.txt"}},
		{name: "nested and duplicate", body: map[string]any{"paths": []string{"docs/x.txt", "docs", "docs-b/y.txt", "docs"}}, wantStatus: http.StatusNoContent, wantGone: []string{"docs/x.txt", "docs-b/y.txt"}, wantKept: []string{"a.txt"}},
		{name: "missing", body: map[string]any{"paths": []string{"nope"}}, wantStatus: http.StatusNotFound, wantKept: []string{"a.txt"}},
		{name: "root", body: map[string]any{"paths": []string{"a.txt", "/"}}, wantStatus: http.StatusBadRequest, wantKept: []string{"a.txt", "docs/x.txt"}},
		{name: "invalid path validated first", body: map[string]any{"paths": []string{"a.txt", "../x"}}, wantStatus: http.StatusBadRequest, wantKept: []string{"a.txt"}},
		{name: "empty list", body: map[string]any{"paths": []string{}}, wantStatus: http.StatusBadRequest, wantKept: []string{"a.txt"}},
		{name: "no paths field", body: map[string]any{}, wantStatus: http.StatusBadRequest, wantKept: []string{"a.txt"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("a.txt", "a")
			e.write("docs/x.txt", "x")
			e.write("docs-b/y.txt", "y")
			resp := e.writer().postJSON("/api/delete", tt.body)
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			for _, p := range tt.wantGone {
				_, err := e.read(p)
				assert.Error(t, err, p)
			}
			for _, p := range tt.wantKept {
				_, err := e.read(p)
				assert.NoError(t, err, p)
			}
		})
	}
}

func TestPruneNested(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{name: "single", in: []string{"a"}, want: []string{"a"}},
		{name: "duplicates", in: []string{"b", "a", "b"}, want: []string{"a", "b"}},
		{name: "nested", in: []string{"a/b/c", "a", "a/b"}, want: []string{"a"}},
		{name: "sibling prefix", in: []string{"a/x", "a-b", "a"}, want: []string{"a", "a-b"}},
		{name: "similar names are not nested", in: []string{"ab", "a"}, want: []string{"a", "ab"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := append([]string(nil), tt.in...)
			assert.Equal(t, tt.want, server.PruneNested(in))
			assert.Equal(t, tt.in, in, "input must not be modified")
		})
	}
}

func TestUsage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		user func(e *testEnv) *client
		// trash is deleted (to the trash) first.
		trash         []string
		wantTrashSize int64
	}{
		{name: "writer", user: (*testEnv).writer},
		{name: "reader", user: (*testEnv).reader},
		{name: "trash", user: (*testEnv).writer, trash: []string{"a.txt", "docs"}, wantTrashSize: 6},
		{name: "trash of the shared home", user: (*testEnv).reader, trash: []string{"a.txt"}, wantTrashSize: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, withTrash(30))
			e.write("a.txt", "a")
			e.write("docs/x.txt", "xxxxx")
			if len(tt.trash) > 0 {
				e.writer().trashItems(tt.trash...)
			}
			resp := tt.user(e).get("/api/usage")
			if runtime.GOOS != "linux" {
				assert.Equal(t, http.StatusNotImplemented, resp.StatusCode)
				assert.NotEmpty(t, resp.errorMessage())
				return
			}
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			var got struct {
				storage.Usage
				Low        bool  `json:"low"`
				TrashItems int   `json:"trashItems"`
				TrashSize  int64 `json:"trashSize"`
			}
			require.NoError(t, resp.json(&got))
			assert.Positive(t, got.Total)
			assert.LessOrEqual(t, got.Free, got.Total)
			assert.Equal(t, got.Usage.Low(), got.Low)
			assert.Equal(t, len(tt.trash), got.TrashItems)
			assert.Equal(t, tt.wantTrashSize, got.TrashSize)
		})
	}
}

func TestDeleteToTrash(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		paths      []string
		wantStatus int
		// wantTrashed are the paths of the trashed items, in request order
		// after pruning.
		wantTrashed []string
		wantKept    []string
	}{
		{name: "file", paths: []string{"/a.txt"}, wantStatus: http.StatusOK, wantTrashed: []string{"a.txt"}, wantKept: []string{"docs/x.txt"}},
		{name: "nested and duplicate", paths: []string{"docs/x.txt", "docs", "a.txt", "docs"}, wantStatus: http.StatusOK, wantTrashed: []string{"a.txt", "docs"}},
		{name: "missing", paths: []string{"nope"}, wantStatus: http.StatusNotFound, wantKept: []string{"a.txt"}},
		{name: "root", paths: []string{"/"}, wantStatus: http.StatusBadRequest, wantKept: []string{"a.txt"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, withTrash(30))
			e.write("a.txt", "a")
			e.write("docs/x.txt", "x")
			w := e.writer()
			resp := w.postJSON("/api/delete", map[string]any{"paths": tt.paths})
			require.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantStatus == http.StatusOK {
				var v struct {
					Items []storage.TrashItem `json:"items"`
				}
				require.NoError(t, resp.json(&v))
				got := make([]string, 0, len(v.Items))
				for _, it := range v.Items {
					got = append(got, it.Path)
					assert.True(t, it.DeletedAt.Equal(e.clock.Now()), "deleted at the server time")
				}
				assert.Equal(t, tt.wantTrashed, got)
				assert.ElementsMatch(t, v.Items, w.trash().Items)
			}
			for _, p := range tt.wantTrashed {
				_, err := e.read(p)
				assert.Error(t, err, p)
			}
			for _, p := range tt.wantKept {
				_, err := e.read(p)
				assert.NoError(t, err, p)
			}
		})
	}
}
