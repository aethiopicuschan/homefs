package server_test

import (
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/share"
)

func TestCreateShare(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		publicURL string
		body      map[string]any
		check     func(t *testing.T, v shareView)
	}{
		{
			name: "defaults",
			body: map[string]any{"path": "/docs/report.pdf"},
			check: func(t *testing.T, v shareView) {
				assert.True(t, share.ValidID(v.ID))
				assert.Equal(t, "docs/report.pdf", v.Path)
				assert.Equal(t, writerName, v.Owner)
				assert.Equal(t, start, v.CreatedAt.UTC())
				assert.Nil(t, v.ExpiresAt)
				assert.False(t, v.HasPassword)
				assert.Zero(t, v.MaxDownloads)
				assert.Zero(t, v.Downloads)
				assert.Equal(t, "/share/"+v.ID, v.URL)
			},
		},
		{
			name:      "all options with public url",
			publicURL: "https://share.example.com",
			body:      map[string]any{"path": "docs/report.pdf", "expiresIn": 7 * 86400, "password": "pw", "maxDownloads": 3},
			check: func(t *testing.T, v shareView) {
				require.NotNil(t, v.ExpiresAt)
				assert.Equal(t, start.Add(7*24*time.Hour), v.ExpiresAt.UTC())
				assert.True(t, v.HasPassword)
				assert.Equal(t, 3, v.MaxDownloads)
				assert.Equal(t, "https://share.example.com/share/"+v.ID, v.URL)
			},
		},
		{
			name: "limits",
			body: map[string]any{"path": "docs/report.pdf", "expiresIn": 365 * 86400, "password": strings.Repeat("p", 72), "maxDownloads": 1_000_000},
			check: func(t *testing.T, v shareView) {
				require.NotNil(t, v.ExpiresAt)
				assert.Equal(t, start.Add(365*24*time.Hour), v.ExpiresAt.UTC())
				assert.Equal(t, 1_000_000, v.MaxDownloads)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(c *config.Config) { c.Public.URL = tt.publicURL })
			e.write("docs/report.pdf", "%PDF")
			c := e.writer()
			resp := c.postJSON("/api/shares", tt.body)
			require.Equal(t, http.StatusCreated, resp.StatusCode, string(resp.body))
			assert.NotContains(t, string(resp.body), "passwordHash")
			assert.NotContains(t, string(resp.body), "$2")
			var v struct {
				Share shareView `json:"share"`
			}
			require.NoError(t, resp.json(&v))
			tt.check(t, v.Share)
			// The share is listed and persisted.
			assert.Equal(t, []shareView{v.Share}, c.listShares(""))
			sh, ok := e.shares.Get(v.Share.ID)
			require.True(t, ok)
			assert.Equal(t, writerName, sh.Home)
		})
	}
}

func TestCreateShareErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		user       string // "" for anonymous
		body       any
		headers    map[string]string
		wantStatus int
		wantError  string
	}{
		{name: "directory", user: writerName, body: map[string]any{"path": "docs"}, wantStatus: http.StatusBadRequest, wantError: "is a directory"},
		{name: "root", user: writerName, body: map[string]any{"path": ""}, wantStatus: http.StatusBadRequest, wantError: "is a directory"},
		{name: "missing", user: writerName, body: map[string]any{"path": "nope.txt"}, wantStatus: http.StatusNotFound},
		{name: "traversal", user: writerName, body: map[string]any{"path": "../x"}, wantStatus: http.StatusBadRequest, wantError: "invalid path"},
		{name: "negative expiry", user: writerName, body: map[string]any{"path": "a.txt", "expiresIn": -1}, wantStatus: http.StatusBadRequest, wantError: "expiresIn"},
		{name: "expiry too long", user: writerName, body: map[string]any{"path": "a.txt", "expiresIn": 365*86400 + 1}, wantStatus: http.StatusBadRequest, wantError: "expiresIn"},
		{name: "fractional expiry", user: writerName, body: map[string]any{"path": "a.txt", "expiresIn": 1.5}, wantStatus: http.StatusBadRequest},
		{name: "password too long", user: writerName, body: map[string]any{"path": "a.txt", "password": strings.Repeat("p", 73)}, wantStatus: http.StatusBadRequest, wantError: "72 bytes"},
		{name: "negative downloads", user: writerName, body: map[string]any{"path": "a.txt", "maxDownloads": -1}, wantStatus: http.StatusBadRequest, wantError: "maxDownloads"},
		{name: "too many downloads", user: writerName, body: map[string]any{"path": "a.txt", "maxDownloads": 1_000_001}, wantStatus: http.StatusBadRequest, wantError: "maxDownloads"},
		{name: "unknown field is ignored but wrong type is not", user: writerName, body: map[string]any{"path": 5}, wantStatus: http.StatusBadRequest},
		{name: "read-only user", user: readerName, body: map[string]any{"path": "a.txt"}, wantStatus: http.StatusForbidden, wantError: "read-only"},
		{name: "anonymous", body: map[string]any{"path": "a.txt"}, wantStatus: http.StatusUnauthorized},
		{name: "missing csrf header", user: writerName, body: map[string]any{"path": "a.txt"}, headers: map[string]string{server.CSRFHeader: ""}, wantStatus: http.StatusForbidden},
		{name: "wrong content type", user: writerName, body: map[string]any{"path": "a.txt"}, headers: map[string]string{"Content-Type": "text/plain"}, wantStatus: http.StatusUnsupportedMediaType},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("a.txt", "a")
			e.mkdir("docs")
			c := e.client()
			switch tt.user {
			case writerName:
				c = e.writer()
			case readerName:
				c = e.reader()
			}
			var resp *response
			if tt.headers != nil {
				headers := map[string]string{"Content-Type": "application/json"}
				maps.Copy(headers, tt.headers)
				resp = c.do(http.MethodPost, "/api/shares", stringReader(`{"path":"a.txt"}`), headers)
			} else {
				resp = c.postJSON("/api/shares", tt.body)
			}
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			if tt.wantError != "" {
				assert.Contains(t, resp.errorMessage(), tt.wantError)
			}
			assert.Empty(t, e.shares.ListHome(writerName))
		})
	}
}

func TestListShares(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		user      string
		pass      string
		query     string
		want      []string
		wantError int
	}{
		{name: "all, newest first", user: writerName, pass: writerPass, want: []string{"docs/sub/c.txt", "docs/b.txt", "a.txt"}},
		{name: "read-only user of the same home", user: viewerName, pass: readerPass, want: []string{"docs/sub/c.txt", "docs/b.txt", "a.txt"}},
		{name: "writer sharing the home", user: sharerName, pass: readerPass, want: []string{"docs/sub/c.txt", "docs/b.txt", "a.txt"}},
		{name: "other home", user: ownerName, pass: readerPass, want: []string{"bob.txt"}},
		{name: "directory filter", user: writerName, pass: writerPass, query: "?path=/docs/", want: []string{"docs/sub/c.txt", "docs/b.txt"}},
		{name: "file filter", user: writerName, pass: writerPass, query: "?path=a.txt", want: []string{"a.txt"}},
		{name: "prefix is not a directory", user: writerName, pass: writerPass, query: "?path=doc", want: []string{}},
		{name: "root filter", user: writerName, pass: writerPass, query: "?path=/", want: []string{"docs/sub/c.txt", "docs/b.txt", "a.txt"}},
		{name: "invalid filter", user: writerName, pass: writerPass, query: "?path=../bob", wantError: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := homesEnv(t)
			e.writeData("alice/docs/sub/c.txt", "c")
			alice := e.writer()
			for _, p := range []string{"a.txt", "docs/b.txt", "docs/sub/c.txt"} {
				alice.createShare(map[string]any{"path": p})
				e.clock.Advance(time.Second)
			}
			e.loggedIn(ownerName, readerPass).createShare(map[string]any{"path": "bob.txt"})

			c := e.loggedIn(tt.user, tt.pass)
			if tt.wantError != 0 {
				assert.Equal(t, tt.wantError, c.get("/api/shares"+tt.query).StatusCode)
				return
			}
			resp := c.get("/api/shares" + tt.query)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assert.NotContains(t, string(resp.body), "passwordHash")
			paths := []string{}
			for _, v := range c.listShares(tt.query) {
				paths = append(paths, v.Path)
			}
			assert.Equal(t, tt.want, paths)
		})
	}
}

func TestListSharesExhausted(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// advance is the time that passes after the last download.
		advance       time.Duration
		wantListed    bool
		wantExhausted bool
	}{
		{name: "listed as used up while resumable", wantListed: true, wantExhausted: true},
		{name: "gone after the resume window", advance: share.ResumeWindow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("a.txt", "data")
			w := e.writer()
			v := w.createShare(map[string]any{"path": "a.txt", "maxDownloads": 1})
			require.Equal(t, http.StatusOK, e.publicClient().get("/share/"+v.ID+"/download").StatusCode)
			e.clock.Advance(tt.advance)
			w = e.writer() // the session may have expired
			list := w.listShares("")
			if !tt.wantListed {
				assert.Empty(t, list)
				return
			}
			require.Len(t, list, 1)
			assert.Equal(t, v.ID, list[0].ID)
			assert.Equal(t, tt.wantExhausted, list[0].Exhausted)
			assert.Equal(t, 1, list[0].Downloads)
			// It can still be revoked, which also ends resumed downloads.
			require.Equal(t, http.StatusNoContent, w.postJSON("/api/shares/revoke", map[string]string{"id": v.ID}).StatusCode)
			assert.Empty(t, w.listShares(""))
		})
	}
}

func TestListSharesResponse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		publicURL string
		wantURL   string
	}{
		{name: "no public url"},
		{name: "public url", publicURL: "https://share.example.com", wantURL: "https://share.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(c *config.Config) { c.Public.URL = tt.publicURL })
			resp := e.writer().get("/api/shares")
			require.Equal(t, http.StatusOK, resp.StatusCode)
			var v struct {
				Shares    []shareView `json:"shares"`
				PublicURL *string     `json:"publicURL"`
			}
			require.NoError(t, resp.json(&v))
			assert.NotNil(t, v.Shares, "an empty list is [] rather than null")
			require.NotNil(t, v.PublicURL)
			assert.Equal(t, tt.wantURL, *v.PublicURL)
			assert.Equal(t, http.StatusUnauthorized, e.client().get("/api/shares").StatusCode)
		})
	}
}

func TestRevokeShare(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		user       string
		pass       string
		id         func(id string) string
		wantStatus int
	}{
		{name: "creator", user: writerName, pass: writerPass, wantStatus: http.StatusNoContent},
		{name: "other writer of the home", user: sharerName, pass: readerPass, wantStatus: http.StatusNoContent},
		{name: "read-only user of the home", user: viewerName, pass: readerPass, wantStatus: http.StatusForbidden},
		{name: "user of another home", user: ownerName, pass: readerPass, wantStatus: http.StatusNotFound},
		{name: "unknown id", user: writerName, pass: writerPass, id: func(string) string { return share.NewID() }, wantStatus: http.StatusNotFound},
		{name: "uppercase id", user: writerName, pass: writerPass, id: strings.ToUpper, wantStatus: http.StatusNotFound},
		{name: "empty id", user: writerName, pass: writerPass, id: func(string) string { return "" }, wantStatus: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := homesEnv(t)
			v := e.writer().createShare(map[string]any{"path": "a.txt"})
			id := v.ID
			if tt.id != nil {
				id = tt.id(id)
			}
			resp := e.loggedIn(tt.user, tt.pass).postJSON("/api/shares/revoke", map[string]string{"id": id})
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			link := e.publicClient().get("/share/" + v.ID + "/download")
			if tt.wantStatus == http.StatusNoContent {
				assert.Equal(t, http.StatusNotFound, link.StatusCode)
				assert.Empty(t, e.writer().listShares(""))
			} else {
				assert.Equal(t, http.StatusOK, link.StatusCode)
				assert.Equal(t, "alice-data", string(link.body))
			}
		})
	}
}

func TestShareHomeIsolation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// path is shared by alice; bob has a file of the same name.
		path string
		want string
	}{
		{name: "same name in both homes", path: "same.txt", want: "alice-same"},
		{name: "nested", path: "dir/inner.txt", want: "alice-inner"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := homesEnv(t)
			e.writeData("alice/same.txt", "alice-same")
			e.writeData("bob/same.txt", "bob-same")
			e.writeData("alice/dir/inner.txt", "alice-inner")
			v := e.writer().createShare(map[string]any{"path": tt.path})
			for _, c := range []*client{e.publicClient(), e.client(), e.loggedIn(ownerName, readerPass)} {
				resp := c.get("/share/" + v.ID + "/download")
				assert.Equal(t, http.StatusOK, resp.StatusCode)
				assert.Equal(t, tt.want, string(resp.body))
			}
			// Bob neither sees nor can revoke alice's share, and his own
			// changes do not touch it.
			bob := e.loggedIn(ownerName, readerPass)
			assert.Empty(t, bob.listShares(""))
			assert.Equal(t, http.StatusNoContent, bob.postJSON("/api/delete", map[string]any{"paths": []string{tt.path}}).StatusCode)
			assert.Equal(t, http.StatusNotFound, bob.postJSON("/api/shares/revoke", map[string]string{"id": v.ID}).StatusCode)
			assert.Equal(t, http.StatusOK, e.publicClient().get("/share/"+v.ID+"/download").StatusCode)
			// Symbolic links out of the home cannot be shared.
			resp := e.writer().postJSON("/api/shares", map[string]any{"path": "to-bob-file"})
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
			resp = e.writer().postJSON("/api/shares", map[string]any{"path": "to-bob/bob.txt"})
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		})
	}
}

func TestSharesFollowFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// op changes the files as alice after "docs/a.txt" was shared.
		op       func(c *client) *response
		wantPath string // "" if the share must be gone
		// recreate writes docs/a.txt again after op.
		recreate bool
	}{
		{
			name: "file moved",
			op: func(c *client) *response {
				return c.postJSON("/api/move", map[string]string{"from": "docs/a.txt", "to": "/b.txt"})
			},
			wantPath: "b.txt",
		},
		{
			name: "directory moved",
			op: func(c *client) *response {
				return c.postJSON("/api/move", map[string]string{"from": "docs", "to": "archive"})
			},
			wantPath: "archive/a.txt",
		},
		{
			name: "sibling moved",
			op: func(c *client) *response {
				return c.postJSON("/api/move", map[string]string{"from": "docs-2", "to": "x"})
			},
			wantPath: "docs/a.txt",
		},
		{
			name: "failed move",
			op: func(c *client) *response {
				return c.postJSON("/api/move", map[string]string{"from": "docs/a.txt", "to": "docs-2/a.txt"})
			},
			wantPath: "docs/a.txt",
		},
		{
			name: "file deleted",
			op: func(c *client) *response {
				return c.postJSON("/api/delete", map[string]any{"paths": []string{"docs/a.txt"}})
			},
		},
		{
			name: "directory deleted",
			op: func(c *client) *response {
				return c.postJSON("/api/delete", map[string]any{"paths": []string{"/docs/"}})
			},
		},
		{
			name: "file deleted and recreated",
			op: func(c *client) *response {
				return c.postJSON("/api/delete", map[string]any{"paths": []string{"docs/a.txt"}})
			},
			recreate: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.write("docs/a.txt", "shared")
			e.write("docs-2/a.txt", "other")
			alice := e.writer()
			v := alice.createShare(map[string]any{"path": "docs/a.txt"})
			tt.op(alice)
			if tt.recreate {
				e.write("docs/a.txt", "new content")
			}
			shares := alice.listShares("")
			pub := e.publicClient().get("/share/" + v.ID + "/download")
			if tt.wantPath == "" {
				assert.Empty(t, shares)
				assert.Equal(t, http.StatusNotFound, pub.StatusCode)
				assert.NotContains(t, string(pub.body), "new content")
				return
			}
			require.Len(t, shares, 1)
			assert.Equal(t, tt.wantPath, shares[0].Path)
			assert.Equal(t, http.StatusOK, pub.StatusCode)
			assert.Equal(t, "shared", string(pub.body))
		})
	}
}

func TestMePublic(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		public      config.PublicConfig
		wantURL     string
		wantEnabled bool
	}{
		{name: "not configured"},
		{name: "url only", public: config.PublicConfig{URL: "http://nas.local:8080"}, wantURL: "http://nas.local:8080"},
		{name: "listener", public: config.PublicConfig{Listen: "127.0.0.1:0", URL: "https://share.example.com/"}, wantURL: "https://share.example.com", wantEnabled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(c *config.Config) { c.Listen = "127.0.0.1:1"; c.Public = tt.public })
			resp := e.reader().get("/api/me")
			require.Equal(t, http.StatusOK, resp.StatusCode)
			var me struct {
				PublicURL     *string `json:"publicURL"`
				PublicEnabled *bool   `json:"publicEnabled"`
			}
			require.NoError(t, resp.json(&me))
			require.NotNil(t, me.PublicURL)
			require.NotNil(t, me.PublicEnabled)
			assert.Equal(t, tt.wantURL, *me.PublicURL)
			assert.Equal(t, tt.wantEnabled, *me.PublicEnabled)
		})
	}
}
