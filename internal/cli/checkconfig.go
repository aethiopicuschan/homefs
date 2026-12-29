package cli

import (
	"fmt"

	"github.com/aethiopicuschan/homefs/internal/config"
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
	if cfg.TLS.Enabled() {
		fmt.Fprintf(w, "  tls:             %s, %s\n", cfg.TLS.CertFile, cfg.TLS.KeyFile)
	} else {
		fmt.Fprintf(w, "  tls:             disabled\n")
	}
	fmt.Fprintf(w, "  users:           %d\n", len(cfg.Users))
	for _, u := range cfg.Users {
		mode := "read-write"
		if u.ReadOnly {
			mode = "read-only"
		}
		fmt.Fprintf(w, "    - %s (%s, home: %s)\n", u.Name, mode, u.HomeDir())
	}
	return exitOK
}
