package update_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/update"
)

func TestCheckerLatest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		status  int
		body    string
		want    string
		wantErr string
	}{
		{name: "release", status: http.StatusOK, body: releaseJSON("v1.4.0"), want: "v1.4.0"},
		{name: "prerelease tag", status: http.StatusOK, body: releaseJSON("v1.4.0-rc.1"), want: "v1.4.0-rc.1"},
		{name: "invalid tag", status: http.StatusOK, body: releaseJSON("nightly"), wantErr: "unexpected tag"},
		{name: "tag with newline", status: http.StatusOK, body: releaseJSON("v1.4.0\n"), wantErr: "unexpected tag"},
		{name: "empty tag", status: http.StatusOK, body: `{}`, wantErr: "unexpected tag"},
		{name: "not found", status: http.StatusNotFound, body: `{"message":"Not Found"}`, wantErr: "unexpected status 404"},
		{name: "rate limited", status: http.StatusForbidden, body: `{}`, wantErr: "unexpected status 403"},
		{name: "invalid JSON", status: http.StatusOK, body: `{"tag_name":`, wantErr: "parse release"},
		{name: "body at limit", status: http.StatusOK, body: padJSON(releaseJSON("v1.4.0"), 256), want: "v1.4.0"},
		{name: "body too large", status: http.StatusOK, body: padJSON(releaseJSON("v1.4.0"), 257), wantErr: "exceeds 256 bytes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			api := newAPIServer(t, tt.status, tt.body)
			c := update.NewChecker("v1.3.0", true,
				update.WithLatestURL(api.URL),
				update.WithCheckerClock(newClock().Now),
				update.WithMaxReleaseBody(256),
				update.WithCheckerLogger(discardLogger()),
			)
			got, err := c.Latest(context.Background())
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.want, got)
			assert.Equal(t, "homefs/v1.3.0", api.lastUserAgent())
			assert.Equal(t, int64(1), api.requests.Load())
		})
	}
}

// padJSON pads the JSON object s with whitespace to n bytes.
func padJSON(s string, n int) string {
	return s + strings.Repeat(" ", n-len(s))
}

func TestCheckerCache(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// first is the status of the first response; the second is a
		// successful v2.0.0.
		first        int
		advance      time.Duration
		wantRequests int64
		want         string
	}{
		{name: "success still fresh", first: http.StatusOK, advance: update.SuccessTTL - time.Second, wantRequests: 1, want: "v1.4.0"},
		{name: "success expired", first: http.StatusOK, advance: update.SuccessTTL, wantRequests: 2, want: "v2.0.0"},
		{name: "failure still cached", first: http.StatusBadGateway, advance: update.FailureTTL - time.Second, wantRequests: 1},
		{name: "failure expired", first: http.StatusBadGateway, advance: update.FailureTTL, wantRequests: 2, want: "v2.0.0"},
		{name: "failure not cached as long as success", first: http.StatusBadGateway, advance: time.Hour, wantRequests: 2, want: "v2.0.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			api := newAPIServer(t, tt.first, releaseJSON("v1.4.0"))
			clk := newClock()
			c := update.NewChecker("v1.3.0", true,
				update.WithLatestURL(api.URL),
				update.WithCheckerClock(clk.Now),
				update.WithCheckerLogger(discardLogger()),
			)
			first, firstErr := c.Latest(context.Background())
			api.set(http.StatusOK, releaseJSON("v2.0.0"))
			clk.Advance(tt.advance)
			got, err := c.Latest(context.Background())
			assert.Equal(t, tt.wantRequests, api.requests.Load())
			assert.Equal(t, tt.want, got)
			if tt.want == "" {
				// The cached failure is returned again.
				require.Error(t, err)
				assert.Equal(t, firstErr, err)
				assert.Empty(t, first)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestCheckerDisabled(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		calls int
	}{
		{name: "one call", calls: 1},
		{name: "many calls", calls: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			api := newAPIServer(t, http.StatusOK, releaseJSON("v1.4.0"))
			c := update.NewChecker("v1.3.0", false, update.WithLatestURL(api.URL))
			assert.False(t, c.Enabled())
			assert.Equal(t, "v1.3.0", c.Current())
			for range tt.calls {
				got, err := c.Latest(context.Background())
				require.ErrorIs(t, err, update.ErrCheckDisabled)
				assert.Empty(t, got)
				got, err = c.Refresh(context.Background())
				require.ErrorIs(t, err, update.ErrCheckDisabled)
				assert.Empty(t, got)
			}
			assert.Zero(t, api.requests.Load())
		})
	}
}

func TestCheckerRefresh(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// first is the status of a Latest call before the refresh
		// (v1.4.0 on success); 0 means none.
		first int
		// second is the status of later responses (v2.0.0 on success).
		second  int
		advance time.Duration
		// wantRefresh is the result of Refresh, which is returned again by
		// a second Refresh right after it.
		wantRefresh    string
		wantRefreshErr string
		// wantLatest is the result of Latest after the refresh.
		wantLatest    string
		wantLatestErr string
		wantRequests  int64
	}{
		{
			name: "nothing cached", second: http.StatusOK,
			wantRefresh: "v2.0.0", wantLatest: "v2.0.0", wantRequests: 1,
		},
		{
			name: "fresh cache is bypassed", first: http.StatusOK, second: http.StatusOK, advance: update.RefreshInterval,
			wantRefresh: "v2.0.0", wantLatest: "v2.0.0", wantRequests: 2,
		},
		{
			name: "cached failure is bypassed", first: http.StatusBadGateway, second: http.StatusOK, advance: update.RefreshInterval,
			wantRefresh: "v2.0.0", wantLatest: "v2.0.0", wantRequests: 2,
		},
		{
			name: "within a minute of the last lookup", first: http.StatusOK, second: http.StatusOK, advance: update.RefreshInterval - time.Second,
			wantRefresh: "v1.4.0", wantLatest: "v1.4.0", wantRequests: 1,
		},
		{
			name: "within a minute of a failed lookup", first: http.StatusBadGateway, second: http.StatusOK, advance: update.RefreshInterval - time.Second,
			wantRefreshErr: "unexpected status 502", wantLatestErr: "unexpected status 502", wantRequests: 1,
		},
		{
			name: "failure keeps the cached success", first: http.StatusOK, second: http.StatusBadGateway, advance: update.RefreshInterval,
			wantRefreshErr: "unexpected status 502", wantLatest: "v1.4.0", wantRequests: 2,
		},
		{
			name: "failure replaces an expired success", first: http.StatusOK, second: http.StatusBadGateway, advance: update.SuccessTTL,
			wantRefreshErr: "unexpected status 502", wantLatestErr: "unexpected status 502", wantRequests: 2,
		},
		{
			name: "failure with nothing cached", second: http.StatusBadGateway,
			wantRefreshErr: "unexpected status 502", wantLatestErr: "unexpected status 502", wantRequests: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			api := newAPIServer(t, tt.first, releaseJSON("v1.4.0"))
			clk := newClock()
			c := update.NewChecker("v1.3.0", true,
				update.WithLatestURL(api.URL),
				update.WithCheckerClock(clk.Now),
				update.WithCheckerLogger(discardLogger()),
			)
			if tt.first != 0 {
				_, _ = c.Latest(context.Background())
			}
			api.set(tt.second, releaseJSON("v2.0.0"))
			clk.Advance(tt.advance)
			for range 2 {
				got, err := c.Refresh(context.Background())
				assertResult(t, tt.wantRefresh, tt.wantRefreshErr, got, err)
			}
			got, err := c.Latest(context.Background())
			assertResult(t, tt.wantLatest, tt.wantLatestErr, got, err)
			assert.Equal(t, tt.wantRequests, api.requests.Load())

			// A minute later, Refresh asks again.
			api.set(http.StatusOK, releaseJSON("v2.1.0"))
			clk.Advance(update.RefreshInterval)
			got, err = c.Refresh(context.Background())
			assertResult(t, "v2.1.0", "", got, err)
			assert.Equal(t, tt.wantRequests+1, api.requests.Load())
		})
	}
}

func TestCheckerRefreshSingleFlight(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// latestFirst starts the shared fetch with Latest instead of
		// Refresh.
		latestFirst bool
		callers     int
	}{
		{name: "refresh joins a running check", latestFirst: true, callers: 3},
		{name: "refreshes share one lookup", callers: 3},
		{name: "many refreshes", callers: 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			api := newAPIServer(t, http.StatusOK, releaseJSON("v1.4.0"))
			gate := make(chan struct{})
			api.setGate(gate)
			c := update.NewChecker("v1.3.0", true,
				update.WithLatestURL(api.URL),
				update.WithCheckerClock(newClock().Now),
			)
			var wg sync.WaitGroup
			results := make([]string, tt.callers+1)
			wg.Go(func() {
				if tt.latestFirst {
					results[0], _ = c.Latest(context.Background())
				} else {
					results[0], _ = c.Refresh(context.Background())
				}
			})
			require.Eventually(t, func() bool { return api.requests.Load() == 1 }, 5*time.Second, 5*time.Millisecond)
			for i := range tt.callers {
				wg.Go(func() {
					results[i+1], _ = c.Refresh(context.Background())
				})
			}
			// Give the other callers time to join the running fetch.
			time.Sleep(50 * time.Millisecond)
			close(gate)
			wg.Wait()
			assert.Equal(t, int64(1), api.requests.Load())
			for _, r := range results {
				assert.Equal(t, "v1.4.0", r)
			}
		})
	}
}

func TestCheckerSingleFlight(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		callers int
	}{
		{name: "two callers", callers: 2},
		{name: "many callers", callers: 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			api := newAPIServer(t, http.StatusOK, releaseJSON("v1.4.0"))
			gate := make(chan struct{})
			api.setGate(gate)
			c := update.NewChecker("v1.3.0", true,
				update.WithLatestURL(api.URL),
				update.WithCheckerClock(newClock().Now),
			)
			var wg sync.WaitGroup
			results := make([]string, tt.callers)
			for i := range tt.callers {
				wg.Go(func() {
					results[i], _ = c.Latest(context.Background())
				})
			}
			require.Eventually(t, func() bool { return api.requests.Load() == 1 }, 5*time.Second, 5*time.Millisecond)
			// Give the other callers time to join the running fetch.
			time.Sleep(50 * time.Millisecond)
			close(gate)
			wg.Wait()
			assert.Equal(t, int64(1), api.requests.Load())
			for _, r := range results {
				assert.Equal(t, "v1.4.0", r)
			}
		})
	}
}

func TestCheckerContext(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
	}{
		{name: "caller gives up, fetch is still cached"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			api := newAPIServer(t, http.StatusOK, releaseJSON("v1.4.0"))
			gate := make(chan struct{})
			api.setGate(gate)
			c := update.NewChecker("v1.3.0", true,
				update.WithLatestURL(api.URL),
				update.WithCheckerClock(newClock().Now),
			)
			ctx, cancel := context.WithCancel(context.Background())
			errc := make(chan error, 1)
			go func() {
				_, err := c.Latest(ctx)
				errc <- err
			}()
			require.Eventually(t, func() bool { return api.requests.Load() == 1 }, 5*time.Second, 5*time.Millisecond)
			cancel()
			require.ErrorIs(t, <-errc, context.Canceled)
			close(gate)
			got, err := c.Latest(context.Background())
			require.NoError(t, err)
			assert.Equal(t, "v1.4.0", got)
			assert.Equal(t, int64(1), api.requests.Load())
		})
	}
}
