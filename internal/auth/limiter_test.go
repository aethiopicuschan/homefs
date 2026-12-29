package auth_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/homefs/internal/auth"
)

func TestLimiter(t *testing.T) {
	t.Parallel()
	const window = 15 * time.Minute
	tests := []struct {
		name string
		max  int
		run  func(t *testing.T, l *auth.Limiter, c *clock)
	}{
		{
			name: "blocks after max failures",
			max:  3,
			run: func(t *testing.T, l *auth.Limiter, _ *clock) {
				for range 3 {
					assert.True(t, l.Allow("ip"))
					assert.Zero(t, l.RetryAfter("ip"))
					l.Fail("ip")
				}
				assert.False(t, l.Allow("ip"))
				assert.Equal(t, window, l.RetryAfter("ip"))
				assert.True(t, l.Allow("other"))
			},
		},
		{
			name: "failures expire after window",
			max:  2,
			run: func(t *testing.T, l *auth.Limiter, c *clock) {
				l.Fail("ip")
				c.Advance(10 * time.Minute)
				l.Fail("ip")
				assert.False(t, l.Allow("ip"))
				assert.Equal(t, 5*time.Minute, l.RetryAfter("ip"))
				c.Advance(5 * time.Minute)
				assert.True(t, l.Allow("ip"))
				c.Advance(10 * time.Minute)
				assert.True(t, l.Allow("ip"))
				assert.Equal(t, 0, l.Len())
			},
		},
		{
			name: "reset clears failures",
			max:  1,
			run: func(t *testing.T, l *auth.Limiter, _ *clock) {
				l.Fail("ip")
				assert.False(t, l.Allow("ip"))
				l.Reset("ip")
				assert.True(t, l.Allow("ip"))
				l.Reset("unknown")
				assert.Equal(t, 0, l.Len())
			},
		},
		{
			name: "max below one is treated as one",
			max:  0,
			run: func(t *testing.T, l *auth.Limiter, _ *clock) {
				assert.True(t, l.Allow("ip"))
				l.Fail("ip")
				assert.False(t, l.Allow("ip"))
			},
		},
		{
			name: "extra failures keep key blocked",
			max:  2,
			run: func(t *testing.T, l *auth.Limiter, c *clock) {
				for range 10 {
					l.Fail("ip")
					c.Advance(time.Minute)
				}
				assert.False(t, l.Allow("ip"))
				// The newest two failures happened 2m and 1m ago.
				assert.Equal(t, window-2*time.Minute, l.RetryAfter("ip"))
			},
		},
		{
			name: "memory is bounded",
			max:  5,
			run: func(t *testing.T, l *auth.Limiter, c *clock) {
				l.Fail("first")
				c.Advance(time.Second)
				for i := range auth.MaxLimiterKeys + 100 {
					l.Fail(string(rune('a'+i%26)) + time.Duration(i).String())
				}
				assert.LessOrEqual(t, l.Len(), auth.MaxLimiterKeys)
				// The oldest key was evicted first.
				assert.True(t, l.Allow("first"))
			},
		},
		{
			name: "expired keys are pruned when full",
			max:  5,
			run: func(t *testing.T, l *auth.Limiter, c *clock) {
				for i := range auth.MaxLimiterKeys {
					l.Fail(time.Duration(i).String())
				}
				assert.Equal(t, auth.MaxLimiterKeys, l.Len())
				c.Advance(window)
				l.Fail("new")
				assert.Equal(t, 1, l.Len())
			},
		},
		{
			name: "reserved attempts count toward the limit",
			max:  2,
			run: func(t *testing.T, l *auth.Limiter, _ *clock) {
				assert.True(t, l.Reserve("ip"))
				assert.True(t, l.Reserve("ip"))
				assert.False(t, l.Reserve("ip"))
				assert.False(t, l.Allow("ip"))
				assert.Equal(t, time.Second, l.RetryAfter("ip"))
				l.Release("ip", false)
				assert.True(t, l.Allow("ip"))
				l.Release("ip", true)
				assert.True(t, l.Reserve("ip"))
				l.Release("ip", true)
				assert.False(t, l.Allow("ip"))
				assert.Equal(t, window, l.RetryAfter("ip"))
			},
		},
		{
			name: "concurrent reservations are bounded",
			max:  5,
			run: func(t *testing.T, l *auth.Limiter, _ *clock) {
				var (
					wg      sync.WaitGroup
					mu      sync.Mutex
					granted int
				)
				start := make(chan struct{})
				for range 100 {
					wg.Go(func() {
						<-start
						if l.Reserve("ip") {
							mu.Lock()
							granted++
							mu.Unlock()
						}
					})
				}
				close(start)
				wg.Wait()
				assert.Equal(t, 5, granted)
				for range granted {
					l.Release("ip", true)
				}
				assert.False(t, l.Allow("ip"))
			},
		},
		{
			name: "concurrent use",
			max:  1000,
			run: func(t *testing.T, l *auth.Limiter, _ *clock) {
				var wg sync.WaitGroup
				for range 50 {
					wg.Go(func() {
						for range 10 {
							l.Allow("ip")
							l.Fail("ip")
						}
					})
				}
				wg.Wait()
				// 50 goroutines x 10 failures = 500, below the max of 1000.
				assert.True(t, l.Allow("ip"))
				for range 500 {
					l.Fail("ip")
				}
				assert.False(t, l.Allow("ip"))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			tt.run(t, auth.NewLimiter(tt.max, window, c.Now), c)
		})
	}
}

func TestNewLimiterNilNow(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		key  string
	}{
		{name: "ip key", key: "192.0.2.1"},
		{name: "user key", key: "user:alice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			l := auth.NewLimiter(1, time.Hour, nil)
			assert.True(t, l.Allow(tt.key))
			l.Fail(tt.key)
			assert.False(t, l.Allow(tt.key))
		})
	}
}
