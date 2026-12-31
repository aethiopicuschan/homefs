package cli_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/cli"
	"github.com/aethiopicuschan/homefs/internal/update"
)

const (
	updOld    = "v1.3.0"
	updNew    = "v1.4.0"
	updNewest = "v1.5.0"
	updOlder  = "v1.2.0"
)

// commandLog records the commands run through cli.Hooks.RunCommand.
type commandLog struct {
	mu   sync.Mutex
	cmds []string
	err  error
}

func (l *commandLog) run(_ context.Context, name string, args ...string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cmds = append(l.cmds, strings.Join(append([]string{name}, args...), " "))
	return l.err
}

func (l *commandLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cmds
}

// updateEnv is an installed fake homefs binary and a fake GitHub serving
// the latest release latest and the assets of updNew and updNewest.
type updateEnv struct {
	dir      string
	exe      string
	requests *atomic.Int64
	commands *commandLog
	hooks    cli.Hooks
}

func newUpdateEnv(t *testing.T, current, latest, goos string, cmdErr error) *updateEnv {
	t.Helper()
	dir := t.TempDir()
	exe := writeFile(t, dir, "bin/homefs", "#!/bin/sh\necho \"homefs "+updOld+"\"\n")
	require.NoError(t, os.Chmod(exe, 0o755))
	apiURL, downloadURL, requests := fakeReleases(t, latest, updNew, updNewest)
	cmds := &commandLog{err: cmdErr}
	return &updateEnv{
		dir: dir, exe: exe, requests: requests, commands: cmds,
		hooks: cli.Hooks{
			Version:        current,
			CheckerOptions: []update.CheckerOption{update.WithLatestURL(apiURL)},
			UpdateOptions: []update.Option{
				update.WithDownloadURL(downloadURL),
				update.WithPlatform(goos, "amd64"),
				update.WithExecutable(func() (string, error) { return exe, nil }),
			},
			RunCommand: cmds.run,
		},
	}
}

// installed returns the version the fake binary reports.
func (e *updateEnv) installed(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(e.exe)
	require.NoError(t, err)
	s := strings.TrimPrefix(string(b), "#!/bin/sh\necho \"homefs ")
	return strings.TrimSuffix(s, "\"\n")
}

func TestUpdateCommand(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		args    []string
		current string
		latest  string
		goos    string
		cmdErr  error
		// envs is the environment of the command.
		envs          map[string]string
		wantCode      int
		wantStdout    []string
		wantStderr    string
		wantInstalled string
		wantCommands  []string
		// wantNoRequests asserts that nothing was asked from GitHub.
		wantNoRequests bool
	}{
		{
			name: "up to date", latest: updOld,
			wantStdout: []string{"homefs is up to date (v1.3.0)\n"}, wantInstalled: updOld,
		},
		{
			name: "running a prerelease ahead of the latest release", current: "v1.5.0-rc.1", latest: updNew,
			wantStdout: []string{"homefs is up to date (v1.5.0-rc.1; the latest release is v1.4.0)"}, wantInstalled: updOld,
		},
		{
			name: "update installed", latest: updNew,
			wantStdout: []string{
				"downloading homefs v1.4.0\n",
				"updated homefs v1.3.0 -> v1.4.0 (",
				"restart HomeFS to run the new version",
			},
			wantInstalled: updNew,
		},
		{
			name: "update installed and restarted", args: []string{"-restart", "homefs.service"}, latest: updNew,
			wantStdout:    []string{"updated homefs v1.3.0 -> v1.4.0", "restarted homefs.service\n"},
			wantInstalled: updNew, wantCommands: []string{"systemctl restart -- homefs.service"},
		},
		{
			name: "restart fails", args: []string{"-restart", "homefs.service"}, latest: updNew, cmdErr: errors.New("exit status 5"),
			wantCode: 1, wantStdout: []string{"updated homefs v1.3.0 -> v1.4.0"},
			wantStderr:    "restart homefs.service: exit status 5 (the new version is installed",
			wantInstalled: updNew, wantCommands: []string{"systemctl restart -- homefs.service"},
		},
		{
			name: "no restart when up to date", args: []string{"-restart", "homefs.service"}, latest: updOld,
			wantStdout: []string{"homefs is up to date"}, wantInstalled: updOld,
		},
		{
			name: "no restart after a failed download", args: []string{"-to", "v1.9.0", "-restart", "homefs.service"}, latest: updNew,
			wantCode: 1, wantStderr: "update to v1.9.0 failed: download checksums.txt: unexpected status 404", wantInstalled: updOld,
		},
		{
			name: "-to a newer release than the latest", args: []string{"-to", updNewest}, latest: updNew,
			wantStdout: []string{"updated homefs v1.3.0 -> v1.5.0"}, wantInstalled: updNewest,
		},
		{
			name: "-to an older release", args: []string{"-to", updOlder}, latest: updNew,
			wantCode: 1, wantStderr: "v1.2.0 is older than the running v1.3.0; downgrades are not supported", wantInstalled: updOld,
			wantNoRequests: true,
		},
		{
			name: "-to the running release", args: []string{"-to", updOld}, latest: updNew,
			wantStdout: []string{"homefs is up to date (v1.3.0)"}, wantInstalled: updOld, wantNoRequests: true,
		},
		{
			name: "-to an invalid version", args: []string{"-to", "1.4.0"}, latest: updNew,
			wantCode: 1, wantStderr: `-to: "1.4.0" is not a release version`, wantInstalled: updOld, wantNoRequests: true,
		},
		{
			name: "-check with an update", args: []string{"-check"}, latest: updNew,
			wantStdout:    []string{"current: v1.3.0\nlatest:  v1.4.0\n", `an update is available; run "homefs update" to install it`},
			wantInstalled: updOld,
		},
		{
			name: "-check up to date", args: []string{"-check"}, latest: updOld,
			wantStdout: []string{"current: v1.3.0\nlatest:  v1.3.0\nhomefs is up to date\n"}, wantInstalled: updOld,
		},
		{
			name: "-check of a dev build", args: []string{"-check"}, current: "dev", latest: updNew,
			wantStdout:    []string{"current: dev\nlatest:  v1.4.0\n" + `the running version "dev" is not a release; homefs update cannot update it` + "\n"},
			wantInstalled: updOld,
		},
		{
			name: "-check of a prerelease ahead of the latest release", args: []string{"-check"}, current: "v1.5.0-rc.1", latest: updNew,
			wantStdout:    []string{"current: v1.5.0-rc.1\nlatest:  v1.4.0\nhomefs is up to date (the running version is ahead of the latest release)\n"},
			wantInstalled: updOld,
		},
		{
			name: "dev build refused", current: "dev", latest: updNew,
			wantCode: 1, wantStderr: `the running version "dev" is not a release`, wantInstalled: updOld, wantNoRequests: true,
		},
		{
			name: "not Linux", goos: "darwin", latest: updNew,
			wantCode: 1, wantStderr: "only Linux binaries are published (this is darwin)", wantInstalled: updOld, wantNoRequests: true,
		},
		{
			name: "disabled in Docker", latest: updNew, envs: map[string]string{update.EnvDisableSelfUpdate: "1"},
			wantCode: 1, wantStderr: update.EnvDisableSelfUpdate, wantInstalled: updOld, wantNoRequests: true,
		},
		{
			name: "check_updates does not matter", latest: updNew, envs: map[string]string{"HOMEFS_CONFIG": "/nonexistent/config.toml"},
			wantStdout: []string{"updated homefs v1.3.0 -> v1.4.0"}, wantInstalled: updNew,
		},
		{
			name: "GitHub fails", latest: "<bad>",
			wantCode: 1, wantStderr: "cannot check for the latest version", wantInstalled: updOld,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			current := updOld
			if tt.current != "" {
				current = tt.current
			}
			goos := "linux"
			if tt.goos != "" {
				goos = tt.goos
			}
			e := newUpdateEnv(t, current, tt.latest, goos, tt.cmdErr)
			res := run(t, append([]string{"update"}, tt.args...), "", env(tt.envs), e.hooks)
			assert.Equal(t, tt.wantCode, res.code, res.stderr)
			for _, s := range tt.wantStdout {
				assert.Contains(t, res.stdout, s)
			}
			if tt.wantStderr == "" {
				assert.Empty(t, res.stderr)
			} else {
				assert.Contains(t, res.stderr, tt.wantStderr)
			}
			assert.Equal(t, tt.wantInstalled, e.installed(t))
			assert.Equal(t, tt.wantCommands, e.commands.list())
			if tt.wantNoRequests {
				assert.Zero(t, e.requests.Load())
			}
		})
	}
}

func TestUpdateCommandUsage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
	}{
		{name: "help", args: []string{"-h"}, wantCode: 0, wantStderr: "-request file"},
		{name: "extra argument", args: []string{"v1.4.0"}, wantCode: 2, wantStderr: `unexpected argument "v1.4.0"`},
		{name: "-check and -to", args: []string{"-check", "-to", updNew}, wantCode: 2, wantStderr: "-check cannot be combined"},
		{name: "-check and -restart", args: []string{"-check", "-restart", "homefs.service"}, wantCode: 2, wantStderr: "-check cannot be combined"},
		{name: "-to and -request", args: []string{"-to", updNew, "-request", "/x"}, wantCode: 2, wantStderr: "-to and -request cannot be combined"},
		{name: "unit without suffix", args: []string{"-restart", "homefs"}, wantCode: 2, wantStderr: `-restart: "homefs" is not a systemd service name`},
		{name: "other unit type", args: []string{"-restart", "homefs.socket"}, wantCode: 2, wantStderr: "is not a systemd service name"},
		{name: "option-like unit", args: []string{"-restart", "--force.service"}, wantCode: 2, wantStderr: "is not a systemd service name"},
		{name: "unit with a space", args: []string{"-restart", "a b.service"}, wantCode: 2, wantStderr: "is not a systemd service name"},
		{name: "unit with a slash", args: []string{"-restart", "../a.service"}, wantCode: 2, wantStderr: "is not a systemd service name"},
		{name: "unit with a glob", args: []string{"-restart", "*.service"}, wantCode: 2, wantStderr: "is not a systemd service name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newUpdateEnv(t, updOld, updNew, "linux", nil)
			res := run(t, append([]string{"update"}, tt.args...), "", env(nil), e.hooks)
			assert.Equal(t, tt.wantCode, res.code)
			assert.Contains(t, res.stderr, tt.wantStderr)
			assert.Equal(t, updOld, e.installed(t))
			assert.Empty(t, e.commands.list())
			assert.Zero(t, e.requests.Load())
		})
	}
}

func TestUpdateCommandRequest(t *testing.T) {
	t.Parallel()
	const secret = "s3cret-content"
	tests := []struct {
		name    string
		current string
		// latest is the latest release on GitHub (default updNew).
		latest string
		// setup creates the request in dir and returns extra checks.
		setup         func(t *testing.T, req string) func(t *testing.T)
		wantCode      int
		wantStdout    string
		wantStderr    string
		wantInstalled string
		wantCommands  []string
	}{
		{
			name:       "missing file",
			setup:      func(*testing.T, string) func(*testing.T) { return nil },
			wantStdout: "no update requested (", wantInstalled: updOld,
		},
		{
			name: "valid request",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte(updNew+"\n"), 0o644))
				return nil
			},
			wantStdout:    "update to v1.4.0 requested\ndownloading homefs v1.4.0\nupdated homefs v1.3.0 -> v1.4.0",
			wantInstalled: updNew, wantCommands: []string{"systemctl restart -- homefs.service"},
		},
		{
			name: "valid request without a newline and with spaces", latest: updNewest,
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte("  "+updNewest+" \r\n"), 0o600))
				return nil
			},
			wantStdout:    "updated homefs v1.3.0 -> v1.5.0",
			wantInstalled: updNewest, wantCommands: []string{"systemctl restart -- homefs.service"},
		},
		{
			name: "newer release that is not the latest", latest: updNew,
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte(updNewest+"\n"), 0o644))
				return nil
			},
			wantCode: 1, wantStdout: "update to v1.5.0 requested",
			wantStderr:    "the requested v1.5.0 is not the latest release v1.4.0",
			wantInstalled: updOld,
		},
		{
			name: "older release than the latest", latest: updNewest,
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte(updNew+"\n"), 0o644))
				return nil
			},
			wantCode: 1, wantStderr: "the requested v1.4.0 is not the latest release v1.5.0", wantInstalled: updOld,
		},
		{
			name: "prerelease", latest: updNew,
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte("v1.5.0-rc.1\n"), 0o644))
				return nil
			},
			wantCode: 1, wantStderr: "the requested v1.5.0-rc.1 is not the latest release v1.4.0", wantInstalled: updOld,
		},
		{
			name: "GitHub fails", latest: "<bad>",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte(updNew+"\n"), 0o644))
				return nil
			},
			wantCode: 1, wantStderr: "cannot check for the latest version", wantInstalled: updOld,
		},
		{
			name: "same version",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte(updOld+"\n"), 0o644))
				return nil
			},
			wantStdout: "homefs is up to date (v1.3.0)", wantInstalled: updOld,
		},
		{
			name: "older version",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte(updOlder+"\n"), 0o644))
				return nil
			},
			wantCode: 1, wantStderr: "v1.2.0 is older than the running v1.3.0", wantInstalled: updOld,
		},
		{
			name: "invalid content",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte(secret+"\n"), 0o644))
				return nil
			},
			wantCode: 1, wantStderr: "it does not contain a release version", wantInstalled: updOld,
		},
		{
			name: "path traversal",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte("../../v1.4.0\n"), 0o644))
				return nil
			},
			wantCode: 1, wantStderr: "it does not contain a release version", wantInstalled: updOld,
		},
		{
			name: "two versions",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte(updNew+"\n"+updNewest+"\n"), 0o644))
				return nil
			},
			wantCode: 1, wantStderr: "it does not contain a release version", wantInstalled: updOld,
		},
		{
			name: "empty",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, nil, 0o644))
				return nil
			},
			wantCode: 1, wantStderr: "it does not contain a release version", wantInstalled: updOld,
		},
		{
			name: "oversize",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte(updNew+strings.Repeat(" ", 200)+secret), 0o644))
				return nil
			},
			wantCode: 1, wantStderr: "it is larger than 128 bytes", wantInstalled: updOld,
		},
		{
			name: "symlink to a file",
			setup: func(t *testing.T, req string) func(*testing.T) {
				target := filepath.Join(t.TempDir(), "target")
				require.NoError(t, os.WriteFile(target, []byte(updNew+"\n"), 0o644))
				require.NoError(t, os.Symlink(target, req))
				return func(t *testing.T) {
					b, err := os.ReadFile(target)
					require.NoError(t, err, "the target of the symlink is untouched")
					assert.Equal(t, updNew+"\n", string(b))
				}
			},
			wantCode: 1, wantStderr: "it is a symbolic link", wantInstalled: updOld,
		},
		{
			name: "dangling symlink",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "missing"), req))
				return nil
			},
			wantCode: 1, wantStderr: "it is a symbolic link", wantInstalled: updOld,
		},
		{
			name: "directory",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.Mkdir(req, 0o755))
				return nil
			},
			wantCode: 1, wantStderr: "it is not a regular file", wantInstalled: updOld,
		},
		{
			name: "FIFO",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, syscall.Mkfifo(req, 0o644))
				return nil
			},
			wantCode: 1, wantStderr: "it is not a regular file", wantInstalled: updOld,
		},
		{
			name: "dev build",
			// The request is consumed even if the binary cannot update.
			current: "dev",
			setup: func(t *testing.T, req string) func(*testing.T) {
				require.NoError(t, os.WriteFile(req, []byte(updNew+"\n"), 0o644))
				return nil
			},
			wantCode: 1, wantStdout: "update to v1.4.0 requested", wantStderr: `the running version "dev" is not a release`,
			wantInstalled: updOld,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			current := updOld
			if tt.current != "" {
				current = tt.current
			}
			latest := updNew
			if tt.latest != "" {
				latest = tt.latest
			}
			e := newUpdateEnv(t, current, latest, "linux", nil)
			reqDir := t.TempDir()
			req := filepath.Join(reqDir, ".homefs-update-request")
			check := tt.setup(t, req)
			res := run(t, []string{"update", "-request", req, "-restart", "homefs.service"}, "", env(nil), e.hooks)
			assert.Equal(t, tt.wantCode, res.code, res.stderr)
			assert.Contains(t, res.stdout, tt.wantStdout)
			if tt.wantStderr == "" {
				assert.Empty(t, res.stderr)
			} else {
				assert.Contains(t, res.stderr, tt.wantStderr)
			}
			assert.NotContains(t, res.stdout+res.stderr, secret, "the content of the request is never shown")
			assert.Equal(t, tt.wantInstalled, e.installed(t))
			assert.Equal(t, tt.wantCommands, e.commands.list())
			_, err := os.Lstat(req)
			require.ErrorIs(t, err, os.ErrNotExist, "the request is removed")
			des, err := os.ReadDir(reqDir)
			require.NoError(t, err)
			assert.Empty(t, des)
			if check != nil {
				check(t)
			}
		})
	}
}
