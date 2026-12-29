package cli

import (
	"fmt"
	"runtime/debug"
)

// Version is the release version, set at build time with
// -ldflags "-X github.com/aethiopicuschan/homefs/internal/cli.Version=v1.2.3".
var Version = "dev"

// version returns the version of the running binary.
func version() string {
	return resolveVersion(Version, debug.ReadBuildInfo)
}

// resolveVersion returns v, falling back to the module version recorded by
// "go install module@version" when v was not set at build time.
func resolveVersion(v string, readBuildInfo func() (*debug.BuildInfo, bool)) string {
	if v != "dev" {
		return v
	}
	if bi, ok := readBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return v
}

func (a *app) version(args []string) int {
	fs := a.newFlagSet("version", "", "Print the version.")
	if code, ok := a.parseFlags(fs, args); !ok {
		return code
	}
	fmt.Fprintf(a.stdout, "homefs %s\n", version())
	return exitOK
}
