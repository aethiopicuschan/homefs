package share_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/homefs/internal/share"
)

func TestShareState(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time {
		v := now.Add(d)
		return &v
	}
	tests := []struct {
		name          string
		share         share.Share
		wantExpired   bool
		wantExhausted bool
		wantActive    bool
		wantResumable bool
		wantRemaining int
		wantLimited   bool
	}{
		{name: "never expires, unlimited", wantActive: true, wantResumable: true},
		{name: "expires later", share: share.Share{ExpiresAt: at(time.Second)}, wantActive: true, wantResumable: true},
		{name: "expires now", share: share.Share{ExpiresAt: at(0)}, wantExpired: true},
		{name: "expired", share: share.Share{ExpiresAt: at(-time.Hour)}, wantExpired: true},
		{
			name: "downloads left", share: share.Share{MaxDownloads: 3, Downloads: 1},
			wantActive: true, wantResumable: true, wantRemaining: 2, wantLimited: true,
		},
		{
			name: "exhausted recently", share: share.Share{MaxDownloads: 1, Downloads: 1, LastDownloadAt: at(-time.Hour)},
			wantExhausted: true, wantResumable: true, wantLimited: true,
		},
		{
			name: "exhausted long ago", share: share.Share{MaxDownloads: 1, Downloads: 1, LastDownloadAt: at(-share.ResumeWindow)},
			wantExhausted: true, wantLimited: true,
		},
		{
			name: "exhausted without timestamp", share: share.Share{MaxDownloads: 2, Downloads: 5},
			wantExhausted: true, wantLimited: true,
		},
		{
			name: "exhausted and expired", share: share.Share{MaxDownloads: 1, Downloads: 1, LastDownloadAt: at(-time.Minute), ExpiresAt: at(-time.Second)},
			wantExpired: true, wantExhausted: true, wantLimited: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.wantExpired, tt.share.Expired(now))
			assert.Equal(t, tt.wantExhausted, tt.share.Exhausted())
			assert.Equal(t, tt.wantActive, tt.share.Active(now))
			assert.Equal(t, tt.wantResumable, tt.share.Resumable(now))
			remaining, limited := tt.share.Remaining()
			assert.Equal(t, tt.wantRemaining, remaining)
			assert.Equal(t, tt.wantLimited, limited)
		})
	}
}

func TestShareHasPassword(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		share share.Share
		want  bool
	}{
		{name: "none"},
		{name: "hash", share: share.Share{PasswordHash: testHash}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.share.HasPassword())
		})
	}
}
