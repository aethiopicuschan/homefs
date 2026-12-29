package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// errPasswordMismatch is returned when the confirmation differs.
var errPasswordMismatch = errors.New("passwords do not match")

// errNoPassword is returned when stdin ends before a password was read.
var errNoPassword = errors.New("no password given on standard input")

// defaultReadPassword reads a password from stdin. On a terminal, it prompts
// on stderr, turns off echo and (if confirm is set) asks twice. Otherwise it
// reads a single line, which allows scripting such as
// `echo secret | homefs hash-password`.
//
// Echo is controlled with stty(1) rather than termios ioctls, which would
// require unsafe (directly or through golang.org/x/sys) and is not allowed
// by the project's purego policy.
func (a *app) defaultReadPassword(prompt string, confirm bool) (string, error) {
	f, ok := a.stdin.(*os.File)
	if !ok || !isCharDevice(f) {
		return a.readLine()
	}
	restore, err := disableEcho(f)
	if err != nil {
		fmt.Fprintln(a.stderr, "warning: cannot disable terminal echo; the password will be visible")
		restore = func() {}
	}
	defer restore()
	pw, err := a.prompt(prompt)
	if err != nil || !confirm {
		return pw, err
	}
	again, err := a.prompt("Repeat password: ")
	if err != nil {
		return "", err
	}
	if pw != again {
		return "", errPasswordMismatch
	}
	return pw, nil
}

func (a *app) prompt(prompt string) (string, error) {
	fmt.Fprint(a.stderr, prompt)
	pw, err := a.readLine()
	// The newline typed by the user is not echoed.
	fmt.Fprintln(a.stderr)
	return pw, err
}

// isCharDevice reports whether f is a character device such as a terminal.
func isCharDevice(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// disableEcho turns off echo on the terminal f and returns a function that
// turns it back on.
func disableEcho(f *os.File) (func(), error) {
	if err := stty(f, "-echo"); err != nil {
		return nil, err
	}
	return func() { _ = stty(f, "echo") }, nil
}

func stty(f *os.File, arg string) error {
	cmd := exec.Command("stty", arg)
	cmd.Stdin = f
	return cmd.Run()
}

// readLine reads one line from stdin without the line terminator. If the
// command's context is cancelled (e.g. by Ctrl-C) while waiting, it returns
// the context error.
func (a *app) readLine() (string, error) {
	if a.stdin == nil {
		return "", errNoPassword
	}
	if a.lines == nil {
		a.lines = bufio.NewReader(a.stdin)
	}
	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := a.lines.ReadString('\n')
		ch <- result{line, err}
	}()
	var r result
	select {
	case r = <-ch:
	case <-a.ctx.Done():
		return "", a.ctx.Err()
	}
	if r.err != nil && (!errors.Is(r.err, io.EOF) || r.line == "") {
		if errors.Is(r.err, io.EOF) {
			return "", errNoPassword
		}
		return "", fmt.Errorf("read password: %w", r.err)
	}
	return strings.TrimRight(r.line, "\r\n"), nil
}
