// Package cli implements the homefs command line interface.
package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/update"
)

// Exit codes returned by Run.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// PasswordReader reads a password, showing prompt. When confirm is set and
// the input is interactive, the password is asked for twice.
type PasswordReader func(prompt string, confirm bool) (string, error)

// app holds the I/O environment of one Run invocation.
type app struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	getenv func(string) string

	// readPassword reads passwords for init and hash-password.
	readPassword PasswordReader
	// onListen, if set, is called with the bound address once serve listens.
	onListen func(net.Addr)
	// onPublicListen, if set, is called with the bound address of the public
	// listener (before onListen).
	onPublicListen func(net.Addr)
	// onRestart, if set, is called with the context of serve once an update
	// or a restart
	// asked for a restart, before the servers shut down.
	onRestart func(context.Context)

	// exec replaces the process with an updated binary, or with itself
	// again for a restart.
	exec func(path string) error
	// execSupported returns nil if exec can work on this system.
	execSupported func() error
	// runCommand runs external commands (systemctl for update -restart).
	runCommand CommandRunner
	// versionOverride, if set, replaces the version of the binary for serve.
	versionOverride string
	// checkerOptions and updateOptions are appended to the options of the
	// update checker and updater of serve.
	checkerOptions []update.CheckerOption
	updateOptions  []update.Option

	// ctx is the context of the running command.
	ctx   context.Context
	lines *bufio.Reader
}

func newApp(stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) *app {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	a := &app{stdin: stdin, stdout: stdout, stderr: stderr, getenv: getenv, ctx: context.Background()}
	a.readPassword = a.defaultReadPassword
	a.exec = execSelf
	a.execSupported = execSupported
	a.runCommand = a.defaultRunCommand
	return a
}

// Run executes the command line args (without the program name) and returns
// the process exit code. Without a command, or when the first argument is a
// flag, it runs "serve".
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	return newApp(stdin, stdout, stderr, getenv).run(ctx, args)
}

func (a *app) run(ctx context.Context, args []string) int {
	a.ctx = ctx
	if len(args) == 0 {
		return a.serve(ctx, nil)
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "-h", "-help", "--help", "help":
		a.usage(a.stdout)
		return exitOK
	case "serve":
		return a.serve(ctx, rest)
	case "init":
		return a.init(rest)
	case "hash-password":
		return a.hashPassword(rest)
	case "check-config":
		return a.checkConfig(rest)
	case "user":
		return a.user(rest)
	case "update":
		return a.update(rest)
	case "version", "-version", "--version":
		return a.version(rest)
	}
	if strings.HasPrefix(cmd, "-") {
		return a.serve(ctx, args)
	}
	fmt.Fprintf(a.stderr, "homefs: unknown command %q\n\n", cmd)
	a.usage(a.stderr)
	return exitUsage
}

func (a *app) usage(w io.Writer) {
	fmt.Fprintf(w, `HomeFS %s - a self-hosted file server for your home.

Usage:
  homefs [serve] [-config path] [-listen addr] [-data dir]
  homefs <command> [flags]

Commands:
  serve          Run the server (default command).
  init           Create a configuration file and a first user.
  user add       Add a user.
  user passwd    Set the password of a user.
  hash-password  Read a password and print its bcrypt hash.
  check-config   Load and validate the configuration file.
  update         Replace this binary with the latest release (Linux only).
  version        Print the version.
  help           Show this help.

Run "homefs <command> -h" for the flags of a command.

Configuration file search order:
`, version())
	if a.getenv(config.EnvConfig) != "" {
		fmt.Fprintf(w, "  $%s is set; only this file is used:\n", config.EnvConfig)
	}
	for _, p := range config.DefaultPaths(a.getenv) {
		fmt.Fprintf(w, "  %s\n", p)
	}
}

// newFlagSet returns a flag set for a subcommand that reports to stderr.
func (a *app) newFlagSet(name, args, desc string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: homefs %s %s\n\n%s\n", name, args, desc)
		if hasFlags(fs) {
			fmt.Fprintln(fs.Output(), "\nFlags:")
			fs.PrintDefaults()
		}
	}
	return fs
}

func hasFlags(fs *flag.FlagSet) bool {
	n := 0
	fs.VisitAll(func(*flag.Flag) { n++ })
	return n > 0
}

// parseFlags parses args and rejects positional arguments. It returns the
// exit code to use and false when the command must not continue.
func (a *app) parseFlags(fs *flag.FlagSet, args []string) (int, bool) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK, false
		}
		return exitUsage, false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(a.stderr, "homefs %s: unexpected argument %q\n", fs.Name(), fs.Arg(0))
		fs.Usage()
		return exitUsage, false
	}
	return exitOK, true
}

// errorf prints an error message for command cmd and returns exitError.
func (a *app) errorf(cmd, format string, args ...any) int {
	fmt.Fprintf(a.stderr, "homefs %s: %s\n", cmd, fmt.Sprintf(format, args...))
	return exitError
}

// configPath returns the -config flag value, or the first existing default.
func (a *app) configPath(flagValue string) (string, error) {
	if flagValue != "" {
		return config.ExpandPath(flagValue, a.getenv)
	}
	p, err := config.Find(a.getenv, nil)
	if err != nil {
		return "", fmt.Errorf("%w\nRun \"homefs init\" to create a configuration file", err)
	}
	return p, nil
}
