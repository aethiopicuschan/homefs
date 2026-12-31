// Package redisstore keeps the state of a HomeFS server (sessions, unlocked
// shares, failure limiters and secrets) in Redis, so that it survives
// restarts and is shared by every server that uses the same Redis and key
// prefix.
//
// Session tokens, user names and client addresses are never stored as is:
// keys contain their SHA-256 digests.
package redisstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/aethiopicuschan/homefs/internal/auth"
)

const (
	// DefaultKeyPrefix is the key prefix used when none is configured.
	DefaultKeyPrefix = "homefs:"
	// pingTimeout bounds the connection check of Open.
	pingTimeout = 5 * time.Second
	// pendingTTL bounds how long an attempt reserved by a limiter counts if
	// the server dies before releasing it. Attempts take about a second
	// (one bcrypt comparison).
	pendingTTL = time.Minute
)

// ErrUnavailable wraps every error of the stores: Redis could not be reached
// or answered with an error.
var ErrUnavailable = errors.New("redis unavailable")

// Store is an auth.StateStore backed by Redis.
type Store struct {
	client redis.UniversalClient
	prefix string
}

var _ auth.StateStore = (*Store)(nil)

// Open connects to the Redis server at rawURL (redis://, rediss:// for TLS,
// or unix://) and checks the connection. Keys start with prefix
// (DefaultKeyPrefix if empty). Errors do not contain the password of the URL.
func Open(ctx context.Context, rawURL, prefix string) (*Store, error) {
	if _, err := url.Parse(rawURL); err != nil {
		// The error quotes the URL, password included.
		return nil, errors.New("redis: invalid url")
	}
	opts, err := redis.ParseURL(rawURL)
	if err != nil {
		return nil, fmt.Errorf("redis: invalid url %s: %w", Redact(rawURL), redactErr(err, rawURL))
	}
	// Redis 6 and later: CLIENT SETINFO fails on older servers and proxies;
	// leave it out, it is informational only.
	opts.DisableIdentity = true
	client := redis.NewClient(opts)
	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis: connect to %s: %w", Redact(rawURL), redactErr(err, rawURL))
	}
	return New(client, prefix), nil
}

// New returns a Store that uses client. Keys start with prefix
// (DefaultKeyPrefix if empty).
func New(client redis.UniversalClient, prefix string) *Store {
	if prefix == "" {
		prefix = DefaultKeyPrefix
	}
	return &Store{client: client, prefix: prefix}
}

// Close closes the connection.
func (s *Store) Close() error {
	return s.client.Close()
}

// Redact returns rawURL with its password replaced by "xxxxx".
func Redact(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "(invalid url)"
	}
	return u.Redacted()
}

// redactErr removes the password of rawURL from err, in case a parser
// quotes the URL.
func redactErr(err error, rawURL string) error {
	u, perr := url.Parse(rawURL)
	if perr != nil || u.User == nil {
		return err
	}
	if pw, ok := u.User.Password(); ok && pw != "" {
		if msg := err.Error(); strings.Contains(msg, pw) {
			return errors.New(strings.ReplaceAll(msg, pw, "xxxxx"))
		}
	}
	return err
}

// unavailable wraps a Redis error in ErrUnavailable.
func unavailable(err error) error {
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}

// digest returns the hex SHA-256 digest of s, used in keys instead of s.
func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// key joins the prefix and parts.
func (s *Store) key(parts ...string) string {
	return s.prefix + strings.Join(parts, ":")
}

// Secret returns the random secret called name, of size bytes. The first
// server to ask stores a new one; every later call, by any server using the
// same Redis and prefix, returns it.
func (s *Store) Secret(ctx context.Context, name string, size int) ([]byte, error) {
	key := s.key("secret", name)
	b := make([]byte, size)
	_, _ = rand.Read(b) // never fails
	// SET NX GET (Redis 7) would do this in one step; SETNX and GET work
	// on older servers too.
	if err := s.client.SetNX(ctx, key, b, 0).Err(); err != nil {
		return nil, unavailable(err)
	}
	v, err := s.client.Get(ctx, key).Bytes()
	if err != nil {
		return nil, unavailable(err)
	}
	if len(v) != size {
		return nil, fmt.Errorf("redis: secret %s has %d bytes, want %d", key, len(v), size)
	}
	return v, nil
}

// --- Sessions --------------------------------------------------------------

// Sessions implements auth.StateStore.
func (s *Store) Sessions(name string, ttl time.Duration, _ func() time.Time) auth.SessionStore {
	if ttl <= 0 {
		ttl = auth.DefaultSessionTTL
	}
	return &sessions{store: s, name: name, ttl: ttl}
}

// sessions keeps each session as a string key (the digest of its token)
// holding the subject, which expires with the session. A set per subject
// lists the digests of its sessions for DeleteSubject; it expires with the
// newest session of the subject.
//
// Expiry is up to Redis, so the clock of the server is not used.
type sessions struct {
	store *Store
	name  string
	ttl   time.Duration
}

func (r *sessions) sessionKey(tokenDigest string) string {
	return r.store.key(r.name, "token", tokenDigest)
}

func (r *sessions) subjectKey(subject string) string {
	return r.store.key(r.name, "subject", digest(subject))
}

func (r *sessions) TTL() time.Duration { return r.ttl }

func (r *sessions) Create(ctx context.Context, subject string) (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	d := digest(token)
	subjectKey := r.subjectKey(subject)
	_, err := r.store.client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Set(ctx, r.sessionKey(d), subject, r.ttl)
		p.SAdd(ctx, subjectKey, d)
		p.PExpire(ctx, subjectKey, r.ttl)
		return nil
	})
	if err != nil {
		return "", unavailable(err)
	}
	return token, nil
}

func (r *sessions) Lookup(ctx context.Context, token string) (string, bool, error) {
	if token == "" {
		return "", false, nil
	}
	subject, err := r.store.client.Get(ctx, r.sessionKey(digest(token))).Result()
	switch {
	case errors.Is(err, redis.Nil):
		return "", false, nil
	case err != nil:
		return "", false, unavailable(err)
	}
	return subject, true, nil
}

func (r *sessions) Delete(ctx context.Context, token string) error {
	// The digest stays in the set of the subject until it expires;
	// DeleteSubject ignores sessions that are gone.
	if err := r.store.client.Del(ctx, r.sessionKey(digest(token))).Err(); err != nil {
		return unavailable(err)
	}
	return nil
}

func (r *sessions) DeleteSubject(ctx context.Context, subject string) error {
	subjectKey := r.subjectKey(subject)
	digests, err := r.store.client.SMembers(ctx, subjectKey).Result()
	if err != nil {
		return unavailable(err)
	}
	keys := make([]string, 0, len(digests)+1)
	for _, d := range digests {
		keys = append(keys, r.sessionKey(d))
	}
	keys = append(keys, subjectKey)
	if err := r.store.client.Del(ctx, keys...).Err(); err != nil {
		return unavailable(err)
	}
	return nil
}

// --- Limiters --------------------------------------------------------------

// Limiter implements auth.StateStore.
func (s *Store) Limiter(name string, maxFailures int, window time.Duration, now func() time.Time) auth.FailureLimiter {
	if maxFailures < 1 {
		maxFailures = 1
	}
	if now == nil {
		now = time.Now
	}
	return &limiter{store: s, name: name, max: maxFailures, window: window, now: now}
}

// limiter keeps the failures of a key as a sorted set of unique members
// scored by their time in milliseconds (at most max of them), and the
// attempts in flight as a counter. Both expire on their own: the set a
// window after the last failure, the counter pendingTTL after the last
// reservation. Each operation is one Lua script, so concurrent servers
// cannot all pass Reserve before a failure is recorded.
type limiter struct {
	store  *Store
	name   string
	max    int
	window time.Duration
	now    func() time.Time
}

func (l *limiter) keys(key string) []string {
	d := digest(key)
	return []string{l.store.key(l.name, "failures", d), l.store.key(l.name, "pending", d)}
}

// reserveScript: KEYS = failures, pending; ARGV = now, window, max,
// pendingTTL (milliseconds). Returns 1 if reserved.
var reserveScript = redis.NewScript(`
local now, window, max = tonumber(ARGV[1]), tonumber(ARGV[2]), tonumber(ARGV[3])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - window)
local n = redis.call('ZCARD', KEYS[1]) + tonumber(redis.call('GET', KEYS[2]) or '0')
if n >= max then
	return 0
end
redis.call('INCR', KEYS[2])
redis.call('PEXPIRE', KEYS[2], ARGV[4])
return 1
`)

// releaseScript: KEYS = failures, pending; ARGV = now, window, max, failed
// ("1" or "0"), member.
var releaseScript = redis.NewScript(`
local now, window, max = tonumber(ARGV[1]), tonumber(ARGV[2]), tonumber(ARGV[3])
local pending = tonumber(redis.call('GET', KEYS[2]) or '0')
if pending > 1 then
	redis.call('DECR', KEYS[2])
else
	redis.call('DEL', KEYS[2])
end
if ARGV[4] == '1' then
	redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - window)
	redis.call('ZADD', KEYS[1], now, ARGV[5])
	local n = redis.call('ZCARD', KEYS[1])
	if n > max then
		redis.call('ZREMRANGEBYRANK', KEYS[1], 0, n - max - 1)
	end
	redis.call('PEXPIRE', KEYS[1], window)
end
return 0
`)

// retryScript: KEYS = failures, pending; ARGV = now, window, max. Returns
// {failures, pending, score of the failure that has to expire (or -1)}.
var retryScript = redis.NewScript(`
local now, window, max = tonumber(ARGV[1]), tonumber(ARGV[2]), tonumber(ARGV[3])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - window)
local n = redis.call('ZCARD', KEYS[1])
local pending = tonumber(redis.call('GET', KEYS[2]) or '0')
local oldest = -1
if n >= max then
	local e = redis.call('ZRANGE', KEYS[1], n - max, n - max, 'WITHSCORES')
	oldest = tonumber(e[2])
end
return {n, pending, oldest}
`)

func (l *limiter) args(now time.Time) []any {
	return []any{now.UnixMilli(), l.window.Milliseconds(), l.max}
}

func (l *limiter) Reserve(ctx context.Context, key string) (bool, error) {
	args := append(l.args(l.now()), pendingTTL.Milliseconds())
	n, err := reserveScript.Run(ctx, l.store.client, l.keys(key), args...).Int()
	if err != nil {
		return false, unavailable(err)
	}
	return n == 1, nil
}

func (l *limiter) Release(ctx context.Context, key string, failed bool) error {
	var raw [16]byte
	_, _ = rand.Read(raw[:]) // never fails
	flag := "0"
	if failed {
		flag = "1"
	}
	args := append(l.args(l.now()), flag, hex.EncodeToString(raw[:]))
	if err := releaseScript.Run(ctx, l.store.client, l.keys(key), args...).Err(); err != nil && !errors.Is(err, redis.Nil) {
		return unavailable(err)
	}
	return nil
}

func (l *limiter) RetryAfter(ctx context.Context, key string) (time.Duration, error) {
	now := l.now()
	v, err := retryScript.Run(ctx, l.store.client, l.keys(key), l.args(now)...).Int64Slice()
	if err != nil {
		return 0, unavailable(err)
	}
	if len(v) != 3 {
		return 0, fmt.Errorf("redis: unexpected reply %v", v)
	}
	failures, pending, oldest := v[0], v[1], v[2]
	switch {
	case failures+pending < int64(l.max):
		return 0, nil
	case failures < int64(l.max):
		// Blocked only by attempts in flight, which finish quickly.
		return time.Second, nil
	}
	return time.UnixMilli(oldest).Add(l.window).Sub(now), nil
}

func (l *limiter) Reset(ctx context.Context, key string) error {
	if err := l.store.client.Del(ctx, l.keys(key)[0]).Err(); err != nil {
		return unavailable(err)
	}
	return nil
}
