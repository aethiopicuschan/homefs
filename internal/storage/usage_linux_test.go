//go:build linux

package storage_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUsage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
	}{
		{name: "data dir"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, fixture{})
			u, err := e.st.Usage()
			require.NoError(t, err)
			assert.Positive(t, u.Total)
			assert.LessOrEqual(t, u.Free, u.Total)
			assert.LessOrEqual(t, u.Used, u.Total)
		})
	}
}
