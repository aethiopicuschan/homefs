//go:build !(linux || darwin)

package storage_test

import (
	"testing"
)

// mkfifo skips the test because named pipes are unavailable on this OS.
func mkfifo(t *testing.T, _ string) error {
	t.Helper()
	t.Skip("named pipes are not supported on this OS")
	return nil
}
