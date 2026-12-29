package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"time"
)

// DefaultSessionTTL is used by NewSessions when ttl is not positive.
const DefaultSessionTTL = 7 * 24 * time.Hour

type session struct {
	user    string
	expires time.Time
}

// Sessions is an in-memory, concurrency-safe session store.
// Only SHA-256 digests of tokens are stored.
type Sessions struct {
	mu       sync.Mutex
	ttl      time.Duration
	now      func() time.Time
	sessions map[[sha256.Size]byte]session
}

// NewSessions returns a session store whose sessions expire ttl after
// creation. A nil now uses time.Now; a non-positive ttl uses DefaultSessionTTL.
func NewSessions(ttl time.Duration, now func() time.Time) *Sessions {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	if now == nil {
		now = time.Now
	}
	return &Sessions{
		ttl:      ttl,
		now:      now,
		sessions: make(map[[sha256.Size]byte]session),
	}
}

// TTL returns the session lifetime.
func (s *Sessions) TTL() time.Duration {
	return s.ttl
}

// Create starts a new session for user and returns its token.
func (s *Sessions) Create(user string) (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.pruneLocked(now)
	s.sessions[sha256.Sum256([]byte(token))] = session{user: user, expires: now.Add(s.ttl)}
	return token, nil
}

// Lookup returns the user of a valid session. Expired sessions are deleted.
func (s *Sessions) Lookup(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	key := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[key]
	if !ok {
		return "", false
	}
	if !s.now().Before(sess.expires) {
		delete(s.sessions, key)
		return "", false
	}
	return sess.user, true
}

// Delete removes the session identified by token.
func (s *Sessions) Delete(token string) {
	key := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, key)
}

// DeleteUser removes all sessions of user.
func (s *Sessions) DeleteUser(user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, sess := range s.sessions {
		if sess.user == user {
			delete(s.sessions, k)
		}
	}
}

// Prune removes expired sessions.
func (s *Sessions) Prune() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(s.now())
}

// Len returns the number of stored sessions, including expired ones not yet pruned.
func (s *Sessions) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

func (s *Sessions) pruneLocked(now time.Time) {
	for k, sess := range s.sessions {
		if !now.Before(sess.expires) {
			delete(s.sessions, k)
		}
	}
}
