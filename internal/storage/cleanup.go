package storage

import (
	"context"
	"io/fs"
	"time"
)

// StaleTempAge is the age after which leftover temporary upload files are
// considered abandoned. No upload is expected to stall for that long.
const StaleTempAge = 24 * time.Hour

// RemoveStaleTemp deletes temporary upload files (left behind when the
// process was killed mid-upload) that were last modified before cutoff. It
// walks the whole data directory without following symbolic links and
// returns the number of files removed. The walk stops with ctx.Err() once ctx
// is done. Unreadable directories are skipped.
func (s *Storage) RemoveStaleTemp(ctx context.Context, cutoff time.Time) (int, error) {
	removed := 0
	err := fs.WalkDir(s.root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			if p != "." && skippable(err) {
				return nil
			}
			return mapErr(err)
		}
		// Trashed folders are kept as they were deleted.
		if p == trashDir && d.IsDir() {
			return fs.SkipDir
		}
		if !isTemp(d.Name()) || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			return nil
		}
		if err := s.root.Remove(p); err == nil {
			removed++
		}
		return nil
	})
	return removed, err
}
