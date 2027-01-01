package storage

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

// The trash lives in trashDir at the top of the storage, one directory per
// trashed item:
//
//	.homefs-trash/<id>/info.json  where it came from and when (trashInfo)
//	.homefs-trash/<id>/item       the file or directory itself
//
// Trashing renames the item within the same directory tree, so it is instant
// even for large folders and never copies data.
const (
	trashInfoName = "info.json"
	trashItemName = "item"
	// trashIDLen is the length of trash IDs in hex digits.
	trashIDLen = 24
	// maxTrashInfo bounds the size of an info file.
	maxTrashInfo = 64 << 10
	// brokenTrashAge is the age after which trash entries without an info
	// file or an item (left behind by a crash while trashing) are removed.
	brokenTrashAge = time.Hour
)

// TrashItem describes an item in the trash.
type TrashItem struct {
	// ID identifies the item in the trash.
	ID string `json:"id"`
	// Name is the base name of the item.
	Name string `json:"name"`
	// Path is the path the item was deleted from, relative to the root.
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
	// Size is the size of the file, or the total size of the files in the
	// directory, when the item was deleted.
	Size      int64     `json:"size"`
	DeletedAt time.Time `json:"deletedAt"`
}

// trashInfo is the contents of an info file.
type trashInfo struct {
	Path      string    `json:"path"`
	IsDir     bool      `json:"isDir"`
	Size      int64     `json:"size"`
	DeletedAt time.Time `json:"deletedAt"`
}

// validTrashID reports whether id has the form of a trash ID, so that it is
// safe to use as a file name.
func validTrashID(id string) bool {
	if len(id) != trashIDLen {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// trashEntry returns the directory of the trash entry id.
func trashEntry(id string) string {
	return trashDir + "/" + id
}

// Trash moves p into the trash, recording now as the time of deletion.
// Symbolic links are trashed, not followed.
func (s *Storage) Trash(p string, now time.Time) (TrashItem, error) {
	name, err := Clean(p)
	if err != nil {
		return TrashItem{}, err
	}
	if name == "." {
		return TrashItem{}, ErrIsRoot
	}
	fi, err := s.root.Lstat(name)
	if err != nil {
		return TrashItem{}, mapErr(err)
	}
	info := trashInfo{Path: name, IsDir: fi.IsDir(), DeletedAt: now.UTC()}
	switch {
	case fi.IsDir():
		info.Size = s.treeSize(name)
	case fi.Mode().IsRegular():
		info.Size = fi.Size()
	}
	if err := s.root.MkdirAll(trashDir, dirPerm); err != nil {
		return TrashItem{}, mkdirAllErr(err)
	}
	id, err := s.createTrashEntry()
	if err != nil {
		return TrashItem{}, err
	}
	entry := trashEntry(id)
	// Write the info first: a crash before the rename below then leaves an
	// entry without an item, which PurgeTrash removes, instead of an item
	// nobody knows the origin of.
	if err := s.writeTrashInfo(entry, info); err != nil {
		_ = s.root.RemoveAll(entry)
		return TrashItem{}, err
	}
	if err := s.root.Rename(name, entry+"/"+trashItemName); err != nil {
		_ = s.root.RemoveAll(entry)
		return TrashItem{}, mapErr(err)
	}
	return info.item(id), nil
}

func (info trashInfo) item(id string) TrashItem {
	return TrashItem{
		ID:        id,
		Name:      path.Base(info.Path),
		Path:      info.Path,
		IsDir:     info.IsDir,
		Size:      info.Size,
		DeletedAt: info.DeletedAt,
	}
}

// treeSize returns the total size of the regular files below the directory
// name, without following symbolic links. Unreadable parts are skipped.
func (s *Storage) treeSize(name string) int64 {
	var size int64
	_ = fs.WalkDir(s.root.FS(), name, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			size += fi.Size()
		}
		return nil
	})
	return size
}

// createTrashEntry creates the directory of a new trash entry and returns
// its ID.
func (s *Storage) createTrashEntry() (string, error) {
	for range 10 {
		var b [trashIDLen / 2]byte
		_, _ = rand.Read(b[:])
		id := hex.EncodeToString(b[:])
		err := s.root.Mkdir(trashEntry(id), dirPerm)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", mapErr(err)
		}
		return id, nil
	}
	return "", errors.New("storage: cannot create trash entry")
}

func (s *Storage) writeTrashInfo(entry string, info trashInfo) error {
	data, err := json.Marshal(info)
	if err != nil {
		return err
	}
	f, err := s.root.OpenFile(entry+"/"+trashInfoName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, filePerm)
	if err != nil {
		return mapErr(err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return mapErr(err)
}

// readTrashInfo reads the info file of the trash entry id and checks that
// the item is present.
func (s *Storage) readTrashInfo(id string) (trashInfo, error) {
	entry := trashEntry(id)
	f, err := s.root.Open(entry + "/" + trashInfoName)
	if err != nil {
		return trashInfo{}, mapErr(err)
	}
	defer f.Close()
	var info trashInfo
	if err := json.NewDecoder(io.LimitReader(f, maxTrashInfo)).Decode(&info); err != nil {
		return trashInfo{}, ErrNotFound
	}
	// The path is only ever written by Trash, but check it anyway before
	// it is used to restore the item.
	if name, err := Clean(info.Path); err != nil || name != info.Path || name == "." {
		return trashInfo{}, ErrNotFound
	}
	if _, err := s.root.Lstat(entry + "/" + trashItemName); err != nil {
		return trashInfo{}, mapErr(err)
	}
	return info, nil
}

// trashIDs returns the IDs of the entries in the trash (none if there is no
// trash yet).
func (s *Storage) trashIDs() ([]string, error) {
	f, err := s.root.Open(trashDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, mapErr(err)
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, mapErr(err)
	}
	ids := names[:0]
	for _, n := range names {
		if validTrashID(n) {
			ids = append(ids, n)
		}
	}
	return ids, nil
}

// TrashList returns the items in the trash, most recently deleted first.
// Incomplete entries are omitted.
func (s *Storage) TrashList() ([]TrashItem, error) {
	ids, err := s.trashIDs()
	if err != nil {
		return nil, err
	}
	items := make([]TrashItem, 0, len(ids))
	for _, id := range ids {
		info, err := s.readTrashInfo(id)
		if err != nil {
			continue
		}
		items = append(items, info.item(id))
	}
	slices.SortFunc(items, func(a, b TrashItem) int {
		return cmp.Or(b.DeletedAt.Compare(a.DeletedAt), strings.Compare(a.ID, b.ID))
	})
	return items, nil
}

// Restore moves the trash item id back to the path it was deleted from,
// creating missing parent directories. It returns ErrExist if something
// exists at that path by now, and ErrNotFound for unknown IDs.
func (s *Storage) Restore(id string) (TrashItem, error) {
	if !validTrashID(id) {
		return TrashItem{}, ErrNotFound
	}
	info, err := s.readTrashInfo(id)
	if err != nil {
		return TrashItem{}, err
	}
	if parent := path.Dir(info.Path); parent != "." {
		if err := s.root.MkdirAll(parent, dirPerm); err != nil {
			return TrashItem{}, mkdirAllErr(err)
		}
	}
	entry := trashEntry(id)
	if err := s.renameNoReplace(entry+"/"+trashItemName, info.Path); err != nil {
		return TrashItem{}, err
	}
	_ = s.root.RemoveAll(entry)
	return info.item(id), nil
}

// renameNoReplace renames from to to, failing with ErrExist if to exists.
// Like Move, it uses a hard link for regular files so that a file created
// concurrently at to is never replaced.
func (s *Storage) renameNoReplace(from, to string) error {
	fi, err := s.root.Lstat(from)
	if err != nil {
		return mapErr(err)
	}
	if _, err := s.root.Lstat(to); err == nil {
		return ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return mapErr(err)
	}
	if fi.Mode().IsRegular() {
		switch err := s.moveNoReplace(from, to); {
		case err == nil:
			return nil
		case !errors.Is(err, errors.ErrUnsupported):
			return err
		}
	}
	return mapErr(s.root.Rename(from, to))
}

// DeleteTrash permanently deletes the trash item id. It returns ErrNotFound
// for unknown IDs.
func (s *Storage) DeleteTrash(id string) error {
	if !validTrashID(id) {
		return ErrNotFound
	}
	entry := trashEntry(id)
	if _, err := s.root.Lstat(entry); err != nil {
		return mapErr(err)
	}
	return mapErr(s.root.RemoveAll(entry))
}

// EmptyTrash permanently deletes every item in the trash and returns the
// number of items deleted.
func (s *Storage) EmptyTrash(ctx context.Context) (int, error) {
	return s.purgeTrash(ctx, func(trashInfo, error) bool { return true })
}

// PurgeTrash permanently deletes the trash items deleted before cutoff, and
// entries left incomplete by a crash. It returns the number of items
// deleted. It stops with ctx.Err() once ctx is done.
func (s *Storage) PurgeTrash(ctx context.Context, cutoff time.Time) (int, error) {
	return s.purgeTrash(ctx, func(info trashInfo, err error) bool {
		if err != nil {
			return true
		}
		return info.DeletedAt.Before(cutoff)
	})
}

// purgeTrash deletes the trash entries for which del returns true. del gets
// the info of the entry, or an error for incomplete ones; those are only
// passed once they are older than brokenTrashAge, since Trash may still be
// working on them.
func (s *Storage) purgeTrash(ctx context.Context, del func(trashInfo, error) bool) (int, error) {
	ids, err := s.trashIDs()
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		entry := trashEntry(id)
		info, infoErr := s.readTrashInfo(id)
		if infoErr != nil {
			fi, err := s.root.Lstat(entry)
			if err != nil || time.Since(fi.ModTime()) < brokenTrashAge {
				continue
			}
		}
		if !del(info, infoErr) {
			continue
		}
		if err := s.root.RemoveAll(entry); err != nil {
			return deleted, mapErr(err)
		}
		// Incomplete entries are cleaned up, not counted as items.
		if infoErr == nil {
			deleted++
		}
	}
	return deleted, nil
}
