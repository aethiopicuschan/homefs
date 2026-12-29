// Package auth provides password hashing, sessions and login rate limiting.
package auth

import (
	"errors"
	"sync"

	"golang.org/x/crypto/bcrypt"
)

// MaxPasswordLength is the maximum password length in bytes supported by bcrypt.
const MaxPasswordLength = 72

var (
	// ErrEmptyPassword is returned when hashing an empty password.
	ErrEmptyPassword = errors.New("password must not be empty")
	// ErrPasswordTooLong is returned when a password exceeds MaxPasswordLength bytes.
	ErrPasswordTooLong = errors.New("password must be at most 72 bytes")
)

// HashPassword returns a bcrypt hash of pw using bcrypt.DefaultCost.
func HashPassword(pw string) (string, error) {
	if pw == "" {
		return "", ErrEmptyPassword
	}
	if len(pw) > MaxPasswordLength {
		return "", ErrPasswordTooLong
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// CheckPassword reports whether pw matches the bcrypt hash.
func CheckPassword(hash, pw string) bool {
	if pw == "" || len(pw) > MaxPasswordLength {
		// Still spend the bcrypt time so the response time does not leak
		// that the input was rejected early.
		DummyCheckCost(pw, HashCost(hash))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// HashCost returns the bcrypt cost of hash, or bcrypt.DefaultCost if hash is
// not a valid bcrypt hash.
func HashCost(hash string) int {
	cost, err := bcrypt.Cost([]byte(hash))
	if err != nil {
		return bcrypt.DefaultCost
	}
	return cost
}

// dummyHashes caches one dummy hash per bcrypt cost.
var dummyHashes sync.Map // map[int]func() []byte

// dummyHash returns a fixed hash with the given cost, generating it once.
func dummyHash(cost int) []byte {
	cost = min(max(cost, bcrypt.MinCost), bcrypt.MaxCost)
	if f, ok := dummyHashes.Load(cost); ok {
		return f.(func() []byte)()
	}
	f, _ := dummyHashes.LoadOrStore(cost, sync.OnceValue(func() []byte {
		h, err := bcrypt.GenerateFromPassword([]byte("homefs-dummy-password"), cost)
		if err != nil {
			panic("auth: generate dummy hash: " + err.Error())
		}
		return h
	}))
	return f.(func() []byte)()
}

// DummyCheck runs a bcrypt comparison at bcrypt.DefaultCost against a fixed
// hash and discards the result. Call it when the user is unknown to avoid
// user enumeration by timing.
func DummyCheck(pw string) {
	DummyCheckCost(pw, bcrypt.DefaultCost)
}

// DummyCheckCost is like DummyCheck but uses the given bcrypt cost. Use the
// highest cost among the configured hashes so that unknown users take at
// least as long as known ones.
func DummyCheckCost(pw string, cost int) {
	b := []byte(pw)
	if len(b) > MaxPasswordLength {
		b = b[:MaxPasswordLength]
	}
	_ = bcrypt.CompareHashAndPassword(dummyHash(cost), b)
}
