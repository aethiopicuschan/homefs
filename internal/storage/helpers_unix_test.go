//go:build linux || darwin

package storage_test

import (
	"syscall"
	"testing"
)

// mkfifo creates a named pipe at path.
func mkfifo(t *testing.T, path string) error {
	t.Helper()
	return syscall.Mkfifo(path, 0o644)
}
