package server_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/storage"
)

func TestErrorStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantMsg    string
	}{
		{name: "invalid path", err: storage.ErrInvalidPath, wantStatus: http.StatusBadRequest, wantMsg: storage.ErrInvalidPath.Error()},
		{name: "invalid move", err: storage.ErrInvalidMove, wantStatus: http.StatusBadRequest, wantMsg: storage.ErrInvalidMove.Error()},
		{name: "is root", err: storage.ErrIsRoot, wantStatus: http.StatusBadRequest, wantMsg: storage.ErrIsRoot.Error()},
		{name: "is dir", err: storage.ErrIsDir, wantStatus: http.StatusBadRequest, wantMsg: storage.ErrIsDir.Error()},
		{name: "not dir", err: storage.ErrNotDir, wantStatus: http.StatusBadRequest, wantMsg: storage.ErrNotDir.Error()},
		{name: "not found", err: storage.ErrNotFound, wantStatus: http.StatusNotFound, wantMsg: storage.ErrNotFound.Error()},
		{name: "wrapped not found", err: fmt.Errorf("x: %w", storage.ErrNotFound), wantStatus: http.StatusNotFound, wantMsg: storage.ErrNotFound.Error()},
		{name: "exist", err: storage.ErrExist, wantStatus: http.StatusConflict, wantMsg: storage.ErrExist.Error()},
		{name: "max bytes", err: fmt.Errorf("read: %w", &http.MaxBytesError{Limit: 1}), wantStatus: http.StatusRequestEntityTooLarge, wantMsg: "request body too large"},
		{name: "no space", err: fmt.Errorf("write: %w", syscall.ENOSPC), wantStatus: http.StatusInsufficientStorage, wantMsg: "not enough storage space"},
		{name: "unsupported", err: errors.ErrUnsupported, wantStatus: http.StatusNotImplemented, wantMsg: "not supported on this platform"},
		{name: "unknown", err: errors.New("open /secret/path: boom"), wantStatus: http.StatusInternalServerError, wantMsg: "internal server error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			status, msg := server.ErrorStatus(tt.err)
			assert.Equal(t, tt.wantStatus, status)
			assert.Equal(t, tt.wantMsg, msg)
		})
	}
}

func TestDecodeJSON(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		ctype      string
		body       string
		wantStatus int
	}{
		{name: "valid", ctype: "application/json", body: `{"path":"a"}`, wantStatus: http.StatusCreated},
		{name: "valid with charset", ctype: "application/json; charset=utf-8", body: `{"path":"b"}`, wantStatus: http.StatusCreated},
		{name: "missing content type", ctype: "", body: `{"path":"a"}`, wantStatus: http.StatusUnsupportedMediaType},
		{name: "wrong content type", ctype: "text/plain", body: `{"path":"a"}`, wantStatus: http.StatusUnsupportedMediaType},
		{name: "form content type", ctype: "application/x-www-form-urlencoded", body: `path=a`, wantStatus: http.StatusUnsupportedMediaType},
		{name: "malformed", ctype: "application/json", body: `{"path":`, wantStatus: http.StatusBadRequest},
		{name: "wrong type", ctype: "application/json", body: `{"path":1}`, wantStatus: http.StatusBadRequest},
		{name: "trailing data", ctype: "application/json", body: `{"path":"a"} {}`, wantStatus: http.StatusBadRequest},
		{name: "too large", ctype: "application/json", body: `{"path":"` + strings.Repeat("a", 2<<20) + `"}`, wantStatus: http.StatusRequestEntityTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			c := e.writer()
			resp := c.do(http.MethodPost, "/api/mkdir", strings.NewReader(tt.body), map[string]string{"Content-Type": tt.ctype})
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			assert.Equal(t, "application/json; charset=utf-8", resp.Header.Get("Content-Type"))
			if tt.wantStatus >= 400 {
				assert.NotEmpty(t, resp.errorMessage())
			}
		})
	}
}
