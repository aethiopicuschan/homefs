package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/aethiopicuschan/homefs/internal/auth"
	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/storage"
)

type sessionKey struct{}

// sessionInfo is what authed stores in the request context.
type sessionInfo struct {
	user config.User
	st   *storage.Storage
}

// currentUser returns the authenticated user stored in the request context.
func currentUser(r *http.Request) config.User {
	si, _ := r.Context().Value(sessionKey{}).(sessionInfo)
	return si.user
}

// userStorage returns the storage of the authenticated user's home. It is
// never nil inside handlers wrapped by authed.
func userStorage(r *http.Request) *storage.Storage {
	si, _ := r.Context().Value(sessionKey{}).(sessionInfo)
	return si.st
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type meResponse struct {
	Username string `json:"username"`
	ReadOnly bool   `json:"readOnly"`
	// Admin reports whether the user may update HomeFS.
	Admin bool `json:"admin"`
	// SelfUpdate reports whether the user is an admin and this server can
	// update itself (POST /api/update).
	SelfUpdate bool `json:"selfUpdate"`
	// SelfUpdateUnavailable explains to admins why SelfUpdate is false (""
	// otherwise, and always "" for other users).
	SelfUpdateUnavailable string `json:"selfUpdateUnavailable"`
	// MaxUploadSize is the upload request size limit in bytes (0 = none),
	// so that the UI can reject oversized files before sending them.
	MaxUploadSize int64 `json:"maxUploadSize"`
	// PublicURL is the configured base URL of share links ("" if unset).
	PublicURL string `json:"publicURL"`
	// PublicEnabled reports whether the public listener is configured.
	PublicEnabled bool `json:"publicEnabled"`
	// SessionsPersist reports whether sessions survive a restart (they are
	// kept in Redis), so that the UI does not warn about being signed out.
	SessionsPersist bool `json:"sessionsPersist"`
	// Restart reports whether the user is an admin and the server can
	// restart itself (POST /api/restart); RestartUnavailable explains to
	// admins why not ("" otherwise).
	Restart            bool   `json:"restart"`
	RestartUnavailable string `json:"restartUnavailable"`
	// ConfigUsers is, for admins, the configuration file that still has
	// [[users]] entries, which are ignored ("" if none, and always "" for
	// other users).
	ConfigUsers string `json:"configUsers"`
	// TrashEnabled reports whether deleting moves files to the trash, and
	// TrashRetentionDays after how many days they are deleted for good (0:
	// never).
	TrashEnabled       bool `json:"trashEnabled"`
	TrashRetentionDays int  `json:"trashRetentionDays"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decodeJSONLimit(w, r, &req, maxLoginBody) {
		return
	}
	ip := s.clientIP(r)
	// Releases must happen even if the client goes away meanwhile.
	ctx := context.WithoutCancel(r.Context())
	// Reserve the attempts before running bcrypt, so that concurrent
	// requests cannot all pass the limiter before any failure is recorded.
	if ok, err := s.ipLimiter.Reserve(ctx, ip); err != nil {
		s.stateUnavailable(w, r, err)
		return
	} else if !ok {
		s.tooManyLogins(w, r, s.ipLimiter, ip)
		return
	}
	if len(req.Username) > config.MaxUserNameLength {
		// No configured user can have this name. Reject it before it is
		// used as a limiter key or logged.
		auth.DummyCheckCost(req.Password, s.dummyCost)
		s.release(ctx, s.ipLimiter, ip, true)
		s.logger.WarnContext(r.Context(), "login failed", "user_length", len(req.Username), "remote", ip)
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	// Failures are counted per (user, client) pair rather than per user, so
	// that nobody can lock a user out from another address.
	pair := req.Username + "\x00" + ip
	if ok, err := s.pairLimiter.Reserve(ctx, pair); err != nil || !ok {
		s.release(ctx, s.ipLimiter, ip, false)
		if err != nil {
			s.stateUnavailable(w, r, err)
		} else {
			s.tooManyLogins(w, r, s.pairLimiter, pair)
		}
		return
	}
	user, ok := s.users.User(req.Username)
	if ok {
		ok = auth.CheckPassword(user.PasswordHash, req.Password)
		if ok && s.homes[user.HomeDir()] == nil {
			// The user was added to the users file after the start.
			s.logger.WarnContext(r.Context(), "the user was added after homefs started; restart homefs to let the user log in", "user", user.Name)
			ok = false
		}
	} else {
		// Spend at least as much time as for a real user to avoid user
		// enumeration.
		auth.DummyCheckCost(req.Password, s.dummyCost)
	}
	s.release(ctx, s.ipLimiter, ip, !ok)
	s.release(ctx, s.pairLimiter, pair, !ok)
	if !ok {
		s.logger.WarnContext(r.Context(), "login failed", "user", req.Username, "remote", ip)
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	if err := s.pairLimiter.Reset(ctx, pair); err != nil {
		s.logger.WarnContext(r.Context(), "resetting the failed logins failed", "error", err)
	}
	if !s.startSession(ctx, w, r, user) {
		return
	}
	s.logger.InfoContext(r.Context(), "login", "user", user.Name, "remote", ip)
	w.WriteHeader(http.StatusNoContent)
}

// sessionSubject is the subject of the sessions of u: the user name and a
// fingerprint of the password hash. Changing the password (in the web UI, with
// "homefs user passwd" or by hand) thus ends every session started with the
// old one, on every server that shares the session store.
func sessionSubject(u config.User) string {
	sum := sha256.Sum256([]byte(u.PasswordHash))
	return u.Name + "\x00" + hex.EncodeToString(sum[:8])
}

// startSession creates a session for u and sets its cookie. On failure it
// answers the request and returns false.
func (s *Server) startSession(ctx context.Context, w http.ResponseWriter, r *http.Request, u config.User) bool {
	token, err := s.sessions.Create(ctx, sessionSubject(u))
	if err != nil {
		s.stateUnavailable(w, r, err)
		return false
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   int(s.sessions.TTL().Seconds()),
		HttpOnly: true,
		Secure:   s.isSecure(r),
		// Lax rather than Strict: an installed PWA on Android opens links
		// with target=_blank through an intent, which Chrome treats as a
		// cross-site navigation, so a Strict cookie would be missing when a
		// file is opened in a new tab. Lax only adds the cookie to top-level
		// GET navigations; every mutating request still needs CSRFHeader.
		SameSite: http.SameSiteLaxMode,
	})
	return true
}

func (s *Server) tooManyLogins(w http.ResponseWriter, r *http.Request, l auth.FailureLimiter, key string) {
	setRetryAfter(w, s.retryAfter(r, l, key))
	writeError(w, http.StatusTooManyRequests, "too many failed login attempts, try again later")
}

// retryAfter returns how long until key is allowed by l again, or a minute
// if the state store cannot tell.
func (s *Server) retryAfter(r *http.Request, l auth.FailureLimiter, key string) time.Duration {
	d, err := l.RetryAfter(r.Context(), key)
	if err != nil {
		s.logger.WarnContext(r.Context(), "state store unavailable", "error", err)
		return time.Minute
	}
	return d
}

// setRetryAfter sets the Retry-After header to d, rounded up to a second.
func setRetryAfter(w http.ResponseWriter, d time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(d.Seconds())))))
}

// release ends an attempt reserved with l.Reserve. A failure is logged: the
// reservation expires on its own.
func (s *Server) release(ctx context.Context, l auth.FailureLimiter, key string, failed bool) {
	if err := l.Release(ctx, key, failed); err != nil {
		s.logger.ErrorContext(ctx, "state store unavailable", "error", err)
	}
}

// stateUnavailable answers 503 when the state store (Redis) cannot be
// reached. Access is denied rather than granted without it.
func (s *Server) stateUnavailable(w http.ResponseWriter, r *http.Request, err error) {
	s.logger.ErrorContext(r.Context(), "state store unavailable", "error", err)
	w.Header().Set("Retry-After", "5")
	writeError(w, http.StatusServiceUnavailable, "session store unavailable, try again later")
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(SessionCookie); err == nil {
		// Keep the cookie if the session could not be removed, so that
		// signing out can be retried.
		if err := s.sessions.Delete(context.WithoutCancel(r.Context()), c.Value); err != nil {
			s.stateUnavailable(w, r, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.isSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var selfUpdate bool
	var unavailable, configUsers, restartUnavailable string
	var restart bool
	if u.Admin {
		configUsers = s.configUsers
		if err := s.restartAvailable(); err != nil {
			restartUnavailable = err.Error()
		} else {
			restart = true
		}
		if err := s.selfUpdateSupported(); err != nil {
			unavailable = err.Error()
		} else {
			selfUpdate = true
		}
	}
	writeJSON(w, http.StatusOK, meResponse{
		Username:              u.Name,
		ReadOnly:              u.ReadOnly,
		Admin:                 u.Admin,
		SelfUpdate:            selfUpdate,
		SelfUpdateUnavailable: unavailable,
		MaxUploadSize:         s.cfg.MaxUploadSize,
		PublicURL:             s.cfg.Public.BaseURL(),
		PublicEnabled:         s.cfg.Public.Enabled(),
		SessionsPersist:       s.sessionsPersist(),
		TrashEnabled:          s.cfg.Trash.Enabled,
		TrashRetentionDays:    s.cfg.Trash.RetentionDays,
		ConfigUsers:           configUsers,
		Restart:               restart,
		RestartUnavailable:    restartUnavailable,
	})
}

// authed requires a valid session and stores the user and the storage of
// the user's home in the request context. The storage is chosen only from
// the session's user, never from request input.
func (s *Server) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(SessionCookie)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "not logged in")
			return
		}
		subject, ok, err := s.sessions.Lookup(r.Context(), c.Value)
		if err != nil {
			s.stateUnavailable(w, r, err)
			return
		}
		if !ok {
			writeError(w, http.StatusUnauthorized, "session expired")
			return
		}
		name, _, _ := strings.Cut(subject, "\x00")
		user, ok := s.users.User(name)
		if !ok || sessionSubject(user) != subject {
			// The user was removed or the password changed.
			if err := s.sessions.Delete(r.Context(), c.Value); err != nil {
				s.logger.WarnContext(r.Context(), "state store unavailable", "error", err)
			}
			writeError(w, http.StatusUnauthorized, "session expired")
			return
		}
		st := s.homes[user.HomeDir()]
		if st == nil {
			s.logger.ErrorContext(r.Context(), "no storage for the home of the user", "user", user.Name, "home", user.HomeDir())
			writeError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, sessionInfo{user: user, st: st})))
	}
}

// writable rejects read-only users.
func (s *Server) writable(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if currentUser(r).ReadOnly {
			writeError(w, http.StatusForbidden, "read-only user")
			return
		}
		next(w, r)
	}
}

// adminOnly rejects users that are not admins.
func (s *Server) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			writeError(w, http.StatusForbidden, "admin only")
			return
		}
		next(w, r)
	}
}

// trustProxy reports whether forwarding headers are trusted for r: the
// top-level trust_proxy applies to the main handler, public.trust_proxy to
// the public one.
func (s *Server) trustProxy(r *http.Request) bool {
	if isPublic(r) {
		return s.cfg.Public.TrustProxy
	}
	return s.cfg.TrustProxy
}

// clientIP returns the client address. When trust_proxy is enabled, it is
// the rightmost X-Forwarded-For entry, which was added by the reverse proxy
// itself; entries further left are supplied by the client and can be forged.
// Otherwise (or if that entry is not an IP address) it is the host of
// RemoteAddr.
func (s *Server) clientIP(r *http.Request) string {
	if s.trustProxy(r) {
		if values := r.Header.Values("X-Forwarded-For"); len(values) > 0 {
			last := values[len(values)-1]
			if i := strings.LastIndexByte(last, ','); i >= 0 {
				last = last[i+1:]
			}
			if addr, err := netip.ParseAddr(strings.TrimSpace(last)); err == nil {
				return addr.Unmap().WithZone("").String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// isSecure reports whether the client connection uses HTTPS.
func (s *Server) isSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return s.trustProxy(r) && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

// sessionsPersist reports whether sessions are kept outside of the process.
func (s *Server) sessionsPersist() bool {
	_, inMemory := s.state.(auth.MemoryState)
	return !inMemory
}
