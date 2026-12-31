package update_test

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/update"
)

const (
	oldVersion = "v1.3.0"
	newVersion = "v1.4.0"
	assetName  = "homefs_" + newVersion + "_linux_amd64"
	exeMode    = 0o751
)

// release describes the files served for newVersion.
type release struct {
	// archive is the .tar.gz; nil means the default one.
	archive []byte
	// checksums is checksums.txt; nil means a correct one for archive.
	checksums []byte
	// omitChecksums serves no checksums.txt at all.
	omitChecksums bool
}

// updaterEnv is an executable in a temporary directory and a fake GitHub.
type updaterEnv struct {
	dir string
	exe string
	api *apiServer
	// assets serves the release downloads; assetRequests counts its requests.
	assets        *httptest.Server
	assetRequests *atomic.Int64
	up            *update.Updater
}

// newUpdaterEnv installs a fake old binary and serves rel as the latest
// release. opts are applied after the defaults.
func newUpdaterEnv(t *testing.T, latest string, rel release, opts ...update.Option) *updaterEnv {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "homefs")
	require.NoError(t, os.WriteFile(exe, []byte(fakeScript(oldVersion)), 0o700))
	require.NoError(t, os.Chmod(exe, exeMode))
	archive := rel.archive
	if archive == nil {
		archive = makeArchive(t, tarEntry{name: assetName, content: fakeScript(newVersion)})
	}
	sums := rel.checksums
	if sums == nil {
		sums = []byte(checksumLine([]byte("other"), "homefs_"+newVersion+"_linux_arm64.tar.gz") +
			checksumLine(archive, assetName+".tar.gz"))
	}
	files := map[string][]byte{"/" + newVersion + "/" + assetName + ".tar.gz": archive}
	if !rel.omitChecksums {
		files["/"+newVersion+"/checksums.txt"] = sums
	}
	assets, assetRequests := assetServer(t, files)
	api := newAPIServer(t, http.StatusOK, releaseJSON(latest))
	checker := update.NewChecker(oldVersion, true,
		update.WithLatestURL(api.URL),
		update.WithCheckerClock(newClock().Now),
		update.WithCheckerLogger(discardLogger()),
	)
	up := update.NewUpdater(oldVersion, checker, append([]update.Option{
		update.WithDownloadURL(assets.URL),
		update.WithPlatform("linux", "amd64"),
		update.WithGetenv(func(string) string { return "" }),
		update.WithExecutable(func() (string, error) { return exe, nil }),
		update.WithLogger(discardLogger()),
	}, opts...)...)
	return &updaterEnv{dir: dir, exe: exe, api: api, assets: assets, assetRequests: assetRequests, up: up}
}

// assertUnchanged checks that the old binary is in place and no temporary
// files are left.
func (e *updaterEnv) assertUnchanged(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(e.exe)
	require.NoError(t, err)
	assert.Equal(t, fakeScript(oldVersion), string(b))
	des, err := os.ReadDir(e.dir)
	require.NoError(t, err)
	assert.Len(t, des, 1)
}

func TestUpdateSuccess(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		rel  release
		// symlink runs the binary through a symlink to it.
		symlink bool
	}{
		{name: "default"},
		{name: "binary-mode checksum and ./ prefix", rel: release{
			archive: makeArchive(t,
				tarEntry{name: "README.md", content: "readme"},
				tarEntry{name: "./" + assetName, content: fakeScript(newVersion)},
			),
		}},
		{name: "through a symlink", symlink: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rel := tt.rel
			if rel.archive != nil {
				rel.checksums = fmt.Appendf(nil, "%x *%s.tar.gz\n", sha256.Sum256(rel.archive), assetName)
			}
			var opts []update.Option
			var link string
			if tt.symlink {
				link = filepath.Join(t.TempDir(), "homefs-link")
				opts = append(opts, update.WithExecutable(func() (string, error) { return link, nil }))
			}
			e := newUpdaterEnv(t, newVersion, rel, opts...)
			if tt.symlink {
				require.NoError(t, os.Symlink(e.exe, link))
			}
			require.NoError(t, e.up.Supported())
			res, err := e.up.Update(context.Background())
			require.NoError(t, err)
			want, err := filepath.EvalSymlinks(e.exe)
			require.NoError(t, err)
			assert.Equal(t, update.Result{Version: newVersion, Path: want}, res)

			b, err := os.ReadFile(e.exe)
			require.NoError(t, err)
			assert.Equal(t, fakeScript(newVersion), string(b))
			fi, err := os.Stat(e.exe)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(exeMode), fi.Mode().Perm())
			des, err := os.ReadDir(e.dir)
			require.NoError(t, err)
			assert.Len(t, des, 1, "no temporary files are left")
			if tt.symlink {
				target, err := os.Readlink(link)
				require.NoError(t, err)
				assert.Equal(t, e.exe, target, "the symlink is kept")
			}

			// The restart is pending: no second update.
			_, err = e.up.Update(context.Background())
			require.ErrorIs(t, err, update.ErrBusy)
		})
	}
}

func TestUpdateFailure(t *testing.T) {
	t.Parallel()
	goodArchive := makeArchive(t, tarEntry{name: assetName, content: fakeScript(newVersion)})
	tests := []struct {
		name    string
		latest  string
		rel     release
		opts    []update.Option
		apiFail bool
		wantIs  error
		wantErr string
	}{
		{name: "not newer", latest: oldVersion, wantIs: update.ErrNotNewer},
		{name: "older", latest: "v1.2.0", wantIs: update.ErrNotNewer},
		{name: "check fails", latest: newVersion, apiFail: true, wantIs: update.ErrCheck},
		{
			name: "checksum mismatch", latest: newVersion,
			rel:     release{archive: goodArchive, checksums: []byte(checksumLine([]byte("tampered"), assetName+".tar.gz"))},
			wantErr: "checksum mismatch",
		},
		{
			name: "missing checksum line", latest: newVersion,
			rel:     release{checksums: []byte(checksumLine([]byte("x"), "homefs_"+newVersion+"_linux_arm64.tar.gz"))},
			wantErr: "no checksum for " + assetName + ".tar.gz",
		},
		{
			name: "invalid checksum", latest: newVersion,
			rel:     release{checksums: []byte("abcd  " + assetName + ".tar.gz\n")},
			wantErr: "invalid SHA-256",
		},
		{name: "no checksums.txt", latest: newVersion, rel: release{omitChecksums: true}, wantErr: "unexpected status 404"},
		{
			name: "wrong entry", latest: newVersion,
			rel:     release{archive: makeArchive(t, tarEntry{name: "homefs", content: fakeScript(newVersion)})},
			wantErr: "does not contain " + assetName,
		},
		{
			name: "entry in a directory", latest: newVersion,
			rel:     release{archive: makeArchive(t, tarEntry{name: "dir/" + assetName, content: fakeScript(newVersion)})},
			wantErr: "does not contain " + assetName,
		},
		{
			name: "symlink entry", latest: newVersion,
			rel:     release{archive: makeArchive(t, tarEntry{name: assetName, content: "/bin/sh", typeflag: tar.TypeSymlink})},
			wantErr: "not a regular file",
		},
		{
			name: "duplicate entry", latest: newVersion,
			rel: release{archive: makeArchive(t,
				tarEntry{name: assetName, content: fakeScript(newVersion)},
				tarEntry{name: assetName, content: fakeScript(newVersion)},
			)},
			wantErr: "more than once",
		},
		{
			name: "not an archive", latest: newVersion,
			rel:     release{archive: []byte("not gzip")},
			wantErr: "read archive",
		},
		{
			name: "binary too large", latest: newVersion,
			opts:    []update.Option{update.WithLimits(1<<20, 1<<20, 10)},
			wantErr: "invalid size",
		},
		{
			name: "archive too large", latest: newVersion,
			opts:    []update.Option{update.WithLimits(1<<20, 10, 1<<20)},
			wantErr: "exceeds 10 bytes",
		},
		{
			name: "checksums too large", latest: newVersion,
			opts:    []update.Option{update.WithLimits(10, 1<<20, 1<<20)},
			wantErr: "exceeds 10 bytes",
		},
		{
			name: "binary reports another version", latest: newVersion,
			rel:     release{archive: makeArchive(t, tarEntry{name: assetName, content: fakeScript("v9.9.9")})},
			wantErr: "check the downloaded binary",
		},
		{
			name: "verification fails", latest: newVersion,
			opts: []update.Option{update.WithVerify(func(context.Context, string, string) error {
				return errors.New("boom")
			})},
			wantErr: "boom",
		},
		{
			name: "unsupported", latest: newVersion,
			opts:   []update.Option{update.WithPlatform("darwin", "arm64")},
			wantIs: update.ErrUnsupported,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newUpdaterEnv(t, tt.latest, tt.rel, tt.opts...)
			if tt.apiFail {
				e.api.set(http.StatusInternalServerError, "")
			}
			for range 2 {
				// A failed update can be retried: the second attempt fails
				// the same way instead of with ErrBusy.
				_, err := e.up.Update(context.Background())
				require.Error(t, err)
				assert.NotErrorIs(t, err, update.ErrBusy)
				if tt.wantIs != nil {
					require.ErrorIs(t, err, tt.wantIs)
				}
				if tt.wantErr != "" {
					assert.Contains(t, err.Error(), tt.wantErr)
				}
			}
			e.assertUnchanged(t)
		})
	}
}

func TestSupported(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		current string
		env     string
		opts    []update.Option
		// checkerOff turns update checks off.
		checkerOff bool
		// setup changes the environment; it may return a reason to skip.
		setup   func(t *testing.T, e *updaterEnv) string
		wantErr string
	}{
		{name: "supported"},
		{name: "prerelease running", current: "v1.3.0-rc.1"},
		{name: "env false", env: "false"},
		{name: "env 0", env: "0"},
		{name: "not linux", opts: []update.Option{update.WithPlatform("darwin", "arm64")}, wantErr: "only Linux"},
		{name: "dev version", current: "dev", wantErr: `running version "dev" is not a release`},
		{name: "env 1", env: "1", wantErr: update.EnvDisableSelfUpdate},
		{name: "env true", env: "true", wantErr: update.EnvDisableSelfUpdate},
		{name: "env yes", env: "yes", wantErr: update.EnvDisableSelfUpdate},
		{name: "checks disabled", checkerOff: true, wantErr: "check_updates = false"},
		{
			name: "executable unknown",
			opts: []update.Option{update.WithExecutable(func() (string, error) {
				return "", errors.New("no /proc")
			})},
			wantErr: "cannot locate the executable: no /proc",
		},
		{
			name: "executable missing",
			setup: func(t *testing.T, e *updaterEnv) string {
				require.NoError(t, os.Remove(e.exe))
				return ""
			},
			wantErr: "cannot locate the executable",
		},
		{
			name: "executable is a directory",
			setup: func(t *testing.T, e *updaterEnv) string {
				require.NoError(t, os.Remove(e.exe))
				require.NoError(t, os.Mkdir(e.exe, 0o755))
				return ""
			},
			wantErr: "is not a regular file",
		},
		{
			name: "directory not writable",
			setup: func(t *testing.T, e *updaterEnv) string {
				if os.Geteuid() == 0 {
					return "root can write to any directory"
				}
				require.NoError(t, os.Chmod(e.dir, 0o555))
				t.Cleanup(func() { _ = os.Chmod(e.dir, 0o755) })
				return ""
			},
			wantErr: "is not writable",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newUpdaterEnv(t, newVersion, release{}, tt.opts...)
			if tt.setup != nil {
				if reason := tt.setup(t, e); reason != "" {
					t.Skip(reason)
				}
			}
			current := oldVersion
			if tt.current != "" {
				current = tt.current
			}
			// Both servers of e count the requests; nothing may reach GitHub.
			opts := append([]update.Option{
				update.WithDownloadURL(e.assets.URL),
				update.WithLogger(discardLogger()),
				update.WithPlatform("linux", "amd64"),
				update.WithGetenv(func(k string) string {
					if k == update.EnvDisableSelfUpdate {
						return tt.env
					}
					return ""
				}),
				update.WithExecutable(func() (string, error) { return e.exe, nil }),
			}, tt.opts...)
			checker := update.NewChecker(current, !tt.checkerOff,
				update.WithLatestURL(e.api.URL),
				update.WithCheckerLogger(discardLogger()),
			)
			up := update.NewUpdater(current, checker, opts...)
			err := up.Supported()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, update.ErrUnsupported)
			assert.Contains(t, err.Error(), tt.wantErr)
			// Update refuses for the same reason, without any request.
			_, err = up.Update(context.Background())
			require.ErrorIs(t, err, update.ErrUnsupported)
			assert.Zero(t, e.api.requests.Load())
			assert.Zero(t, e.assetRequests.Load())
		})
	}
}

func TestFindChecksum(t *testing.T) {
	t.Parallel()
	const sum = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	tests := []struct {
		name    string
		sums    string
		wantErr string
	}{
		{name: "text mode", sums: sum + "  a.tar.gz\n"},
		{name: "binary mode", sums: sum + " *a.tar.gz\n"},
		{name: "CRLF", sums: sum + "  a.tar.gz\r\n"},
		{name: "among others", sums: "00  b.tar.gz\n" + sum + "  a.tar.gz\n"},
		{name: "same line twice", sums: sum + "  a.tar.gz\n" + sum + "  a.tar.gz\n"},
		{name: "conflicting lines", sums: sum + "  a.tar.gz\n" + sum[:63] + "0  a.tar.gz\n", wantErr: "conflicting"},
		{name: "prefix of another name", sums: sum + "  a.tar.gz.sig\n", wantErr: "no checksum"},
		{name: "empty", sums: "", wantErr: "no checksum"},
		{name: "not hex", sums: "zz  a.tar.gz\n", wantErr: "invalid SHA-256"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := update.FindChecksum([]byte(tt.sums), "a.tar.gz")
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Len(t, got, 32)
		})
	}
}

func TestVerifyBinary(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		script  string
		wantErr string
	}{
		{name: "matching version", script: fakeScript(newVersion)},
		{name: "other version", script: fakeScript("v0.0.1"), wantErr: `it reports "homefs v0.0.1"`},
		{name: "fails", script: "#!/bin/sh\nexit 3\n", wantErr: "exit status 3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(t.TempDir(), "homefs")
			require.NoError(t, os.WriteFile(p, []byte(tt.script), 0o700))
			err := update.VerifyBinary(context.Background(), p, newVersion)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestInstall(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		tag  string
		opts []update.Option
		// latest is what the checker would report; Install must ignore it.
		latest  string
		wantIs  error
		wantNew bool
	}{
		{name: "newer", tag: newVersion, latest: oldVersion, wantNew: true},
		{name: "same", tag: oldVersion, latest: newVersion, wantIs: update.ErrNotNewer},
		{name: "older", tag: "v1.2.0", latest: newVersion, wantIs: update.ErrNotNewer},
		{name: "not a release", tag: "latest", latest: newVersion, wantIs: update.ErrInvalidVersion},
		{name: "path traversal", tag: "../v1.4.0", latest: newVersion, wantIs: update.ErrInvalidVersion},
		{
			name: "not linux", tag: newVersion, latest: newVersion,
			opts:   []update.Option{update.WithPlatform("darwin", "arm64")},
			wantIs: update.ErrUnsupported,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newUpdaterEnv(t, tt.latest, release{}, tt.opts...)
			res, err := e.up.Install(context.Background(), tt.tag)
			assert.Zero(t, e.api.requests.Load(), "Install does not ask the checker")
			if !tt.wantNew {
				require.ErrorIs(t, err, tt.wantIs)
				assert.Zero(t, e.assetRequests.Load())
				e.assertUnchanged(t)
				return
			}
			require.NoError(t, err)
			want, err := filepath.EvalSymlinks(e.exe)
			require.NoError(t, err)
			assert.Equal(t, update.Result{Version: newVersion, Path: want}, res)
			b, err := os.ReadFile(e.exe)
			require.NoError(t, err)
			assert.Equal(t, fakeScript(newVersion), string(b))
			_, err = e.up.Install(context.Background(), tt.tag)
			require.ErrorIs(t, err, update.ErrBusy)
		})
	}
}

func TestInstallWithoutChecker(t *testing.T) {
	t.Parallel()
	e := newUpdaterEnv(t, newVersion, release{})
	up := update.NewUpdater(oldVersion, nil,
		update.WithDownloadURL(e.assets.URL),
		update.WithPlatform("linux", "amd64"),
		update.WithGetenv(func(string) string { return "" }),
		update.WithExecutable(func() (string, error) { return e.exe, nil }),
		update.WithLogger(discardLogger()),
	)
	res, err := up.Install(context.Background(), newVersion)
	require.NoError(t, err)
	assert.Equal(t, newVersion, res.Version)
}

func TestUpdateRequestMode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup prepares the request directory and returns the request path.
		setup   func(t *testing.T, dir string) string
		latest  string
		wantIs  error
		wantErr string
		// wantFile is the expected content of the request file afterwards,
		// "" for no regular file.
		wantFile string
	}{
		{
			name:     "written",
			setup:    func(t *testing.T, dir string) string { return filepath.Join(dir, ".homefs-update-request") },
			latest:   newVersion,
			wantFile: newVersion + "\n",
		},
		{
			name: "pending",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, ".homefs-update-request")
				require.NoError(t, os.WriteFile(p, []byte("v1.3.5\n"), 0o600))
				return p
			},
			latest:   newVersion,
			wantIs:   update.ErrBusy,
			wantFile: "v1.3.5\n",
		},
		{
			name: "not a regular file",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, ".homefs-update-request")
				require.NoError(t, os.Mkdir(p, 0o700))
				return p
			},
			latest:  newVersion,
			wantErr: "is not a regular file",
		},
		{
			name: "dangling symlink",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, ".homefs-update-request")
				require.NoError(t, os.Symlink(filepath.Join(dir, "target"), p))
				return p
			},
			latest:  newVersion,
			wantErr: "is not a regular file",
		},
		{
			name:    "not newer",
			setup:   func(t *testing.T, dir string) string { return filepath.Join(dir, ".homefs-update-request") },
			latest:  oldVersion,
			wantIs:  update.ErrNotNewer,
			wantErr: "no newer version",
		},
		{
			name:    "relative path",
			setup:   func(t *testing.T, dir string) string { return ".homefs-update-request" },
			latest:  newVersion,
			wantIs:  update.ErrUnsupported,
			wantErr: "must be an absolute path",
		},
		{
			name:    "missing directory",
			setup:   func(t *testing.T, dir string) string { return filepath.Join(dir, "missing", ".homefs-update-request") },
			latest:  newVersion,
			wantIs:  update.ErrUnsupported,
			wantErr: "update request file is not writable",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			req := tt.setup(t, dir)
			e := newUpdaterEnv(t, tt.latest, release{},
				update.WithRequestFile(req),
				// The executable is not needed in request mode.
				update.WithExecutable(func() (string, error) { return "", errors.New("no executable") }),
			)
			res, err := e.up.Update(context.Background())
			assert.Zero(t, e.assetRequests.Load(), "nothing is downloaded in request mode")
			e.assertUnchanged(t)
			if tt.wantIs == nil && tt.wantErr == "" {
				require.NoError(t, err)
				require.NoError(t, e.up.Supported())
				assert.Equal(t, update.Result{Version: newVersion, Requested: true}, res)
				// Only the request file is left, without temporary files.
				des, err := os.ReadDir(dir)
				require.NoError(t, err)
				require.Len(t, des, 1)
				// A second update is refused while the request is pending,
				// and allowed again once the helper removed it.
				_, err = e.up.Update(context.Background())
				require.ErrorIs(t, err, update.ErrBusy)
				b, err := os.ReadFile(req)
				require.NoError(t, err)
				assert.Equal(t, tt.wantFile, string(b))
				require.NoError(t, os.Remove(req))
				_, err = e.up.Update(context.Background())
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			if tt.wantIs != nil {
				require.ErrorIs(t, err, tt.wantIs)
			}
			if tt.wantErr != "" {
				assert.Contains(t, err.Error(), tt.wantErr)
			}
			if tt.wantFile != "" {
				b, err := os.ReadFile(req)
				require.NoError(t, err)
				assert.Equal(t, tt.wantFile, string(b))
			}
		})
	}
}

func TestSupportedRequestMode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// readOnly makes the request directory read-only.
		readOnly bool
		// exeDirReadOnly makes the directory of the executable read-only.
		exeDirReadOnly bool
		wantErr        string
	}{
		{name: "writable"},
		{name: "executable directory read-only", exeDirReadOnly: true},
		{name: "request directory read-only", readOnly: true, wantErr: "update request file is not writable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if os.Geteuid() == 0 && (tt.readOnly || tt.exeDirReadOnly) {
				t.Skip("root can write to any directory")
			}
			dir := t.TempDir()
			e := newUpdaterEnv(t, newVersion, release{}, update.WithRequestFile(filepath.Join(dir, ".homefs-update-request")))
			if tt.readOnly {
				require.NoError(t, os.Chmod(dir, 0o555))
				t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
			}
			if tt.exeDirReadOnly {
				require.NoError(t, os.Chmod(e.dir, 0o555))
				t.Cleanup(func() { _ = os.Chmod(e.dir, 0o755) })
			}
			err := e.up.Supported()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, update.ErrUnsupported)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}
