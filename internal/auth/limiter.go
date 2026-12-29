package auth

import (
	"sync"
	"time"
)

// MaxLimiterKeys bounds the number of keys a Limiter tracks.
const MaxLimiterKeys = 10000

// Limiter counts failures per key within a sliding window.
// It is concurrency-safe and uses bounded memory.
type Limiter struct {
	mu       sync.Mutex
	max      int
	window   time.Duration
	now      func() time.Time
	failures map[string][]time.Time
	// pending counts reserved attempts that are still in flight. They count
	// toward the limit so that concurrent requests cannot all pass Allow
	// before any of them records a failure.
	pending map[string]int
}

// NewLimiter returns a limiter that blocks a key after maxFailures failures within
// window. A maxFailures below 1 is treated as 1; a nil now uses time.Now.
func NewLimiter(maxFailures int, window time.Duration, now func() time.Time) *Limiter {
	if maxFailures < 1 {
		maxFailures = 1
	}
	if now == nil {
		now = time.Now
	}
	return &Limiter{
		max:      maxFailures,
		window:   window,
		now:      now,
		failures: make(map[string][]time.Time),
		pending:  make(map[string]int),
	}
}

// Allow reports whether key has fewer than max failures (plus reserved
// in-flight attempts) within the window.
func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.allowLocked(key, l.now())
}

func (l *Limiter) allowLocked(key string, now time.Time) bool {
	return len(l.recentLocked(key, now))+l.pending[key] < l.max
}

// Reserve atomically checks that key is allowed and, if so, records an
// in-flight attempt that counts toward the limit until Release is called.
// It returns false (reserving nothing) when key is blocked.
func (l *Limiter) Reserve(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.allowLocked(key, l.now()) {
		return false
	}
	l.pending[key]++
	return true
}

// Release ends an attempt reserved with Reserve. If failed is set, the
// attempt is recorded as a failure.
func (l *Limiter) Release(key string, failed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := l.pending[key]; n > 1 {
		l.pending[key] = n - 1
	} else {
		delete(l.pending, key)
	}
	if failed {
		l.failLocked(key, l.now())
	}
}

// RetryAfter returns how long until key is allowed again, or 0 if it is allowed.
func (l *Limiter) RetryAfter(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	recent := l.recentLocked(key, now)
	if len(recent)+l.pending[key] < l.max {
		return 0
	}
	if len(recent) < l.max {
		// Blocked only by in-flight attempts, which finish quickly.
		return time.Second
	}
	// The key becomes allowed once enough of the oldest failures expire.
	return recent[len(recent)-l.max].Add(l.window).Sub(now)
}

// Fail records a failure for key.
func (l *Limiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failLocked(key, l.now())
}

func (l *Limiter) failLocked(key string, now time.Time) {
	recent := l.recentLocked(key, now)
	if recent == nil && len(l.failures) >= MaxLimiterKeys {
		l.pruneLocked(now)
		if len(l.failures) >= MaxLimiterKeys {
			l.evictOldestLocked()
		}
	}
	recent = append(recent, now)
	if len(recent) > l.max {
		recent = recent[len(recent)-l.max:]
	}
	l.failures[key] = recent
}

// Reset forgets all failures of key.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, key)
}

// Len returns the number of tracked keys.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.failures)
}

// recentLocked drops failures of key outside the window and returns the rest.
func (l *Limiter) recentLocked(key string, now time.Time) []time.Time {
	ts, ok := l.failures[key]
	if !ok {
		return nil
	}
	ts = l.trim(ts, now)
	if len(ts) == 0 {
		delete(l.failures, key)
		return nil
	}
	l.failures[key] = ts
	return ts
}

func (l *Limiter) trim(ts []time.Time, now time.Time) []time.Time {
	cutoff := now.Add(-l.window)
	i := 0
	for i < len(ts) && !ts[i].After(cutoff) {
		i++
	}
	return ts[i:]
}

func (l *Limiter) pruneLocked(now time.Time) {
	for k, ts := range l.failures {
		if len(l.trim(ts, now)) == 0 {
			delete(l.failures, k)
		}
	}
}

func (l *Limiter) evictOldestLocked() {
	var oldestKey string
	var oldest time.Time
	first := true
	for k, ts := range l.failures {
		last := ts[len(ts)-1]
		if first || last.Before(oldest) {
			oldestKey, oldest, first = k, last, false
		}
	}
	if !first {
		delete(l.failures, oldestKey)
	}
}
