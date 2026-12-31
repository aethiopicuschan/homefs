package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/aethiopicuschan/homefs/internal/auth"
	"github.com/aethiopicuschan/homefs/internal/share"
	"github.com/aethiopicuschan/homefs/internal/storage"
	"github.com/aethiopicuschan/homefs/web"
)

const (
	// ShareCookie holds the unlock grant of a password-protected share. It
	// has no Path attribute, so browsers scope it to the directory of the
	// unlock URL: the share's own .../share/{id}, with or without a path
	// prefix added by a reverse proxy.
	ShareCookie = "homefs_share"
	// ShareResumeCookie holds the resume token issued with every counted
	// download of a share with a download limit. Like ShareCookie, it is
	// scoped to the share's own path.
	ShareResumeCookie = "homefs_resume"
	// ShareGrantTTL is how long an unlocked share stays unlocked.
	ShareGrantTTL = time.Hour
	// ShareUnlockMaxFailures is the number of failed unlocks allowed per
	// client IP and per share within ShareUnlockWindow.
	ShareUnlockMaxFailures = 5
	// ShareUnlockWindow is the window in which failed unlocks are counted.
	ShareUnlockWindow = 15 * time.Minute

	// shareUnavailable is the error of every share that cannot be served,
	// whatever the reason, so that responses do not tell them apart.
	shareUnavailable = "link not available"
)

// initShares sets up the share store (in memory unless WithShares was
// given) and the unlock state.
func (s *Server) initShares() {
	if s.shares == nil {
		// Open never fails without a path.
		s.shares, _ = share.Open("", s.now)
	}
	if s.shareCost == 0 {
		s.shareCost = bcrypt.DefaultCost
	}
	s.grants = s.state.Sessions("share-grant", ShareGrantTTL, s.now)
	s.unlockIPLimiter = s.state.Limiter("unlock-ip", ShareUnlockMaxFailures, ShareUnlockWindow, s.now)
	s.unlockShareLimiter = s.state.Limiter("unlock-share", ShareUnlockMaxFailures, ShareUnlockWindow, s.now)
	if s.resumeKey == nil {
		s.resumeKey = make([]byte, 32)
		_, _ = rand.Read(s.resumeKey) // never fails
	}
	s.publicAssets = map[string]bool{}
	for _, name := range web.SharePageAssets() {
		s.publicAssets[name] = true
	}
}

// PublicHandler returns a handler for the public listener. It serves share
// links (/share/{id} and below) and the static files of the share page only;
// every other request, including the web UI and the whole API, gets a plain
// 404. It shares its state (shares, unlocks, rate limits) with s. Client
// addresses are taken from X-Forwarded-For only if public.trust_proxy is set.
func (s *Server) PublicHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.serve(w, r, true, func(w http.ResponseWriter, r *http.Request) {
			p := r.URL.Path
			switch {
			case r.URL.RawPath != "" || strings.Contains(p, "%"):
				// Every valid public path is plain ASCII; reject escapes
				// such as %2e%2e or %2f outright.
				http.NotFound(w, r)
			case strings.HasPrefix(p, "/share/"):
				s.routeShare(w, r)
			case (r.Method == http.MethodGet || r.Method == http.MethodHead) && s.publicAssets[strings.TrimPrefix(p, "/")]:
				s.handleStatic(w, r)
			default:
				http.NotFound(w, r)
			}
		})
	})
}

// routeShare dispatches the requests below /share/ of both handlers.
func (s *Server) routeShare(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Cache-Control", "no-store")
	rest, ok := strings.CutPrefix(r.URL.Path, "/share/")
	if !ok || r.URL.RawPath != "" {
		http.NotFound(w, r)
		return
	}
	id, action, sub := strings.Cut(rest, "/")
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	switch {
	case id == "":
		http.NotFound(w, r)
	case !sub && get:
		s.handleSharePage(w, r, id)
	case action == "info" && r.Method == http.MethodGet:
		s.handleShareInfo(w, r, id)
	case action == "unlock" && r.Method == http.MethodPost:
		s.handleShareUnlock(w, r, id)
	case action == "download" && get:
		s.handleShareDownload(w, r, id)
	default:
		http.NotFound(w, r)
	}
}

// handleSharePage serves the share page. Links that are not available get
// the same page with status 404; the page then shows the error.
func (s *Server) handleSharePage(w http.ResponseWriter, r *http.Request, id string) {
	a, ok := s.assets[web.SharePage]
	if !ok {
		http.NotFound(w, r)
		return
	}
	status := http.StatusOK
	if _, ok := s.shares.Get(id); !ok {
		status = http.StatusNotFound
	}
	h := w.Header()
	h.Set("Content-Type", a.ctype)
	h.Set("Content-Length", strconv.Itoa(len(a.data)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(a.data)
	}
}

// shareInfo describes a shared file to the share page. The file details are
// only filled in once the share is unlocked.
type shareInfo struct {
	Name        string     `json:"name"`
	Size        int64      `json:"size"`
	ModTime     *time.Time `json:"modTime"`
	HasPassword bool       `json:"hasPassword"`
	Unlocked    bool       `json:"unlocked"`
	ExpiresAt   *time.Time `json:"expiresAt"`
	// RemainingDownloads is null for shares without a download limit.
	RemainingDownloads *int `json:"remainingDownloads"`
	// Previewable is "image", "video", "audio", "pdf", "text" or "".
	Previewable string `json:"previewable"`
}

// shareFile returns the share id and its file entry if the share is usable
// (active, or only resumable when resumable is set) and the file still
// exists as a regular file. ok is false in every other case.
func (s *Server) shareFile(r *http.Request, id string, resumable bool) (share.Share, *storage.Storage, storage.Entry, bool) {
	var sh share.Share
	var ok bool
	if resumable {
		sh, ok = s.shares.GetResumable(id)
	} else {
		sh, ok = s.shares.Get(id)
	}
	if !ok {
		return share.Share{}, nil, storage.Entry{}, false
	}
	st := s.homes[sh.Home]
	if st == nil {
		return share.Share{}, nil, storage.Entry{}, false
	}
	e, err := st.Stat(sh.Path)
	if err != nil || e.IsDir {
		s.logShareFileError(r, err)
		return share.Share{}, nil, storage.Entry{}, false
	}
	return sh, st, e, true
}

func (s *Server) logShareFileError(r *http.Request, err error) {
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, storage.ErrIsDir) && !errors.Is(err, storage.ErrNotDir) {
		s.logger.LogAttrs(r.Context(), slog.LevelError, "shared file not accessible",
			slog.String("path", redactPath(r.URL.Path)), slog.Any("error", err))
	}
}

// unlocked reports whether the request may access the file of sh.
func (s *Server) unlocked(r *http.Request, sh share.Share) bool {
	if !sh.HasPassword() {
		return true
	}
	c, err := r.Cookie(ShareCookie)
	if err != nil {
		return false
	}
	id, ok, err := s.grants.Lookup(r.Context(), c.Value)
	if err != nil {
		// Without the store, the share stays locked.
		s.logger.ErrorContext(r.Context(), "state store unavailable", "error", err)
		return false
	}
	return ok && id == sh.ID
}

func (s *Server) handleShareInfo(w http.ResponseWriter, r *http.Request, id string) {
	sh, _, e, ok := s.shareFile(r, id, false)
	if !ok {
		writeError(w, http.StatusNotFound, shareUnavailable)
		return
	}
	info := shareInfo{
		HasPassword: sh.HasPassword(),
		Unlocked:    s.unlocked(r, sh),
		ExpiresAt:   sh.ExpiresAt,
	}
	if n, limited := sh.Remaining(); limited {
		info.RemainingDownloads = &n
	}
	if info.Unlocked {
		info.Name = e.Name
		info.Size = e.Size
		info.ModTime = &e.ModTime
		info.Previewable = previewKind(e.Name)
	}
	writeJSON(w, http.StatusOK, info)
}

// previewKind returns how the share page can preview name inline.
func previewKind(name string) string {
	t := inlineType(name)
	switch {
	case t == "":
		return ""
	case t == textPlain:
		return "text"
	case t == "application/pdf":
		return "pdf"
	}
	kind, _, _ := strings.Cut(t, "/")
	return kind
}

type unlockRequest struct {
	Password string `json:"password"`
}

func (s *Server) handleShareUnlock(w http.ResponseWriter, r *http.Request, id string) {
	if r.Header.Get(CSRFHeader) != "1" {
		writeError(w, http.StatusForbidden, "missing "+CSRFHeader+" header")
		return
	}
	var req unlockRequest
	if !decodeJSONLimit(w, r, &req, maxLoginBody) {
		return
	}
	sh, _, _, ok := s.shareFile(r, id, false)
	if !ok {
		writeError(w, http.StatusNotFound, shareUnavailable)
		return
	}
	if !sh.HasPassword() {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ip := s.clientIP(r)
	perIP := s.limitUnlocksByIP(r)
	ctx := context.WithoutCancel(r.Context())
	// Reserve before running bcrypt, as for logins.
	if perIP {
		if ok, err := s.unlockIPLimiter.Reserve(ctx, ip); err != nil {
			s.stateUnavailable(w, r, err)
			return
		} else if !ok {
			s.tooManyUnlocks(w, r, s.unlockIPLimiter, ip)
			return
		}
	}
	if ok, err := s.unlockShareLimiter.Reserve(ctx, sh.ID); err != nil || !ok {
		if perIP {
			s.release(ctx, s.unlockIPLimiter, ip, false)
		}
		if err != nil {
			s.stateUnavailable(w, r, err)
		} else {
			s.tooManyUnlocks(w, r, s.unlockShareLimiter, sh.ID)
		}
		return
	}
	ok = auth.CheckPassword(sh.PasswordHash, req.Password)
	if perIP {
		s.release(ctx, s.unlockIPLimiter, ip, !ok)
	}
	s.release(ctx, s.unlockShareLimiter, sh.ID, !ok)
	if !ok {
		s.logger.WarnContext(r.Context(), "share unlock failed", "remote", ip, "public", isPublic(r))
		writeError(w, http.StatusUnauthorized, "wrong password")
		return
	}
	token, err := s.grants.Create(ctx, sh.ID)
	if err != nil {
		s.stateUnavailable(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:  ShareCookie,
		Value: token,
		// No Path: the default path of .../share/{id}/unlock is
		// .../share/{id}, which also works below a path prefix.
		MaxAge:   int(ShareGrantTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.isSecure(r),
		SameSite: http.SameSiteStrictMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

// limitUnlocksByIP reports whether failed unlocks of r count towards the
// limit of its client address. They do not for requests to the public
// handler that come from a loopback address while public.trust_proxy is
// off: those are relayed by a local tunnel daemon, so all Internet clients
// would share one limit and one visitor could lock out everybody. The limit
// per share still applies.
func (s *Server) limitUnlocksByIP(r *http.Request) bool {
	if !isPublic(r) || s.trustProxy(r) {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return true
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

func (s *Server) tooManyUnlocks(w http.ResponseWriter, r *http.Request, l auth.FailureLimiter, key string) {
	setRetryAfter(w, s.retryAfter(r, l, key))
	writeError(w, http.StatusTooManyRequests, "too many failed attempts, try again later")
}

// handleShareDownload sends the shared file. Every GET counts as a download
// except resumed ones: a single range starting after byte 0 that will be
// honored. For shares without a download limit, resumptions are always
// allowed. For shares with a limit, they are only free for clients holding
// the resume token (ShareResumeCookie) of an earlier counted download, as
// long as the share is resumable; other resumptions count like full
// downloads, so that the limit cannot be bypassed with ranges. HEAD never
// counts. Malformed ranges count (and get 416) rather than risk sending the
// whole file uncounted.
func (s *Server) handleShareDownload(w http.ResponseWriter, r *http.Request, id string) {
	sh, st, _, ok := s.shareFile(r, id, true)
	if !ok {
		writeError(w, http.StatusNotFound, shareUnavailable)
		return
	}
	if !s.unlocked(r, sh) {
		writeError(w, http.StatusUnauthorized, "password required")
		return
	}
	f, e, err := st.OpenFile(sh.Path)
	if err != nil {
		s.logShareFileError(r, err)
		writeError(w, http.StatusNotFound, shareUnavailable)
		return
	}
	defer f.Close()

	counting := countsAsDownload(r, e.ModTime)
	if !counting && sh.MaxDownloads > 0 && !s.validResumeToken(r, sh.ID) {
		// Nothing is sent for ranges starting after the end of the file
		// (416), so those need not count.
		start, _ := rangeStart(r.Header.Get("Range"))
		counting = start < e.Size
		if !counting && !sh.Active(s.now()) {
			writeError(w, http.StatusNotFound, shareUnavailable)
			return
		}
	}
	if counting && r.Method == http.MethodHead {
		// HEAD never counts, but answers like the GET it stands for.
		if !sh.Active(s.now()) {
			writeError(w, http.StatusNotFound, shareUnavailable)
			return
		}
	} else if counting {
		if _, err := s.shares.CountDownload(sh.ID); err != nil {
			if errors.Is(err, share.ErrNotFound) || errors.Is(err, share.ErrExhausted) {
				writeError(w, http.StatusNotFound, shareUnavailable)
				return
			}
			s.fail(w, r, err)
			return
		}
		if sh.MaxDownloads > 0 {
			s.setResumeToken(w, r, sh.ID)
		}
		// A counted download always sends the file: a 304 or 412 answer
		// would use up a download without delivering anything.
		for _, k := range []string{"If-None-Match", "If-Modified-Since", "If-Match", "If-Unmodified-Since"} {
			r.Header.Del(k)
		}
	}
	w.Header().Set("Content-Security-Policy", downloadCSP)
	serveFile(w, r, f, e, r.URL.Query().Get("inline") == "1")
}

// resumeToken returns the resume token of share id that is valid until exp:
// the expiry and an HMAC of it and the ID with a key that changes with every
// start of the server.
func (s *Server) resumeToken(id string, exp int64) string {
	e := strconv.FormatInt(exp, 10)
	m := hmac.New(sha256.New, s.resumeKey)
	m.Write([]byte(id + "\x00" + e))
	return e + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// setResumeToken issues a resume token of share id, valid for
// share.ResumeWindow.
func (s *Server) setResumeToken(w http.ResponseWriter, r *http.Request, id string) {
	http.SetCookie(w, &http.Cookie{
		Name:  ShareResumeCookie,
		Value: s.resumeToken(id, s.now().Add(share.ResumeWindow).Unix()),
		// No Path: the default path of .../share/{id}/download is
		// .../share/{id}.
		MaxAge:   int(share.ResumeWindow.Seconds()),
		HttpOnly: true,
		Secure:   s.isSecure(r),
		// Lax rather than Strict, so that download managers resuming a
		// download that was started from a link elsewhere still send it.
		SameSite: http.SameSiteLaxMode,
	})
}

// validResumeToken reports whether r carries an unexpired resume token of
// share id.
func (s *Server) validResumeToken(r *http.Request, id string) bool {
	for _, c := range r.CookiesNamed(ShareResumeCookie) {
		e, _, ok := strings.Cut(c.Value, ".")
		if !ok {
			continue
		}
		exp, err := strconv.ParseInt(e, 10, 64)
		if err != nil || s.now().Unix() >= exp {
			continue
		}
		if hmac.Equal([]byte(c.Value), []byte(s.resumeToken(id, exp))) {
			return true
		}
	}
	return false
}

// countsAsDownload reports whether a GET request counts as a download: all
// do except resumptions, i.e. requests for a single byte range that starts
// after byte 0 and that http.ServeContent will honor (an If-Range that does
// not match makes it send the whole file).
func countsAsDownload(r *http.Request, modTime time.Time) bool {
	rng := r.Header.Get("Range")
	if rng == "" {
		return true
	}
	start, ok := rangeStart(rng)
	if !ok || start == 0 {
		return true
	}
	if ir := r.Header.Get("If-Range"); ir != "" && !ifRangeMatches(ir, modTime) {
		return true
	}
	return false
}

// rangeStart parses a Range header holding a single range "bytes=N-" or
// "bytes=N-M" and returns N. Suffix ranges ("bytes=-N"), multiple ranges and
// malformed headers report false.
func rangeStart(header string) (int64, bool) {
	spec, ok := strings.CutPrefix(header, "bytes=")
	if !ok || strings.Contains(spec, ",") {
		return 0, false
	}
	first, last, ok := strings.Cut(strings.TrimSpace(spec), "-")
	if !ok {
		return 0, false
	}
	first, last = strings.TrimSpace(first), strings.TrimSpace(last)
	if first == "" {
		return 0, false
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil || start < 0 {
		return 0, false
	}
	if last != "" {
		end, err := strconv.ParseInt(last, 10, 64)
		if err != nil || end < start {
			return 0, false
		}
	}
	return start, true
}

// ifRangeMatches mirrors the If-Range check of http.ServeContent for
// responses without an ETag: only an HTTP date equal to the modification
// time (in seconds) matches.
func ifRangeMatches(ir string, modTime time.Time) bool {
	if strings.HasPrefix(ir, `"`) || strings.HasPrefix(ir, "W/") {
		return false
	}
	t, err := http.ParseTime(ir)
	if err != nil {
		return false
	}
	return !modTime.IsZero() && !modTime.Equal(time.Unix(0, 0)) && t.Unix() == modTime.Unix()
}

// redactPath replaces the share ID in /share/{id}/... with a placeholder:
// the ID is the secret of the link and must not end up in logs.
func redactPath(p string) string {
	rest, ok := strings.CutPrefix(p, "/share/")
	if !ok || rest == "" {
		return p
	}
	if _, action, sub := strings.Cut(rest, "/"); sub {
		return "/share/[redacted]/" + action
	}
	return "/share/[redacted]"
}
