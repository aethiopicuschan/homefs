package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/aethiopicuschan/homefs/internal/auth"
	"github.com/aethiopicuschan/homefs/internal/userdb"
)

type passwordRequest struct {
	// Current is the password the user has now, which must be given to
	// change it.
	Current string `json:"current"`
	New     string `json:"new"`
}

// handleChangePassword changes the password of the signed-in user. The
// current password is checked like a login, and wrong ones count toward the
// same limits. Every session of the user ends, and the request's client gets
// a new one.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req passwordRequest
	if !decodeJSONLimit(w, r, &req, maxLoginBody) {
		return
	}
	switch {
	case req.New == "":
		writeError(w, http.StatusBadRequest, "the new password must not be empty")
		return
	case len(req.New) > auth.MaxPasswordLength:
		writeError(w, http.StatusBadRequest, "the new password must be at most 72 bytes")
		return
	case req.New == req.Current:
		writeError(w, http.StatusBadRequest, "the new password must differ from the current one")
		return
	}

	name := currentUser(r).Name
	ip := s.clientIP(r)
	ctx := context.WithoutCancel(r.Context())
	if ok, err := s.ipLimiter.Reserve(ctx, ip); err != nil {
		s.stateUnavailable(w, r, err)
		return
	} else if !ok {
		s.tooManyLogins(w, r, s.ipLimiter, ip)
		return
	}
	pair := name + "\x00" + ip
	if ok, err := s.pairLimiter.Reserve(ctx, pair); err != nil || !ok {
		s.release(ctx, s.ipLimiter, ip, false)
		if err != nil {
			s.stateUnavailable(w, r, err)
		} else {
			s.tooManyLogins(w, r, s.pairLimiter, pair)
		}
		return
	}
	// The session was checked against the user just before; look the user
	// up again only to get the hash to compare with.
	user, ok := s.users.User(name)
	ok = ok && auth.CheckPassword(user.PasswordHash, req.Current)
	s.release(ctx, s.ipLimiter, ip, !ok)
	s.release(ctx, s.pairLimiter, pair, !ok)
	if !ok {
		s.logger.WarnContext(r.Context(), "changing the password failed: wrong current password", "user", name, "remote", ip)
		// Not 401, which the web UI takes for an expired session.
		writeError(w, http.StatusForbidden, "the current password is incorrect")
		return
	}

	hash, err := auth.HashPassword(req.New)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch err := s.users.SetPassword(name, user.PasswordHash, hash); {
	case errors.Is(err, userdb.ErrChanged):
		writeError(w, http.StatusConflict, "the password was changed meanwhile")
		return
	case errors.Is(err, userdb.ErrNotFound):
		writeError(w, http.StatusUnauthorized, "session expired")
		return
	case err != nil:
		s.logger.ErrorContext(r.Context(), "saving the new password failed", "user", name, "error", err)
		writeError(w, http.StatusInternalServerError, "the new password could not be saved")
		return
	}
	// The sessions with the old password no longer match the user; remove
	// them from the store right away.
	if err := s.sessions.DeleteSubject(ctx, sessionSubject(user)); err != nil {
		s.logger.WarnContext(r.Context(), "removing the old sessions failed", "user", name, "error", err)
	}
	if err := s.pairLimiter.Reset(ctx, pair); err != nil {
		s.logger.WarnContext(r.Context(), "resetting the failed logins failed", "error", err)
	}
	s.logger.InfoContext(r.Context(), "password changed", "user", name, "remote", ip)
	user.PasswordHash = hash
	if !s.startSession(ctx, w, r, user) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
