package licenses_test

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/licenses"
)

func TestAll(t *testing.T) {
	t.Parallel()
	known := []string{licenses.MIT, licenses.BSD3Clause, licenses.BSD2Clause, licenses.Apache20, licenses.ISC}
	mods, err := licenses.All()
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(mods), 2)

	tests := []struct {
		name  string
		check func(t *testing.T)
	}{
		{name: "homefs first", check: func(t *testing.T) {
			assert.Equal(t, "HomeFS", mods[0].Name)
			assert.Equal(t, licenses.MIT, mods[0].License)
			assert.Empty(t, mods[0].Version)
		}},
		{name: "go standard library second", check: func(t *testing.T) {
			assert.Equal(t, "Go standard library", mods[1].Name)
			assert.Equal(t, licenses.BSD3Clause, mods[1].License)
		}},
		{name: "dependencies sorted by path", check: func(t *testing.T) {
			for i := 3; i < len(mods); i++ {
				assert.Less(t, mods[i-1].Name, mods[i].Name)
			}
		}},
		{name: "dependencies have versions", check: func(t *testing.T) {
			for _, m := range mods[2:] {
				assert.True(t, strings.HasPrefix(m.Version, "v"), m.Name)
			}
		}},
		{name: "every module is complete", check: func(t *testing.T) {
			for _, m := range mods {
				assert.NotEmpty(t, m.Name)
				assert.Contains(t, known, m.License, m.Name)
				assert.True(t, strings.HasPrefix(m.URL, "https://"), m.Name)
				if assert.NotEmpty(t, m.Files, m.Name) {
					for _, f := range m.Files {
						assert.NotEmpty(t, f.Name, m.Name)
						assert.NotEmpty(t, strings.TrimSpace(f.Text), m.Name+" "+f.Name)
					}
				}
			}
		}},
		{name: "no local paths", check: func(t *testing.T) {
			for _, s := range []string{"/Users/", "/home/", "/go/pkg/mod", "/usr/local/go", "/opt/homebrew"} {
				assert.NotContains(t, string(licenses.JSON()), s)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.check(t)
		})
	}
}

func TestAllReturnsCopy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		modify func(mods []licenses.Module)
	}{
		{name: "module", modify: func(mods []licenses.Module) { mods[0].Name = "changed" }},
		{name: "file", modify: func(mods []licenses.Module) { mods[0].Files[0].Text = "changed" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			mods, err := licenses.All()
			require.NoError(t, err)
			tt.modify(mods)
			again, err := licenses.All()
			require.NoError(t, err)
			assert.Equal(t, "HomeFS", again[0].Name)
			assert.NotEqual(t, "changed", again[0].Files[0].Text)
		})
	}
}

func TestJSON(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		check func(t *testing.T, data []byte)
	}{
		{name: "is a json array", check: func(t *testing.T, data []byte) {
			var v []map[string]any
			assert.NoError(t, json.Unmarshal(data, &v))
			assert.NotEmpty(t, v)
		}},
		{name: "is in canonical form", check: func(t *testing.T, data []byte) {
			mods, err := licenses.All()
			require.NoError(t, err)
			want, err := licenses.Marshal(mods)
			require.NoError(t, err)
			assert.Equal(t, string(want), string(data))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.check(t, licenses.JSON())
		})
	}
}

// TestUpToDate fails when the dependencies changed without regenerating the
// embedded list.
func TestUpToDate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		dir  string
	}{
		{name: "repository", dir: "."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := exec.LookPath("go"); err != nil {
				t.Skip("the go command is not in PATH")
			}
			root, err := licenses.FindModuleRoot(tt.dir)
			require.NoError(t, err)
			mods, err := licenses.Collect(t.Context(), root)
			require.NoError(t, err)
			got, err := licenses.Marshal(mods)
			require.NoError(t, err)
			assert.Equal(t, string(licenses.JSON()), string(got),
				"internal/licenses/generated/licenses.json is out of date: run `go generate ./internal/licenses`")
		})
	}
}
