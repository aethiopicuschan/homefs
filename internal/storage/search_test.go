package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

func TestSearch(t *testing.T) {
	t.Parallel()
	fx := fixture{
		dirs: []string{"Photos/Holiday", "empty"},
		files: map[string]string{
			"Photos/Holiday/beach.JPG":         "",
			"Photos/holiday-notes.txt":         "",
			"docs/Report.pdf":                  "",
			"docs/report-draft.txt":            "",
			"docs/" + storage.TempPrefix + "r": "",
			"other.txt":                        "",
		},
		links: map[string]string{
			"docs/loop":       ".",
			"docs/report-ln":  "Report.pdf",
			"report-escape":   "../outside/secret.txt",
			"report-abs":      "@outside/secret.txt",
			"report-broken":   "missing",
			"docs/up-to-root": "..",
		},
	}
	tests := []struct {
		name    string
		path    string
		query   string
		limit   int
		want    []string
		wantErr error
	}{
		{name: "case-insensitive across tree", path: "/", query: "HOLIDAY", want: []string{"Photos/Holiday", "Photos/holiday-notes.txt"}},
		{name: "symlinks followed but not descended", path: "", query: "report", want: []string{"docs/Report.pdf", "docs/report-draft.txt", "docs/report-ln"}},
		{name: "extension", path: "", query: ".jpg", want: []string{"Photos/Holiday/beach.JPG"}},
		{name: "under subdirectory", path: "Photos/Holiday", query: "a", want: []string{"Photos/Holiday/beach.JPG"}},
		{name: "query trimmed", path: "", query: "  other ", want: []string{"other.txt"}},
		{name: "limit", path: "", query: "o", limit: 2, want: []string{"Photos", "Photos/Holiday"}},
		{name: "temp files skipped", path: "", query: "homefs", want: []string{}},
		{name: "no match", path: "empty", query: "x", want: []string{}},
		{name: "dir itself not matched", path: "docs", query: "docs", want: []string{}},
		{name: "empty query", path: "", query: "  ", wantErr: storage.ErrInvalidPath},
		{name: "not a dir", path: "other.txt", query: "o", wantErr: storage.ErrNotDir},
		{name: "missing", path: "nope", query: "o", wantErr: storage.ErrNotFound},
		{name: "dotdot", path: "..", query: "secret", wantErr: storage.ErrInvalidPath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fx)
			got, err := e.st.Search(t.Context(), tt.path, tt.query, tt.limit)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, names(got))
		})
	}
}

func TestSearchCanceled(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		ctx  func(t *testing.T) context.Context
		want error
	}{
		{
			name: "canceled",
			ctx: func(t *testing.T) context.Context {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				return ctx
			},
			want: context.Canceled,
		},
		{
			name: "deadline exceeded",
			ctx: func(t *testing.T) context.Context {
				ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
				t.Cleanup(cancel)
				return ctx
			},
			want: context.DeadlineExceeded,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fixture{files: map[string]string{"a/match.txt": "", "b/match.txt": ""}})
			got, err := e.st.Search(tt.ctx(t), "", "match", 0)
			assert.ErrorIs(t, err, tt.want)
			assert.Nil(t, got)
		})
	}
}
