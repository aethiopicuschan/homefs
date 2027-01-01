// Package config loads and validates the homefs configuration file.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	// DefaultListen is the listen address used when none is configured.
	DefaultListen = ":8080"
	// DefaultSessionTTL is the session lifetime used when none is configured.
	DefaultSessionTTL = 7 * 24 * time.Hour
	// DefaultTrashRetentionDays is the number of days items stay in the
	// trash when none is configured.
	DefaultTrashRetentionDays = 30
	// maxTrashRetentionDays bounds trash.retention_days (100 years).
	maxTrashRetentionDays = 36500
	// EnvConfig is the environment variable that overrides the config path.
	EnvConfig = "HOMEFS_CONFIG"
	// SystemConfigPath is the system-wide config file location.
	SystemConfigPath = "/etc/homefs/config.toml"
)

// ErrNotFound is returned by Find when no config file exists.
var ErrNotFound = errors.New("config file not found")

// Duration wraps time.Duration so it can be written as "24h" in TOML.
type Duration struct {
	time.Duration
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", text, err)
	}
	d.Duration = v
	return nil
}

// MarshalText implements encoding.TextMarshaler.
func (d Duration) MarshalText() ([]byte, error) {
	return []byte(d.String()), nil
}

// TLSConfig holds optional TLS certificate settings.
type TLSConfig struct {
	CertFile string `toml:"cert_file"`
	KeyFile  string `toml:"key_file"`
}

// Enabled reports whether TLS is configured.
func (t TLSConfig) Enabled() bool {
	return t.CertFile != "" && t.KeyFile != ""
}

// PublicConfig configures the optional public listener, which serves nothing
// but share links and is meant to be reached from the Internet through a
// tunnel (e.g. Cloudflare Tunnel or Tailscale Funnel).
type PublicConfig struct {
	// Listen is the address of the public listener. Empty disables it; share
	// links are then only reachable through the main listener.
	Listen string `toml:"listen"`
	// URL is the absolute base URL (scheme and host only) under which the
	// public listener is reachable, used to build share links. Optional.
	URL string `toml:"url"`
	// TrustProxy makes the public listener trust X-Forwarded-For and
	// X-Forwarded-Proto, like the top-level trust_proxy does for the main
	// listener.
	TrustProxy bool `toml:"trust_proxy"`
}

// Enabled reports whether the public listener is configured.
func (p PublicConfig) Enabled() bool {
	return p.Listen != ""
}

// BaseURL returns URL without trailing slashes.
func (p PublicConfig) BaseURL() string {
	return strings.TrimRight(p.URL, "/")
}

// validatePublicURL checks that raw is an absolute http(s) URL consisting of
// a scheme and a host only (a trailing slash is allowed).
func validatePublicURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("public.url: %w", err)
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return fmt.Errorf("public.url %q must start with http:// or https://", raw)
	case u.Host == "" || u.Hostname() == "":
		return fmt.Errorf("public.url %q must contain a host", raw)
	case u.User != nil:
		return fmt.Errorf("public.url %q must not contain user information", raw)
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(raw, "?#"):
		return fmt.Errorf("public.url %q must not contain a query or fragment", raw)
	case strings.Trim(u.Path, "/") != "":
		return fmt.Errorf("public.url %q must not contain a path: share links are served at /share/ of the host", raw)
	}
	return nil
}

// DefaultRedisKeyPrefix is the key prefix used when redis.key_prefix is not
// set.
const DefaultRedisKeyPrefix = "homefs:"

// RedisConfig makes HomeFS keep its state (sessions, unlocked shares and
// the failed login counters) in Redis instead of its memory. It is used only
// if URL is set.
type RedisConfig struct {
	// URL is the address of the server: redis://[user:password@]host[:port][/db],
	// rediss:// for TLS, or unix:///path/to/socket[?db=N].
	URL string `toml:"url"`
	// KeyPrefix starts every key (DefaultRedisKeyPrefix if empty), so that
	// several HomeFS instances, or other applications, can share a Redis.
	KeyPrefix string `toml:"key_prefix"`
}

// Enabled reports whether Redis is configured.
func (r RedisConfig) Enabled() bool {
	return r.URL != ""
}

// RedactedURL returns URL with its password replaced by "xxxxx", for logs.
func (r RedisConfig) RedactedURL() string {
	u, err := url.Parse(r.URL)
	if err != nil {
		return "(invalid url)"
	}
	return u.Redacted()
}

// validateRedis checks redis.url and redis.key_prefix. Errors never contain
// the password.
func validateRedis(r RedisConfig) error {
	if r.URL == "" {
		if r.KeyPrefix != "" {
			return errors.New("redis.key_prefix requires redis.url")
		}
		return nil
	}
	u, err := url.Parse(r.URL)
	if err != nil {
		// The error quotes the URL, which may contain the password.
		return errors.New("redis.url is not a valid URL")
	}
	switch u.Scheme {
	case "redis", "rediss":
		if u.Hostname() == "" {
			return fmt.Errorf("redis.url %q must contain a host", u.Redacted())
		}
	case "unix":
		if u.Path == "" {
			return fmt.Errorf("redis.url %q must contain the path of the socket", u.Redacted())
		}
	default:
		return fmt.Errorf("redis.url %q must start with redis://, rediss:// or unix://", u.Redacted())
	}
	if strings.ContainsFunc(r.KeyPrefix, func(c rune) bool { return c <= ' ' || c == 0x7f }) {
		return errors.New("redis.key_prefix must not contain spaces or control characters")
	}
	return nil
}

// sameListenAddr reports whether two listen addresses certainly collide:
// they use the same (non-zero) port on the same host, or at least one of
// them listens on all interfaces.
func sameListenAddr(a, b string) bool {
	ha, pa, errA := net.SplitHostPort(a)
	hb, pb, errB := net.SplitHostPort(b)
	if errA != nil || errB != nil {
		return a == b
	}
	// Port 0 picks a free port for each listener.
	if pa != pb || pa == "0" {
		return false
	}
	wildcard := func(h string) bool { return h == "" || h == "0.0.0.0" || h == "::" }
	return ha == hb || wildcard(ha) || wildcard(hb)
}

// MaxUserNameLength is the maximum length of a user name in bytes.
const MaxUserNameLength = 255

// User is an account allowed to log in.
type User struct {
	Name         string `toml:"name"`
	PasswordHash string `toml:"password_hash"`
	ReadOnly     bool   `toml:"read_only"`
	// Home is the directory below data_dir holding the user's files. If
	// empty, the user name is used. Users may share a home.
	Home string `toml:"home"`
	// Admin allows the user to update HomeFS from the web UI.
	Admin bool `toml:"admin"`
}

// HomeDir returns the name of the user's home directory below data_dir:
// Home if set, otherwise the user name.
func (u User) HomeDir() string {
	if u.Home != "" {
		return u.Home
	}
	return u.Name
}

// Config is the homefs configuration.
type Config struct {
	Listen        string   `toml:"listen"`
	DataDir       string   `toml:"data_dir"`
	MaxUploadSize int64    `toml:"max_upload_size"`
	SessionTTL    Duration `toml:"session_ttl"`
	TrustProxy    bool     `toml:"trust_proxy"`
	// CheckUpdates enables the lookup of new releases on GitHub. Default
	// true; false disables every outbound request.
	CheckUpdates bool         `toml:"check_updates"`
	TLS          TLSConfig    `toml:"tls"`
	Public       PublicConfig `toml:"public"`
	Redis        RedisConfig  `toml:"redis"`
	Trash        TrashConfig  `toml:"trash"`
	Users        []User       `toml:"users"`
}

// TrashConfig controls the trash.
type TrashConfig struct {
	// Enabled moves deleted files to the trash (default true). When false,
	// deleting removes files immediately.
	Enabled bool `toml:"enabled"`
	// RetentionDays is the number of days after which trashed items are
	// deleted for good (default 30). 0 keeps them until they are deleted or
	// the trash is emptied by hand.
	RetentionDays int `toml:"retention_days"`
}

// Retention returns how long items stay in the trash, or 0 if they are
// kept until deleted by hand.
func (t TrashConfig) Retention() time.Duration {
	return time.Duration(t.RetentionDays) * 24 * time.Hour
}

// User returns the user with the given name.
func (c *Config) User(name string) (User, bool) {
	for _, u := range c.Users {
		if u.Name == name {
			return u, true
		}
	}
	return User{}, false
}

// Validate checks the configuration for errors.
func (c *Config) Validate() error {
	var errs []error
	if c.Listen == "" {
		errs = append(errs, errors.New("listen must not be empty"))
	}
	if c.DataDir == "" {
		errs = append(errs, errors.New("data_dir is required"))
	}
	if c.MaxUploadSize < 0 {
		errs = append(errs, errors.New("max_upload_size must not be negative"))
	}
	if c.SessionTTL.Duration <= 0 {
		errs = append(errs, errors.New("session_ttl must be positive"))
	}
	if (c.TLS.CertFile == "") != (c.TLS.KeyFile == "") {
		errs = append(errs, errors.New("tls.cert_file and tls.key_file must be set together"))
	}
	if c.Public.Listen != "" && sameListenAddr(c.Public.Listen, c.Listen) {
		errs = append(errs, fmt.Errorf("public.listen %q must differ from listen %q", c.Public.Listen, c.Listen))
	}
	if c.Public.URL != "" {
		if err := validatePublicURL(c.Public.URL); err != nil {
			errs = append(errs, err)
		}
	}
	if err := validateRedis(c.Redis); err != nil {
		errs = append(errs, err)
	}
	if c.Trash.RetentionDays < 0 || c.Trash.RetentionDays > maxTrashRetentionDays {
		errs = append(errs, fmt.Errorf("trash.retention_days must be between 0 (keep until emptied) and %d", maxTrashRetentionDays))
	}
	if len(c.Users) == 0 {
		errs = append(errs, errors.New("at least one [[users]] entry is required"))
	}
	seen := make(map[string]bool, len(c.Users))
	for i, u := range c.Users {
		nameErr := ValidateUserName(u.Name)
		if nameErr != nil {
			errs = append(errs, fmt.Errorf("users[%d]: %w", i, nameErr))
		} else if seen[u.Name] {
			errs = append(errs, fmt.Errorf("users[%d]: duplicate user name %q", i, u.Name))
		}
		seen[u.Name] = true
		// An invalid name is reported above; only check the home derived
		// from it when the name itself is fine.
		if nameErr == nil || u.Home != "" {
			if err := validateUserHome(u); err != nil {
				errs = append(errs, fmt.Errorf("users[%d]: %w", i, err))
			}
		}
		if !strings.HasPrefix(u.PasswordHash, "$2") {
			errs = append(errs, fmt.Errorf("users[%d]: password_hash must be a bcrypt hash (use `homefs hash-password`)", i))
		}
	}
	return errors.Join(errs...)
}

// DefaultPaths returns the config file locations in search order.
// If HOMEFS_CONFIG is set, only that path is returned.
func DefaultPaths(getenv func(string) string) []string {
	if p := getenv(EnvConfig); p != "" {
		return []string{p}
	}
	var paths []string
	if xdg := getenv("XDG_CONFIG_HOME"); xdg != "" && filepath.IsAbs(xdg) {
		paths = append(paths, filepath.Join(xdg, "homefs", "config.toml"))
	}
	if home := getenv("HOME"); home != "" {
		p := filepath.Join(home, ".config", "homefs", "config.toml")
		if !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	return append(paths, SystemConfigPath)
}

// UserConfigPath returns the path where `homefs init` writes the config.
func UserConfigPath(getenv func(string) string) (string, error) {
	if p := getenv(EnvConfig); p != "" {
		return p, nil
	}
	if xdg := getenv("XDG_CONFIG_HOME"); xdg != "" && filepath.IsAbs(xdg) {
		return filepath.Join(xdg, "homefs", "config.toml"), nil
	}
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".config", "homefs", "config.toml"), nil
	}
	return "", errors.New("cannot determine config path: set HOME, XDG_CONFIG_HOME or HOMEFS_CONFIG")
}

// Find returns the first existing config file from DefaultPaths.
// If exists is nil, the file system is checked with os.Stat.
func Find(getenv func(string) string, exists func(string) bool) (string, error) {
	if exists == nil {
		exists = fileExists
	}
	paths := DefaultPaths(getenv)
	for _, p := range paths {
		if exists(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w (searched: %s)", ErrNotFound, strings.Join(paths, ", "))
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// Load reads, parses and validates the config file at path.
func Load(path string, getenv func(string) string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg, err := Parse(data, getenv)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// Parse decodes, applies defaults to and validates a TOML config.
func Parse(data []byte, getenv func(string) string) (*Config, error) {
	var cfg Config
	md, err := toml.NewDecoder(bytes.NewReader(data)).Decode(&cfg)
	if err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("unknown config key(s): %s", strings.Join(keys, ", "))
	}
	if cfg.Listen == "" {
		cfg.Listen = DefaultListen
	}
	if !md.IsDefined("session_ttl") {
		cfg.SessionTTL.Duration = DefaultSessionTTL
	}
	if !md.IsDefined("check_updates") {
		cfg.CheckUpdates = true
	}
	if !md.IsDefined("trash", "enabled") {
		cfg.Trash.Enabled = true
	}
	if !md.IsDefined("trash", "retention_days") {
		cfg.Trash.RetentionDays = DefaultTrashRetentionDays
	}
	if cfg.DataDir != "" {
		if cfg.DataDir, err = ExpandPath(cfg.DataDir, getenv); err != nil {
			return nil, fmt.Errorf("data_dir: %w", err)
		}
	}
	if cfg.TLS.CertFile != "" {
		if cfg.TLS.CertFile, err = ExpandPath(cfg.TLS.CertFile, getenv); err != nil {
			return nil, fmt.Errorf("tls.cert_file: %w", err)
		}
	}
	if cfg.TLS.KeyFile != "" {
		if cfg.TLS.KeyFile, err = ExpandPath(cfg.TLS.KeyFile, getenv); err != nil {
			return nil, fmt.Errorf("tls.key_file: %w", err)
		}
	}
	cfg.Public.URL = cfg.Public.BaseURL()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return &cfg, nil
}

// ExpandPath expands a leading "~" or "~/" using HOME from getenv and
// returns an absolute, cleaned path.
func ExpandPath(p string, getenv func(string) string) (string, error) {
	if p == "" {
		return "", errors.New("empty path")
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home := getenv("HOME")
		if home == "" {
			return "", fmt.Errorf("cannot expand %q: HOME is not set", p)
		}
		p = filepath.Join(home, p[1:])
	} else if strings.HasPrefix(p, "~") {
		return "", fmt.Errorf("cannot expand %q: only ~ and ~/ are supported", p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve %q: %w", p, err)
	}
	return abs, nil
}

// Example returns a commented example config that is valid and loadable.
func Example(dataDir string, user string, passwordHash string) string {
	var b strings.Builder
	b.WriteString(`# homefs configuration file.
# Search order: $HOMEFS_CONFIG, $XDG_CONFIG_HOME/homefs/config.toml,
# ~/.config/homefs/config.toml, /etc/homefs/config.toml.

# Address to listen on.
listen = ":8080"

# Directory where files are stored. "~" is expanded to your home directory.
`)
	fmt.Fprintf(&b, "data_dir = %s\n", quote(dataDir))
	b.WriteString(`
# Maximum upload size in bytes per request. 0 means unlimited.
max_upload_size = 0

# How long a login session stays valid.
session_ttl = "168h"

# Set to true when running behind a reverse proxy that sets
# X-Forwarded-For and X-Forwarded-Proto. The rightmost X-Forwarded-For entry
# (the one appended by the proxy) is used as the client address.
trust_proxy = false

# Look up new releases on GitHub (only while someone uses the web UI; results
# are cached for 6 hours, failed checks for 15 minutes) and show a notice in
# the web UI. false disables every request to GitHub, and with it updating
# from the web UI.
check_updates = true

# Serve HTTPS directly. Set both or neither.
# [tls]
# cert_file = "/etc/homefs/cert.pem"
# key_file = "/etc/homefs/key.pem"

# Share links for single files. Without [public] they work on the address
# above only (e.g. your LAN). To share over the Internet without exposing
# HomeFS itself, run a separate public listener that serves nothing but share
# pages, and point a tunnel (Cloudflare Tunnel, Tailscale Funnel) at it. It
# always speaks plain HTTP, so keep it on localhost.
# [public]
# listen = "127.0.0.1:8081"
# # Base URL of the tunnel, used to build the links (scheme and host only).
# url = "https://share.example.com"
# # Trust X-Forwarded-For/-Proto on the public listener (set for tunnels).
# trust_proxy = true

# Keep sessions, unlocked share links and the failed login counters in Redis
# instead of memory, so that a restart signs nobody out. Without [redis]
# (the default) HomeFS needs no Redis. HomeFS does not start while Redis
# cannot be reached, and answers 503 to logins while it is down.
# [redis]
# url = "redis://localhost:6379/0" # rediss:// for TLS, or unix:///run/redis/redis.sock
# key_prefix = "homefs:"

# Deleted files go to the trash, from where they can be restored. Items are
# deleted for good after retention_days days (0 keeps them until the trash
# is emptied by hand). enabled = false deletes files immediately instead.
# [trash]
# enabled = true
# retention_days = 30

# Users allowed to log in. Generate hashes with ` + "`homefs hash-password`" + `.
[[users]]
`)
	fmt.Fprintf(&b, "name = %s\n", quote(user))
	fmt.Fprintf(&b, "password_hash = %s\n", quote(passwordHash))
	b.WriteString(`read_only = false
# Admins can update HomeFS from the web UI (see the README).
admin = true

# Each user's files live in data_dir/<home>, where home defaults to the user
# name. Users with the same home share their files; e.g. a read-only guest
# that can browse (but not change) the files of the user above:
# [[users]]
# name = "guest"
# password_hash = "$2a$10$..."
# read_only = true
`)
	fmt.Fprintf(&b, "# home = %s\n", quote(user))
	return b.String()
}

// quote returns s as a TOML basic string.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
