package share

import "time"

// Exported for tests in package share_test.
var FormatID = formatID

// SetMaxPerHome lowers the per-home share limit.
func (s *Store) SetMaxPerHome(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maxPerHome = n
}

// SetFlushDelay changes the delay of deferred writes.
func (s *Store) SetFlushDelay(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushDelay = d
}
