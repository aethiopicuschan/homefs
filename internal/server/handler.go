// Package server implements the HomeFS HTTP handler: a JSON API for file
// operations plus the embedded single-page web UI.
package server

import (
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
	"github.com/aethiopicuschan/homefs/internal/storage"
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
	cfg         *config.Config
	homes       map[string]*storage.Storage
	sessions    *auth.Sessions
	ipLimiter   *auth.Limiter
	pairLimiter *auth.Limiter
	dummyCost   int
	logger      *slog.Logger
	now         func() time.Time
	static      fs.FS
	assets      map[string]asset
	mux         *http.ServeMux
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

// New returns a handler serving the API and the web UI, authenticating
// against the users in cfg. homes maps the home directory name of each user
// (config.User.HomeDir) to the storage holding that user's files; users that
// share a home share its storage. Every API request operates only on the
// storage of the authenticated user. The map is copied; the caller keeps
// ownership of the storages.
func New(cfg *config.Config, homes map[string]*storage.Storage, opts ...Option) *Server {
	s := &Server{
		cfg:    cfg,
		homes:  maps.Clone(homes),
		logger: slog.Default(),
		now:    time.Now,
		static: web.FS(),
	}
	for _, opt := range opts {
		opt(s)
	}
	s.sessions = auth.NewSessions(cfg.SessionTTL.Duration, s.now)
	s.ipLimiter = auth.NewLimiter(LoginMaxFailures, LoginWindow, s.now)
	s.pairLimiter = auth.NewLimiter(LoginMaxFailures, LoginWindow, s.now)
	// Unknown users are checked against a dummy hash with the highest cost
	// among the configured users, so that they take as long as known ones.
	s.dummyCost = bcrypt.DefaultCost
	if len(cfg.Users) > 0 {
		s.dummyCost = 0
		for _, u := range cfg.Users {
			s.dummyCost = max(s.dummyCost, auth.HashCost(u.PasswordHash))
		}
	}
	s.assets = loadAssets(s.static, s.logger)
	s.routes()
	return s
}

func (s *Server) routes() {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/me", s.authed(s.handleMe))
	mux.HandleFunc("GET /api/list", s.authed(s.handleList))
	mux.HandleFunc("GET /api/stat", s.authed(s.handleStat))
	mux.HandleFunc("GET /api/search", s.authed(s.handleSearch))
	mux.HandleFunc("GET /api/download", s.authed(s.handleDownload))
	mux.HandleFunc("GET /api/usage", s.authed(s.handleUsage))
	mux.HandleFunc("POST /api/upload", s.authed(s.writable(s.handleUpload)))
	mux.HandleFunc("POST /api/mkdir", s.authed(s.writable(s.handleMkdir)))
	mux.HandleFunc("POST /api/move", s.authed(s.writable(s.handleMove)))
	mux.HandleFunc("POST /api/delete", s.authed(s.writable(s.handleDelete)))
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	mux.HandleFunc("GET /", s.handleStatic)
	s.mux = mux
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w}
	defer func() {
		s.logger.LogAttrs(r.Context(), slog.LevelInfo, "request",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", rec.status()),
			slog.Int64("bytes", rec.bytes),
			slog.Duration("duration", time.Since(start)),
			slog.String("remote", s.clientIP(r)),
		)
	}()

	h := rec.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", uiCSP)

	if strings.HasPrefix(r.URL.Path, "/api/") {
		h.Set("Cache-Control", "no-store")
		if !isSafeMethod(r.Method) && r.Header.Get(CSRFHeader) != "1" {
			writeError(rec, http.StatusForbidden, "missing "+CSRFHeader+" header")
			return
		}
	}
	s.mux.ServeHTTP(rec, r)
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
