package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/aethiopicuschan/homefs/internal/auth"
	"github.com/aethiopicuschan/homefs/internal/share"
	"github.com/aethiopicuschan/homefs/internal/storage"
)

// maxExpiresIn is the longest share lifetime in seconds.
const maxExpiresIn = int64(share.MaxTTL / time.Second)

type createShareRequest struct {
	Path string `json:"path"`
	// ExpiresIn is the lifetime in seconds; 0 means the link never expires.
	ExpiresIn int64 `json:"expiresIn"`
	// Password protects the link if not empty.
	Password string `json:"password"`
	// MaxDownloads limits the number of downloads; 0 means unlimited.
	MaxDownloads int `json:"maxDownloads"`
}

type revokeShareRequest struct {
	ID string `json:"id"`
}

// shareView is the API representation of a share. It never contains the
// password hash.
type shareView struct {
	ID           string     `json:"id"`
	Path         string     `json:"path"`
	Owner        string     `json:"owner"`
	CreatedAt    time.Time  `json:"createdAt"`
	ExpiresAt    *time.Time `json:"expiresAt"`
	HasPassword  bool       `json:"hasPassword"`
	MaxDownloads int        `json:"maxDownloads"`
	Downloads    int        `json:"downloads"`
	// Exhausted reports that the download limit is reached. Such shares
	// are listed while they still serve resumed downloads, so that they
	// can be revoked.
	Exhausted bool `json:"exhausted"`
	// URL is the link: public.url + "/share/" + ID, or a path relative to
	// the server's origin when public.url is not set.
	URL string `json:"url"`
}

type shareResponse struct {
	Share shareView `json:"share"`
}

type sharesResponse struct {
	Shares []shareView `json:"shares"`
	// PublicURL is the configured base URL of share links ("" if unset).
	PublicURL string `json:"publicURL"`
}

func (s *Server) shareURL(id string) string {
	return s.cfg.Public.BaseURL() + "/share/" + id
}

func (s *Server) viewShare(sh share.Share) shareView {
	return shareView{
		ID:           sh.ID,
		Path:         sh.Path,
		Owner:        sh.Owner,
		CreatedAt:    sh.CreatedAt,
		ExpiresAt:    sh.ExpiresAt,
		HasPassword:  sh.HasPassword(),
		MaxDownloads: sh.MaxDownloads,
		Downloads:    sh.Downloads,
		Exhausted:    sh.Exhausted(),
		URL:          s.shareURL(sh.ID),
	}
}

func (s *Server) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	st := userStorage(r)
	user := currentUser(r)
	var req createShareRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	switch {
	case req.ExpiresIn < 0 || req.ExpiresIn > maxExpiresIn:
		writeError(w, http.StatusBadRequest, "expiresIn must be between 0 and 31536000 seconds")
		return
	case len(req.Password) > auth.MaxPasswordLength:
		writeError(w, http.StatusBadRequest, "password must be at most 72 bytes")
		return
	case req.MaxDownloads < 0 || req.MaxDownloads > share.MaxDownloadsLimit:
		writeError(w, http.StatusBadRequest, "maxDownloads must be between 0 and 1000000")
		return
	}
	e, err := st.Stat(req.Path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if e.IsDir {
		s.fail(w, r, storage.ErrIsDir)
		return
	}
	var hash string
	if req.Password != "" {
		b, err := bcrypt.GenerateFromPassword([]byte(req.Password), s.shareCost)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		hash = string(b)
	}
	sh, err := s.shares.Create(share.NewShare{
		Home:         user.HomeDir(),
		Path:         e.Path,
		Owner:        user.Name,
		TTL:          time.Duration(req.ExpiresIn) * time.Second,
		PasswordHash: hash,
		MaxDownloads: req.MaxDownloads,
	})
	switch {
	case errors.Is(err, share.ErrTooMany):
		writeError(w, http.StatusConflict, "too many share links")
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	s.logger.InfoContext(r.Context(), "share created", "user", user.Name, "home", user.HomeDir(), "path", sh.Path,
		"expires", sh.ExpiresAt != nil, "password", sh.HasPassword(), "max_downloads", sh.MaxDownloads)
	writeJSON(w, http.StatusCreated, shareResponse{Share: s.viewShare(sh)})
}

// handleListShares lists the shares of the user's home. With ?path=, only
// shares of that file, or of files below that directory, are listed.
func (s *Server) handleListShares(w http.ResponseWriter, r *http.Request) {
	name, err := storage.Clean(r.URL.Query().Get("path"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views := []shareView{}
	for _, sh := range s.shares.ListHome(currentUser(r).HomeDir()) {
		if name == "." || sh.Path == name || strings.HasPrefix(sh.Path, name+"/") {
			views = append(views, s.viewShare(sh))
		}
	}
	writeJSON(w, http.StatusOK, sharesResponse{Shares: views, PublicURL: s.cfg.Public.BaseURL()})
}

func (s *Server) handleRevokeShare(w http.ResponseWriter, r *http.Request) {
	var req revokeShareRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	user := currentUser(r)
	err := s.shares.Revoke(user.HomeDir(), req.ID)
	switch {
	case errors.Is(err, share.ErrNotFound):
		writeError(w, http.StatusNotFound, "share not found")
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	// Forget the unlocks of the share; they are useless now anyway.
	if err := s.grants.DeleteSubject(context.WithoutCancel(r.Context()), req.ID); err != nil {
		// They expire within ShareGrantTTL, and the share is gone.
		s.logger.WarnContext(r.Context(), "state store unavailable", "error", err)
	}
	s.logger.InfoContext(r.Context(), "share revoked", "user", user.Name, "home", user.HomeDir())
	w.WriteHeader(http.StatusNoContent)
}

// sharesChanged logs a failure to persist the share updates that follow a
// move or delete. The updates still apply in memory.
func (s *Server) sharesChanged(r *http.Request, err error) {
	if err != nil {
		s.logger.LogAttrs(r.Context(), slog.LevelError, "updating share links failed",
			slog.String("path", r.URL.Path), slog.Any("error", err))
	}
}
