package web_test

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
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
		{name: "licenses module", file: "licenses.js"},
		{name: "ui module", file: "ui.js"},
		{name: "update module", file: "update.js"},
		{name: "uploads module", file: "uploads.js"},
		{name: "util module", file: "util.js"},
		{name: "share page", file: "share.html"},
		{name: "share script", file: "share.js"},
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
	assetRefRe    = regexp.MustCompile(`(?i)\s(?:href|src)\s*=\s*"([^"]*)"`)
	importRe      = regexp.MustCompile(`(?m)^\s*(?:import|export)\b[^;]*?\bfrom\s+"([^"]+)"|^\s*import\s+"([^"]+)"`)
)

func TestHTMLIsCSPCompatible(t *testing.T) {
	t.Parallel()

	for _, page := range []string{"index.html", web.SharePage} {
		t.Run(page, func(t *testing.T) {
			t.Parallel()
			checkCSPCompatible(t, page)
		})
	}
}

func checkCSPCompatible(t *testing.T, page string) {
	t.Helper()

	data, err := fs.ReadFile(web.FS(), page)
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

// sharePageClosure returns every asset the share page loads: the files
// share.html references and, transitively, the modules its scripts import.
func sharePageClosure(t *testing.T) []string {
	t.Helper()

	data, err := fs.ReadFile(web.FS(), web.SharePage)
	require.NoError(t, err)
	// share.html is served at /share/{id}, so "../x" names the asset x.
	var queue []string
	for _, m := range assetRefRe.FindAllStringSubmatch(string(data), -1) {
		ref := m[1]
		require.Truef(t, strings.HasPrefix(ref, "../"), "share.html reference %q must start with ../", ref)
		queue = append(queue, path.Clean(strings.TrimPrefix(ref, "../")))
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if seen[name] {
			continue
		}
		seen[name] = true
		if path.Ext(name) != ".js" {
			continue
		}
		src, err := fs.ReadFile(web.FS(), name)
		require.NoError(t, err, name)
		for _, m := range importRe.FindAllStringSubmatch(string(src), -1) {
			spec := m[1] + m[2]
			require.Truef(t, strings.HasPrefix(spec, "./"), "%s imports %q; only relative imports are allowed", name, spec)
			queue = append(queue, path.Join(path.Dir(name), spec))
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func TestSharePageAssets(t *testing.T) {
	t.Parallel()

	closure := sharePageClosure(t)
	assets := web.SharePageAssets()

	tests := []struct {
		name  string
		check func(t *testing.T)
	}{
		{
			name: "matches what share.html loads",
			check: func(t *testing.T) {
				t.Helper()
				assert.Equal(t, closure, assets)
			},
		},
		{
			name: "every asset exists",
			check: func(t *testing.T) {
				t.Helper()
				for _, name := range assets {
					info, err := fs.Stat(web.FS(), name)
					if assert.NoError(t, err, name) {
						assert.True(t, info.Mode().IsRegular(), name)
					}
				}
			},
		},
		{
			name: "main UI modules are not exposed",
			check: func(t *testing.T) {
				t.Helper()
				for _, name := range []string{"index.html", "app.js", "api.js", "ui.js", "uploads.js", "manifest.json"} {
					assert.NotContains(t, assets, name)
				}
			},
		},
		{
			name: "returns a fresh slice",
			check: func(t *testing.T) {
				t.Helper()
				a := web.SharePageAssets()
				a[0] = "index.html"
				assert.NotEqual(t, a, web.SharePageAssets())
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

// genericElemRe matches h(tag, {attributes}) calls that create an element
// with the generic ARIA role.
var genericElemRe = regexp.MustCompile(`\bh\(\s*"(div|span|pre|p|code)"\s*,\s*\{([^{}]*)\}`)

func TestScriptsDoNotNameGenericElements(t *testing.T) {
	t.Parallel()

	// ARIA 1.2 prohibits naming elements with the generic role: screen
	// readers ignore the name, so such elements need an explicit role.
	tests := []struct {
		name string
		file string
	}{
		{name: "app script", file: "app.js"},
		{name: "licenses module", file: "licenses.js"},
		{name: "share script", file: "share.js"},
		{name: "ui module", file: "ui.js"},
		{name: "update module", file: "update.js"},
		{name: "uploads module", file: "uploads.js"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src, err := fs.ReadFile(web.FS(), tt.file)
			require.NoError(t, err)
			for _, m := range genericElemRe.FindAllStringSubmatch(string(src), -1) {
				attrs := m[2]
				if strings.Contains(attrs, `"aria-label"`) || strings.Contains(attrs, `"aria-labelledby"`) {
					assert.Regexp(t, `\brole:`, attrs, "named <%s> without a role in %s", m[1], tt.file)
				}
			}
		})
	}
}
