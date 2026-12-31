package cli

import (
	"fmt"
	"regexp"
	"runtime/debug"

	"github.com/aethiopicuschan/homefs/internal/update"
)

// Version is the release version, set at build time with
// -ldflags "-X github.com/aethiopicuschan/homefs/internal/cli.Version=v1.2.3".
var Version = "dev"

// version returns the version of the running binary.
func version() string {
	return resolveVersion(Version, debug.ReadBuildInfo)
}

// pseudoVersion matches the timestamp and commit suffix of a Go
// pseudo-version (v0.0.0-20261229042001-e1a9e8b930dd and its variants).
var pseudoVersion = regexp.MustCompile(`[-.]\d{14}-[0-9a-f]{12}$`)

// resolveVersion returns v when it was set at build time. Otherwise it
// returns the module version recorded in the build info if that is a release
// tag (as with "go install module@v1.2.3", or "go build" on a clean checkout
// of a tag), and "dev" for anything else, such as pseudo-versions of
// untagged commits and builds with uncommitted changes ("+dirty").
func resolveVersion(v string, readBuildInfo func() (*debug.BuildInfo, bool)) string {
	if v != "dev" {
		return v
	}
	bi, ok := readBuildInfo()
	if !ok {
		return v
	}
	if mv := bi.Main.Version; update.IsRelease(mv) && !pseudoVersion.MatchString(mv) {
		return mv
	}
	return v
}

// currentVersion returns the version that serve reports and updates from.
func (a *app) currentVersion() string {
	if a.versionOverride != "" {
		return a.versionOverride
	}
	return version()
}

func (a *app) version(args []string) int {
	fs := a.newFlagSet("version", "", "Print the version.")
	if code, ok := a.parseFlags(fs, args); !ok {
		return code
	}
	fmt.Fprintf(a.stdout, "homefs %s\n", version())
	return exitOK
}
