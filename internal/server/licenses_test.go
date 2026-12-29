package server_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/licenses"
)

func TestLicenses(t *testing.T) {
	t.Parallel()
	want, err := licenses.All()
	require.NoError(t, err)

	tests := []struct {
		name       string
		method     string
		login      bool
		wantStatus int
		wantBody   bool
	}{
		{name: "without a session", method: http.MethodGet, wantStatus: http.StatusOK, wantBody: true},
		{name: "with a session", method: http.MethodGet, login: true, wantStatus: http.StatusOK, wantBody: true},
		{name: "head", method: http.MethodHead, wantStatus: http.StatusOK},
		{name: "post", method: http.MethodPost, wantStatus: http.StatusMethodNotAllowed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			c := e.client()
			if tt.login {
				c = e.writer()
			}
			resp := c.do(tt.method, "/api/licenses", nil, nil)
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(resp.body))
			assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
			assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
			if tt.wantStatus != http.StatusOK {
				return
			}
			assert.Equal(t, "application/json; charset=utf-8", resp.Header.Get("Content-Type"))
			assert.Positive(t, resp.ContentLength)
			if !tt.wantBody {
				assert.Empty(t, resp.body)
				return
			}
			var got struct {
				Modules []licenses.Module `json:"modules"`
			}
			require.NoError(t, resp.json(&got))
			assert.Equal(t, want, got.Modules)
		})
	}
}
