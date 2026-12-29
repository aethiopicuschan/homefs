//go:build !linux

package storage_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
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
			_, err := e.st.Usage()
			assert.ErrorIs(t, err, errors.ErrUnsupported)
		})
	}
}
