// Package licenses lists the software compiled into HomeFS together with its
// license texts, so that the web UI can show the notices the licenses ask
// for.
//
// The list is generated from the module graph by "go generate
// ./internal/licenses" and embedded into the binary. Regenerate it whenever
// the dependencies change; a test fails while it is out of date.
package licenses

import (
	_ "embed"
	"encoding/json"
	"slices"
	"sync"
)

//go:generate go run ./gen

// Module is a piece of software compiled into HomeFS.
type Module struct {
	// Name is "HomeFS", "Go standard library" or the module path.
	Name string `json:"name"`
	// Version is the module version; empty for HomeFS and Go.
	Version string `json:"version,omitempty"`
	// License is the SPDX identifier of the license.
	License string `json:"license"`
	// URL is the home page of the software.
	URL string `json:"url"`
	// Files are the license files (LICENSE, NOTICE, PATENTS...), sorted by
	// name.
	Files []File `json:"files"`
}

// File is a license file.
type File struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

//go:embed generated/licenses.json
var generated []byte

var parsed = sync.OnceValues(func() ([]Module, error) {
	var mods []Module
	if err := json.Unmarshal(generated, &mods); err != nil {
		return nil, err
	}
	return mods, nil
})

// All returns the embedded list: HomeFS first, then the Go standard library,
// then the other modules sorted by path. The caller may modify the result.
func All() ([]Module, error) {
	mods, err := parsed()
	if err != nil {
		return nil, err
	}
	out := make([]Module, len(mods))
	for i, m := range mods {
		m.Files = slices.Clone(m.Files)
		out[i] = m
	}
	return out, nil
}

// JSON returns the embedded list as a JSON array of Module. The caller must
// not modify it.
func JSON() []byte {
	return generated
}
