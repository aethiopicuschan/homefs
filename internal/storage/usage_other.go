//go:build !linux

package storage

import "errors"

// Usage is only supported on Linux; elsewhere it returns errors.ErrUnsupported.
func (s *Storage) Usage() (Usage, error) {
	return Usage{}, errors.ErrUnsupported
}
