package update

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// DefaultDownloadURL is the base URL of the release assets; the tag and
	// the asset name are appended.
	DefaultDownloadURL = "https://github.com/aethiopicuschan/homefs/releases/download"
	// EnvDisableSelfUpdate turns self-updates off when set to a true value
	// (e.g. in the Docker image).
	EnvDisableSelfUpdate = "HOMEFS_DISABLE_SELF_UPDATE"
	// EnvUpdateRequest, when set to an absolute path, makes the server hand
	// updates to a privileged helper: instead of replacing its own binary,
	// it writes the tag to install to this file (see WithRequestFile).
	EnvUpdateRequest = "HOMEFS_UPDATE_REQUEST"

	// maxChecksums is the maximum size of checksums.txt.
	maxChecksums = 1 << 20
	// maxArchive is the maximum size of a release archive.
	maxArchive = 128 << 20
	// maxBinary is the maximum size of the binary in a release archive.
	maxBinary = 256 << 20

	checksumsTimeout = 30 * time.Second
	archiveTimeout   = 10 * time.Minute
	verifyTimeout    = 10 * time.Second
)

var (
	// ErrUnsupported is wrapped by the errors of Updater.Supported.
	ErrUnsupported = errors.New("self-update is not supported")
	// ErrBusy is returned by Updater.Update while another update runs or
	// after an update was installed and the restart is pending.
	ErrBusy = errors.New("an update is already in progress")
	// ErrNotNewer is returned by Updater.Update when the latest release is
	// not newer than the running version.
	ErrNotNewer = errors.New("no newer version is available")
	// ErrCheck is wrapped when the latest version cannot be determined.
	ErrCheck = errors.New("cannot check for the latest version")
	// ErrInvalidVersion is returned by Updater.Install for a tag that is not
	// a release version.
	ErrInvalidVersion = errors.New("not a release version")
)

// Result describes an installed update.
type Result struct {
	// Version is the installed release tag.
	Version string
	// Path is the executable that was replaced; restart by executing it.
	// It is empty if Requested is set.
	Path string
	// Requested is set when the update was not installed but handed to the
	// privileged helper through the request file (see WithRequestFile). The
	// helper restarts the server; the caller must not.
	Requested bool
}

// Updater replaces the running binary with the latest release.
type Updater struct {
	current     string
	checker     *Checker
	downloadURL string
	client      *http.Client
	goos        string
	goarch      string
	getenv      func(string) string
	executable  func() (string, error)
	verify      func(ctx context.Context, path, version string) error
	logger      *slog.Logger
	// requestFile, if set, switches Update to request mode.
	requestFile string
	running     atomic.Bool

	maxChecksums int64
	maxArchive   int64
	maxBinary    int64
}

// Option configures an Updater.
type Option func(*Updater)

// WithDownloadURL replaces the base URL of release assets (for tests).
func WithDownloadURL(u string) Option {
	return func(up *Updater) {
		if u != "" {
			up.downloadURL = strings.TrimRight(u, "/")
		}
	}
}

// WithHTTPClient sets the HTTP client used for downloads.
func WithHTTPClient(hc *http.Client) Option {
	return func(up *Updater) {
		if hc != nil {
			up.client = hc
		}
	}
}

// WithPlatform replaces runtime.GOOS and runtime.GOARCH (for tests).
func WithPlatform(goos, goarch string) Option {
	return func(up *Updater) {
		up.goos, up.goarch = goos, goarch
	}
}

// WithGetenv sets the environment lookup for EnvDisableSelfUpdate. The
// default is os.Getenv.
func WithGetenv(getenv func(string) string) Option {
	return func(up *Updater) {
		if getenv != nil {
			up.getenv = getenv
		}
	}
}

// WithExecutable replaces os.Executable (for tests).
func WithExecutable(f func() (string, error)) Option {
	return func(up *Updater) {
		if f != nil {
			up.executable = f
		}
	}
}

// WithVerify replaces the check of a downloaded binary, which by default
// runs "<binary> version" and expects "homefs <version>".
func WithVerify(f func(ctx context.Context, path, version string) error) Option {
	return func(up *Updater) {
		if f != nil {
			up.verify = f
		}
	}
}

// WithLogger sets the logger.
func WithLogger(l *slog.Logger) Option {
	return func(up *Updater) {
		if l != nil {
			up.logger = l
		}
	}
}

// WithRequestFile switches Update to request mode: instead of installing
// the latest release itself, it writes its tag to path, which must be an
// absolute path, for a privileged helper (such as "homefs update -request
// path" run by systemd) to install it and restart the server. An empty path
// keeps the default mode.
func WithRequestFile(path string) Option {
	return func(up *Updater) {
		up.requestFile = path
	}
}

// NewUpdater returns an updater for the running version current that
// installs the latest version reported by checker.
func NewUpdater(current string, checker *Checker, opts ...Option) *Updater {
	up := &Updater{
		current:      current,
		checker:      checker,
		downloadURL:  DefaultDownloadURL,
		client:       &http.Client{},
		goos:         runtime.GOOS,
		goarch:       runtime.GOARCH,
		getenv:       os.Getenv,
		executable:   os.Executable,
		verify:       verifyBinary,
		logger:       slog.Default(),
		maxChecksums: maxChecksums,
		maxArchive:   maxArchive,
		maxBinary:    maxBinary,
	}
	for _, opt := range opts {
		opt(up)
	}
	return up
}

// Supported returns nil if Update can install (or, in request mode,
// request) updates on this server, or an error wrapping ErrUnsupported that
// explains why not.
func (up *Updater) Supported() error {
	if err := up.checkPlatform(); err != nil {
		return err
	}
	if up.checker == nil || !up.checker.Enabled() {
		return unsupported("update checks are disabled (check_updates = false)")
	}
	if up.requestFile != "" {
		return up.checkRequestFile()
	}
	_, _, err := up.target()
	return err
}

// InstallSupported returns nil if Install can replace the running
// executable, or an error wrapping ErrUnsupported that explains why not.
// Unlike Supported, it ignores the update checker and request mode.
func (up *Updater) InstallSupported() error {
	if err := up.checkPlatform(); err != nil {
		return err
	}
	_, _, err := up.target()
	return err
}

// unsupported returns an error wrapping ErrUnsupported.
func unsupported(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsupported, fmt.Sprintf(format, args...))
}

// checkPlatform checks that this binary may update itself at all.
func (up *Updater) checkPlatform() error {
	if up.goos != "linux" {
		return unsupported("only Linux binaries are published (this is %s)", up.goos)
	}
	if !IsRelease(up.current) {
		return unsupported("the running version %q is not a release", up.current)
	}
	if v := strings.TrimSpace(up.getenv(EnvDisableSelfUpdate)); v != "" {
		if off, err := strconv.ParseBool(v); err != nil || off {
			return unsupported("disabled by %s (e.g. in the Docker image; pull a new image instead)", EnvDisableSelfUpdate)
		}
	}
	return nil
}

// checkRequestFile checks that the request file can be written.
func (up *Updater) checkRequestFile() error {
	if !filepath.IsAbs(up.requestFile) {
		return unsupported("%s must be an absolute path (it is %q)", EnvUpdateRequest, up.requestFile)
	}
	dir := filepath.Dir(up.requestFile)
	if err := syscall.Access(dir, 2 /* W_OK */); err != nil {
		return unsupported("the directory %s of the update request file is not writable by the server (%v)", dir, err)
	}
	return nil
}

// target returns the resolved executable to replace with its file info.
func (up *Updater) target() (string, os.FileInfo, error) {
	exe, err := up.executable()
	if err != nil {
		return "", nil, unsupported("cannot locate the executable: %v", err)
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return "", nil, unsupported("cannot locate the executable: %v", err)
	}
	fi, err := os.Stat(exe)
	if err != nil {
		return "", nil, unsupported("cannot locate the executable: %v", err)
	}
	if !fi.Mode().IsRegular() {
		return "", nil, unsupported("the executable %s is not a regular file", exe)
	}
	dir := filepath.Dir(exe)
	if err := syscall.Access(dir, 2 /* W_OK */); err != nil {
		return "", nil, unsupported("the directory %s of the executable is not writable by the server (%v)", dir, err)
	}
	return exe, fi, nil
}

// Update installs the latest release reported by the checker: it
// downloads it, verifies its checksum and replaces the executable with it.
// It does not restart; the caller must execute Result.Path. After a
// successful update, further calls return ErrBusy.
//
// In request mode (WithRequestFile), it only writes the tag of the latest
// release to the request file and returns a Result with Requested set. It
// returns ErrBusy while the request file exists.
func (up *Updater) Update(ctx context.Context) (res Result, err error) {
	if !up.running.CompareAndSwap(false, true) {
		return Result{}, ErrBusy
	}
	defer func() {
		// Keep the lock after an installed update: the restart is pending.
		// A request is handled by the helper, which restarts the server.
		if err != nil || res.Requested {
			up.running.Store(false)
		}
	}()
	if err := up.Supported(); err != nil {
		return Result{}, err
	}
	latest, err := up.checker.Latest(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrCheck, err)
	}
	if !Newer(latest, up.current) {
		return Result{}, fmt.Errorf("%w (running %s, latest %s)", ErrNotNewer, up.current, latest)
	}
	if up.requestFile != "" {
		if err := writeRequest(up.requestFile, latest); err != nil {
			return Result{}, err
		}
		up.logger.Info("update requested from the helper", "from", up.current, "to", latest, "request", up.requestFile)
		return Result{Version: latest, Requested: true}, nil
	}
	return up.installTag(ctx, latest)
}

// Install installs release tag over the running executable, regardless of
// the update checker. tag must be a release version newer than the running
// one. After a successful install, further calls return ErrBusy.
func (up *Updater) Install(ctx context.Context, tag string) (res Result, err error) {
	if !up.running.CompareAndSwap(false, true) {
		return Result{}, ErrBusy
	}
	defer func() {
		if err != nil {
			up.running.Store(false)
		}
	}()
	if err := up.checkPlatform(); err != nil {
		return Result{}, err
	}
	if !IsRelease(tag) {
		return Result{}, ErrInvalidVersion
	}
	if !Newer(tag, up.current) {
		return Result{}, fmt.Errorf("%w (running %s, requested %s)", ErrNotNewer, up.current, tag)
	}
	return up.installTag(ctx, tag)
}

// installTag installs release tag over the executable.
func (up *Updater) installTag(ctx context.Context, tag string) (res Result, err error) {
	exe, fi, err := up.target()
	if err != nil {
		return Result{}, err
	}
	up.logger.Info("self-update started", "from", up.current, "to", tag, "executable", exe)
	defer func() {
		if err != nil {
			up.logger.Error("self-update failed", "to", tag, "error", err)
		}
	}()
	if err := up.install(ctx, tag, exe, fi); err != nil {
		return Result{}, err
	}
	up.logger.Info("self-update installed", "version", tag, "executable", exe)
	return Result{Version: tag, Path: exe}, nil
}

// writeRequest atomically writes tag to the request file path. It returns
// ErrBusy if the file exists (a request is pending).
func writeRequest(path, tag string) (err error) {
	switch fi, err := os.Lstat(path); {
	case err == nil && fi.Mode().IsRegular():
		return ErrBusy
	case err == nil:
		return fmt.Errorf("the update request file %s exists and is not a regular file", path)
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("update request: %w", err)
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("update request: %w", err)
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if err = f.Chmod(0o644); err != nil {
		return fmt.Errorf("update request: %w", err)
	}
	if _, err = f.WriteString(tag + "\n"); err != nil {
		return fmt.Errorf("update request: %w", err)
	}
	if err = f.Sync(); err != nil {
		return fmt.Errorf("update request: %w", err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("update request: %w", err)
	}
	if err = os.Rename(tmp, path); err != nil {
		return fmt.Errorf("update request: %w", err)
	}
	syncDir(dir)
	return nil
}

// assetName returns the name of the binary of tag in the release archives.
func (up *Updater) assetName(tag string) string {
	return fmt.Sprintf("homefs_%s_linux_%s", tag, up.goarch)
}

// install downloads and installs release tag over exe.
func (up *Updater) install(ctx context.Context, tag, exe string, fi os.FileInfo) (err error) {
	name := up.assetName(tag)
	archiveName := name + ".tar.gz"
	sums, err := up.download(ctx, tag, "checksums.txt", up.maxChecksums, checksumsTimeout)
	if err != nil {
		return err
	}
	want, err := findChecksum(sums, archiveName)
	if err != nil {
		return err
	}
	archive, err := up.download(ctx, tag, archiveName, up.maxArchive, archiveTimeout)
	if err != nil {
		return err
	}
	got := sha256.Sum256(archive)
	if subtle.ConstantTimeCompare(got[:], want) != 1 {
		return fmt.Errorf("checksum mismatch for %s: got %x, want %x", archiveName, got, want)
	}

	dir := filepath.Dir(exe)
	f, err := os.CreateTemp(dir, "."+filepath.Base(exe)+".update-*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if err = extractBinary(archive, name, f, up.maxBinary); err != nil {
		return err
	}
	if err = f.Chmod(fi.Mode().Perm()); err != nil {
		return err
	}
	if err = keepOwner(f, fi); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	vctx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()
	if err = up.verify(vctx, tmp, tag); err != nil {
		return fmt.Errorf("check the downloaded binary: %w", err)
	}
	if err = os.Rename(tmp, exe); err != nil {
		return fmt.Errorf("replace the executable: %w", err)
	}
	syncDir(dir)
	return nil
}

// download fetches asset of release tag, failing if it exceeds limit bytes.
func (up *Updater) download(ctx context.Context, tag, asset string, limit int64, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	u := up.downloadURL + "/" + url.PathEscape(tag) + "/" + url.PathEscape(asset)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent(up.current))
	resp, err := up.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", asset, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: unexpected status %s", asset, resp.Status)
	}
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("download %s: exceeds %d bytes", asset, limit)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", asset, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("download %s: exceeds %d bytes", asset, limit)
	}
	return b, nil
}

// findChecksum returns the SHA-256 of name from a sha256sum listing.
func findChecksum(sums []byte, name string) ([]byte, error) {
	var found []byte
	sc := bufio.NewScanner(bytes.NewReader(sums))
	sc.Buffer(make([]byte, 0, 4096), len(sums)+1)
	for sc.Scan() {
		sum, file, ok := strings.Cut(strings.TrimRight(sc.Text(), "\r"), " ")
		if !ok {
			continue
		}
		// "<hex>  <name>" (text mode) or "<hex> *<name>" (binary mode).
		if strings.TrimPrefix(strings.TrimPrefix(file, " "), "*") != name {
			continue
		}
		b, err := hex.DecodeString(sum)
		if err != nil || len(b) != sha256.Size {
			return nil, fmt.Errorf("checksums.txt: invalid SHA-256 for %s", name)
		}
		if found != nil && !bytes.Equal(found, b) {
			return nil, fmt.Errorf("checksums.txt: conflicting checksums for %s", name)
		}
		found = b
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("checksums.txt: %w", err)
	}
	if found == nil {
		return nil, fmt.Errorf("checksums.txt has no checksum for %s", name)
	}
	return found, nil
}

// extractBinary writes the regular file name of the gzipped tar archive to
// w. Other entries are ignored; the file must appear exactly once and be at
// most limit bytes.
func extractBinary(archive []byte, name string, w io.Writer, limit int64) error {
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return fmt.Errorf("read archive: %w", err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	found := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}
		if strings.TrimPrefix(hdr.Name, "./") != name {
			continue
		}
		switch {
		case found:
			return fmt.Errorf("archive contains %s more than once", name)
		case hdr.Typeflag != tar.TypeReg:
			return fmt.Errorf("archive entry %s is not a regular file", name)
		case hdr.Size <= 0 || hdr.Size > limit:
			return fmt.Errorf("archive entry %s has an invalid size %d (limit %d)", name, hdr.Size, limit)
		}
		if _, err := io.Copy(w, io.LimitReader(tr, hdr.Size)); err != nil {
			return fmt.Errorf("extract %s: %w", name, err)
		}
		found = true
	}
	if !found {
		return fmt.Errorf("archive does not contain %s", name)
	}
	return nil
}

// verifyBinary runs "<path> version" and checks that it reports version.
func verifyBinary(ctx context.Context, path, version string) error {
	var out []byte
	var err error
	for range 5 {
		out, err = exec.CommandContext(ctx, path, "version").Output()
		// A child forked concurrently by another goroutine may still hold
		// the file open for writing until it executes; retry briefly.
		if !errors.Is(err, syscall.ETXTBSY) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	if got, want := strings.TrimSpace(string(out)), "homefs "+version; got != want {
		return fmt.Errorf("it reports %q, want %q", got, want)
	}
	return nil
}

// keepOwner gives f the owner and group of old if they differ.
func keepOwner(f *os.File, old os.FileInfo) error {
	want, ok := old.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	cur, err := f.Stat()
	if err != nil {
		return err
	}
	have, ok := cur.Sys().(*syscall.Stat_t)
	if !ok || (have.Uid == want.Uid && have.Gid == want.Gid) {
		return nil
	}
	if err := f.Chown(int(want.Uid), int(want.Gid)); err != nil {
		return fmt.Errorf("keep owner %d:%d of the executable: %w", want.Uid, want.Gid, err)
	}
	return nil
}

// syncDir flushes the directory entry of a rename; errors are ignored.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}
