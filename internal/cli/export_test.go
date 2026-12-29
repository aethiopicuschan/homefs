package cli

import (
	"context"
	"io"
	"net"
)

// Hooks replaces parts of the environment in tests.
type Hooks struct {
	// ReadPassword, if set, replaces the terminal/stdin password reader.
	ReadPassword PasswordReader
	// OnListen is called with the bound address once serve listens.
	OnListen func(net.Addr)
	// OnPublicListen is called with the bound address of the public
	// listener, before OnListen.
	OnPublicListen func(net.Addr)
}

// RunWithHooks is Run with test hooks.
func RunWithHooks(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, h Hooks) int {
	a := newApp(stdin, stdout, stderr, getenv)
	if h.ReadPassword != nil {
		a.readPassword = h.ReadPassword
	}
	a.onListen = h.OnListen
	a.onPublicListen = h.OnPublicListen
	return a.run(ctx, args)
}

var (
	ResolveVersion = resolveVersion
	WriteConfig    = writeConfig
	ReplaceFile    = replaceFile
)

// DefaultPasswordReader returns the password reader Run uses for stdin.
func DefaultPasswordReader(ctx context.Context, stdin io.Reader, stderr io.Writer) PasswordReader {
	a := newApp(stdin, io.Discard, stderr, nil)
	a.ctx = ctx
	return a.readPassword
}
