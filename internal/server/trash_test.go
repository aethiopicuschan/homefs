package server_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/config"
)

func TestTrashList(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		modify func(*config.Config)
		// trash lists the paths deleted before listing.
		trash         []string
		user          func(e *testEnv) *client
		wantEnabled   bool
		wantRetention int
		wantPaths     []string
		wantSize      int64
	}{
		{name: "empty", modify: withTrash(30), user: (*testEnv).writer, wantEnabled: true, wantRetention: 30, wantPaths: []string{}},
		{
			name: "items", modify: withTrash(7), trash: []string{"a.txt", "docs"}, user: (*testEnv).writer,
			wantEnabled: true, wantRetention: 7, wantPaths: []string{"a.txt", "docs"}, wantSize: 5,
		},
		{
			name: "read-only users see the trash of their home", modify: withTrash(0), trash: []string{"a.txt"}, user: (*testEnv).reader,
			wantEnabled: true, wantPaths: []string{"a.txt"}, wantSize: 1,
		},
		{
			name: "other homes have their own trash", trash: []string{"a.txt"}, user: (*testEnv).reader,
			modify: func(c *config.Config) {
				withTrash(30)(c)
				c.Users[1].Home = ""
			},
			wantEnabled: true, wantRetention: 30, wantPaths: []string{},
		},
		{name: "disabled", user: (*testEnv).writer, wantPaths: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var mods []func(*config.Config)
			if tt.modify != nil {
				mods = append(mods, tt.modify)
			}
			e := newEnv(t, mods...)
			e.write("a.txt", "a")
			e.write("docs/x.txt", "xxxx")
			for _, p := range tt.trash {
				e.writer().trashItems(p)
				e.clock.Advance(1)
			}
			v := tt.user(e).trash()
			assert.Equal(t, tt.wantEnabled, v.Enabled)
			assert.Equal(t, tt.wantRetention, v.RetentionDays)
			assert.Equal(t, tt.wantSize, v.Size)
			paths := make([]string, 0, len(v.Items))
			for _, it := range v.Items {
				paths = append(paths, it.Path)
			}
			assert.ElementsMatch(t, tt.wantPaths, paths)
			assert.NotNil(t, v.Items, "items is a JSON array")
		})
	}
}

func TestTrashRestore(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// ids builds the request IDs from the trashed items a.txt and docs.
		ids        func(ids []string) []string
		body       any
		prepare    func(e *testEnv)
		user       func(e *testEnv) *client
		wantStatus int
		// wantRestored and wantTrashed are the paths afterwards.
		wantRestored []string
		wantTrashed  []string
	}{
		{
			name: "all", ids: func(ids []string) []string { return ids }, user: (*testEnv).writer,
			wantStatus: http.StatusOK, wantRestored: []string{"a.txt", "docs/x.txt"}, wantTrashed: []string{},
		},
		{
			name: "one", ids: func(ids []string) []string { return ids[1:] }, user: (*testEnv).writer,
			wantStatus: http.StatusOK, wantRestored: []string{"docs/x.txt"}, wantTrashed: []string{"a.txt"},
		},
		{
			name: "something exists at the path", ids: func(ids []string) []string { return ids }, user: (*testEnv).writer,
			prepare:    func(e *testEnv) { e.write("a.txt", "new") },
			wantStatus: http.StatusConflict, wantTrashed: []string{"a.txt", "docs"},
		},
		{
			name: "stops at the first failure", user: (*testEnv).writer,
			ids:        func(ids []string) []string { return []string{ids[1], "0123456789abcdef01234567", ids[0]} },
			wantStatus: http.StatusNotFound, wantRestored: []string{"docs/x.txt"}, wantTrashed: []string{"a.txt"},
		},
		{
			name: "malformed id", ids: func([]string) []string { return []string{"../a.txt"} }, user: (*testEnv).writer,
			wantStatus: http.StatusNotFound, wantTrashed: []string{"a.txt", "docs"},
		},
		{
			name: "no ids", ids: func([]string) []string { return []string{} }, user: (*testEnv).writer,
			wantStatus: http.StatusBadRequest, wantTrashed: []string{"a.txt", "docs"},
		},
		{
			name: "missing field", body: map[string]any{}, user: (*testEnv).writer,
			wantStatus: http.StatusBadRequest, wantTrashed: []string{"a.txt", "docs"},
		},
		{
			name: "read-only user", ids: func(ids []string) []string { return ids }, user: (*testEnv).reader,
			wantStatus: http.StatusForbidden, wantTrashed: []string{"a.txt", "docs"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, withTrash(30))
			e.write("a.txt", "a")
			e.write("docs/x.txt", "x")
			w := e.writer()
			items := w.trashItems("a.txt", "docs")
			require.Len(t, items, 2)
			if tt.prepare != nil {
				tt.prepare(e)
			}
			body := tt.body
			if body == nil {
				body = map[string]any{"ids": tt.ids(trashIDs(items))}
			}
			resp := tt.user(e).postJSON("/api/trash/restore", body)
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			for _, p := range tt.wantRestored {
				_, err := e.read(p)
				assert.NoError(t, err, p)
			}
			paths := []string{}
			for _, it := range w.trash().Items {
				paths = append(paths, it.Path)
			}
			assert.ElementsMatch(t, tt.wantTrashed, paths)
		})
	}
}

func TestTrashDelete(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		ids         func(ids []string) []string
		user        func(e *testEnv) *client
		wantStatus  int
		wantTrashed []string
	}{
		{name: "one", ids: func(ids []string) []string { return ids[:1] }, user: (*testEnv).writer, wantStatus: http.StatusNoContent, wantTrashed: []string{"docs"}},
		{
			name: "gone already", ids: func(ids []string) []string { return append(ids, "0123456789abcdef01234567", "..") }, user: (*testEnv).writer,
			wantStatus: http.StatusNoContent, wantTrashed: []string{},
		},
		{name: "no ids", ids: func([]string) []string { return nil }, user: (*testEnv).writer, wantStatus: http.StatusBadRequest, wantTrashed: []string{"a.txt", "docs"}},
		{name: "read-only user", ids: func(ids []string) []string { return ids }, user: (*testEnv).reader, wantStatus: http.StatusForbidden, wantTrashed: []string{"a.txt", "docs"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, withTrash(30))
			e.write("a.txt", "a")
			e.write("docs/x.txt", "x")
			w := e.writer()
			items := w.trashItems("a.txt", "docs")
			resp := tt.user(e).postJSON("/api/trash/delete", map[string]any{"ids": tt.ids(trashIDs(items))})
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			paths := []string{}
			for _, it := range w.trash().Items {
				paths = append(paths, it.Path)
			}
			assert.ElementsMatch(t, tt.wantTrashed, paths)
			_, err := e.read("a.txt")
			assert.Error(t, err, "deleting from the trash does not restore")
		})
	}
}

func TestTrashEmpty(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		user        func(e *testEnv) *client
		wantStatus  int
		wantDeleted int
		wantLeft    int
	}{
		{name: "writer", user: (*testEnv).writer, wantStatus: http.StatusOK, wantDeleted: 2},
		{name: "read-only user", user: (*testEnv).reader, wantStatus: http.StatusForbidden, wantLeft: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, withTrash(30))
			e.write("a.txt", "a")
			e.write("docs/x.txt", "x")
			w := e.writer()
			w.trashItems("a.txt", "docs")
			resp := tt.user(e).postJSON("/api/trash/empty", map[string]any{})
			require.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantStatus == http.StatusOK {
				var v struct {
					Deleted int `json:"deleted"`
				}
				require.NoError(t, resp.json(&v))
				assert.Equal(t, tt.wantDeleted, v.Deleted)
			}
			assert.Len(t, w.trash().Items, tt.wantLeft)
		})
	}
}

func TestTrashRevokesShares(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		path    string
		restore bool
	}{
		{name: "file", path: "docs/a.txt"},
		{name: "directory", path: "docs"},
		{name: "restored file", path: "docs/a.txt", restore: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, withTrash(30))
			e.write("docs/a.txt", "shared")
			w := e.writer()
			v := w.createShare(map[string]any{"path": "docs/a.txt"})
			items := w.trashItems(tt.path)
			if tt.restore {
				resp := w.postJSON("/api/trash/restore", map[string]any{"ids": trashIDs(items)})
				require.Equal(t, http.StatusOK, resp.StatusCode, string(resp.body))
			}
			assert.Empty(t, w.listShares(""))
			assert.Equal(t, http.StatusNotFound, e.publicClient().get("/share/"+v.ID+"/download").StatusCode)
		})
	}
}

func TestTrashNotReachable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		target string
	}{
		{name: "list", target: "/api/list?path=/.homefs-trash"},
		{name: "stat", target: "/api/stat?path=.homefs-trash"},
		{name: "download", target: "/api/download?path=/.homefs-trash/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, withTrash(30))
			e.write("a.txt", "a")
			w := e.writer()
			w.trashItems("a.txt")
			resp := w.get(tt.target)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(resp.body))
			list := w.get("/api/list?path=/")
			assert.NotContains(t, string(list.body), ".homefs-trash")
		})
	}
}
