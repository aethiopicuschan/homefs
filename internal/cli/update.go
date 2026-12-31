package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"

	"github.com/aethiopicuschan/homefs/internal/update"
)

// maxUpdateRequest is the maximum size of an update request file.
const maxUpdateRequest = 128

// serviceName matches the systemd unit names accepted by update -restart.
var serviceName = regexp.MustCompile(`^[A-Za-z0-9_:.@][A-Za-z0-9_:.@-]*\.service$`)

// errNoRequest is returned by readUpdateRequest when there is no request.
var errNoRequest = errors.New("no update request")

// CommandRunner runs an external command, such as systemctl.
type CommandRunner func(ctx context.Context, name string, args ...string) error

// defaultRunCommand runs name with args, passing its output through.
func (a *app) defaultRunCommand(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = a.stdout
	cmd.Stderr = a.stderr
	return cmd.Run()
}

func (a *app) update(args []string) int {
	const cmd = "update"
	fs := a.newFlagSet(cmd, "[flags]",
		"Replace this homefs binary with the latest release from GitHub (Linux only).\n"+
			"The download is verified against the checksums of the release, and only\n"+
			"newer versions are installed. Run it as the owner of the binary (e.g. with\n"+
			"sudo), then restart HomeFS; check_updates of the configuration is not used.\n\n"+
			"Exit status: 0 on success (also when nothing was to be done), 1 on errors,\n"+
			"2 on invalid flags.")
	check := fs.Bool("check", false, "only print the running and the latest version")
	to := fs.String("to", "", "install this release `version` (e.g. v1.2.3) instead of the latest; it must be newer")
	request := fs.String("request", "", "remove this `file`, written by the HomeFS service, and install the latest "+
		"release if the file names it (for the bundled homefs-update.service)")
	restart := fs.String("restart", "", "after installing, restart this systemd `unit` (e.g. homefs.service)")
	if code, ok := a.parseFlags(fs, args); !ok {
		return code
	}
	if code, ok := a.checkUpdateFlags(fs.Usage, *check, *to, *request, *restart); !ok {
		return code
	}

	current := a.currentVersion()
	checker := update.NewChecker(current, true, append([]update.CheckerOption{
		update.WithCheckerLogger(slog.New(slog.DiscardHandler)),
	}, a.checkerOptions...)...)
	updater := update.NewUpdater(current, checker, append([]update.Option{
		update.WithLogger(slog.New(slog.DiscardHandler)),
		update.WithGetenv(a.getenv),
	}, a.updateOptions...)...)

	if *check {
		return a.updateCheck(checker, current)
	}

	var target string
	if *request != "" {
		// Read and remove the request before anything else, so that it is
		// consumed even if this binary cannot update itself.
		tag, err := readUpdateRequest(*request)
		switch {
		case errors.Is(err, errNoRequest):
			fmt.Fprintf(a.stdout, "no update requested (%s does not exist)\n", *request)
			return exitOK
		case err != nil:
			return a.errorf(cmd, "%v", err)
		}
		fmt.Fprintf(a.stdout, "update to %s requested\n", tag)
		target = tag
	}
	if err := updater.InstallSupported(); err != nil {
		return a.errorf(cmd, "%v", err)
	}
	switch {
	case *to != "":
		if !update.IsRelease(*to) {
			return a.errorf(cmd, "-to: %q is not a release version (such as v1.2.3)", *to)
		}
		target = *to
	case target == "":
		latest, err := checker.Latest(a.ctx)
		if err != nil {
			return a.errorf(cmd, "cannot check for the latest version: %v", err)
		}
		target = latest
	}
	c, ok := update.Compare(target, current)
	switch {
	case !ok:
		return a.errorf(cmd, "cannot compare %s with the running version %s", target, current)
	case c == 0:
		fmt.Fprintf(a.stdout, "homefs is up to date (%s)\n", current)
		return exitOK
	case c < 0 && *to == "" && *request == "":
		// The running version (e.g. a prerelease) is ahead of the latest
		// release.
		fmt.Fprintf(a.stdout, "homefs is up to date (%s; the latest release is %s)\n", current, target)
		return exitOK
	case c < 0:
		return a.errorf(cmd, "%s is older than the running %s; downgrades are not supported", target, current)
	}
	if *request != "" {
		// The request only asks for an update: the unprivileged service must
		// not choose what gets installed, so only the latest release (never a
		// prerelease or an older release) is installed.
		latest, err := checker.Latest(a.ctx)
		if err != nil {
			return a.errorf(cmd, "cannot check for the latest version: %v", err)
		}
		if target != latest {
			return a.errorf(cmd, "the requested %s is not the latest release %s; only the latest release is installed on request", target, latest)
		}
	}

	fmt.Fprintf(a.stdout, "downloading homefs %s\n", target)
	res, err := updater.Install(a.ctx, target)
	if err != nil {
		return a.errorf(cmd, "update to %s failed: %v", target, err)
	}
	fmt.Fprintf(a.stdout, "updated homefs %s -> %s (%s)\n", current, res.Version, res.Path)
	if *restart == "" {
		fmt.Fprintln(a.stdout, "restart HomeFS to run the new version (e.g. sudo systemctl restart homefs)")
		return exitOK
	}
	// Wait for the restart, so that a failure to start the new version
	// shows up as a failure of this command (and of homefs-update.service).
	if err := a.runCommand(a.ctx, "systemctl", "restart", "--", *restart); err != nil {
		return a.errorf(cmd, "restart %s: %v (the new version is installed; restart it manually)", *restart, err)
	}
	fmt.Fprintf(a.stdout, "restarted %s\n", *restart)
	return exitOK
}

// checkUpdateFlags rejects invalid combinations of the update flags.
func (a *app) checkUpdateFlags(usage func(), check bool, to, request, restart string) (int, bool) {
	fail := func(format string, args ...any) (int, bool) {
		fmt.Fprintf(a.stderr, "homefs update: %s\n", fmt.Sprintf(format, args...))
		usage()
		return exitUsage, false
	}
	switch {
	case check && (to != "" || request != "" || restart != ""):
		return fail("-check cannot be combined with -to, -request or -restart")
	case to != "" && request != "":
		return fail("-to and -request cannot be combined")
	case restart != "" && !serviceName.MatchString(restart):
		return fail("-restart: %q is not a systemd service name (such as homefs.service)", restart)
	}
	return exitOK, true
}

// updateCheck prints the running and the latest version.
func (a *app) updateCheck(checker *update.Checker, current string) int {
	latest, err := checker.Latest(a.ctx)
	if err != nil {
		return a.errorf("update", "cannot check for the latest version: %v", err)
	}
	fmt.Fprintf(a.stdout, "current: %s\nlatest:  %s\n", current, latest)
	c, ok := update.Compare(latest, current)
	switch {
	case !ok:
		fmt.Fprintf(a.stdout, "the running version %q is not a release; homefs update cannot update it\n", current)
	case c > 0:
		fmt.Fprintln(a.stdout, `an update is available; run "homefs update" to install it`)
	case c < 0:
		fmt.Fprintln(a.stdout, "homefs is up to date (the running version is ahead of the latest release)")
	default:
		fmt.Fprintln(a.stdout, "homefs is up to date")
	}
	return exitOK
}

// readUpdateRequest reads the release tag from the update request file path
// and removes the file. The file is written by the unprivileged HomeFS
// service while this runs as root, so it is untrusted: symbolic links and
// anything but a small regular file are refused, and its content is never
// shown. The file is removed whether or not it is valid, so that a bad
// request does not trigger the helper again. It returns errNoRequest if the
// file does not exist.
func readUpdateRequest(path string) (string, error) {
	tag, err := readRequestFile(path)
	if errors.Is(err, errNoRequest) {
		return "", err
	}
	// os.Remove removes a symbolic link itself, not its target.
	if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
		err = errors.Join(err, fmt.Errorf("remove the update request: %w", rerr))
	}
	if err != nil {
		return "", err
	}
	return tag, nil
}

// readRequestFile returns the validated release tag of the request file.
func readRequestFile(path string) (string, error) {
	invalid := func(reason string) error {
		return fmt.Errorf("invalid update request %s: %s", path, reason)
	}
	// Refuse anything but a regular file before opening it, so that no
	// device or FIFO is opened; O_NOFOLLOW and the fstat below close the race
	// with a file swapped in between.
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", errNoRequest
	case err != nil:
		return "", fmt.Errorf("update request: %w", err)
	case fi.Mode()&fs.ModeSymlink != 0:
		return "", invalid("it is a symbolic link")
	case !fi.Mode().IsRegular():
		return "", invalid("it is not a regular file")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", errNoRequest
	case errors.Is(err, syscall.ELOOP):
		return "", invalid("it is a symbolic link")
	case err != nil:
		return "", fmt.Errorf("update request: %w", err)
	}
	defer f.Close()
	if fi, err = f.Stat(); err != nil {
		return "", fmt.Errorf("update request: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return "", invalid("it is not a regular file")
	}
	if fi.Size() > maxUpdateRequest {
		return "", invalid(fmt.Sprintf("it is larger than %d bytes", maxUpdateRequest))
	}
	b, err := io.ReadAll(io.LimitReader(f, maxUpdateRequest+1))
	if err != nil {
		return "", fmt.Errorf("update request: %w", err)
	}
	if len(b) > maxUpdateRequest {
		return "", invalid(fmt.Sprintf("it is larger than %d bytes", maxUpdateRequest))
	}
	tag := strings.TrimSpace(string(b))
	if !update.IsRelease(tag) {
		return "", invalid("it does not contain a release version")
	}
	return tag, nil
}
