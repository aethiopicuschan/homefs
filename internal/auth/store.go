package auth

import (
	"context"
	"time"
)

// SessionStore keeps sessions: random tokens that map to a subject (a user
// name, or the ID of an unlocked share) until they expire. Implementations
// must be safe for concurrent use. Errors mean that the store could not be
// reached; callers must then deny access rather than assume anything.
type SessionStore interface {
	// TTL returns the session lifetime.
	TTL() time.Duration
	// Create starts a new session for subject and returns its token.
	Create(ctx context.Context, subject string) (string, error)
	// Lookup returns the subject of a valid session.
	Lookup(ctx context.Context, token string) (subject string, ok bool, err error)
	// Delete removes the session identified by token.
	Delete(ctx context.Context, token string) error
	// DeleteSubject removes all sessions of subject.
	DeleteSubject(ctx context.Context, subject string) error
}

// FailureLimiter counts failures per key within a sliding window, like
// Limiter. Implementations must be safe for concurrent use.
type FailureLimiter interface {
	// Reserve atomically checks that key is allowed and, if so, records an
	// in-flight attempt that counts toward the limit until Release.
	Reserve(ctx context.Context, key string) (bool, error)
	// Release ends an attempt reserved with Reserve, recording a failure if
	// failed is set.
	Release(ctx context.Context, key string, failed bool) error
	// RetryAfter returns how long until key is allowed again, or 0.
	RetryAfter(ctx context.Context, key string) (time.Duration, error)
	// Reset forgets all failures of key.
	Reset(ctx context.Context, key string) error
}

// StateStore creates the stores that hold the state of a server: sessions
// and failure limiters. The name of each store separates its keys
// from those of the other stores. now is the clock of the server.
type StateStore interface {
	Sessions(name string, ttl time.Duration, now func() time.Time) SessionStore
	Limiter(name string, maxFailures int, window time.Duration, now func() time.Time) FailureLimiter
}

// MemoryState is the StateStore that keeps everything in the memory of the
// process: it is lost on restart and not shared between processes.
type MemoryState struct{}

var _ StateStore = MemoryState{}

// Sessions implements StateStore.
func (MemoryState) Sessions(_ string, ttl time.Duration, now func() time.Time) SessionStore {
	return memorySessions{NewSessions(ttl, now)}
}

// Limiter implements StateStore.
func (MemoryState) Limiter(_ string, maxFailures int, window time.Duration, now func() time.Time) FailureLimiter {
	return memoryLimiter{NewLimiter(maxFailures, window, now)}
}

// memorySessions adapts Sessions to SessionStore; it never fails.
type memorySessions struct{ s *Sessions }

func (m memorySessions) TTL() time.Duration { return m.s.TTL() }

func (m memorySessions) Create(_ context.Context, subject string) (string, error) {
	return m.s.Create(subject)
}

func (m memorySessions) Lookup(_ context.Context, token string) (string, bool, error) {
	subject, ok := m.s.Lookup(token)
	return subject, ok, nil
}

func (m memorySessions) Delete(_ context.Context, token string) error {
	m.s.Delete(token)
	return nil
}

func (m memorySessions) DeleteSubject(_ context.Context, subject string) error {
	m.s.DeleteUser(subject)
	return nil
}

// memoryLimiter adapts Limiter to FailureLimiter; it never fails.
type memoryLimiter struct{ l *Limiter }

func (m memoryLimiter) Reserve(_ context.Context, key string) (bool, error) {
	return m.l.Reserve(key), nil
}

func (m memoryLimiter) Release(_ context.Context, key string, failed bool) error {
	m.l.Release(key, failed)
	return nil
}

func (m memoryLimiter) RetryAfter(_ context.Context, key string) (time.Duration, error) {
	return m.l.RetryAfter(key), nil
}

func (m memoryLimiter) Reset(_ context.Context, key string) error {
	m.l.Reset(key)
	return nil
}
