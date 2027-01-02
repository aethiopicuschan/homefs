package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/aethiopicuschan/homefs/internal/update"
)

// updateTimeout bounds a self-update. The update is not bound to the
// request, so that a client going away does not abort it halfway.
const updateTimeout = 15 * time.Minute

// Updater installs new releases; *update.Updater implements it.
type Updater interface {
	// Supported returns nil if updates can be installed, or an error
	// wrapping update.ErrUnsupported that explains why not.
	Supported() error
	// Update installs the latest release, or requests it from an update
	// helper (update.Result.Requested).
	Update(ctx context.Context) (update.Result, error)
}

type versionResponse struct {
	// Current is the running version: a release tag such as v1.2.3, or
	// "dev".
	Current string `json:"current"`
	// Latest is the latest published release, or "" if it is unknown
	// (checks disabled or failed).
	Latest string `json:"latest"`
	// Instance identifies the running process; it changes with every
	// start.
	Instance string `json:"instance"`
}

type updateResponse struct {
	// Version is the installed release, or the requested one when an update
	// helper installs it.
	Version string `json:"version"`
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	var latest string
	if s.checker != nil {
		// Errors are logged by the checker; the version is then unknown.
		latest, _ = s.checker.Latest(r.Context())
	}
	writeJSON(w, http.StatusOK, versionResponse{Current: s.version, Latest: latest, Instance: s.instance})
}

// handleVersionCheck is POST /api/version/check: like GET /api/version, but
// it asks GitHub again instead of answering from the cache (at most once a
// minute server-wide, see update.Checker.Refresh). Unlike GET, it reports
// why the latest version is unknown: 409 if checks are disabled
// (check_updates = false) and 502 if GitHub could not be asked.
func (s *Server) handleVersionCheck(w http.ResponseWriter, r *http.Request) {
	if s.checker == nil || !s.checker.Enabled() {
		writeError(w, http.StatusConflict, update.ErrCheckDisabled.Error())
		return
	}
	latest, err := s.checker.Refresh(r.Context())
	if err != nil {
		if r.Context().Err() != nil {
			// The client went away; nobody reads the answer.
			return
		}
		writeError(w, http.StatusBadGateway, "cannot check for the latest version: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, versionResponse{Current: s.version, Latest: latest, Instance: s.instance})
}

// selfUpdateSupported returns nil if POST /api/update can install updates.
func (s *Server) selfUpdateSupported() error {
	if s.updater == nil {
		return fmt.Errorf("%w: not enabled on this server", update.ErrUnsupported)
	}
	return s.updater.Supported()
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	if err := s.selfUpdateSupported(); err != nil {
		writeError(w, http.StatusNotImplemented, err.Error())
		return
	}
	user := currentUser(r).Name
	s.logger.InfoContext(r.Context(), "self-update requested", "user", user, "remote", s.clientIP(r))
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), updateTimeout)
	defer cancel()
	res, err := s.updater.Update(ctx)
	if err != nil {
		status, msg := updateErrorStatus(err)
		s.logger.WarnContext(r.Context(), "self-update not installed", "user", user, "status", status, "error", err)
		writeError(w, status, msg)
		return
	}
	if res.Requested {
		// The privileged helper installs the update and restarts this
		// process; keep serving until then.
		s.logger.InfoContext(r.Context(), "self-update requested from the update helper", "user", user, "version", res.Version)
		writeJSON(w, http.StatusAccepted, updateResponse{Version: res.Version})
		return
	}
	s.logger.InfoContext(r.Context(), "self-update installed, restarting", "user", user, "version", res.Version)
	writeJSON(w, http.StatusAccepted, updateResponse{Version: res.Version})
	// The client must get the answer before the server goes down.
	_ = http.NewResponseController(w).Flush()
	if s.restart != nil {
		s.restart(res)
	}
}

// updateErrorStatus maps an error of Updater.Update to a status and message.
func updateErrorStatus(err error) (int, string) {
	switch {
	case errors.Is(err, update.ErrUnsupported):
		return http.StatusNotImplemented, err.Error()
	case errors.Is(err, update.ErrBusy), errors.Is(err, update.ErrNotNewer):
		return http.StatusConflict, err.Error()
	case errors.Is(err, update.ErrCheck):
		return http.StatusBadGateway, err.Error()
	default:
		return http.StatusInternalServerError, "update failed: " + err.Error()
	}
}
