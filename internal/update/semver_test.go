package update_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/homefs/internal/update"
)

func TestIsRelease(t *testing.T) {
	t.Parallel()
	tests := []struct {
		v    string
		want bool
	}{
		{v: "v1.2.3", want: true},
		{v: "v0.0.1-rc.1", want: true},
		{v: "v10.20.30-alpha.beta-1", want: true},
		{v: "1.2.3"},
		{v: "v1.2"},
		{v: "v1.2.3+build"},
		{v: "dev"},
		{v: ""},
		{v: "v1.2.3\n"},
		{v: "v1.2.3-"},
	}
	for _, tt := range tests {
		t.Run(tt.v, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, update.IsRelease(tt.v))
		})
	}
}

func TestCompare(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		a, b   string
		want   int
		wantOK bool
	}{
		{name: "equal", a: "v1.2.3", b: "v1.2.3", want: 0, wantOK: true},
		{name: "patch", a: "v1.2.4", b: "v1.2.3", want: 1, wantOK: true},
		{name: "minor", a: "v1.3.0", b: "v1.2.9", want: 1, wantOK: true},
		{name: "major", a: "v1.0.0", b: "v2.0.0", want: -1, wantOK: true},
		{name: "numeric not lexical", a: "v1.10.0", b: "v1.9.0", want: 1, wantOK: true},
		{name: "leading zeros", a: "v1.02.0", b: "v1.2.0", want: 0, wantOK: true},
		{name: "huge numbers", a: "v1.99999999999999999999999.0", b: "v1.99999999999999999999998.0", want: 1, wantOK: true},
		{name: "release above prerelease", a: "v1.0.0", b: "v1.0.0-rc.1", want: 1, wantOK: true},
		{name: "prerelease below release", a: "v1.0.0-rc.1", b: "v1.0.0", want: -1, wantOK: true},
		{name: "prerelease of next version", a: "v1.1.0-rc.1", b: "v1.0.0", want: 1, wantOK: true},
		{name: "alpha before beta", a: "v1.0.0-alpha", b: "v1.0.0-beta", want: -1, wantOK: true},
		{name: "numeric identifiers", a: "v1.0.0-rc.10", b: "v1.0.0-rc.9", want: 1, wantOK: true},
		{name: "numeric below alphanumeric", a: "v1.0.0-1", b: "v1.0.0-alpha", want: -1, wantOK: true},
		{name: "alphanumeric above numeric", a: "v1.0.0-alpha", b: "v1.0.0-1", want: 1, wantOK: true},
		{name: "more identifiers", a: "v1.0.0-alpha.1", b: "v1.0.0-alpha", want: 1, wantOK: true},
		{name: "fewer identifiers", a: "v1.0.0-alpha", b: "v1.0.0-alpha.1", want: -1, wantOK: true},
		{name: "semver spec order", a: "v1.0.0-beta.11", b: "v1.0.0-beta.2", want: 1, wantOK: true},
		{name: "dev", a: "v1.0.0", b: "dev"},
		{name: "empty", a: "", b: "v1.0.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := update.Compare(tt.a, tt.b)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestNewer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		latest, current string
		want            bool
	}{
		{name: "newer", latest: "v1.2.4", current: "v1.2.3", want: true},
		{name: "same", latest: "v1.2.3", current: "v1.2.3"},
		{name: "older", latest: "v1.2.2", current: "v1.2.3"},
		{name: "release after prerelease", latest: "v1.2.3", current: "v1.2.3-rc.1", want: true},
		{name: "dev current", latest: "v1.2.3", current: "dev"},
		{name: "unknown latest", latest: "", current: "v1.2.3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, update.Newer(tt.latest, tt.current))
		})
	}
}
