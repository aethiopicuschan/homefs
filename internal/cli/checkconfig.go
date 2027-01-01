package cli

import (
	"cmp"
	"fmt"
	"path/filepath"

	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/share"
)

func (a *app) checkConfig(args []string) int {
	fs := a.newFlagSet("check-config", "[flags]", "Load and validate the configuration file and print a summary.")
	cfgFlag := fs.String("config", "", "configuration `file` (default: first existing file of the search path)")
	if code, ok := a.parseFlags(fs, args); !ok {
		return code
	}
	path, err := a.configPath(*cfgFlag)
	if err != nil {
		return a.errorf("check-config", "%v", err)
	}
	cfg, err := config.Load(path, a.getenv)
	if err != nil {
		return a.errorf("check-config", "%v", err)
	}

	w := a.stdout
	fmt.Fprintf(w, "Configuration OK: %s\n", path)
	fmt.Fprintf(w, "  listen:          %s\n", cfg.Listen)
	fmt.Fprintf(w, "  data_dir:        %s\n", cfg.DataDir)
	if cfg.MaxUploadSize > 0 {
		fmt.Fprintf(w, "  max_upload_size: %d bytes\n", cfg.MaxUploadSize)
	} else {
		fmt.Fprintf(w, "  max_upload_size: unlimited\n")
	}
	fmt.Fprintf(w, "  session_ttl:     %s\n", cfg.SessionTTL.Duration)
	fmt.Fprintf(w, "  trust_proxy:     %t\n", cfg.TrustProxy)
	fmt.Fprintf(w, "  check_updates:   %t\n", cfg.CheckUpdates)
	if cfg.TLS.Enabled() {
		fmt.Fprintf(w, "  tls:             %s, %s\n", cfg.TLS.CertFile, cfg.TLS.KeyFile)
	} else {
		fmt.Fprintf(w, "  tls:             disabled\n")
	}
	switch {
	case cfg.Public.Enabled():
		url := cfg.Public.BaseURL()
		if url == "" {
			url = "not set"
		}
		fmt.Fprintf(w, "  public:          %s (url: %s, trust_proxy: %t)\n", cfg.Public.Listen, url, cfg.Public.TrustProxy)
	case cfg.Public.URL != "":
		fmt.Fprintf(w, "  public:          no listener (url: %s)\n", cfg.Public.BaseURL())
	default:
		fmt.Fprintf(w, "  public:          disabled (share links work on listen only)\n")
	}
	if cfg.Redis.Enabled() {
		// The connection is not checked here: serve does that at startup.
		fmt.Fprintf(w, "  redis:           %s (key_prefix: %s)\n", cfg.Redis.RedactedURL(), cmp.Or(cfg.Redis.KeyPrefix, config.DefaultRedisKeyPrefix))
	} else {
		fmt.Fprintf(w, "  redis:           disabled (sessions are kept in memory)\n")
	}
	switch {
	case !cfg.Trash.Enabled:
		fmt.Fprintf(w, "  trash:           disabled (deleted files are removed immediately)\n")
	case cfg.Trash.RetentionDays == 0:
		fmt.Fprintf(w, "  trash:           enabled (items are kept until the trash is emptied)\n")
	default:
		fmt.Fprintf(w, "  trash:           enabled (items are deleted after %d days)\n", cfg.Trash.RetentionDays)
	}
	fmt.Fprintf(w, "  shares:          %s\n", filepath.Join(cfg.DataDir, share.FileName))
	fmt.Fprintf(w, "  users:           %d\n", len(cfg.Users))
	for _, u := range cfg.Users {
		mode := "read-write"
		if u.ReadOnly {
			mode = "read-only"
		}
		if u.Admin {
			mode += ", admin"
		}
		fmt.Fprintf(w, "    - %s (%s, home: %s)\n", u.Name, mode, u.HomeDir())
	}
	return exitOK
}
