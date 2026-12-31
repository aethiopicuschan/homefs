package auth_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/auth"
)

func TestMemoryState(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		run  func(t *testing.T, st auth.StateStore, c *clock)
	}{
		{
			name: "sessions",
			run: func(t *testing.T, st auth.StateStore, c *clock) {
				ctx := t.Context()
				s := st.Sessions("session", time.Hour, c.Now)
				assert.Equal(t, time.Hour, s.TTL())
				a, err := s.Create(ctx, "alice")
				require.NoError(t, err)
				b, err := s.Create(ctx, "bob")
				require.NoError(t, err)
				user, ok, err := s.Lookup(ctx, a)
				require.NoError(t, err)
				assert.True(t, ok)
				assert.Equal(t, "alice", user)
				require.NoError(t, s.Delete(ctx, a))
				_, ok, err = s.Lookup(ctx, a)
				require.NoError(t, err)
				assert.False(t, ok)
				require.NoError(t, s.DeleteSubject(ctx, "bob"))
				_, ok, err = s.Lookup(ctx, b)
				require.NoError(t, err)
				assert.False(t, ok)
			},
		},
		{
			name: "sessions expire with the clock",
			run: func(t *testing.T, st auth.StateStore, c *clock) {
				s := st.Sessions("session", time.Hour, c.Now)
				tok, err := s.Create(t.Context(), "alice")
				require.NoError(t, err)
				c.Advance(time.Hour)
				_, ok, err := s.Lookup(t.Context(), tok)
				require.NoError(t, err)
				assert.False(t, ok)
			},
		},
		{
			name: "limiter",
			run: func(t *testing.T, st auth.StateStore, c *clock) {
				ctx := t.Context()
				l := st.Limiter("login", 1, time.Minute, c.Now)
				ok, err := l.Reserve(ctx, "ip")
				require.NoError(t, err)
				assert.True(t, ok)
				require.NoError(t, l.Release(ctx, "ip", true))
				ok, err = l.Reserve(ctx, "ip")
				require.NoError(t, err)
				assert.False(t, ok)
				d, err := l.RetryAfter(ctx, "ip")
				require.NoError(t, err)
				assert.Equal(t, time.Minute, d)
				require.NoError(t, l.Reset(ctx, "ip"))
				d, err = l.RetryAfter(ctx, "ip")
				require.NoError(t, err)
				assert.Zero(t, d)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t, auth.MemoryState{}, newClock())
		})
	}
}
