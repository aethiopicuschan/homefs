package server

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"syscall"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

// errorResponse is the JSON body of every API error.
type errorResponse struct {
	Error string `json:"error"`
}

// writeJSON writes v as a JSON response with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes a JSON error response.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errorResponse{Error: msg})
}

// errorStatus maps an error to an HTTP status and a message that is safe to
// show to clients. Unknown errors map to 500 with a generic message.
func errorStatus(err error) (int, string) {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return http.StatusRequestEntityTooLarge, "request body too large"
	}
	for _, m := range []struct {
		err    error
		status int
	}{
		{storage.ErrInvalidPath, http.StatusBadRequest},
		{storage.ErrInvalidMove, http.StatusBadRequest},
		{storage.ErrIsRoot, http.StatusBadRequest},
		{storage.ErrIsDir, http.StatusBadRequest},
		{storage.ErrNotDir, http.StatusBadRequest},
		{storage.ErrNotFound, http.StatusNotFound},
		{storage.ErrExist, http.StatusConflict},
	} {
		if errors.Is(err, m.err) {
			return m.status, m.err.Error()
		}
	}
	if errors.Is(err, syscall.ENOSPC) {
		return http.StatusInsufficientStorage, "not enough storage space"
	}
	if errors.Is(err, errors.ErrUnsupported) {
		return http.StatusNotImplemented, "not supported on this platform"
	}
	return http.StatusInternalServerError, "internal server error"
}

// fail writes the error response for err, logging unexpected errors.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, msg := errorStatus(err)
	if status >= http.StatusInternalServerError && status != http.StatusNotImplemented {
		s.logger.LogAttrs(r.Context(), slog.LevelError, "request failed",
			slog.String("method", r.Method),
			slog.String("path", redactPath(r.URL.Path)),
			slog.Any("error", err),
		)
	}
	writeError(w, status, msg)
}

// errBadRequest marks a malformed request body.
var errBadRequest = errors.New("bad request")

// errUnsupportedMedia marks a request with the wrong Content-Type.
var errUnsupportedMedia = errors.New("unsupported media type")

// decodeJSON decodes a JSON request body of at most maxJSONBody bytes into v.
// It writes the error response itself and returns false on failure.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSONLimit(w, r, v, maxJSONBody)
}

// decodeJSONLimit is like decodeJSON with a custom body size limit.
func decodeJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	err := readJSON(w, r, v, limit)
	switch {
	case err == nil:
		return true
	case errors.Is(err, errUnsupportedMedia):
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
	default:
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		} else {
			writeError(w, http.StatusBadRequest, "invalid JSON request body")
		}
	}
	return false
}

func readJSON(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return errUnsupportedMedia
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if err := dec.Decode(v); err != nil {
		return err
	}
	// Reject trailing data after the JSON value.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return err
		}
		return errBadRequest
	}
	return nil
}
