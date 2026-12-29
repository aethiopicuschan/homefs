package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"sync"

	"github.com/aethiopicuschan/homefs/internal/licenses"
)

// licensesBody is the response of /api/licenses: {"modules": [...]} with
// the embedded license list. It is built once.
var licensesBody = sync.OnceValues(func() ([]byte, error) {
	return json.Marshal(struct {
		Modules json.RawMessage `json:"modules"`
	}{Modules: licenses.JSON()})
})

// handleLicenses serves the licenses of the software compiled into HomeFS.
// It needs no session: license notices are not secret, and the login screen
// links to them.
func (s *Server) handleLicenses(w http.ResponseWriter, r *http.Request) {
	body, err := licensesBody()
	if err != nil {
		s.logger.ErrorContext(r.Context(), "cannot build the license list", "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}
