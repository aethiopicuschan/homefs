package redisstore_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/auth"
	"github.com/aethiopicuschan/homefs/internal/redisstore"
)

func TestOpenErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		url     string
		wantErr string
	}{
		{name: "invalid url", url: "redis://u:secret-pw@exa mple.com", wantErr: "redis: invalid url"},
		{name: "unknown scheme", url: "http://u:secret-pw@localhost", wantErr: "redis: invalid url http://u:xxxxx@localhost"},
		// Port 1 refuses connections.
		{name: "unreachable", url: "redis://u:secret-pw@127.0.0.1:1/0", wantErr: "redis: connect to redis://u:xxxxx@127.0.0.1:1/0:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, err := redisstore.Open(t.Context(), tt.url, "")
			require.Error(t, err)
			assert.Nil(t, st)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.NotContains(t, err.Error(), "secret-pw")
		})
	}
}

func TestRedact(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		url  string
		want string
	}{
		{name: "password", url: "redis://user:pw@host:6379/1", want: "redis://user:xxxxx@host:6379/1"},
		{name: "no password", url: "rediss://host", want: "rediss://host"},
		{name: "invalid", url: "redis://u:pw@a b", want: "(invalid url)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, redisstore.Redact(tt.url))
		})
	}
}

// TestSessions runs the same checks against every StateStore.
func TestSessions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		run  func(t *testing.T, st auth.StateStore)
	}{
		{
			name: "create, look up and delete",
			run: func(t *testing.T, st auth.StateStore) {
				ctx := t.Context()
				s := st.Sessions("session", time.Hour, nil)
				assert.Equal(t, time.Hour, s.TTL())
				tok, err := s.Create(ctx, "alice")
				require.NoError(t, err)
				assert.Len(t, tok, 43)
				user, ok, err := s.Lookup(ctx, tok)
				require.NoError(t, err)
				assert.True(t, ok)
				assert.Equal(t, "alice", user)
				require.NoError(t, s.Delete(ctx, tok))
				_, ok, err = s.Lookup(ctx, tok)
				require.NoError(t, err)
				assert.False(t, ok)
				require.NoError(t, s.Delete(ctx, tok))
			},
		},
		{
			name: "unknown and empty tokens",
			run: func(t *testing.T, st auth.StateStore) {
				s := st.Sessions("session", time.Hour, nil)
				for _, tok := range []string{"", "nope"} {
					_, ok, err := s.Lookup(t.Context(), tok)
					require.NoError(t, err)
					assert.False(t, ok, tok)
				}
			},
		},
		{
			name: "delete subject",
			run: func(t *testing.T, st auth.StateStore) {
				ctx := t.Context()
				s := st.Sessions("grant", time.Hour, nil)
				a1, err := s.Create(ctx, "share-a")
				require.NoError(t, err)
				a2, err := s.Create(ctx, "share-a")
				require.NoError(t, err)
				b, err := s.Create(ctx, "share-b")
				require.NoError(t, err)
				require.NoError(t, s.Delete(ctx, a2))
				require.NoError(t, s.DeleteSubject(ctx, "share-a"))
				require.NoError(t, s.DeleteSubject(ctx, "unknown"))
				for tok, want := range map[string]bool{a1: false, a2: false, b: true} {
					_, ok, err := s.Lookup(ctx, tok)
					require.NoError(t, err)
					assert.Equal(t, want, ok)
				}
				// New sessions of the subject work again.
				a3, err := s.Create(ctx, "share-a")
				require.NoError(t, err)
				_, ok, err := s.Lookup(ctx, a3)
				require.NoError(t, err)
				assert.True(t, ok)
			},
		},
		{
			name: "stores of different names are separate",
			run: func(t *testing.T, st auth.StateStore) {
				ctx := t.Context()
				a := st.Sessions("session", time.Hour, nil)
				b := st.Sessions("grant", time.Hour, nil)
				tok, err := a.Create(ctx, "alice")
				require.NoError(t, err)
				_, ok, err := b.Lookup(ctx, tok)
				require.NoError(t, err)
				assert.False(t, ok)
				require.NoError(t, b.DeleteSubject(ctx, "alice"))
				_, ok, err = a.Lookup(ctx, tok)
				require.NoError(t, err)
				assert.True(t, ok)
			},
		},
		{
			name: "non-positive ttl uses the default",
			run: func(t *testing.T, st auth.StateStore) {
				assert.Equal(t, auth.DefaultSessionTTL, st.Sessions("session", 0, nil).TTL())
			},
		},
	}
	for name, newStore := range stateStores(t) {
		for _, tt := range tests {
			t.Run(name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				tt.run(t, newStore(t))
			})
		}
	}
}

// TestLimiter runs the same checks against every StateStore, with the
// semantics of auth.Limiter.
func TestLimiter(t *testing.T) {
	t.Parallel()
	const window = 15 * time.Minute
	tests := []struct {
		name string
		max  int
		run  func(t *testing.T, l auth.FailureLimiter, c *clock)
	}{
		{
			name: "blocks after max failures",
			max:  3,
			run: func(t *testing.T, l auth.FailureLimiter, _ *clock) {
				for range 3 {
					assert.Zero(t, retryAfter(t, l, "ip"))
					fail(t, l, "ip")
				}
				reserve(t, l, "ip", false)
				assert.Equal(t, window, retryAfter(t, l, "ip"))
				reserve(t, l, "other", true)
			},
		},
		{
			name: "successes are not counted",
			max:  1,
			run: func(t *testing.T, l auth.FailureLimiter, _ *clock) {
				for range 3 {
					reserve(t, l, "ip", true)
					require.NoError(t, l.Release(t.Context(), "ip", false))
				}
				assert.Zero(t, retryAfter(t, l, "ip"))
			},
		},
		{
			name: "failures expire after the window",
			max:  2,
			run: func(t *testing.T, l auth.FailureLimiter, c *clock) {
				fail(t, l, "ip")
				c.Advance(10 * time.Minute)
				fail(t, l, "ip")
				assert.Equal(t, 5*time.Minute, retryAfter(t, l, "ip"))
				c.Advance(5 * time.Minute)
				assert.Zero(t, retryAfter(t, l, "ip"))
				reserve(t, l, "ip", true)
			},
		},
		{
			name: "pending attempts count",
			max:  2,
			run: func(t *testing.T, l auth.FailureLimiter, _ *clock) {
				reserve(t, l, "ip", true)
				reserve(t, l, "ip", true)
				reserve(t, l, "ip", false)
				assert.Equal(t, time.Second, retryAfter(t, l, "ip"))
				require.NoError(t, l.Release(t.Context(), "ip", false))
				reserve(t, l, "ip", true)
			},
		},
		{
			name: "reset forgets failures",
			max:  1,
			run: func(t *testing.T, l auth.FailureLimiter, _ *clock) {
				fail(t, l, "ip")
				reserve(t, l, "ip", false)
				require.NoError(t, l.Reset(t.Context(), "ip"))
				require.NoError(t, l.Reset(t.Context(), "unknown"))
				reserve(t, l, "ip", true)
			},
		},
		{
			name: "the oldest failure that has to expire",
			max:  2,
			run: func(t *testing.T, l auth.FailureLimiter, c *clock) {
				fail(t, l, "ip")
				c.Advance(time.Minute)
				// Two attempts in flight at once both fail.
				reserve(t, l, "ip", true)
				c.Advance(time.Minute)
				require.NoError(t, l.Release(t.Context(), "ip", true))
				assert.Equal(t, window-2*time.Minute, retryAfter(t, l, "ip"))
			},
		},
		{
			name: "keys with odd characters",
			max:  1,
			run: func(t *testing.T, l auth.FailureLimiter, _ *clock) {
				key := "user name\x00::1"
				fail(t, l, key)
				reserve(t, l, key, false)
				reserve(t, l, "user name\x00::2", true)
			},
		},
	}
	for name, newStore := range stateStores(t) {
		for _, tt := range tests {
			t.Run(name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				c := newClock()
				tt.run(t, newStore(t).Limiter("login", tt.max, window, c.Now), c)
			})
		}
	}
}

func reserve(t *testing.T, l auth.FailureLimiter, key string, want bool) {
	t.Helper()
	ok, err := l.Reserve(t.Context(), key)
	require.NoError(t, err)
	require.Equal(t, want, ok, "Reserve(%q)", key)
}

func fail(t *testing.T, l auth.FailureLimiter, key string) {
	t.Helper()
	reserve(t, l, key, true)
	require.NoError(t, l.Release(t.Context(), key, true))
}

func retryAfter(t *testing.T, l auth.FailureLimiter, key string) time.Duration {
	t.Helper()
	d, err := l.RetryAfter(t.Context(), key)
	require.NoError(t, err)
	return d
}

func TestRedisShared(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		run  func(t *testing.T, a, b *redisstore.Store)
	}{
		{
			name: "sessions are shared",
			run: func(t *testing.T, a, b *redisstore.Store) {
				tok, err := a.Sessions("session", time.Hour, nil).Create(t.Context(), "alice")
				require.NoError(t, err)
				user, ok, err := b.Sessions("session", time.Hour, nil).Lookup(t.Context(), tok)
				require.NoError(t, err)
				assert.True(t, ok)
				assert.Equal(t, "alice", user)
			},
		},
		{
			name: "concurrent reservations of two servers",
			run: func(t *testing.T, a, b *redisstore.Store) {
				const maxFailures = 5
				ls := []auth.FailureLimiter{
					a.Limiter("login", maxFailures, time.Minute, nil),
					b.Limiter("login", maxFailures, time.Minute, nil),
				}
				var granted atomic.Int64
				var wg sync.WaitGroup
				for i := range 40 {
					wg.Go(func() {
						ok, err := ls[i%2].Reserve(context.Background(), "ip")
						assert.NoError(t, err)
						if ok {
							granted.Add(1)
						}
					})
				}
				wg.Wait()
				assert.Equal(t, int64(maxFailures), granted.Load())
			},
		},
		{
			name: "secrets are shared",
			run: func(t *testing.T, a, b *redisstore.Store) {
				ka, err := a.Secret(t.Context(), "resume-key", 32)
				require.NoError(t, err)
				assert.Len(t, ka, 32)
				kb, err := b.Secret(t.Context(), "resume-key", 32)
				require.NoError(t, err)
				assert.Equal(t, ka, kb)
				other, err := b.Secret(t.Context(), "other", 32)
				require.NoError(t, err)
				assert.NotEqual(t, ka, other)
				_, err = b.Secret(t.Context(), "resume-key", 16)
				assert.ErrorContains(t, err, "has 32 bytes, want 16")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			prefix := testPrefix(t)
			tt.run(t, openStore(t, prefix), openStore(t, prefix))
		})
	}
}

func TestRedisKeys(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// secrets are written by run and must not appear in any key.
		secrets []string
		run     func(t *testing.T, st *redisstore.Store) []string
	}{
		{
			name: "sessions",
			run: func(t *testing.T, st *redisstore.Store) []string {
				tok, err := st.Sessions("session", time.Hour, nil).Create(t.Context(), "alice-user")
				require.NoError(t, err)
				return []string{tok, "alice-user"}
			},
		},
		{
			name: "limiter",
			run: func(t *testing.T, st *redisstore.Store) []string {
				l := st.Limiter("login-user", 5, time.Minute, nil)
				fail(t, l, "alice-user\x00192.0.2.1")
				return []string{"alice-user", "192.0.2.1"}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			prefix := testPrefix(t)
			st := openStore(t, prefix)
			secrets := tt.run(t, st)
			c := rawClient(t)
			keys, err := c.Keys(t.Context(), prefix+"*").Result()
			require.NoError(t, err)
			require.NotEmpty(t, keys)
			for _, k := range keys {
				assert.True(t, strings.HasPrefix(k, prefix), k)
				for _, s := range secrets {
					assert.NotContains(t, k, s)
				}
				// Every key expires on its own.
				ttl, err := c.PTTL(t.Context(), k).Result()
				require.NoError(t, err)
				assert.Positive(t, ttl, k)
			}
		})
	}
}

func TestRedisSessionExpiry(t *testing.T) {
	t.Parallel()
	st := openStore(t, testPrefix(t))
	s := st.Sessions("session", 200*time.Millisecond, nil)
	tok, err := s.Create(t.Context(), "alice")
	require.NoError(t, err)
	assert.Eventually(t, func() bool {
		_, ok, err := s.Lookup(t.Context(), tok)
		return err == nil && !ok
	}, 5*time.Second, 50*time.Millisecond)
}

func TestRedisUnavailable(t *testing.T) {
	t.Parallel()
	st := openStore(t, testPrefix(t))
	sessions := st.Sessions("session", time.Hour, nil)
	limiter := st.Limiter("login", 5, time.Minute, nil)
	require.NoError(t, st.Close())
	ctx := t.Context()
	_, err := sessions.Create(ctx, "alice")
	assert.ErrorIs(t, err, redisstore.ErrUnavailable)
	_, _, err = sessions.Lookup(ctx, "tok")
	assert.ErrorIs(t, err, redisstore.ErrUnavailable)
	assert.ErrorIs(t, sessions.Delete(ctx, "tok"), redisstore.ErrUnavailable)
	assert.ErrorIs(t, sessions.DeleteSubject(ctx, "alice"), redisstore.ErrUnavailable)
	_, err = limiter.Reserve(ctx, "ip")
	assert.ErrorIs(t, err, redisstore.ErrUnavailable)
	assert.ErrorIs(t, limiter.Release(ctx, "ip", true), redisstore.ErrUnavailable)
	_, err = limiter.RetryAfter(ctx, "ip")
	assert.ErrorIs(t, err, redisstore.ErrUnavailable)
	assert.ErrorIs(t, limiter.Reset(ctx, "ip"), redisstore.ErrUnavailable)
	_, err = st.Secret(ctx, "k", 32)
	assert.ErrorIs(t, err, redisstore.ErrUnavailable)
}
