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
