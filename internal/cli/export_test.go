package cli

import (
	"context"
	"io"
	"net"

	"github.com/aethiopicuschan/homefs/internal/update"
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
	// OnRestart is called with the context of serve once an update asked
	// for a restart, before the servers shut down.
	OnRestart func(context.Context)
	// Exec, if set, replaces the re-execution of the updated binary.
	Exec func(path string) error
	// RunCommand, if set, replaces running external commands (systemctl).
	RunCommand CommandRunner
	// Version, if set, replaces the version of the binary for serve.
	Version string
	// CheckerOptions and UpdateOptions are appended to the options of the
	// update checker and updater of serve.
	CheckerOptions []update.CheckerOption
	UpdateOptions  []update.Option
}

// RunWithHooks is Run with test hooks.
func RunWithHooks(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, h Hooks) int {
	a := newApp(stdin, stdout, stderr, getenv)
	if h.ReadPassword != nil {
		a.readPassword = h.ReadPassword
	}
	a.onListen = h.OnListen
	a.onPublicListen = h.OnPublicListen
	a.onRestart = h.OnRestart
	if h.Exec != nil {
		a.exec = h.Exec
		a.execSupported = func() error { return nil }
	}
	if h.RunCommand != nil {
		a.runCommand = h.RunCommand
	}
	a.versionOverride = h.Version
	a.checkerOptions = h.CheckerOptions
	a.updateOptions = h.UpdateOptions
	return a.run(ctx, args)
}

var (
	ResolveVersion = resolveVersion
	WriteConfig    = writeConfig
	ExecSelf       = execSelf
)

// DefaultPasswordReader returns the password reader Run uses for stdin.
func DefaultPasswordReader(ctx context.Context, stdin io.Reader, stderr io.Writer) PasswordReader {
	a := newApp(stdin, io.Discard, stderr, nil)
	a.ctx = ctx
	return a.readPassword
}
