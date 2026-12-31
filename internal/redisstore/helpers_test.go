package redisstore_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/auth"
	"github.com/aethiopicuschan/homefs/internal/redisstore"
)

// envRedisURL names the Redis server used by the tests, e.g.
// redis://localhost:6379/15. Tests that need Redis are skipped without it.
// Every test uses its own key prefix and removes its keys.
const envRedisURL = "HOMEFS_TEST_REDIS_URL"

// redisURL returns the URL of the test server, or skips the test.
func redisURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv(envRedisURL)
	if u == "" {
		t.Skip(envRedisURL + " is not set")
	}
	return u
}

// testPrefix returns a key prefix that no other test uses.
func testPrefix(t *testing.T) string {
	t.Helper()
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "homefs-test:" + hex.EncodeToString(b[:]) + ":"
}

// openStore opens a store with prefix on the test server and removes the
// keys of prefix when the test ends.
func openStore(t *testing.T, prefix string) *redisstore.Store {
	t.Helper()
	u := redisURL(t)
	st, err := redisstore.Open(t.Context(), u, prefix)
	require.NoError(t, err)
	t.Cleanup(func() {
		opts, err := redis.ParseURL(u)
		if err == nil {
			c := redis.NewClient(opts)
			ctx := context.Background()
			keys, _ := c.Keys(ctx, prefix+"*").Result()
			if len(keys) > 0 {
				_ = c.Del(ctx, keys...).Err()
			}
			_ = c.Close()
		}
		_ = st.Close()
	})
	return st
}

// rawClient returns a plain client of the test server.
func rawClient(t *testing.T) *redis.Client {
	t.Helper()
	opts, err := redis.ParseURL(redisURL(t))
	require.NoError(t, err)
	c := redis.NewClient(opts)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// stateStores returns the stores whose behavior must match: the in-memory
// one and, if a test server is configured, Redis.
func stateStores(t *testing.T) map[string]func(t *testing.T) auth.StateStore {
	t.Helper()
	stores := map[string]func(t *testing.T) auth.StateStore{
		"memory": func(*testing.T) auth.StateStore { return auth.MemoryState{} },
	}
	if os.Getenv(envRedisURL) != "" {
		stores["redis"] = func(t *testing.T) auth.StateStore { return openStore(t, testPrefix(t)) }
	}
	return stores
}

// clock is a manually advanced time source.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock {
	return &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}
