package auth_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/aethiopicuschan/homefs/internal/auth"
)

func TestHashPassword(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		pw      string
		wantErr error
	}{
		{name: "simple", pw: "secret"},
		{name: "unicode", pw: "パスワード"},
		{name: "max length", pw: strings.Repeat("a", 72)},
		{name: "empty", pw: "", wantErr: auth.ErrEmptyPassword},
		{name: "too long", pw: strings.Repeat("a", 73), wantErr: auth.ErrPasswordTooLong},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h, err := auth.HashPassword(tt.pw)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				assert.Empty(t, h)
				return
			}
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(h, "$2"), h)
			assert.True(t, auth.CheckPassword(h, tt.pw))
			assert.False(t, auth.CheckPassword(h, tt.pw+"x"))
		})
	}
}

func TestCheckPassword(t *testing.T) {
	t.Parallel()
	hash, err := auth.HashPassword("correct horse")
	require.NoError(t, err)
	tests := []struct {
		name string
		hash string
		pw   string
		want bool
	}{
		{name: "match", hash: hash, pw: "correct horse", want: true},
		{name: "mismatch", hash: hash, pw: "wrong", want: false},
		{name: "empty password", hash: hash, pw: "", want: false},
		{name: "too long password", hash: hash, pw: strings.Repeat("x", 100), want: false},
		{name: "invalid hash", hash: "not-a-hash", pw: "correct horse", want: false},
		{name: "empty hash", hash: "", pw: "correct horse", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, auth.CheckPassword(tt.hash, tt.pw))
		})
	}
}

func TestDummyCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		pw   string
	}{
		{name: "empty", pw: ""},
		{name: "normal", pw: "password"},
		{name: "long", pw: strings.Repeat("y", 200)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.NotPanics(t, func() { auth.DummyCheck(tt.pw) })
		})
	}
}

func TestHashCost(t *testing.T) {
	t.Parallel()
	cost6, err := bcrypt.GenerateFromPassword([]byte("pw"), 6)
	require.NoError(t, err)
	tests := []struct {
		name string
		hash string
		want int
	}{
		{name: "explicit cost", hash: string(cost6), want: 6},
		{name: "invalid hash falls back to default", hash: "not-a-hash", want: bcrypt.DefaultCost},
		{name: "empty hash falls back to default", hash: "", want: bcrypt.DefaultCost},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, auth.HashCost(tt.hash))
		})
	}
}

func TestDummyHashCost(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		cost int
		want int
	}{
		{name: "minimum", cost: bcrypt.MinCost, want: bcrypt.MinCost},
		{name: "custom", cost: 5, want: 5},
		{name: "below minimum is clamped", cost: 0, want: bcrypt.MinCost},
		{name: "default", cost: bcrypt.DefaultCost, want: bcrypt.DefaultCost},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := bcrypt.Cost(auth.DummyHash(tt.cost))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.NotPanics(t, func() { auth.DummyCheckCost("password", tt.cost) })
		})
	}
}
