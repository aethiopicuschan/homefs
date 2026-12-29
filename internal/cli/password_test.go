package cli_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/cli"
)

func TestDefaultPasswordReader(t *testing.T) {
	t.Parallel()
	errBoom := errors.New("boom")
	tests := []struct {
		name    string
		stdin   func(t *testing.T) io.Reader
		reads   int
		want    []string
		wantErr string
	}{
		{name: "sequential lines", stdin: func(*testing.T) io.Reader { return strings.NewReader("one\ntwo\r\nthree") }, reads: 3, want: []string{"one", "two", "three"}},
		{name: "spaces are kept", stdin: func(*testing.T) io.Reader { return strings.NewReader("  a b  \n") }, reads: 1, want: []string{"  a b  "}},
		{name: "eof after lines", stdin: func(*testing.T) io.Reader { return strings.NewReader("one\n") }, reads: 2, want: []string{"one"}, wantErr: "no password given"},
		{name: "nil stdin", stdin: func(*testing.T) io.Reader { return nil }, reads: 1, wantErr: "no password given"},
		{name: "read error", stdin: func(*testing.T) io.Reader { return iotest.ErrReader(errBoom) }, reads: 1, wantErr: "read password: boom"},
		{
			name: "regular file is not a terminal",
			stdin: func(t *testing.T) io.Reader {
				p := filepath.Join(t.TempDir(), "pw")
				require.NoError(t, os.WriteFile(p, []byte("from-file\n"), 0o600))
				f, err := os.Open(p)
				require.NoError(t, err)
				t.Cleanup(func() { _ = f.Close() })
				return f
			},
			reads: 1, want: []string{"from-file"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stderr syncBuffer
			read := cli.DefaultPasswordReader(context.Background(), tt.stdin(t), &stderr)
			var got []string
			var err error
			for range tt.reads {
				var pw string
				if pw, err = read("Password: ", true); err != nil {
					break
				}
				got = append(got, pw)
			}
			assert.Equal(t, tt.want, got)
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
			assert.Empty(t, stderr.String(), "no prompt for non-interactive input")
		})
	}
}

func TestDefaultPasswordReaderCancel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
	}{
		{name: "cancelled while waiting for input"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pr, pw := io.Pipe()
			t.Cleanup(func() { _ = pw.Close() })
			ctx, cancel := context.WithCancel(context.Background())
			read := cli.DefaultPasswordReader(ctx, pr, io.Discard)
			go func() {
				time.Sleep(10 * time.Millisecond)
				cancel()
			}()
			_, err := read("Password: ", false)
			assert.ErrorIs(t, err, context.Canceled, tt.name)
		})
	}
}

func TestDefaultPasswordReaderCharDevice(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat(os.DevNull); err != nil {
		t.Skip("no null device")
	}
	tests := []struct {
		name    string
		confirm bool
	}{
		{name: "without confirmation", confirm: false},
		{name: "with confirmation", confirm: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, err := os.Open(os.DevNull)
			require.NoError(t, err)
			t.Cleanup(func() { _ = f.Close() })
			var stderr syncBuffer
			// The null device is a character device but not a terminal: the
			// prompt is shown, disabling echo fails and EOF yields an error.
			_, err = cli.DefaultPasswordReader(context.Background(), f, &stderr)("Password: ", tt.confirm)
			assert.ErrorContains(t, err, "no password given")
			assert.Contains(t, stderr.String(), "Password: ")
		})
	}
}
