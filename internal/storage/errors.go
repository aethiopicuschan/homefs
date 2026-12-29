package storage

import (
	"errors"
	"io/fs"
	"syscall"
)

// sentinelError is an error with a user-presentable message that optionally
// wraps a standard library sentinel so errors.Is keeps working.
type sentinelError struct {
	msg  string
	base error
}

func (e *sentinelError) Error() string { return e.msg }

func (e *sentinelError) Unwrap() error { return e.base }

// Errors returned by Storage. Messages are safe to show to clients: they never
// contain absolute server paths.
var (
	// ErrInvalidPath reports a path that is malformed or escapes the root.
	ErrInvalidPath = &sentinelError{msg: "invalid path", base: fs.ErrInvalid}
	// ErrNotFound reports a missing file or directory. errors.Is(err, fs.ErrNotExist) holds.
	ErrNotFound = &sentinelError{msg: "file or directory not found", base: fs.ErrNotExist}
	// ErrExist reports that the destination already exists. errors.Is(err, fs.ErrExist) holds.
	ErrExist = &sentinelError{msg: "file or directory already exists", base: fs.ErrExist}
	// ErrIsRoot reports an operation that is not permitted on the root directory.
	ErrIsRoot = errors.New("operation not permitted on the root directory")
	// ErrNotDir reports that a directory was expected.
	ErrNotDir = errors.New("not a directory")
	// ErrIsDir reports that a regular file was expected.
	ErrIsDir = errors.New("is a directory")
	// ErrInvalidMove reports an attempt to move a directory into itself.
	ErrInvalidMove = errors.New("cannot move a directory into itself")
)

// mapErr converts errors from os.Root into package sentinel errors where
// possible. Unknown errors are returned unchanged so callers can log them.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*sentinelError](err); ok {
		return err
	}
	switch {
	case errors.Is(err, ErrIsRoot), errors.Is(err, ErrNotDir), errors.Is(err, ErrIsDir), errors.Is(err, ErrInvalidMove):
		return err
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case errors.Is(err, fs.ErrExist), errors.Is(err, syscall.ENOTEMPTY):
		return ErrExist
	case errors.Is(err, syscall.ENOTDIR):
		return ErrNotDir
	case errors.Is(err, syscall.EISDIR):
		return ErrIsDir
	case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.ENAMETOOLONG), errors.Is(err, fs.ErrInvalid), isEscape(err):
		return ErrInvalidPath
	}
	return err
}

// isEscape reports whether err is os.Root's "path escapes from parent" error,
// which is not exported by the standard library.
func isEscape(err error) bool {
	for ; err != nil; err = errors.Unwrap(err) {
		if _, ok := err.(*fs.PathError); !ok && err.Error() == "path escapes from parent" {
			return true
		}
	}
	return false
}

// mkdirAllErr maps errors of os.Root.MkdirAll, which reports EEXIST when a
// path component exists but is not a directory.
func mkdirAllErr(err error) error {
	if errors.Is(err, fs.ErrExist) {
		return ErrNotDir
	}
	return mapErr(err)
}
