package server

import (
	"errors"
	"fmt"
	"net/http"
)

// errRestartUnavailable is reported when the server was not given a way to
// restart itself.
var errRestartUnavailable = errors.New("restarting is not enabled on this server")

// Restarter restarts the server process.
type Restarter interface {
	// Supported returns nil if Restart works on this system, or an error
	// explaining why not.
	Supported() error
	// Check returns an error if the server would fail to start again, e.g.
	// because of an error in the edited configuration file.
	Check() error
	// Restart is called (from the request goroutine) after the response
	// was flushed. It must not block, and is expected to shut the server
	// down gracefully and execute it again.
	Restart()
}

type restartResponse struct {
	// Instance identifies the process that is about to restart; the new one
	// reports another one in /api/version.
	Instance string `json:"instance"`
}

// restartAvailable returns nil if POST /api/restart can restart the server.
func (s *Server) restartAvailable() error {
	if s.restarter == nil {
		return errRestartUnavailable
	}
	return s.restarter.Supported()
}

// handleRestart restarts the server, e.g. to apply changes to the
// configuration file. It refuses with 409 if the server would not start
// again. Otherwise it answers first; the server then shuts down gracefully
// and starts again.
func (s *Server) handleRestart(w http.ResponseWriter, r *http.Request) {
	if err := s.restartAvailable(); err != nil {
		writeError(w, http.StatusNotImplemented, fmt.Sprintf("cannot restart: %v", err))
		return
	}
	user := currentUser(r).Name
	if err := s.restarter.Check(); err != nil {
		s.logger.WarnContext(r.Context(), "restart refused: the server would not start again", "user", user, "error", err)
		writeError(w, http.StatusConflict, fmt.Sprintf("not restarting, the server would not start again: %v", err))
		return
	}
	s.logger.InfoContext(r.Context(), "restart requested", "user", user, "remote", s.clientIP(r))
	writeJSON(w, http.StatusAccepted, restartResponse{Instance: s.instance})
	// The client must get the answer before the server goes down.
	_ = http.NewResponseController(w).Flush()
	s.restarter.Restart()
}
