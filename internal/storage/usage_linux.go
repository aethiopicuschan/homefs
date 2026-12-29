//go:build linux

package storage

import "syscall"

// Usage reports capacity of the file system holding the data directory.
func (s *Storage) Usage() (Usage, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.dir, &st); err != nil {
		return Usage{}, err
	}
	// Statfs_t field types differ between architectures, hence the conversions.
	bsize := uint64(st.Frsize)
	if bsize == 0 {
		bsize = uint64(st.Bsize)
	}
	u := Usage{
		Total: uint64(st.Blocks) * bsize,
		Free:  uint64(st.Bavail) * bsize,
	}
	if st.Blocks >= st.Bfree {
		u.Used = uint64(st.Blocks-st.Bfree) * bsize
	}
	return u, nil
}
