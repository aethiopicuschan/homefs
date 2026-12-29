package cli_test

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/homefs/internal/cli"
)

func TestVersionCommand(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args []string
	}{
		{name: "command", args: []string{"version"}},
		{name: "flag", args: []string{"--version"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res := run(t, tt.args, "", env(nil), cli.Hooks{})
			assert.Equal(t, 0, res.code)
			assert.Equal(t, "homefs "+cli.ResolveVersion(cli.Version, debug.ReadBuildInfo)+"\n", res.stdout)
		})
	}
}

func TestResolveVersion(t *testing.T) {
	t.Parallel()
	info := func(v string, ok bool) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) {
			if !ok {
				return nil, false
			}
			return &debug.BuildInfo{Main: debug.Module{Version: v}}, true
		}
	}
	tests := []struct {
		name      string
		version   string
		buildInfo func() (*debug.BuildInfo, bool)
		want      string
	}{
		{name: "ldflags version wins", version: "v1.2.3", buildInfo: info("v9.9.9", true), want: "v1.2.3"},
		{name: "go install version", version: "dev", buildInfo: info("v0.4.0", true), want: "v0.4.0"},
		{name: "devel build", version: "dev", buildInfo: info("(devel)", true), want: "dev"},
		{name: "empty module version", version: "dev", buildInfo: info("", true), want: "dev"},
		{name: "no build info", version: "dev", buildInfo: info("", false), want: "dev"},
		{name: "release tag", version: "dev", buildInfo: info("v1.2.3", true), want: "v1.2.3"},
		{name: "prerelease tag", version: "dev", buildInfo: info("v1.2.3-rc.1", true), want: "v1.2.3-rc.1"},
		{name: "pseudo-version", version: "dev", buildInfo: info("v0.0.0-20261229042001-e1a9e8b930dd", true), want: "dev"},
		{name: "dirty pseudo-version", version: "dev", buildInfo: info("v0.0.0-20261229042001-e1a9e8b930dd+dirty", true), want: "dev"},
		{name: "pseudo-version after tag", version: "dev", buildInfo: info("v1.2.4-0.20261229042001-e1a9e8b930dd", true), want: "dev"},
		{name: "pseudo-version after prerelease", version: "dev", buildInfo: info("v1.2.3-rc.1.0.20261229042001-e1a9e8b930dd", true), want: "dev"},
		{name: "dirty tag", version: "dev", buildInfo: info("v1.2.3+dirty", true), want: "dev"},
		{name: "not a version", version: "dev", buildInfo: info("main", true), want: "dev"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, cli.ResolveVersion(tt.version, tt.buildInfo))
		})
	}
}
