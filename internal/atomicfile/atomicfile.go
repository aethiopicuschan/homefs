// Package atomicfile writes files atomically: the data goes to a temporary
// file in the same directory, which is synced and then renamed over the
// target, so that readers see either the old or the new contents.
package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Replace atomically replaces the contents of the existing file at path with
// data. Symlinks are resolved so that the link itself is kept, and the new
// file gets the permission bits and (where possible) the owner of the old
// one.
func Replace(path string, data []byte) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	fi, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", target)
	}
	return write(target, data, fi.Mode().Perm(), fi)
}

// Write atomically writes data to path. An existing file is replaced as by
// Replace. A new file gets perm and, when the process runs as root, the
// owner and group of its directory, so that a file that root creates in the
// data directory of a service stays readable by the service.
func Write(path string, data []byte, perm fs.FileMode) error {
	if _, err := os.Lstat(path); err == nil {
		return Replace(path, data)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var owner fs.FileInfo
	if os.Geteuid() == 0 {
		dir, err := os.Stat(filepath.Dir(path))
		if err != nil {
			return err
		}
		owner = dir
	}
	return write(path, data, perm, owner)
}

// write writes data to a temporary file next to target, gives it perm and
// the owner of owner (if not nil) and renames it to target.
func write(target string, data []byte, perm fs.FileMode, owner fs.FileInfo) (err error) {
	dir := filepath.Dir(target)
	f, err := os.CreateTemp(dir, "."+filepath.Base(target)+".tmp-*")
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
	if err = f.Chmod(perm); err != nil {
		return err
	}
	if owner != nil {
		if err = keepOwner(f, owner); err != nil {
			return err
		}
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
	if err = os.Rename(tmp, target); err != nil {
		return err
	}
	syncDir(dir)
	return nil
}

// keepOwner gives f the owner and group of old if they differ, so that a
// file shared with a service group (e.g. root:homefs 0640) stays readable by
// the service.
func keepOwner(f *os.File, old fs.FileInfo) error {
	want, ok := old.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	cur, err := f.Stat()
	if err != nil {
		return err
	}
	have, ok := cur.Sys().(*syscall.Stat_t)
	if !ok || (have.Uid == want.Uid && have.Gid == want.Gid) {
		return nil
	}
	if err := f.Chown(int(want.Uid), int(want.Gid)); err != nil {
		return fmt.Errorf("keep owner %d:%d: %w", want.Uid, want.Gid, err)
	}
	return nil
}

// syncDir flushes the directory entry of a rename; errors are ignored.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}
