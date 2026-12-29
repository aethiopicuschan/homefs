package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/storage"
)

const (
	writerName = "alice"
	writerPass = "alice-password"
	readerName = "bob"
	readerPass = "bob-password"
)

// hashes are computed once with the minimum bcrypt cost to keep tests fast.
var hashes = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	for _, pw := range []string{writerPass, readerPass} {
		h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
		if err != nil {
			panic(err)
		}
		out[pw] = string(h)
	}
	return out
})

// clock is a manually advanced time source.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// testEnv is a running server over a temporary data directory.
type testEnv struct {
	t *testing.T
	// dataDir is the data directory holding the homes.
	dataDir string
	// dir is the home directory of writerName, and st its storage.
	dir   string
	st    *storage.Storage
	homes map[string]*storage.Storage
	cfg   *config.Config
	h     http.Handler
	srv   *httptest.Server
	clock *clock
	logs  *syncBuffer
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// newEnv starts a server whose read-only reader shares the home of the
// writer, unless modify changes the users. Every distinct home gets its own
// storage below a temporary data directory.
func newEnv(t *testing.T, modify ...func(*config.Config)) *testEnv {
	t.Helper()
	dataDir := t.TempDir()
	cfg := &config.Config{
		Listen:     ":0",
		DataDir:    dataDir,
		SessionTTL: config.Duration{Duration: time.Hour},
		Users: []config.User{
			{Name: writerName, PasswordHash: hashes()[writerPass]},
			{Name: readerName, PasswordHash: hashes()[readerPass], ReadOnly: true, Home: writerName},
		},
	}
	for _, m := range modify {
		m(cfg)
	}
	require.NoError(t, cfg.Validate())
	homes := map[string]*storage.Storage{}
	for _, u := range cfg.Users {
		if homes[u.HomeDir()] != nil {
			continue
		}
		st, err := storage.Open(filepath.Join(dataDir, u.HomeDir()))
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		homes[u.HomeDir()] = st
	}
	writer, ok := cfg.User(writerName)
	if !ok {
		writer = cfg.Users[0]
	}
	dir := filepath.Join(dataDir, writer.HomeDir())
	st := homes[writer.HomeDir()]
	c := &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	logs := &syncBuffer{}
	h := server.New(cfg, homes,
		server.WithLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))),
		server.WithClock(c.Now),
	)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &testEnv{t: t, dataDir: dataDir, dir: dir, st: st, homes: homes, cfg: cfg, h: h, srv: srv, clock: c, logs: logs}
}

// write creates a file below the writer's home.
func (e *testEnv) write(rel, content string) {
	e.t.Helper()
	e.writeData(path.Join(filepath.Base(e.dir), rel), content)
}

// writeData creates a file below the data directory (rel starts with the
// home directory name).
func (e *testEnv) writeData(rel, content string) {
	e.t.Helper()
	p := filepath.Join(e.dataDir, filepath.FromSlash(rel))
	require.NoError(e.t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(e.t, os.WriteFile(p, []byte(content), 0o644))
}

// mkdir creates a directory below the writer's home.
func (e *testEnv) mkdir(rel string) {
	e.t.Helper()
	require.NoError(e.t, os.MkdirAll(filepath.Join(e.dir, filepath.FromSlash(rel)), 0o755))
}

// read returns the content of a file below the writer's home.
func (e *testEnv) read(rel string) (string, error) {
	return e.readData(path.Join(filepath.Base(e.dir), rel))
}

// readData returns the content of a file below the data directory.
func (e *testEnv) readData(rel string) (string, error) {
	b, err := os.ReadFile(filepath.Join(e.dataDir, filepath.FromSlash(rel)))
	return string(b), err
}

// client is an HTTP client with its own cookie jar.
type client struct {
	e  *testEnv
	hc *http.Client
	// headers are added to every request.
	headers map[string]string
}

func (e *testEnv) client() *client {
	jar, err := cookiejar.New(nil)
	require.NoError(e.t, err)
	return &client{e: e, hc: &http.Client{Jar: jar}, headers: map[string]string{server.CSRFHeader: "1"}}
}

// loggedIn returns a client logged in as user.
func (e *testEnv) loggedIn(user, pass string) *client {
	e.t.Helper()
	c := e.client()
	resp := c.postJSON("/api/login", map[string]string{"username": user, "password": pass})
	require.Equal(e.t, http.StatusNoContent, resp.StatusCode)
	return c
}

func (e *testEnv) writer() *client { return e.loggedIn(writerName, writerPass) }
func (e *testEnv) reader() *client { return e.loggedIn(readerName, readerPass) }

type response struct {
	*http.Response
	body []byte
}

func (r *response) json(v any) error {
	return json.Unmarshal(r.body, v)
}

func (r *response) errorMessage() string {
	var v struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(r.body, &v)
	return v.Error
}

// do sends a request and reads the whole response body.
func (c *client) do(method, target string, body io.Reader, headers map[string]string) *response {
	c.e.t.Helper()
	req, err := http.NewRequest(method, c.e.srv.URL+target, body)
	require.NoError(c.e.t, err)
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := c.hc.Do(req)
	require.NoError(c.e.t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(c.e.t, err)
	return &response{Response: resp, body: b}
}

func (c *client) get(target string) *response {
	c.e.t.Helper()
	return c.do(http.MethodGet, target, nil, nil)
}

func (c *client) postJSON(target string, v any) *response {
	c.e.t.Helper()
	b, err := json.Marshal(v)
	require.NoError(c.e.t, err)
	return c.do(http.MethodPost, target, bytes.NewReader(b), map[string]string{"Content-Type": "application/json"})
}

// part is one part of a multipart upload body.
type part struct {
	field    string
	filename string // empty for a text field
	content  string
}

// multipartBody encodes parts and returns the body with its Content-Type.
func multipartBody(t *testing.T, parts ...part) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts {
		var w io.Writer
		var err error
		if p.filename == "" {
			w, err = mw.CreateFormField(p.field)
		} else {
			w, err = mw.CreateFormFile(p.field, p.filename)
		}
		require.NoError(t, err)
		_, err = io.Copy(w, strings.NewReader(p.content))
		require.NoError(t, err)
	}
	require.NoError(t, mw.Close())
	return &buf, mw.FormDataContentType()
}

// upload posts a multipart upload.
func (c *client) upload(target string, parts ...part) *response {
	c.e.t.Helper()
	body, ctype := multipartBody(c.e.t, parts...)
	return c.do(http.MethodPost, target, body, map[string]string{"Content-Type": ctype})
}

// newTLSServer serves the handler of e over HTTPS.
func newTLSServer(t *testing.T, e *testEnv) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(e.h)
	t.Cleanup(srv.Close)
	return srv
}

func stringReader(s string) io.Reader {
	return strings.NewReader(s)
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}

func discardLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}
