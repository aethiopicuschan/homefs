// Package server implements the HomeFS HTTP handler: a JSON API for file
// operations plus the embedded single-page web UI.
package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/aethiopicuschan/homefs/internal/auth"
	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/share"
	"github.com/aethiopicuschan/homefs/internal/storage"
	"github.com/aethiopicuschan/homefs/internal/update"
	"github.com/aethiopicuschan/homefs/internal/userdb"
	"github.com/aethiopicuschan/homefs/web"
)

const (
	// CSRFHeader must be present (with value "1") on every mutating API request.
	CSRFHeader = "X-HomeFS-Request"
	// SessionCookie is the name of the session cookie.
	SessionCookie = "homefs_session"

	// LoginMaxFailures is the number of failed logins allowed per client IP
	// and per (user name, client IP) pair within LoginWindow.
	LoginMaxFailures = 5
	// LoginWindow is the window in which failed logins are counted.
	LoginWindow = 15 * time.Minute

	// SearchLimit is the maximum number of search results returned.
	SearchLimit = 200
	// maxJSONBody is the maximum size of a JSON request body.
	maxJSONBody = 1 << 20
	// maxLoginBody is the maximum size of a login request body.
	maxLoginBody = 4 << 10

	uiCSP = "default-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; " +
		"frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
)

// Server is the HomeFS http.Handler.
type Server struct {
	cfg   *config.Config
	homes map[string]*storage.Storage
	// users are the accounts (cfg.Users unless WithUsers).
	users userdb.DB
	// configUsers is the configuration file that still has [[users]]
	// entries, shown to admins ("" if none).
	configUsers string
	// state creates the stores below (in memory unless WithState).
	state       auth.StateStore
	sessions    auth.SessionStore
	ipLimiter   auth.FailureLimiter
	pairLimiter auth.FailureLimiter
	dummyCost   int
	logger      *slog.Logger
	now         func() time.Time
	version     string
	// checker looks up the latest release; nil reports none.
	checker *update.Checker
	// updater installs updates; nil means self-update is unavailable.
	updater Updater
	// restart is called after an update was installed and the response
	// was sent.
	restart func(update.Result)
	// restarter backs POST /api/restart; nil means restarting is
	// unavailable.
	restarter Restarter
	// instance identifies this process in /api/version, so that the web UI
	// notices when the server was restarted.
	instance string
	static   fs.FS
	assets   map[string]asset
	mux      *http.ServeMux

	shares *share.Store
	// grants maps the tokens of unlocked password-protected shares to the
	// share ID.
	grants auth.SessionStore
	// unlockIPLimiter and unlockShareLimiter count failed share unlocks per
	// client IP and per share ID.
	unlockIPLimiter    auth.FailureLimiter
	unlockShareLimiter auth.FailureLimiter
	// resumeKey signs the resume tokens of downloads.
	resumeKey []byte
	// shareCost is the bcrypt cost of share passwords.
	shareCost int
	// publicAssets are the static files served by the public handler.
	publicAssets map[string]bool
}

// Option configures a Server.
type Option func(*Server)

// WithLogger sets the logger used for request and error logs. The default is
// slog.Default().
func WithLogger(l *slog.Logger) Option {
	return func(s *Server) {
		if l != nil {
			s.logger = l
		}
	}
}

// WithClock sets the time source used for sessions and rate limiting.
func WithClock(now func() time.Time) Option {
	return func(s *Server) {
		if now != nil {
			s.now = now
		}
	}
}

// WithStatic replaces the embedded web UI file system (mainly for tests).
func WithStatic(fsys fs.FS) Option {
	return func(s *Server) {
		if fsys != nil {
			s.static = fsys
		}
	}
}

// WithVersion sets the version reported to signed-in users by /api/version.
// The default is "dev".
func WithVersion(v string) Option {
	return func(s *Server) {
		if v != "" {
			s.version = v
		}
	}
}

// WithUpdateChecker sets the checker that reports the latest release in
// /api/version. Without it, the latest version is always unknown ("").
func WithUpdateChecker(c *update.Checker) Option {
	return func(s *Server) {
		s.checker = c
	}
}

// WithUpdater enables POST /api/update for admins. After an update was
// installed and the response was flushed, restart is called (from the
// request goroutine) with the result; it must not block, and is expected to
// shut the server down gracefully and execute the new binary.
func WithUpdater(u Updater, restart func(update.Result)) Option {
	return func(s *Server) {
		s.updater = u
		s.restart = restart
	}
}

// WithRestart enables POST /api/restart for admins, which restarts the
// server with r.
func WithRestart(r Restarter) Option {
	return func(s *Server) {
		s.restarter = r
	}
}

// WithShares sets the store of share links. Without it, shares are kept in
// memory only and are lost on restart.
func WithShares(st *share.Store) Option {
	return func(s *Server) {
		if st != nil {
			s.shares = st
		}
	}
}

// WithState keeps sessions, unlocked shares and the failed login and unlock
// counters in st (e.g. Redis), instead of the memory of the process.
// Requests that need st fail with 503 while it cannot be reached.
func WithState(st auth.StateStore) Option {
	return func(s *Server) {
		if st != nil {
			s.state = st
		}
	}
}

// WithUsers sets the accounts allowed to log in. The default is the users
// of the configuration, kept in memory.
func WithUsers(db userdb.DB) Option {
	return func(s *Server) {
		if db != nil {
			s.users = db
		}
	}
}

// WithConfigUsers tells admins in the web UI that the configuration file at
// path still has [[users]] entries, which are ignored, so that they delete
// them.
func WithConfigUsers(path string) Option {
	return func(s *Server) {
		s.configUsers = path
	}
}

// WithResumeKey sets the key that signs the resume tokens of share
// downloads (at least 32 bytes). Servers with the same key accept each
// other's tokens, also after a restart. The default is a random key.
func WithResumeKey(key []byte) Option {
	return func(s *Server) {
		if len(key) >= 32 {
			s.resumeKey = key
		}
	}
}

// New returns a handler serving the API and the web UI, authenticating
// against the users of WithUsers (or else cfg). homes maps the home directory name of each user
// (config.User.HomeDir) to the storage holding that user's files; users that
// share a home share its storage. Every API request operates only on the
// storage of the authenticated user. The map is copied; the caller keeps
// ownership of the storages.
func New(cfg *config.Config, homes map[string]*storage.Storage, opts ...Option) *Server {
	s := &Server{
		cfg:     cfg,
		homes:   maps.Clone(homes),
		logger:  slog.Default(),
		now:     time.Now,
		version: "dev",
		static:  web.FS(),
		state:   auth.MemoryState{},
	}
	for _, opt := range opts {
		opt(s)
	}
	if s.users == nil {
		s.users = userdb.NewMemory(cfg.Users)
	}
	var id [8]byte
	_, _ = rand.Read(id[:]) // never fails
	s.instance = hex.EncodeToString(id[:])
	s.sessions = s.state.Sessions("session", cfg.SessionTTL.Duration, s.now)
	s.ipLimiter = s.state.Limiter("login-ip", LoginMaxFailures, LoginWindow, s.now)
	s.pairLimiter = s.state.Limiter("login-user", LoginMaxFailures, LoginWindow, s.now)
	// Unknown users are checked against a dummy hash with the highest cost
	// among the configured users, so that they take as long as known ones.
	s.dummyCost = bcrypt.DefaultCost
	if users := s.users.All(); len(users) > 0 {
		s.dummyCost = 0
		for _, u := range users {
			s.dummyCost = max(s.dummyCost, auth.HashCost(u.PasswordHash))
		}
	}
	s.assets = loadAssets(s.static, s.logger)
	s.initShares()
	s.routes()
	return s
}

func (s *Server) routes() {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/me", s.authed(s.handleMe))
	mux.HandleFunc("POST /api/password", s.authed(s.handleChangePassword))
	mux.HandleFunc("GET /api/version", s.authed(s.handleVersion))
	mux.HandleFunc("POST /api/version/check", s.authed(s.handleVersionCheck))
	mux.HandleFunc("POST /api/update", s.authed(s.adminOnly(s.handleUpdate)))
	mux.HandleFunc("POST /api/restart", s.authed(s.adminOnly(s.handleRestart)))
	mux.HandleFunc("GET /api/licenses", s.handleLicenses)
	mux.HandleFunc("GET /api/list", s.authed(s.handleList))
	mux.HandleFunc("GET /api/stat", s.authed(s.handleStat))
	mux.HandleFunc("GET /api/search", s.authed(s.handleSearch))
	mux.HandleFunc("GET /api/download", s.authed(s.handleDownload))
	mux.HandleFunc("GET /api/usage", s.authed(s.handleUsage))
	mux.HandleFunc("POST /api/upload", s.authed(s.writable(s.handleUpload)))
	mux.HandleFunc("POST /api/mkdir", s.authed(s.writable(s.handleMkdir)))
	mux.HandleFunc("POST /api/move", s.authed(s.writable(s.handleMove)))
	mux.HandleFunc("POST /api/delete", s.authed(s.writable(s.handleDelete)))
	mux.HandleFunc("GET /api/trash", s.authed(s.handleTrash))
	mux.HandleFunc("POST /api/trash/restore", s.authed(s.writable(s.handleRestore)))
	mux.HandleFunc("POST /api/trash/delete", s.authed(s.writable(s.handleDeleteTrash)))
	mux.HandleFunc("POST /api/trash/empty", s.authed(s.writable(s.handleEmptyTrash)))
	mux.HandleFunc("GET /api/shares", s.authed(s.handleListShares))
	mux.HandleFunc("POST /api/shares", s.authed(s.writable(s.handleCreateShare)))
	mux.HandleFunc("POST /api/shares/revoke", s.authed(s.writable(s.handleRevokeShare)))
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	mux.HandleFunc("GET /share/", s.routeShare)
	mux.HandleFunc("POST /share/", s.routeShare)
	mux.HandleFunc("GET /", s.handleStatic)
	s.mux = mux
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.serve(w, r, false, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			if !isSafeMethod(r.Method) && r.Header.Get(CSRFHeader) != "1" {
				writeError(w, http.StatusForbidden, "missing "+CSRFHeader+" header")
				return
			}
		}
		s.mux.ServeHTTP(w, r)
	})
}

// publicKey marks requests received by the public handler.
type publicKey struct{}

// isPublic reports whether r was received by the public handler.
func isPublic(r *http.Request) bool {
	v, _ := r.Context().Value(publicKey{}).(bool)
	return v
}

// serve logs the request, sets the security headers common to every
// response and calls next. public marks requests of the public handler.
func (s *Server) serve(w http.ResponseWriter, r *http.Request, public bool, next http.HandlerFunc) {
	if public {
		r = r.WithContext(context.WithValue(r.Context(), publicKey{}, true))
	}
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w}
	defer func() {
		attrs := []slog.Attr{
			slog.String("method", r.Method),
			slog.String("path", redactPath(r.URL.Path)),
			slog.Int("status", rec.status()),
			slog.Int64("bytes", rec.bytes),
			slog.Duration("duration", time.Since(start)),
			slog.String("remote", s.clientIP(r)),
		}
		if public {
			attrs = append(attrs, slog.Bool("public", true))
		}
		s.logger.LogAttrs(r.Context(), slog.LevelInfo, "request", attrs...)
	}()

	h := rec.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", uiCSP)
	next(rec, r)
}

func isSafeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// statusRecorder records the response status and size for logging.
type statusRecorder struct {
	http.ResponseWriter
	code  int
	bytes int64
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.code == 0 && code >= 200 {
		r.code = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.code == 0 {
		r.code = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

// ReadFrom keeps the sendfile fast path of the underlying writer for large
// downloads.
func (r *statusRecorder) ReadFrom(src io.Reader) (int64, error) {
	if r.code == 0 {
		r.code = http.StatusOK
	}
	var n int64
	var err error
	if rf, ok := r.ResponseWriter.(io.ReaderFrom); ok {
		n, err = rf.ReadFrom(src)
	} else {
		n, err = io.Copy(r.ResponseWriter, src)
	}
	r.bytes += n
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func (r *statusRecorder) status() int {
	if r.code == 0 {
		return http.StatusOK
	}
	return r.code
}
