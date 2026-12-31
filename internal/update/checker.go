package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const (
	// DefaultLatestURL is the GitHub API endpoint of the latest release. It
	// excludes prereleases and drafts.
	DefaultLatestURL = "https://api.github.com/repos/aethiopicuschan/homefs/releases/latest"

	// SuccessTTL is how long a successfully fetched latest version is cached.
	SuccessTTL = 6 * time.Hour
	// FailureTTL is how long a failed check is cached, so that GitHub is not
	// asked on every request while it is unreachable.
	FailureTTL = 15 * time.Minute
	// RefreshInterval is the minimum time between two lookups forced by
	// Refresh. A Refresh within it returns the last result instead.
	RefreshInterval = time.Minute

	// checkTimeout bounds one request to the GitHub API.
	checkTimeout = 10 * time.Second
	// maxReleaseBody is the maximum size of the release JSON.
	maxReleaseBody = 1 << 20
)

// ErrCheckDisabled is returned by Checker.Latest and Checker.Refresh when
// update checks are turned off (check_updates = false).
var ErrCheckDisabled = errors.New("update checks are disabled (check_updates = false)")

// Checker looks up the latest published HomeFS release on GitHub. Results
// are cached, and concurrent callers share a single request. Nothing is
// fetched until Latest or Refresh is called.
type Checker struct {
	current string
	enabled bool
	url     string
	client  *http.Client
	now     func() time.Time
	logger  *slog.Logger

	mu      sync.Mutex
	latest  string
	err     error
	expires time.Time
	// fetched is when the last fetch started; zero before the first.
	fetched time.Time
	// lastLatest and lastErr are the result of the last finished fetch.
	// They differ from latest and err when a failed Refresh kept the
	// cached success.
	lastLatest string
	lastErr    error
	// flight is the running fetch, or nil.
	flight *flight
	// maxBody is the maximum size of the release JSON.
	maxBody int64
}

// flight is a fetch shared by concurrent callers.
type flight struct {
	done chan struct{}
	// forced is set for a fetch started by Refresh.
	forced bool
	latest string
	err    error
}

// CheckerOption configures a Checker.
type CheckerOption func(*Checker)

// WithLatestURL replaces the URL of the latest release (for tests).
func WithLatestURL(u string) CheckerOption {
	return func(c *Checker) {
		if u != "" {
			c.url = u
		}
	}
}

// WithCheckerClient sets the HTTP client used for the check.
func WithCheckerClient(hc *http.Client) CheckerOption {
	return func(c *Checker) {
		if hc != nil {
			c.client = hc
		}
	}
}

// WithCheckerClock sets the time source of the cache.
func WithCheckerClock(now func() time.Time) CheckerOption {
	return func(c *Checker) {
		if now != nil {
			c.now = now
		}
	}
}

// WithCheckerLogger sets the logger for failed checks.
func WithCheckerLogger(l *slog.Logger) CheckerOption {
	return func(c *Checker) {
		if l != nil {
			c.logger = l
		}
	}
}

// NewChecker returns a checker for the running version current. If enabled
// is false, it never makes a request.
func NewChecker(current string, enabled bool, opts ...CheckerOption) *Checker {
	c := &Checker{
		current: current,
		enabled: enabled,
		url:     DefaultLatestURL,
		client:  &http.Client{Timeout: checkTimeout},
		now:     time.Now,
		logger:  slog.Default(),
		maxBody: maxReleaseBody,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Enabled reports whether update checks are turned on.
func (c *Checker) Enabled() bool {
	return c.enabled
}

// Current returns the running version.
func (c *Checker) Current() string {
	return c.current
}

// Latest returns the tag of the latest published release, from the cache if
// it is fresh. It returns an error if checks are disabled, the check failed
// (failures are cached for FailureTTL) or ctx ends while waiting. The
// request itself is not bound to ctx, so that one caller giving up does not
// fail the others sharing it.
func (c *Checker) Latest(ctx context.Context) (string, error) {
	if !c.enabled {
		return "", ErrCheckDisabled
	}
	c.mu.Lock()
	if c.now().Before(c.expires) {
		latest, err := c.latest, c.err
		c.mu.Unlock()
		return latest, err
	}
	f := c.flight
	if f == nil {
		f = c.start(ctx, false)
	}
	c.mu.Unlock()
	return wait(ctx, f)
}

// Refresh looks up the latest published release again, ignoring the cached
// result, and caches the answer like Latest. To keep GitHub from being asked
// too often, a lookup that is already running is shared, and if one started
// less than RefreshInterval ago, its (cached) result is returned instead of
// asking again. A failed forced lookup does not replace a cached success
// that is still fresh, but is returned again by Refresh calls within
// RefreshInterval. Errors are as for Latest.
func (c *Checker) Refresh(ctx context.Context) (string, error) {
	if !c.enabled {
		return "", ErrCheckDisabled
	}
	c.mu.Lock()
	f := c.flight
	if f == nil {
		if !c.fetched.IsZero() && c.now().Sub(c.fetched) < RefreshInterval {
			latest, err := c.lastLatest, c.lastErr
			c.mu.Unlock()
			return latest, err
		}
		f = c.start(ctx, true)
	}
	c.mu.Unlock()
	return wait(ctx, f)
}

// start starts a fetch; c.mu must be held.
func (c *Checker) start(ctx context.Context, forced bool) *flight {
	f := &flight{done: make(chan struct{}), forced: forced}
	c.flight = f
	c.fetched = c.now()
	go c.run(context.WithoutCancel(ctx), f)
	return f
}

// wait returns the result of f, or the error of ctx if it ends first.
func wait(ctx context.Context, f *flight) (string, error) {
	select {
	case <-f.done:
		return f.latest, f.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// run performs the fetch of f and caches its result.
func (c *Checker) run(ctx context.Context, f *flight) {
	f.latest, f.err = c.fetch(ctx)
	ttl := SuccessTTL
	if f.err != nil {
		ttl = FailureTTL
		c.logger.Warn("checking for a new HomeFS release failed", "error", f.err)
	}
	c.mu.Lock()
	now := c.now()
	// A failed manual check keeps a known latest version for the
	// notice; the caller of Refresh still gets the error.
	keep := f.err != nil && f.forced && c.err == nil && c.latest != "" && now.Before(c.expires)
	if !keep {
		c.latest, c.err = f.latest, f.err
		c.expires = now.Add(ttl)
	}
	c.lastLatest, c.lastErr = f.latest, f.err
	c.flight = nil
	c.mu.Unlock()
	close(f.done)
}

// fetch asks the GitHub API for the latest release.
func (c *Checker) fetch(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent(c.current))
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: unexpected status %s", c.url, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	if err != nil {
		return "", fmt.Errorf("read release: %w", err)
	}
	if int64(len(body)) > c.maxBody {
		return "", fmt.Errorf("release response exceeds %d bytes", c.maxBody)
	}
	var rel struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(body, &rel); err != nil {
		return "", fmt.Errorf("parse release: %w", err)
	}
	if !IsRelease(rel.TagName) {
		return "", fmt.Errorf("latest release has an unexpected tag %q", rel.TagName)
	}
	return rel.TagName, nil
}

// userAgent returns the User-Agent of requests made by version v.
func userAgent(v string) string {
	return "homefs/" + v
}
