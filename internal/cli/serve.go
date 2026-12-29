package cli

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/share"
	"github.com/aethiopicuschan/homefs/internal/storage"
)

const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
	shutdownTimeout   = 10 * time.Second

	// maxListedOrphans bounds the names listed in the orphan warning.
	maxListedOrphans = 10
)

func (a *app) serve(ctx context.Context, args []string) int {
	fs := a.newFlagSet("serve", "[flags]", "Run the HomeFS server until interrupted.")
	cfgFlag := fs.String("config", "", "configuration `file` (default: first existing file of the search path)")
	listen := fs.String("listen", "", "listen `address`, overriding the configuration (e.g. :8080)")
	data := fs.String("data", "", "data `directory`, overriding the configuration")
	if code, ok := a.parseFlags(fs, args); !ok {
		return code
	}

	path, err := a.configPath(*cfgFlag)
	if err != nil {
		return a.errorf("serve", "%v", err)
	}
	cfg, err := config.Load(path, a.getenv)
	if err != nil {
		return a.errorf("serve", "%v", err)
	}
	if *listen != "" {
		cfg.Listen = *listen
	}
	if *data != "" {
		if cfg.DataDir, err = config.ExpandPath(*data, a.getenv); err != nil {
			return a.errorf("serve", "-data: %v", err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return a.errorf("serve", "invalid configuration: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(a.stderr, nil))
	homes, err := openHomes(cfg)
	defer func() {
		for _, st := range homes {
			_ = st.Close()
		}
	}()
	if err != nil {
		return a.errorf("serve", "%v", err)
	}
	warnOrphans(cfg, logger)

	// Remove upload leftovers of earlier crashes, at startup and then daily.
	sweepCtx, stopSweep := context.WithCancel(ctx)
	sweepDone := make(chan struct{})
	go func() {
		defer close(sweepDone)
		sweepTempFiles(sweepCtx, homes, logger)
	}()
	defer func() {
		stopSweep()
		<-sweepDone
	}()

	shares, err := share.Open(filepath.Join(cfg.DataDir, share.FileName), nil)
	if err != nil {
		return a.errorf("serve", "%v", err)
	}
	// Download counts of shares without a limit are written in batches;
	// write the last ones (after the servers have stopped).
	defer func() {
		if err := shares.Close(); err != nil {
			logger.Error("saving share links failed", "error", err)
		}
	}()
	handler := server.New(cfg, homes, server.WithLogger(logger), server.WithShares(shares), server.WithVersion(version()))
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
			return a.errorf("serve", "load TLS certificate: %v", err)
		}
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	}

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return a.errorf("serve", "%v", err)
	}
	// The public listener serves share links only, always over plain HTTP:
	// it is meant to be reached by a local tunnel daemon.
	var publicSrv *http.Server
	var publicLn net.Listener
	if cfg.Public.Enabled() {
		publicLn, err = net.Listen("tcp", cfg.Public.Listen)
		if err != nil {
			_ = ln.Close()
			return a.errorf("serve", "public listener: %v", err)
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
		"version", version(),
	)
	if a.onListen != nil {
		a.onListen(ln.Addr())
	}

	code := exitOK
	running := len(servers)
	select {
	case err := <-errc:
		// One server failed; stop the other one as well.
		running--
		logger.Error("server stopped", "error", err)
		code = exitError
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
	if code == exitOK {
		logger.Info("stopped")
	}
	return code
}

// isLoopback reports whether addr is a TCP address on a loopback interface.
func isLoopback(addr net.Addr) bool {
	tcp, ok := addr.(*net.TCPAddr)
	return ok && tcp.IP.IsLoopback()
}

// openHomes opens (creating them if needed) the home directory of every
// user below data_dir, one storage per distinct home. On error, the storages
// opened so far are returned too, so that the caller can close them.
func openHomes(cfg *config.Config) (map[string]*storage.Storage, error) {
	homes := make(map[string]*storage.Storage)
	for _, u := range cfg.Users {
		home := u.HomeDir()
		if _, ok := homes[home]; ok {
			continue
		}
		st, err := storage.Open(filepath.Join(cfg.DataDir, home))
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
func warnOrphans(cfg *config.Config, logger *slog.Logger) {
	des, err := os.ReadDir(cfg.DataDir)
	if err != nil {
		logger.Warn("cannot read data directory", "data_dir", cfg.DataDir, "error", err)
		return
	}
	known := make(map[string]bool, len(cfg.Users))
	for _, u := range cfg.Users {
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
		"data_dir", cfg.DataDir,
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
