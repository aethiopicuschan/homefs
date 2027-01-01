// Package storage implements sandboxed file operations on a single data
// directory. Every access goes through an os.Root, so neither ".." components
// nor symbolic links can reach files outside the directory.
package storage

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
)

// ReservedPrefix starts every name homefs uses for its own files. Callers
// must not give such names to directories they manage (e.g. per-user homes).
const ReservedPrefix = ".homefs-"

const (
	// tempPrefix is the name prefix of in-progress upload files. Such files
	// are never listed, searched or archived, and user paths may not use it.
	tempPrefix = ReservedPrefix + "tmp-"
	// trashDir is the directory holding the trash, at the top of the
	// storage. Like temporary files it is never listed, searched or
	// archived, and user paths may not use the name.
	trashDir = ReservedPrefix + "trash"
	// maxNameLen is the maximum length in bytes of a single path component.
	maxNameLen = 255
	// maxPathLen is the maximum length in bytes of a whole path.
	maxPathLen = 4096

	dirPerm  = 0o755
	filePerm = 0o644
)

// Entry describes a file or directory.
type Entry struct {
	// Name is the base name ("" for the root).
	Name string `json:"name"`
	// Path is the slash-separated path relative to the root, without a
	// leading slash. The root itself is "".
	Path    string    `json:"path"`
	IsDir   bool      `json:"isDir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

// Usage reports file system capacity in bytes.
type Usage struct {
	Total uint64 `json:"total"`
	Free  uint64 `json:"free"`
	Used  uint64 `json:"used"`
}

// LowSpaceRatio is the share of the capacity in use above which the space
// left is considered low.
const LowSpaceRatio = 0.9

// Low reports whether more than LowSpaceRatio of the capacity is in use.
func (u Usage) Low() bool {
	return u.Total > 0 && float64(u.Used) > LowSpaceRatio*float64(u.Total)
}

// Storage provides file operations confined to a directory.
type Storage struct {
	root *os.Root
	dir  string
}

// Clean converts a user-supplied slash path ("/a/b", "a//b/", "", "/") into
// a name usable with os.Root ("a/b", or "." for the root). It rejects NUL
// bytes, ".." components, components longer than 255 bytes, overlong paths and
// the names of internal files (temporary uploads and the trash).
func Clean(p string) (string, error) {
	if len(p) > maxPathLen || strings.IndexByte(p, 0) >= 0 {
		return "", ErrInvalidPath
	}
	parts := make([]string, 0, strings.Count(p, "/")+1)
	for c := range strings.SplitSeq(p, "/") {
		switch {
		case c == "" || c == ".":
			continue
		case c == "..", len(c) > maxNameLen, hidden(c):
			return "", ErrInvalidPath
		}
		parts = append(parts, c)
	}
	if len(parts) == 0 {
		return ".", nil
	}
	return strings.Join(parts, "/"), nil
}

// checkNewName rejects names that may be stored on disk but must not be used
// for newly created files and directories: backslashes are path separators
// on Windows, so such names would turn into "zip slip" paths when an archive
// is extracted there. name must already be cleaned.
func checkNewName(name string) error {
	if strings.ContainsRune(name, '\\') {
		return ErrInvalidPath
	}
	return nil
}

// relPath converts an os.Root name into an Entry path.
func relPath(name string) string {
	if name == "." {
		return ""
	}
	return name
}

func isTemp(name string) bool {
	return strings.HasPrefix(name, tempPrefix)
}

// hidden reports whether the base name belongs to an internal file that is
// never exposed to clients.
func hidden(name string) bool {
	return isTemp(name) || name == trashDir
}

func newEntry(name string, fi fs.FileInfo) Entry {
	e := Entry{
		Path:    relPath(name),
		IsDir:   fi.IsDir(),
		ModTime: fi.ModTime(),
	}
	if e.Path != "" {
		e.Name = path.Base(e.Path)
	}
	if !e.IsDir {
		e.Size = fi.Size()
	}
	return e
}

// usable reports whether a (followed) file is exposed to clients: only
// directories and regular files are.
func usable(fi fs.FileInfo) bool {
	return fi.IsDir() || fi.Mode().IsRegular()
}

// Open opens (creating it if needed) the data directory dir.
func Open(dir string) (*Storage, error) {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Storage{root: root, dir: dir}, nil
}

// Close releases the underlying directory handle.
func (s *Storage) Close() error {
	return s.root.Close()
}

// Dir returns the data directory path given to Open.
func (s *Storage) Dir() string {
	return s.dir
}

// Stat returns information about p, following symbolic links within the root.
func (s *Storage) Stat(p string) (Entry, error) {
	name, err := Clean(p)
	if err != nil {
		return Entry{}, err
	}
	return s.stat(name)
}

func (s *Storage) stat(name string) (Entry, error) {
	fi, err := s.root.Stat(name)
	if err != nil {
		return Entry{}, mapErr(err)
	}
	if !usable(fi) {
		return Entry{}, ErrNotFound
	}
	return newEntry(name, fi), nil
}

// List returns the contents of directory p, directories first and then by
// case-insensitive name. Temporary upload files, broken or escaping symbolic
// links and special files are omitted.
func (s *Storage) List(p string) ([]Entry, error) {
	name, err := Clean(p)
	if err != nil {
		return nil, err
	}
	fi, err := s.root.Stat(name)
	if err != nil {
		return nil, mapErr(err)
	}
	if !fi.IsDir() {
		return nil, ErrNotDir
	}
	f, err := s.root.Open(name)
	if err != nil {
		return nil, mapErr(err)
	}
	defer f.Close()
	des, err := f.ReadDir(-1)
	if err != nil {
		return nil, mapErr(err)
	}
	entries := make([]Entry, 0, len(des))
	for _, de := range des {
		if hidden(de.Name()) {
			continue
		}
		child := path.Join(name, de.Name())
		var info fs.FileInfo
		if de.Type()&fs.ModeSymlink != 0 {
			info, err = s.root.Stat(child)
		} else {
			info, err = de.Info()
		}
		if err != nil || !usable(info) {
			continue
		}
		entries = append(entries, newEntry(child, info))
	}
	sortEntries(entries)
	return entries, nil
}

func sortEntries(entries []Entry) {
	slices.SortFunc(entries, func(a, b Entry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return cmp.Or(
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			strings.Compare(a.Name, b.Name),
		)
	})
}

// OpenFile opens the regular file p for reading. The caller must close it.
func (s *Storage) OpenFile(p string) (*os.File, Entry, error) {
	name, err := Clean(p)
	if err != nil {
		return nil, Entry{}, err
	}
	// Check the type before opening so that opening a FIFO cannot block.
	fi, err := s.root.Stat(name)
	if err != nil {
		return nil, Entry{}, mapErr(err)
	}
	if fi.IsDir() {
		return nil, Entry{}, ErrIsDir
	}
	if !fi.Mode().IsRegular() {
		return nil, Entry{}, ErrNotFound
	}
	f, err := s.root.Open(name)
	if err != nil {
		return nil, Entry{}, mapErr(err)
	}
	fi, err = f.Stat()
	if err != nil {
		f.Close()
		return nil, Entry{}, mapErr(err)
	}
	if fi.IsDir() {
		f.Close()
		return nil, Entry{}, ErrIsDir
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, Entry{}, ErrNotFound
	}
	return f, newEntry(name, fi), nil
}

// Mkdir creates directory p together with any missing parents. It returns
// ErrExist if p already exists.
func (s *Storage) Mkdir(p string) error {
	name, err := Clean(p)
	if err != nil {
		return err
	}
	if name == "." {
		return ErrExist
	}
	if err := checkNewName(name); err != nil {
		return err
	}
	if parent := path.Dir(name); parent != "." {
		if err := s.root.MkdirAll(parent, dirPerm); err != nil {
			return mkdirAllErr(err)
		}
	}
	return mapErr(s.root.Mkdir(name, dirPerm))
}

// Remove deletes p recursively. Symbolic links are removed, not followed.
func (s *Storage) Remove(p string) error {
	name, err := Clean(p)
	if err != nil {
		return err
	}
	if name == "." {
		return ErrIsRoot
	}
	if _, err := s.root.Lstat(name); err != nil {
		return mapErr(err)
	}
	return mapErr(s.root.RemoveAll(name))
}

// Move renames src to dst. The parent directory of dst must exist and dst
// itself must not exist. A directory cannot be moved into its own subtree.
func (s *Storage) Move(src, dst string) error {
	from, err := Clean(src)
	if err != nil {
		return err
	}
	to, err := Clean(dst)
	if err != nil {
		return err
	}
	if from == "." || to == "." {
		return ErrIsRoot
	}
	if err := checkNewName(to); err != nil {
		return err
	}
	srcInfo, err := s.root.Lstat(from)
	if err != nil {
		return mapErr(err)
	}
	if from == to {
		return ErrExist
	}
	if strings.HasPrefix(to, from+"/") {
		return ErrInvalidMove
	}
	parentInfo, err := s.root.Stat(path.Dir(to))
	if err != nil {
		return mapErr(err)
	}
	if !parentInfo.IsDir() {
		return ErrNotDir
	}
	sameFile := false
	if dstInfo, err := s.root.Lstat(to); err == nil {
		// Allow case-only renames on case-insensitive file systems, where
		// dst resolves to the very same file as src.
		if !strings.EqualFold(from, to) || !os.SameFile(srcInfo, dstInfo) {
			return ErrExist
		}
		sameFile = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return mapErr(err)
	}
	if srcInfo.Mode().IsRegular() && !sameFile {
		// Rename silently replaces a destination created after the check
		// above (e.g. by a concurrent upload). A hard link fails atomically
		// instead, so use link + remove for regular files.
		switch err := s.moveNoReplace(from, to); {
		case err == nil:
			return nil
		case !errors.Is(err, errors.ErrUnsupported):
			return err
		}
	}
	// Directories (and file systems without hard links) fall back to
	// rename. For directories, POSIX rename can only replace an empty
	// directory created concurrently, so no file data can be lost.
	if err := s.root.Rename(from, to); err != nil {
		// EINVAL: dst is inside src through a symbolic link.
		if errors.Is(err, syscall.EINVAL) {
			return ErrInvalidMove
		}
		return mapErr(err)
	}
	return nil
}

// moveNoReplace moves the regular file from to to by hard-linking and then
// removing from. It returns ErrExist if to exists, and an error wrapping
// errors.ErrUnsupported if hard links are not available.
func (s *Storage) moveNoReplace(from, to string) error {
	if err := s.root.Link(from, to); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrExist
		}
		if linkUnsupported(err) {
			return errors.ErrUnsupported
		}
		return mapErr(err)
	}
	if err := s.root.Remove(from); err != nil {
		// Roll back so that the file does not end up in both places.
		_ = s.root.Remove(to)
		return mapErr(err)
	}
	return nil
}

// linkUnsupported reports link errors meaning that the file system does not
// support hard links (as opposed to the operation itself being invalid).
func linkUnsupported(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) ||
		errors.Is(err, syscall.EPERM) ||
		errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.EOPNOTSUPP) ||
		errors.Is(err, syscall.EXDEV) ||
		errors.Is(err, syscall.EMLINK)
}

// Save writes the contents of r to the file name inside directory dir. name
// may contain slashes (relative paths from folder uploads); missing parent
// directories are created. Data is written to a hidden temporary file first
// and moved into place only once complete, so readers never observe partial
// files. Unless overwrite is set, an existing file results in ErrExist.
func (s *Storage) Save(dir, name string, r io.Reader, overwrite bool) (Entry, error) {
	if strings.Trim(name, "/") == "" {
		return Entry{}, ErrInvalidPath
	}
	target, err := Clean(dir + "/" + name)
	if err != nil {
		return Entry{}, err
	}
	if target == "." {
		return Entry{}, ErrInvalidPath
	}
	if err := checkNewName(target); err != nil {
		return Entry{}, err
	}
	parent := path.Dir(target)
	if parent != "." {
		if err := s.root.MkdirAll(parent, dirPerm); err != nil {
			return Entry{}, mkdirAllErr(err)
		}
	}
	// Fail early, before receiving a possibly large body.
	if err := s.checkTarget(target, overwrite); err != nil {
		return Entry{}, err
	}

	tmp, err := s.createTemp(parent)
	if err != nil {
		return Entry{}, err
	}
	tmpName := path.Join(parent, path.Base(tmp.Name()))
	committed := false
	defer func() {
		if !committed {
			_ = s.root.Remove(tmpName)
		}
	}()
	_, err = io.Copy(tmp, r)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Entry{}, mapErr(err)
	}

	if err := s.commit(tmpName, target, overwrite); err != nil {
		return Entry{}, err
	}
	committed = true
	return s.stat(target)
}

// checkTarget verifies that target may be written.
func (s *Storage) checkTarget(target string, overwrite bool) error {
	fi, err := s.root.Lstat(target)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return mapErr(err)
	case fi.IsDir():
		return ErrIsDir
	case !overwrite:
		return ErrExist
	}
	return nil
}

// createTemp creates a new temporary file in directory parent.
func (s *Storage) createTemp(parent string) (*os.File, error) {
	for range 10 {
		var b [12]byte
		_, _ = rand.Read(b[:])
		name := path.Join(parent, tempPrefix+hex.EncodeToString(b[:]))
		f, err := s.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, filePerm)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return nil, mapErr(err)
		}
		return f, nil
	}
	return nil, errors.New("storage: cannot create temporary file")
}

// commit moves the finished temporary file into place.
func (s *Storage) commit(tmpName, target string, overwrite bool) error {
	if !overwrite {
		// A hard link fails atomically if target exists. Fall back to a
		// check followed by rename on file systems without hard links.
		err := s.root.Link(tmpName, target)
		if err == nil {
			_ = s.root.Remove(tmpName)
			return nil
		}
		if errors.Is(err, fs.ErrExist) {
			if fi, lerr := s.root.Lstat(target); lerr == nil && fi.IsDir() {
				return ErrIsDir
			}
			return ErrExist
		}
		if err := s.checkTarget(target, false); err != nil {
			return err
		}
	} else if err := s.checkTarget(target, true); err != nil {
		return err
	}
	return mapErr(s.root.Rename(tmpName, target))
}
