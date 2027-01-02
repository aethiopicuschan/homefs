package cli

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/redisstore"
	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/share"
	"github.com/aethiopicuschan/homefs/internal/storage"
	"github.com/aethiopicuschan/homefs/internal/update"
	"github.com/aethiopicuschan/homefs/internal/userdb"
)

const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
	shutdownTimeout   = 10 * time.Second

	// maxListedOrphans bounds the names listed in the orphan warning.
	maxListedOrphans = 10
	// trashSweepInterval is how often expired items are deleted from the
	// trash.
	trashSweepInterval = time.Hour
)

// restartRequest asks serve to execute path once the servers have stopped:
// the binary of an installed update (version is set), or the running
// binary again for a restart requested in the web UI.
type restartRequest struct {
	path    string
	version string
}

func (a *app) serve(ctx context.Context, args []string) int {
	code, restart := a.runServer(ctx, args)
	if restart == nil {
		return code
	}
	// A stop requested while the servers were shutting down (SIGTERM from
	// the service manager, Ctrl-C) wins over the restart: an installed
	// update runs on the next start.
	if ctx.Err() != nil {
		logStopWins(a.stderr, restart)
		return code
	}
	// Every listener is closed and the shares are saved: replace this
	// process with the (updated) binary (same PID, so service managers keep
	// tracking it).
	if err := a.exec(restart.path); err != nil {
		if restart.version == "" {
			return a.errorf("serve", "restart: %v (start homefs again)", err)
		}
		return a.errorf("serve", "restart after the update to %s: %v (start homefs again to run the new version)", restart.version, err)
	}
	return code
}

// loadServeConfig loads and validates the configuration file at path for
// serve, with the -listen and -data flags (if not empty) applied.
func (a *app) loadServeConfig(path, listen, data string) (*config.Config, error) {
	cfg, err := config.Load(path, a.getenv)
	if err != nil {
		return nil, err
	}
	if listen != "" {
		cfg.Listen = listen
	}
	if data != "" {
		if cfg.DataDir, err = config.ExpandPath(data, a.getenv); err != nil {
			return nil, fmt.Errorf("-data: %w", err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}
	return cfg, nil
}

// checkStart returns an error if serve, started with the configuration file
// at path and the -listen and -data flags, would fail because of the
// configuration, the users file or the TLS certificate. It changes nothing.
func (a *app) checkStart(path, listen, data string) error {
	cfg, err := a.loadServeConfig(path, listen, data)
	if err != nil {
		return err
	}
	usersPath := userdb.Path(cfg.DataDir)
	users, err := userdb.Read(usersPath)
	switch {
	case errors.Is(err, fs.ErrNotExist) && len(cfg.Users) > 0:
		// serve moves the users of the configuration file.
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("no users yet (%s does not exist)", usersPath)
	case err != nil:
		return err
	case len(users) == 0:
		return fmt.Errorf("%s has no users", usersPath)
	}
	if cfg.TLS.Enabled() {
		if _, err := tls.LoadX509KeyPair(cfg.TLS.CertFile, cfg.TLS.KeyFile); err != nil {
			return fmt.Errorf("load TLS certificate: %w", err)
		}
	}
	return nil
}

// restarter implements server.Restarter for serve.
type restarter struct {
	supported func() error
	check     func() error
	restart   func()
}

func (r *restarter) Supported() error { return r.supported() }
func (r *restarter) Check() error     { return r.check() }
func (r *restarter) Restart()         { r.restart() }

// execSupported returns nil if execSelf works on this system.
func execSupported() error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("restarting is not supported on %s: %w", runtime.GOOS, errors.ErrUnsupported)
	}
	return nil
}

// execSelf replaces the process with the executable at path, keeping the
// arguments and the environment. Self-updates are only supported on Linux.
func execSelf(path string) error {
	if err := execSupported(); err != nil {
		return err
	}
	return syscall.Exec(path, os.Args, os.Environ())
}

// runServer runs the server until ctx is done, a server fails or an update
// was installed. In the last case it returns the update, after the servers
// were shut down.
func (a *app) runServer(ctx context.Context, args []string) (int, *restartRequest) {
	fs := a.newFlagSet("serve", "[flags]", "Run the HomeFS server until interrupted.")
	cfgFlag := fs.String("config", "", "configuration `file` (default: first existing file of the search path)")
	listen := fs.String("listen", "", "listen `address`, overriding the configuration (e.g. :8080)")
	data := fs.String("data", "", "data `directory`, overriding the configuration")
	if code, ok := a.parseFlags(fs, args); !ok {
		return code, nil
	}

	path, err := a.configPath(*cfgFlag)
	if err != nil {
		return a.errorf("serve", "%v", err), nil
	}
	cfg, err := a.loadServeConfig(path, *listen, *data)
	if err != nil {
		return a.errorf("serve", "%v", err), nil
	}

	logger := slog.New(slog.NewTextHandler(a.stderr, nil))
	// Configuration files of older versions have the users; they move to
	// the users file in data_dir.
	moved, err := a.migrateUsers(path, cfg)
	if err != nil {
		return a.errorf("serve", "%v", err), nil
	}
	moved.log(logger)
	db, err := userdb.Open(cfg.DataDir, logger)
	if errors.Is(err, os.ErrNotExist) {
		return a.errorf("serve", "no users yet (%s does not exist); add one with \"homefs user add\"", userdb.Path(cfg.DataDir)), nil
	} else if err != nil {
		return a.errorf("serve", "%v", err), nil
	}
	users := db.All()
	if len(users) == 0 {
		return a.errorf("serve", "%s has no users; add one with \"homefs user add\"", db.Path()), nil
	}
	homes, err := openHomes(cfg.DataDir, users)
	defer func() {
		for _, st := range homes {
			_ = st.Close()
		}
	}()
	if err != nil {
		return a.errorf("serve", "%v", err), nil
	}
	warnOrphans(cfg.DataDir, users, logger)

	// Remove upload leftovers of earlier crashes, at startup and then daily.
	sweepCtx, stopSweep := context.WithCancel(ctx)
	// Items whose retention ended are deleted from the trash hourly.
	sweepDone := make(chan struct{}, 2)
	go func() {
		defer func() { sweepDone <- struct{}{} }()
		sweepTempFiles(sweepCtx, homes, logger)
	}()
	go func() {
		defer func() { sweepDone <- struct{}{} }()
		sweepTrash(sweepCtx, homes, cfg.Trash, logger)
	}()
	defer func() {
		stopSweep()
		<-sweepDone
		<-sweepDone
	}()

	shares, err := share.Open(filepath.Join(cfg.DataDir, share.FileName), nil)
	if err != nil {
		return a.errorf("serve", "%v", err), nil
	}
	// Download counts of shares without a limit are written in batches;
	// write the last ones (after the servers have stopped).
	defer func() {
		if err := shares.Close(); err != nil {
			logger.Error("saving share links failed", "error", err)
		}
	}()
	// Sessions and the other state stay in memory unless [redis] is set.
	stateOpts := []server.Option{}
	if cfg.Redis.Enabled() {
		rs, err := redisstore.Open(ctx, cfg.Redis.URL, cmp.Or(cfg.Redis.KeyPrefix, config.DefaultRedisKeyPrefix))
		if err != nil {
			return a.errorf("serve", "%v", err), nil
		}
		defer func() { _ = rs.Close() }()
		// Every server of the same Redis signs resume tokens with the same
		// key, which also survives restarts.
		key, err := rs.Secret(ctx, "resume-key", 32)
		if err != nil {
			return a.errorf("serve", "%v", err), nil
		}
		stateOpts = append(stateOpts, server.WithState(rs), server.WithResumeKey(key))
		logger.Info("keeping sessions in redis", "url", cfg.Redis.RedactedURL())
	}
	current := a.currentVersion()
	checker := update.NewChecker(current, cfg.CheckUpdates, append([]update.CheckerOption{
		update.WithCheckerLogger(logger),
	}, a.checkerOptions...)...)
	// With HOMEFS_UPDATE_REQUEST (set by the bundled systemd unit), updates
	// are installed by a privileged helper that this server only asks.
	requestFile := a.getenv(update.EnvUpdateRequest)
	updater := update.NewUpdater(current, checker, append([]update.Option{
		update.WithLogger(logger),
		update.WithGetenv(a.getenv),
		update.WithRequestFile(requestFile),
	}, a.updateOptions...)...)
	if slices.ContainsFunc(users, func(u config.User) bool { return u.Admin }) {
		if err := updater.Supported(); err != nil {
			logger.Info("updating from the web UI is unavailable", "reason", err)
		} else if requestFile != "" {
			logger.Info("updates from the web UI are installed by the update helper", "request_file", requestFile)
		}
	}
	// The update and restart handlers ask for a restart once they have
	// answered.
	restartc := make(chan restartRequest, 1)
	requestRestart := func(req restartRequest) {
		select {
		case restartc <- req:
		default:
		}
	}
	// A restart executes the running binary again; an update may have
	// replaced it meanwhile, which is fine.
	self, selfErr := os.Executable()
	restarter := &restarter{
		supported: func() error {
			if selfErr != nil {
				return fmt.Errorf("cannot find the executable: %w", selfErr)
			}
			return a.execSupported()
		},
		check:   func() error { return a.checkStart(path, *listen, *data) },
		restart: func() { requestRestart(restartRequest{path: self}) },
	}
	var configUsers string
	if moved.left != nil {
		configUsers = path
	}
	handler := server.New(cfg, homes, append([]server.Option{
		server.WithLogger(logger),
		server.WithUsers(db),
		server.WithConfigUsers(configUsers),
		server.WithShares(shares),
		server.WithVersion(current),
		server.WithUpdateChecker(checker),
		server.WithUpdater(updater, func(res update.Result) {
			requestRestart(restartRequest{path: res.Path, version: res.Version})
		}),
		server.WithRestart(restarter),
	}, stateOpts...)...)
	newServer := func(h http.Handler) *http.Server {
		return &http.Server{
			Handler:           h,
			ReadHeaderTimeout: readHeaderTimeout,
			IdleTimeout:       idleTimeout,
			// No WriteTimeout: large downloads may legitimately take hours.
			ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
		}
	}
	srv := newServer(handler)
	if cfg.TLS.Enabled() {
		cert, err := tls.LoadX509KeyPair(cfg.TLS.CertFile, cfg.TLS.KeyFile)
		if err != nil {
			return a.errorf("serve", "load TLS certificate: %v", err), nil
		}
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	}

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return a.errorf("serve", "%v", err), nil
	}
	// The public listener serves share links only, always over plain HTTP:
	// it is meant to be reached by a local tunnel daemon.
	var publicSrv *http.Server
	var publicLn net.Listener
	if cfg.Public.Enabled() {
		publicLn, err = net.Listen("tcp", cfg.Public.Listen)
		if err != nil {
			_ = ln.Close()
			return a.errorf("serve", "public listener: %v", err), nil
		}
		publicSrv = newServer(handler.PublicHandler())
	}

	servers := []*http.Server{srv}
	errc := make(chan error, 2)
	go func() {
		if srv.TLSConfig != nil {
			errc <- srv.ServeTLS(ln, "", "")
		} else {
			errc <- srv.Serve(ln)
		}
	}()
	if publicSrv != nil {
		servers = append(servers, publicSrv)
		go func() { errc <- publicSrv.Serve(publicLn) }()
		logger.Info("homefs public listener",
			"addr", publicLn.Addr().String(),
			"url", cfg.Public.BaseURL(),
			"trust_proxy", cfg.Public.TrustProxy,
		)
		if !isLoopback(publicLn.Addr()) {
			logger.Warn("the public listener is not bound to a loopback address; " +
				"it is meant to be reached through a tunnel running on this host (e.g. public.listen = \"127.0.0.1:8081\")")
		} else if !cfg.Public.TrustProxy {
			logger.Warn("public.trust_proxy is off while the public listener is on a loopback address: " +
				"all clients of a tunnel then share its address in logs and rate limits " +
				"(failed unlocks are then limited per link only); " +
				"set public.trust_proxy = true if a tunnel such as cloudflared or tailscaled forwards to it")
		}
		if a.onPublicListen != nil {
			a.onPublicListen(publicLn.Addr())
		}
	}
	logger.Info("homefs listening",
		"addr", ln.Addr().String(),
		"tls", cfg.TLS.Enabled(),
		"data_dir", cfg.DataDir,
		"config", path,
		"version", current,
	)
	if a.onListen != nil {
		a.onListen(ln.Addr())
	}

	code := exitOK
	var restart *restartRequest
	running := len(servers)
	select {
	case err := <-errc:
		// One server failed; stop the other one as well.
		running--
		logger.Error("server stopped", "error", err)
		code = exitError
	case req := <-restartc:
		if req.version != "" {
			logger.Info("restarting to run the new version", "version", req.version, "executable", req.path)
		} else {
			logger.Info("restarting", "executable", req.path)
		}
		restart = &req
		if a.onRestart != nil {
			a.onRestart(ctx)
		}
	case <-ctx.Done():
	}

	logger.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	for _, s := range servers {
		if err := s.Shutdown(sctx); err != nil {
			logger.Error("graceful shutdown failed", "error", err)
			_ = s.Close()
			code = exitError
		}
	}
	for range running {
		if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server stopped", "error", err)
			code = exitError
		}
	}
	// A stop requested at the same time as the restart (select picks either)
	// or during the shutdown wins over the restart.
	if restart != nil && ctx.Err() != nil {
		logStopWins(a.stderr, restart)
		restart = nil
	}
	if code == exitOK && restart == nil {
		logger.Info("stopped")
	}
	return code, restart
}

// logStopWins logs that req is not carried out because the process was
// asked to stop.
func logStopWins(w io.Writer, req *restartRequest) {
	logger := slog.New(slog.NewTextHandler(w, nil))
	if req.version == "" {
		logger.Info("not restarting because a stop was requested")
		return
	}
	logger.Info("update installed; not restarting because a stop was requested (the new version runs on the next start)",
		"version", req.version)
}

// isLoopback reports whether addr is a TCP address on a loopback interface.
func isLoopback(addr net.Addr) bool {
	tcp, ok := addr.(*net.TCPAddr)
	return ok && tcp.IP.IsLoopback()
}

// openHomes opens (creating them if needed) the home directory of every
// user below data_dir, one storage per distinct home. On error, the storages
// opened so far are returned too, so that the caller can close them.
func openHomes(dataDir string, users []config.User) (map[string]*storage.Storage, error) {
	homes := make(map[string]*storage.Storage)
	for _, u := range users {
		home := u.HomeDir()
		if _, ok := homes[home]; ok {
			continue
		}
		st, err := storage.Open(filepath.Join(dataDir, home))
		if err != nil {
			return homes, fmt.Errorf("open data directory of user %s: %w", u.Name, err)
		}
		homes[home] = st
	}
	return homes, nil
}

// warnOrphans logs a warning if data_dir contains entries that are not the
// home of any user, such as files stored there before homes were per user.
// Nothing is moved.
func warnOrphans(dataDir string, users []config.User, logger *slog.Logger) {
	des, err := os.ReadDir(dataDir)
	if err != nil {
		logger.Warn("cannot read data directory", "data_dir", dataDir, "error", err)
		return
	}
	known := make(map[string]bool, len(users))
	for _, u := range users {
		known[u.HomeDir()] = true
	}
	var orphans []string
	for _, de := range des {
		name := de.Name()
		// lost+found exists at the top of every ext2/3/4 file system, which
		// data_dir may well be.
		if known[name] || strings.HasPrefix(name, storage.ReservedPrefix) || name == "lost+found" {
			continue
		}
		orphans = append(orphans, name)
	}
	if len(orphans) == 0 {
		return
	}
	slices.Sort(orphans)
	listed := orphans[:min(len(orphans), maxListedOrphans)]
	logger.Warn("data_dir contains entries that are not the home of any user; "+
		"files directly in data_dir are no longer visible, move them into data_dir/<home>/ of the user they belong to",
		"data_dir", dataDir,
		"count", len(orphans),
		"entries", strings.Join(listed, ", "),
	)
}

// sweepTempFiles removes stale temporary upload files from every home now
// and then every storage.StaleTempAge until ctx is done.
func sweepTempFiles(ctx context.Context, homes map[string]*storage.Storage, logger *slog.Logger) {
	ticker := time.NewTicker(storage.StaleTempAge)
	defer ticker.Stop()
	for {
		for home, st := range homes {
			n, err := st.RemoveStaleTemp(ctx, time.Now().Add(-storage.StaleTempAge))
			switch {
			case err != nil && ctx.Err() == nil:
				logger.Warn("removing stale temporary files failed", "home", home, "error", err)
			case n > 0:
				logger.Info("removed stale temporary upload files", "home", home, "count", n)
			}
			if ctx.Err() != nil {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sweepTrash deletes the items whose retention has ended (none if trash
// keeps items until emptied) and the incomplete entries from the trash of
// every home now and then every trashSweepInterval until ctx is done. It
// also warns once when the space left gets low while the trash holds files.
func sweepTrash(ctx context.Context, homes map[string]*storage.Storage, trash config.TrashConfig, logger *slog.Logger) {
	ticker := time.NewTicker(trashSweepInterval)
	defer ticker.Stop()
	warned := make(map[string]bool, len(homes))
	for {
		// The zero time deletes only incomplete entries.
		var cutoff time.Time
		if trash.RetentionDays > 0 {
			cutoff = time.Now().Add(-trash.Retention())
		}
		for home, st := range homes {
			n, err := st.PurgeTrash(ctx, cutoff)
			switch {
			case err != nil && ctx.Err() == nil:
				logger.Warn("deleting expired items from the trash failed", "home", home, "error", err)
			case n > 0:
				logger.Info("deleted expired items from the trash", "home", home, "count", n, "retention_days", trash.RetentionDays)
			}
			if ctx.Err() != nil {
				return
			}
			warned[home] = warnLowSpace(st, home, warned[home], logger)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// warnLowSpace logs a warning if the space left on the file system of st is
// low while its trash holds files, unless warned reports that it did so
// already. It returns whether the warning stands (it is logged again only
// after the space recovered).
func warnLowSpace(st *storage.Storage, home string, warned bool, logger *slog.Logger) bool {
	u, err := st.Usage()
	if err != nil || !u.Low() {
		return false
	}
	items, err := st.TrashList()
	if err != nil || len(items) == 0 {
		return warned
	}
	if !warned {
		var size int64
		for _, it := range items {
			size += it.Size
		}
		logger.Warn("disk space is low; emptying the trash in the web UI frees space",
			"home", home,
			"free_bytes", u.Free,
			"total_bytes", u.Total,
			"trash_items", len(items),
			"trash_bytes", size,
		)
	}
	return true
}
