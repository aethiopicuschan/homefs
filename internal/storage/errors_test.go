package storage_test

import (
	"io"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

func TestErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		err    error
		target error
		msg    string
	}{
		{name: "not found is fs.ErrNotExist", err: storage.ErrNotFound, target: fs.ErrNotExist, msg: "file or directory not found"},
		{name: "exist is fs.ErrExist", err: storage.ErrExist, target: fs.ErrExist, msg: "file or directory already exists"},
		{name: "invalid path is fs.ErrInvalid", err: storage.ErrInvalidPath, target: fs.ErrInvalid, msg: "invalid path"},
		{name: "mapped ENOENT", err: storage.MapErr(&fs.PathError{Op: "open", Path: "/srv/x", Err: fs.ErrNotExist}), target: storage.ErrNotFound, msg: "file or directory not found"},
		{name: "unknown kept", err: storage.MapErr(io.ErrUnexpectedEOF), target: io.ErrUnexpectedEOF, msg: io.ErrUnexpectedEOF.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.ErrorIs(t, tt.err, tt.target)
			assert.Equal(t, tt.msg, tt.err.Error())
		})
	}
}
