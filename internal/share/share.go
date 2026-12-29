// Package share stores public share links for single files.
//
// A share is identified by a random version 4 UUID, which is the only secret
// needed to download the file (unless the share also has a password). Shares
// are persisted in a JSON file outside of every user's home.
package share

import (
	"errors"
	"strings"
	"time"
)

const (
	// FileName is the name of the share file below data_dir. It starts with
	// storage.ReservedPrefix, so it can never be a user's home.
	FileName = ".homefs-shares.json"
	// MaxTTL is the longest allowed lifetime of a share.
	MaxTTL = 365 * 24 * time.Hour
	// MaxDownloadsLimit is the highest allowed download limit.
	MaxDownloadsLimit = 1_000_000
	// MaxPerHome bounds the number of shares of one home.
	MaxPerHome = 10_000
	// ResumeWindow is how long after its last counted download a share whose
	// download limit is reached still serves resumed (non-counting) range
	// requests, so that an interrupted final download can be completed.
	ResumeWindow = 24 * time.Hour
)

var (
	// ErrNotFound reports an unknown, expired or revoked share.
	ErrNotFound = errors.New("share not found")
	// ErrExhausted reports a share whose download limit is reached.
	ErrExhausted = errors.New("share download limit reached")
	// ErrInvalid reports invalid parameters for a new share.
	ErrInvalid = errors.New("invalid share")
	// ErrTooMany reports that a home has MaxPerHome shares already.
	ErrTooMany = errors.New("too many share links")
)

// Share is a public link to a single file of a home.
type Share struct {
	// ID is a random version 4 UUID in canonical lowercase form.
	ID string `json:"id"`
	// Home is the home directory (config.User.HomeDir) holding the file.
	Home string `json:"home"`
	// Path is the cleaned slash-separated path of the file in the home.
	Path string `json:"path"`
	// Owner is the name of the user who created the share.
	Owner     string    `json:"owner"`
	CreatedAt time.Time `json:"createdAt"`
	// ExpiresAt is nil for shares that never expire.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// PasswordHash is a bcrypt hash, or empty for shares without password.
	PasswordHash string `json:"passwordHash,omitempty"`
	// MaxDownloads is the download limit; 0 means unlimited.
	MaxDownloads int `json:"maxDownloads,omitempty"`
	// Downloads is the number of counted downloads.
	Downloads int `json:"downloads,omitempty"`
	// LastDownloadAt is the time of the last counted download.
	LastDownloadAt *time.Time `json:"lastDownloadAt,omitempty"`
}

// HasPassword reports whether the share is protected by a password.
func (s Share) HasPassword() bool {
	return s.PasswordHash != ""
}

// Expired reports whether the share has expired at now.
func (s Share) Expired(now time.Time) bool {
	return s.ExpiresAt != nil && !now.Before(*s.ExpiresAt)
}

// Exhausted reports whether the download limit is reached.
func (s Share) Exhausted() bool {
	return s.MaxDownloads > 0 && s.Downloads >= s.MaxDownloads
}

// Remaining returns the number of downloads left and true, or 0 and false
// for shares without a download limit.
func (s Share) Remaining() (int, bool) {
	if s.MaxDownloads <= 0 {
		return 0, false
	}
	return max(0, s.MaxDownloads-s.Downloads), true
}

// Active reports whether the share is usable at now: it is neither expired
// nor exhausted.
func (s Share) Active(now time.Time) bool {
	return !s.Expired(now) && !s.Exhausted()
}

// Resumable reports whether resumed downloads are allowed at now: the share
// is not expired and either not exhausted or exhausted less than
// ResumeWindow ago.
func (s Share) Resumable(now time.Time) bool {
	if s.Expired(now) {
		return false
	}
	if !s.Exhausted() {
		return true
	}
	return s.LastDownloadAt != nil && now.Before(s.LastDownloadAt.Add(ResumeWindow))
}

// clone returns a copy of s that shares no memory with it.
func (s Share) clone() Share {
	if s.ExpiresAt != nil {
		t := *s.ExpiresAt
		s.ExpiresAt = &t
	}
	if s.LastDownloadAt != nil {
		t := *s.LastDownloadAt
		s.LastDownloadAt = &t
	}
	return s
}

// NewShare holds the parameters of a share to create.
type NewShare struct {
	Home string
	// Path is the cleaned path of a regular file in the home, as returned
	// in storage.Entry.Path.
	Path  string
	Owner string
	// TTL is the lifetime of the share; 0 means it never expires.
	TTL time.Duration
	// PasswordHash is a bcrypt hash of the password, or empty.
	PasswordHash string
	// MaxDownloads is the download limit; 0 means unlimited.
	MaxDownloads int
}

func (n NewShare) validate() error {
	switch {
	case n.Home == "":
		return errors.Join(ErrInvalid, errors.New("empty home"))
	case !validPath(n.Path):
		return errors.Join(ErrInvalid, errors.New("path must be a cleaned relative path"))
	case n.TTL < 0 || n.TTL > MaxTTL:
		return errors.Join(ErrInvalid, errors.New("lifetime out of range"))
	case n.MaxDownloads < 0 || n.MaxDownloads > MaxDownloadsLimit:
		return errors.Join(ErrInvalid, errors.New("download limit out of range"))
	case n.PasswordHash != "" && !strings.HasPrefix(n.PasswordHash, "$2"):
		return errors.Join(ErrInvalid, errors.New("password hash must be a bcrypt hash"))
	}
	return nil
}

// validPath reports whether p is a non-root path in the form produced by
// storage.Clean: no leading, trailing or doubled slashes and no "." or ".."
// components.
func validPath(p string) bool {
	if p == "" || strings.IndexByte(p, 0) >= 0 {
		return false
	}
	for c := range strings.SplitSeq(p, "/") {
		if c == "" || c == "." || c == ".." {
			return false
		}
	}
	return true
}

// within reports whether p is dir or lies below it.
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+"/")
}
