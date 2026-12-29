// Package web embeds the HomeFS single-page frontend.
//
// The frontend is plain HTML, CSS and ES modules without a build step, so the
// files under static/ are served exactly as they are stored in the binary.
package web

import (
	"embed"
	"io/fs"
)

// Static holds the embedded frontend assets under the "static" directory.
//
//go:embed static
var Static embed.FS

// FS returns the embedded frontend assets rooted at the static directory, so
// that "index.html" refers to static/index.html.
func FS() fs.FS {
	sub, err := fs.Sub(Static, "static")
	if err != nil {
		// fs.Sub only fails for invalid paths and "static" is a constant valid path.
		panic(err)
	}
	return sub
}

// SharePage is the asset served as the HTML of public share pages
// (/share/{id}).
const SharePage = "share.html"

// SharePageAssets returns the static files that the share page loads, as
// paths relative to FS. A public-only listener must serve these (at
// "/"+name) and nothing else from the frontend. The list is checked against
// the references in share.html and the imports of its scripts by the tests.
func SharePageAssets() []string {
	return []string{"favicon.svg", "i18n.js", "share.js", "style.css", "util.js"}
}
