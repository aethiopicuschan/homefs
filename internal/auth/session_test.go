package auth_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/auth"
)

func TestSessions(t *testing.T) {
	t.Parallel()
	const ttl = time.Hour
	tests := []struct {
		name string
		run  func(t *testing.T, s *auth.Sessions, c *clock)
	}{
		{
			name: "create and lookup",
			run: func(t *testing.T, s *auth.Sessions, _ *clock) {
				tok, err := s.Create("alice")
				require.NoError(t, err)
				assert.Len(t, tok, 43) // 32 bytes, base64url without padding
				assert.NotContains(t, tok, "=")
				u, ok := s.Lookup(tok)
				assert.True(t, ok)
				assert.Equal(t, "alice", u)
			},
		},
		{
			name: "tokens are unique",
			run: func(t *testing.T, s *auth.Sessions, _ *clock) {
				seen := map[string]bool{}
				for range 100 {
					tok, err := s.Create("alice")
					require.NoError(t, err)
					assert.False(t, seen[tok])
					seen[tok] = true
				}
				assert.Equal(t, 100, s.Len())
			},
		},
		{
			name: "unknown and empty token",
			run: func(t *testing.T, s *auth.Sessions, _ *clock) {
				_, err := s.Create("alice")
				require.NoError(t, err)
				_, ok := s.Lookup("bogus")
				assert.False(t, ok)
				_, ok = s.Lookup("")
				assert.False(t, ok)
			},
		},
		{
			name: "expiry deletes session",
			run: func(t *testing.T, s *auth.Sessions, c *clock) {
				tok, err := s.Create("alice")
				require.NoError(t, err)
				c.Advance(ttl - time.Second)
				_, ok := s.Lookup(tok)
				assert.True(t, ok)
				c.Advance(time.Second)
				_, ok = s.Lookup(tok)
				assert.False(t, ok)
				assert.Equal(t, 0, s.Len())
			},
		},
		{
			name: "absolute expiry is not extended by lookup",
			run: func(t *testing.T, s *auth.Sessions, c *clock) {
				tok, err := s.Create("alice")
				require.NoError(t, err)
				for range 3 {
					c.Advance(ttl / 2)
					s.Lookup(tok)
				}
				_, ok := s.Lookup(tok)
				assert.False(t, ok)
			},
		},
		{
			name: "delete",
			run: func(t *testing.T, s *auth.Sessions, _ *clock) {
				tok, err := s.Create("alice")
				require.NoError(t, err)
				other, err := s.Create("alice")
				require.NoError(t, err)
				s.Delete(tok)
				s.Delete("unknown")
				_, ok := s.Lookup(tok)
				assert.False(t, ok)
				_, ok = s.Lookup(other)
				assert.True(t, ok)
			},
		},
		{
			name: "delete user",
			run: func(t *testing.T, s *auth.Sessions, _ *clock) {
				a1, err := s.Create("alice")
				require.NoError(t, err)
				a2, err := s.Create("alice")
				require.NoError(t, err)
				b, err := s.Create("bob")
				require.NoError(t, err)
				s.DeleteUser("alice")
				_, ok := s.Lookup(a1)
				assert.False(t, ok)
				_, ok = s.Lookup(a2)
				assert.False(t, ok)
				u, ok := s.Lookup(b)
				assert.True(t, ok)
				assert.Equal(t, "bob", u)
			},
		},
		{
			name: "prune and create prune expired",
			run: func(t *testing.T, s *auth.Sessions, c *clock) {
				for range 5 {
					_, err := s.Create("alice")
					require.NoError(t, err)
				}
				assert.Equal(t, 5, s.Len())
				c.Advance(ttl)
				s.Prune()
				assert.Equal(t, 0, s.Len())
				for range 3 {
					_, err := s.Create("alice")
					require.NoError(t, err)
				}
				c.Advance(ttl)
				tok, err := s.Create("bob")
				require.NoError(t, err)
				assert.Equal(t, 1, s.Len())
				u, ok := s.Lookup(tok)
				assert.True(t, ok)
				assert.Equal(t, "bob", u)
			},
		},
		{
			name: "concurrent use",
			run: func(t *testing.T, s *auth.Sessions, _ *clock) {
				var wg sync.WaitGroup
				for range 20 {
					wg.Go(func() {
						tok, err := s.Create("alice")
						assert.NoError(t, err)
						_, ok := s.Lookup(tok)
						assert.True(t, ok)
						s.Delete(tok)
						s.Prune()
					})
				}
				wg.Wait()
				assert.Equal(t, 0, s.Len())
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			s := auth.NewSessions(ttl, c.Now)
			assert.Equal(t, ttl, s.TTL())
			tt.run(t, s, c)
		})
	}
}

func TestNewSessionsDefaults(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		ttl  time.Duration
		want time.Duration
	}{
		{name: "zero ttl", ttl: 0, want: auth.DefaultSessionTTL},
		{name: "negative ttl", ttl: -time.Hour, want: auth.DefaultSessionTTL},
		{name: "explicit ttl", ttl: time.Minute, want: time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := auth.NewSessions(tt.ttl, nil)
			assert.Equal(t, tt.want, s.TTL())
			tok, err := s.Create("alice")
			require.NoError(t, err)
			_, ok := s.Lookup(tok)
			assert.True(t, ok)
		})
	}
}
