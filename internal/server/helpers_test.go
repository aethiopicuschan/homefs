package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/aethiopicuschan/homefs/internal/auth"
	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/share"
	"github.com/aethiopicuschan/homefs/internal/storage"
	"github.com/aethiopicuschan/homefs/internal/update"
	"github.com/aethiopicuschan/homefs/internal/userdb"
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
	// users is the users file of the server, in dataDir.
	users *userdb.File
	h     *server.Server
	srv   *httptest.Server
	// public serves the public handler of h.
	public *httptest.Server
	shares *share.Store
	clock  *clock
	logs   *syncBuffer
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
	return newEnvWithOptions(t, nil, modify...)
}

// newEnvWithOptions is newEnv with extra server options, applied after the
// defaults.
func newEnvWithOptions(t *testing.T, opts []server.Option, modify ...func(*config.Config)) *testEnv {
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
	writer := cfg.Users[0]
	if i := slices.IndexFunc(cfg.Users, func(u config.User) bool { return u.Name == writerName }); i >= 0 {
		writer = cfg.Users[i]
	}
	dir := filepath.Join(dataDir, writer.HomeDir())
	st := homes[writer.HomeDir()]
	c := &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	logs := &syncBuffer{}
	shares, err := share.Open(filepath.Join(dataDir, share.FileName), c.Now)
	require.NoError(t, err)
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	require.NoError(t, userdb.Create(dataDir, cfg.Users))
	users, err := userdb.Open(dataDir, logger)
	require.NoError(t, err)
	h := server.New(cfg, homes, append([]server.Option{
		server.WithLogger(logger),
		server.WithUsers(users),
		server.WithClock(c.Now),
		server.WithShares(shares),
		server.WithShareHashCost(bcrypt.MinCost),
	}, opts...)...)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	public := httptest.NewServer(h.PublicHandler())
	t.Cleanup(public.Close)
	return &testEnv{
		t: t, dataDir: dataDir, dir: dir, st: st, homes: homes, cfg: cfg, users: users, h: h, srv: srv,
		public: public, shares: shares, clock: c, logs: logs,
	}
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
	e *testEnv
	// base is the URL of the server the client talks to.
	base string
	hc   *http.Client
	// headers are added to every request.
	headers map[string]string
}

func (e *testEnv) client() *client {
	jar, err := cookiejar.New(nil)
	require.NoError(e.t, err)
	// An own transport: httptest.Server.Close closes the idle connections
	// of http.DefaultTransport, which breaks requests of parallel tests
	// that are about to reuse one.
	tr := &http.Transport{}
	e.t.Cleanup(tr.CloseIdleConnections)
	return &client{e: e, base: e.srv.URL, hc: &http.Client{Jar: jar, Transport: tr}, headers: map[string]string{server.CSRFHeader: "1"}}
}

// publicClient returns a client of the public handler.
func (e *testEnv) publicClient() *client {
	c := e.client()
	c.base = e.public.URL
	return c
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
	req, err := http.NewRequest(method, c.base+target, body)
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

// shareView is the JSON shape of a share returned by the API.
type shareView struct {
	ID           string     `json:"id"`
	Path         string     `json:"path"`
	Owner        string     `json:"owner"`
	CreatedAt    time.Time  `json:"createdAt"`
	ExpiresAt    *time.Time `json:"expiresAt"`
	HasPassword  bool       `json:"hasPassword"`
	MaxDownloads int        `json:"maxDownloads"`
	Downloads    int        `json:"downloads"`
	Exhausted    bool       `json:"exhausted"`
	URL          string     `json:"url"`
}

// createShare creates a share through the API and returns it.
func (c *client) createShare(body map[string]any) shareView {
	c.e.t.Helper()
	resp := c.postJSON("/api/shares", body)
	require.Equal(c.e.t, http.StatusCreated, resp.StatusCode, string(resp.body))
	var v struct {
		Share shareView `json:"share"`
	}
	require.NoError(c.e.t, resp.json(&v))
	return v.Share
}

// listShares returns the shares visible to c, with an optional query.
func (c *client) listShares(query string) []shareView {
	c.e.t.Helper()
	resp := c.get("/api/shares" + query)
	require.Equal(c.e.t, http.StatusOK, resp.StatusCode, string(resp.body))
	var v struct {
		Shares []shareView `json:"shares"`
	}
	require.NoError(c.e.t, resp.json(&v))
	return v.Shares
}

// shareInfo is the JSON shape of /share/{id}/info.
type shareInfo struct {
	Name               string     `json:"name"`
	Size               int64      `json:"size"`
	ModTime            *time.Time `json:"modTime"`
	HasPassword        bool       `json:"hasPassword"`
	Unlocked           bool       `json:"unlocked"`
	ExpiresAt          *time.Time `json:"expiresAt"`
	RemainingDownloads *int       `json:"remainingDownloads"`
	Previewable        string     `json:"previewable"`
}

// unlock posts password to the unlock endpoint of share id.
func (c *client) unlock(id, password string) *response {
	c.e.t.Helper()
	return c.postJSON("/share/"+id+"/unlock", map[string]string{"password": password})
}

// shareCookie returns the share grant cookie of resp, if any.
func shareCookie(resp *response) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == server.ShareCookie {
			return c
		}
	}
	return nil
}

// chtimes sets the modification time of a file below the writer's home.
func chtimes(e *testEnv, rel string, mod time.Time) error {
	return os.Chtimes(filepath.Join(e.dir, filepath.FromSlash(rel)), mod, mod)
}

// fakeUpdater is a server.Updater with canned answers.
type fakeUpdater struct {
	mu        sync.Mutex
	supported error
	result    update.Result
	err       error
	calls     int
}

func (f *fakeUpdater) Supported() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.supported
}

func (f *fakeUpdater) Update(context.Context) (update.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.result, f.err
}

func (f *fakeUpdater) updateCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// makeAdmin turns the writer into an admin.
func makeAdmin(c *config.Config) {
	for i := range c.Users {
		if c.Users[i].Name == writerName {
			c.Users[i].Admin = true
		}
	}
}

// makeReaderAdmin turns the read-only reader into an admin.
func makeReaderAdmin(c *config.Config) {
	for i := range c.Users {
		if c.Users[i].Name == readerName {
			c.Users[i].Admin = true
		}
	}
}

// releaseAPI serves a GitHub "latest release" response with status and body
// and counts the requests.
func releaseAPI(t *testing.T, status int, body string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

// tagAPI serves a successful GitHub "latest release" response with a tag
// that can be changed, and counts the requests.
type tagAPI struct {
	*httptest.Server
	tag      atomic.Pointer[string]
	requests atomic.Int64
}

func newTagAPI(t *testing.T, tag string) *tagAPI {
	t.Helper()
	a := &tagAPI{}
	a.tag.Store(&tag)
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		a.requests.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]string{"tag_name": *a.tag.Load()})
	}))
	t.Cleanup(a.Close)
	return a
}

func (a *tagAPI) set(tag string) { a.tag.Store(&tag) }

// errStateDown is returned by downState while it is down.
var errStateDown = errors.New("state store down")

// downState is an in-memory auth.StateStore that fails every operation
// while down is set, like Redis that cannot be reached.
type downState struct {
	down atomic.Bool
}

func (d *downState) Sessions(name string, ttl time.Duration, now func() time.Time) auth.SessionStore {
	return &downSessions{d: d, s: auth.MemoryState{}.Sessions(name, ttl, now)}
}

func (d *downState) Limiter(name string, maxFailures int, window time.Duration, now func() time.Time) auth.FailureLimiter {
	return &downLimiter{d: d, l: auth.MemoryState{}.Limiter(name, maxFailures, window, now)}
}

func (d *downState) err() error {
	if d.down.Load() {
		return errStateDown
	}
	return nil
}

type downSessions struct {
	d *downState
	s auth.SessionStore
}

func (s *downSessions) TTL() time.Duration { return s.s.TTL() }

func (s *downSessions) Create(ctx context.Context, subject string) (string, error) {
	if err := s.d.err(); err != nil {
		return "", err
	}
	return s.s.Create(ctx, subject)
}

func (s *downSessions) Lookup(ctx context.Context, token string) (string, bool, error) {
	if err := s.d.err(); err != nil {
		return "", false, err
	}
	return s.s.Lookup(ctx, token)
}

func (s *downSessions) Delete(ctx context.Context, token string) error {
	if err := s.d.err(); err != nil {
		return err
	}
	return s.s.Delete(ctx, token)
}

func (s *downSessions) DeleteSubject(ctx context.Context, subject string) error {
	if err := s.d.err(); err != nil {
		return err
	}
	return s.s.DeleteSubject(ctx, subject)
}

type downLimiter struct {
	d *downState
	l auth.FailureLimiter
}

func (l *downLimiter) Reserve(ctx context.Context, key string) (bool, error) {
	if err := l.d.err(); err != nil {
		return false, err
	}
	return l.l.Reserve(ctx, key)
}

func (l *downLimiter) Release(ctx context.Context, key string, failed bool) error {
	if err := l.d.err(); err != nil {
		return err
	}
	return l.l.Release(ctx, key, failed)
}

func (l *downLimiter) RetryAfter(ctx context.Context, key string) (time.Duration, error) {
	if err := l.d.err(); err != nil {
		return 0, err
	}
	return l.l.RetryAfter(ctx, key)
}

func (l *downLimiter) Reset(ctx context.Context, key string) error {
	if err := l.d.err(); err != nil {
		return err
	}
	return l.l.Reset(ctx, key)
}

// withTrash enables the trash, keeping items for days days (0: forever).
func withTrash(days int) func(*config.Config) {
	return func(c *config.Config) {
		c.Trash = config.TrashConfig{Enabled: true, RetentionDays: days}
	}
}

// trashView is the JSON shape of GET /api/trash.
type trashView struct {
	Enabled       bool                `json:"enabled"`
	RetentionDays int                 `json:"retentionDays"`
	Items         []storage.TrashItem `json:"items"`
	Size          int64               `json:"size"`
}

// trash returns the trash visible to c.
func (c *client) trash() trashView {
	c.e.t.Helper()
	resp := c.get("/api/trash")
	require.Equal(c.e.t, http.StatusOK, resp.StatusCode, string(resp.body))
	var v trashView
	require.NoError(c.e.t, resp.json(&v))
	return v
}

// trashItems deletes paths through the API (with the trash enabled) and
// returns the trashed items.
func (c *client) trashItems(paths ...string) []storage.TrashItem {
	c.e.t.Helper()
	resp := c.postJSON("/api/delete", map[string]any{"paths": paths})
	require.Equal(c.e.t, http.StatusOK, resp.StatusCode, string(resp.body))
	var v struct {
		Items []storage.TrashItem `json:"items"`
	}
	require.NoError(c.e.t, resp.json(&v))
	return v.Items
}

// trashIDs returns the IDs of items.
func trashIDs(items []storage.TrashItem) []string {
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	return ids
}
