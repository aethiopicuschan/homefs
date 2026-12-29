package web_test

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/web"
)

func TestFS(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		file string
	}{
		{name: "index", file: "index.html"},
		{name: "app script", file: "app.js"},
		{name: "stylesheet", file: "style.css"},
		{name: "favicon", file: "favicon.svg"},
		{name: "api module", file: "api.js"},
		{name: "i18n module", file: "i18n.js"},
		{name: "ui module", file: "ui.js"},
		{name: "uploads module", file: "uploads.js"},
		{name: "util module", file: "util.js"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			info, err := fs.Stat(web.FS(), tt.file)
			if assert.NoError(t, err) {
				assert.False(t, info.IsDir())
				assert.Positive(t, info.Size())
			}
		})
	}
}

var (
	scriptRe      = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script\s*>`)
	eventAttrRe   = regexp.MustCompile(`(?i)<[^>]*\son[a-z]+\s*=`)
	styleAttrRe   = regexp.MustCompile(`(?i)<[^>]*\sstyle\s*=`)
	styleElemRe   = regexp.MustCompile(`(?i)<style\b`)
	jsURLRe       = regexp.MustCompile(`(?i)(href|src|action)\s*=\s*["']?\s*javascript:`)
	externalURLRe = regexp.MustCompile(`(?i)(href|src)\s*=\s*["']?\s*(https?:)?//`)
)

func TestIndexHTMLIsCSPCompatible(t *testing.T) {
	t.Parallel()

	data, err := fs.ReadFile(web.FS(), "index.html")
	require.NoError(t, err)
	html := string(data)

	tests := []struct {
		name  string
		check func(t *testing.T)
	}{
		{
			name: "scripts are external and have no body",
			check: func(t *testing.T) {
				t.Helper()
				scripts := scriptRe.FindAllStringSubmatch(html, -1)
				require.NotEmpty(t, scripts)
				for _, m := range scripts {
					assert.Empty(t, strings.TrimSpace(m[2]), "inline script body")
					assert.Contains(t, m[1], "src=", "script without src")
				}
			},
		},
		{
			name: "no event handler attributes",
			check: func(t *testing.T) {
				t.Helper()
				assert.Empty(t, eventAttrRe.FindAllString(html, -1))
			},
		},
		{
			name: "no inline styles",
			check: func(t *testing.T) {
				t.Helper()
				assert.Empty(t, styleAttrRe.FindAllString(html, -1))
				assert.False(t, styleElemRe.MatchString(html))
			},
		},
		{
			name: "no javascript URLs",
			check: func(t *testing.T) {
				t.Helper()
				assert.False(t, jsURLRe.MatchString(html))
			},
		},
		{
			name: "no external resources",
			check: func(t *testing.T) {
				t.Helper()
				assert.Empty(t, externalURLRe.FindAllString(html, -1))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.check(t)
		})
	}
}
