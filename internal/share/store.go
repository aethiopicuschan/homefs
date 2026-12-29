package share

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	// fileVersion is the format version of the share file.
	fileVersion = 1
	// filePerm is the mode of the share file: it contains the share IDs,
	// which are the secrets of the links.
	filePerm = 0o600
	// tempPattern names temporary files during atomic writes. Like FileName it
	// starts with storage.ReservedPrefix.
	tempPattern = ".homefs-shares-*.tmp"
	// FlushDelay is how long downloads of shares without a download limit
	// may stay unsaved. Their count is informational only, so it is written
	// in batches instead of once per download.
	FlushDelay = 30 * time.Second
)

// fileData is the JSON layout of the share file.
type fileData struct {
	Version int     `json:"version"`
	Shares  []Share `json:"shares"`
}

// Store is a concurrency-safe set of shares persisted to a JSON file.
// Every mutation is written to disk (atomically, via a temporary file and a
// rename) before the method returns, except downloads of shares without a
// download limit: those are written within FlushDelay, or by Flush and
// Close. Files are written outside of the lock that guards lookups, and
// concurrent writes are merged into one.
type Store struct {
	// writeMu serializes writes of the file. It is taken before mu.
	writeMu sync.Mutex
	mu      sync.RWMutex
	path    string
	now     func() time.Time
	shares  map[string]Share
	// gen counts the changes of shares; savedGen is the last one written.
	gen, savedGen uint64
	// flushTimer is the pending write of unsaved downloads, if any.
	flushTimer *time.Timer
	flushDelay time.Duration
	closed     bool
	// maxPerHome is MaxPerHome, lowered by tests.
	maxPerHome int
}

// Open loads the store from the file at path. A missing file yields an empty
// store; the parent directory must exist. If path is empty, the store lives
// in memory only. A nil now uses time.Now. Expired shares and shares that can
// no longer be downloaded are dropped (and removed from the file with the
// next write).
func Open(path string, now func() time.Time) (*Store, error) {
	if now == nil {
		now = time.Now
	}
	s := &Store{path: path, now: now, shares: map[string]Share{}, maxPerHome: MaxPerHome, flushDelay: FlushDelay}
	if path == "" {
		return s, nil
	}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, fmt.Errorf("read shares: %w", err)
	}
	// Tighten the permissions of a file created or copied with a looser mode.
	if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&^filePerm != 0 {
		if err := os.Chmod(path, filePerm); err != nil {
			return nil, fmt.Errorf("restrict permissions of %s: %w", path, err)
		}
	}
	var fd fileData
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&fd); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if fd.Version != fileVersion {
		return nil, fmt.Errorf("parse %s: unsupported version %d", path, fd.Version)
	}
	for i, sh := range fd.Shares {
		switch {
		case !ValidID(sh.ID):
			return nil, fmt.Errorf("parse %s: shares[%d]: invalid id", path, i)
		case sh.Home == "" || !validPath(sh.Path):
			return nil, fmt.Errorf("parse %s: shares[%d]: invalid home or path", path, i)
		}
		if _, dup := s.shares[sh.ID]; dup {
			return nil, fmt.Errorf("parse %s: shares[%d]: duplicate id", path, i)
		}
		s.shares[sh.ID] = sh
	}
	s.pruneLocked(now())
	return s, nil
}

// Path returns the file the store is persisted to ("" for memory only).
func (s *Store) Path() string {
	return s.path
}

// Create adds a new share with a fresh random ID.
func (s *Store) Create(n NewShare) (Share, error) {
	if err := n.validate(); err != nil {
		return Share{}, err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	now := s.now()
	s.pruneLocked(now)
	count := 0
	for _, sh := range s.shares {
		if sh.Home == n.Home {
			count++
		}
	}
	if count >= s.maxPerHome {
		s.mu.Unlock()
		return Share{}, ErrTooMany
	}
	id := NewID()
	for _, taken := s.shares[id]; taken; _, taken = s.shares[id] {
		id = NewID()
	}
	sh := Share{
		ID:           id,
		Home:         n.Home,
		Path:         n.Path,
		Owner:        n.Owner,
		CreatedAt:    now,
		PasswordHash: n.PasswordHash,
		MaxDownloads: n.MaxDownloads,
	}
	if n.TTL > 0 {
		exp := now.Add(n.TTL)
		sh.ExpiresAt = &exp
	}
	s.shares[id] = sh
	s.gen++
	s.mu.Unlock()
	if err := s.saveWriting(); err != nil {
		s.mu.Lock()
		delete(s.shares, id)
		s.gen++
		s.mu.Unlock()
		return Share{}, err
	}
	return sh.clone(), nil
}

// Get returns the active share with the given ID. Unknown, malformed,
// expired and exhausted IDs all report false.
func (s *Store) Get(id string) (Share, bool) {
	return s.lookup(id, Share.Active)
}

// GetResumable returns the share with the given ID if resumed downloads are
// allowed (see Share.Resumable).
func (s *Store) GetResumable(id string) (Share, bool) {
	return s.lookup(id, Share.Resumable)
}

func (s *Store) lookup(id string, usable func(Share, time.Time) bool) (Share, bool) {
	if !ValidID(id) {
		return Share{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	sh, ok := s.shares[id]
	if !ok || !usable(sh, s.now()) {
		return Share{}, false
	}
	return sh.clone(), true
}

// ListHome returns the shares of home that can still be used, newest first:
// the active ones and those whose download limit is reached but that still
// serve resumed downloads (see Share.Resumable), so that they can be revoked.
func (s *Store) ListHome(home string) []Share {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.now()
	out := []Share{}
	for _, sh := range s.shares {
		if sh.Home == home && sh.Resumable(now) {
			out = append(out, sh.clone())
		}
	}
	slices.SortFunc(out, func(a, b Share) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// Revoke deletes the share id of home. It returns ErrNotFound if no such
// share exists in that home.
func (s *Store) Revoke(home, id string) error {
	if !ValidID(id) {
		return ErrNotFound
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	s.pruneLocked(s.now())
	sh, ok := s.shares[id]
	if !ok || sh.Home != home {
		s.mu.Unlock()
		return ErrNotFound
	}
	delete(s.shares, id)
	s.gen++
	s.mu.Unlock()
	if err := s.saveWriting(); err != nil {
		s.mu.Lock()
		s.shares[id] = sh
		s.gen++
		s.mu.Unlock()
		return err
	}
	return nil
}

// CountDownload atomically checks that the share id is active and counts one
// download. It returns ErrNotFound for unknown or expired shares and
// ErrExhausted when the download limit is reached. Counts of shares with a
// download limit are persisted before it returns; if that fails, the
// download is not counted and the error is returned. Counts of shares
// without a limit are persisted within FlushDelay.
func (s *Store) CountDownload(id string) (Share, error) {
	if !ValidID(id) {
		return Share{}, ErrNotFound
	}
	s.mu.Lock()
	now := s.now()
	s.pruneLocked(now)
	sh, ok := s.shares[id]
	switch {
	case !ok || sh.Expired(now):
		s.mu.Unlock()
		return Share{}, ErrNotFound
	case sh.Exhausted():
		s.mu.Unlock()
		return Share{}, ErrExhausted
	}
	prevLast := sh.LastDownloadAt
	sh.Downloads++
	sh.LastDownloadAt = &now
	s.shares[id] = sh
	s.gen++
	gen := s.gen
	if sh.MaxDownloads == 0 && s.scheduleFlushLocked() {
		s.mu.Unlock()
		return sh.clone(), nil
	}
	s.mu.Unlock()
	if err := s.save(gen); err != nil {
		s.mu.Lock()
		if cur, ok := s.shares[id]; ok && cur.Downloads > 0 {
			cur.Downloads--
			if cur.LastDownloadAt != nil && cur.LastDownloadAt.Equal(now) {
				cur.LastDownloadAt = prevLast
			}
			s.shares[id] = cur
			s.gen++
		}
		s.mu.Unlock()
		return Share{}, err
	}
	return sh.clone(), nil
}

// scheduleFlushLocked arranges for unsaved changes to be written within
// flushDelay. It reports false if the caller must write them itself because
// the store is closed. s.mu must be held.
func (s *Store) scheduleFlushLocked() bool {
	if s.path == "" {
		return true
	}
	if s.closed {
		return false
	}
	if s.flushTimer == nil {
		s.flushTimer = time.AfterFunc(s.flushDelay, func() {
			s.mu.Lock()
			s.flushTimer = nil
			s.mu.Unlock()
			// A failure is retried with the next write; Close reports it.
			_ = s.Flush()
		})
	}
	return true
}

// Flush writes all changes that are not saved yet.
func (s *Store) Flush() error {
	s.mu.RLock()
	gen := s.gen
	s.mu.RUnlock()
	return s.save(gen)
}

// Close writes the changes that are not saved yet. Downloads counted after
// Close are written immediately.
func (s *Store) Close() error {
	s.mu.Lock()
	s.closed = true
	if s.flushTimer != nil {
		s.flushTimer.Stop()
		s.flushTimer = nil
	}
	s.mu.Unlock()
	return s.Flush()
}

// Moved updates the shares of home after from was renamed to to: shares of
// from itself or (for directories) of anything below it follow the move.
// from and to are cleaned paths. The change applies in memory even if it
// cannot be persisted; the error is returned in that case.
func (s *Store) Moved(home, from, to string) error {
	if !validPath(from) || !validPath(to) {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	s.pruneLocked(s.now())
	changed := false
	for id, sh := range s.shares {
		if sh.Home == home && within(sh.Path, from) {
			sh.Path = to + sh.Path[len(from):]
			s.shares[id] = sh
			changed = true
		}
	}
	if changed {
		s.gen++
	}
	s.mu.Unlock()
	if !changed {
		return nil
	}
	return s.saveWriting()
}

// Removed deletes the shares of home for p and (for directories) anything
// below it, after p was deleted. p is a cleaned path. Like Moved, the change
// applies in memory even if it cannot be persisted, so that a file created
// later at the same path is never served by an old link.
func (s *Store) Removed(home, p string) error {
	if !validPath(p) {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	s.pruneLocked(s.now())
	changed := false
	for id, sh := range s.shares {
		if sh.Home == home && within(sh.Path, p) {
			delete(s.shares, id)
			changed = true
		}
	}
	if changed {
		s.gen++
	}
	s.mu.Unlock()
	if !changed {
		return nil
	}
	return s.saveWriting()
}

// pruneLocked drops shares that can no longer be used at all.
func (s *Store) pruneLocked(now time.Time) {
	for id, sh := range s.shares {
		if !sh.Resumable(now) {
			delete(s.shares, id)
			s.gen++
		}
	}
}

// save writes the shares to the file unless change gen is saved already.
func (s *Store) save(gen uint64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	saved := s.savedGen >= gen
	s.mu.RUnlock()
	if saved {
		return nil
	}
	return s.saveWriting()
}

// saveWriting writes the current shares to the file. s.writeMu must be
// held and s.mu must not be: lookups go on while the file is written.
func (s *Store) saveWriting() error {
	if s.path == "" {
		return nil
	}
	s.mu.RLock()
	gen := s.gen
	data, err := s.encodeLocked()
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	if err := writeFileAtomic(s.path, data); err != nil {
		return fmt.Errorf("save shares: %w", err)
	}
	s.mu.Lock()
	s.savedGen = max(s.savedGen, gen)
	s.mu.Unlock()
	return nil
}

// encodeLocked returns the content of the share file. s.mu must be held.
func (s *Store) encodeLocked() ([]byte, error) {
	fd := fileData{Version: fileVersion, Shares: make([]Share, 0, len(s.shares))}
	for _, sh := range s.shares {
		fd.Shares = append(fd.Shares, sh)
	}
	slices.SortFunc(fd.Shares, func(a, b Share) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	data, err := json.MarshalIndent(fd, "", "\t")
	if err != nil {
		return nil, fmt.Errorf("encode shares: %w", err)
	}
	return append(data, '\n'), nil
}

// writeFileAtomic replaces the file at path with data: it writes and syncs a
// temporary file in the same directory, renames it over path and syncs the
// directory, so that a crash leaves either the old or the new content.
func writeFileAtomic(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, tempPattern)
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if err = f.Chmod(filePerm); err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	// Make the rename itself durable. Failing to sync the directory leaves
	// a consistent file either way, so it is not reported.
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
