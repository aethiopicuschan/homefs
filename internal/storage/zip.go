package storage

import (
	"archive/zip"
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"
)

// zipRootName is the top-level folder name used when archiving the root.
const zipRootName = "homefs"

// WriteZip streams a zip archive of p to w. For a directory, entries are
// placed under a folder named after the directory ("homefs" for the root);
// a single file is archived under its own name. Temporary upload files and
// special files are skipped, symbolic links to files inside the root are
// archived as regular files, and symbolic links to directories are not
// followed (avoiding loops).
func (s *Storage) WriteZip(w io.Writer, p string) error {
	name, err := Clean(p)
	if err != nil {
		return err
	}
	fi, err := s.root.Stat(name)
	if err != nil {
		return mapErr(err)
	}
	zw := zip.NewWriter(w)
	switch {
	case fi.Mode().IsRegular():
		err = addZipFile(zw, s.root.FS(), name, path.Base(name), fi)
	case fi.IsDir():
		base := zipRootName
		if name != "." {
			base = path.Base(name)
		}
		err = s.zipDir(zw, name, base)
	default:
		err = ErrNotFound
	}
	if err != nil {
		return err
	}
	return zw.Close()
}

func (s *Storage) zipDir(zw *zip.Writer, name, base string) error {
	sub, err := s.root.OpenRoot(name)
	if err != nil {
		return mapErr(err)
	}
	defer sub.Close()
	fsys := sub.FS()
	return fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p != "." && skippable(err) {
				return nil
			}
			return mapErr(err)
		}
		if p != "." && hidden(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		zipName := base
		if p != "." {
			zipName = base + "/" + p
		}
		switch {
		case d.IsDir():
			info, err := d.Info()
			if err != nil {
				if skippable(err) {
					return fs.SkipDir
				}
				return mapErr(err)
			}
			hdr := &zip.FileHeader{Name: zipEntryName(zipName) + "/", Modified: info.ModTime()}
			hdr.SetMode(fs.ModeDir | dirPerm)
			_, err = zw.CreateHeader(hdr)
			return err
		case d.Type()&fs.ModeSymlink != 0:
			// Follow only links to regular files; sub.FS() refuses links
			// leading outside the archived directory.
			info, err := fs.Stat(fsys, p)
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
			return addZipFile(zw, fsys, p, zipName, info)
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				if skippable(err) {
					return nil
				}
				return mapErr(err)
			}
			return addZipFile(zw, fsys, p, zipName, info)
		}
		return nil
	})
}

// zipEntryName makes a slash path safe as a zip entry name. File names on
// Linux may contain backslashes, which Windows extractors treat as path
// separators; a name such as `..\..\evil.bat` would then be written outside
// the extraction directory ("zip slip"). Backslashes are replaced by "_".
// Components are never "." or ".." (the file system does not allow such
// names), so after the replacement no component can climb up.
func zipEntryName(name string) string {
	return strings.ReplaceAll(name, `\`, "_")
}

// skippable reports errors caused by concurrent removal or missing
// permissions, which should not abort an archive mid-stream.
func skippable(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission)
}

func addZipFile(zw *zip.Writer, fsys fs.FS, name, zipName string, info fs.FileInfo) error {
	f, err := fsys.Open(name)
	if err != nil {
		if skippable(err) {
			return nil
		}
		return mapErr(err)
	}
	defer f.Close()
	// Re-check on the opened file in case it was replaced meanwhile.
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil
	}
	hdr := &zip.FileHeader{
		Name:     zipEntryName(zipName),
		Method:   zip.Deflate,
		Modified: info.ModTime(),
	}
	hdr.SetMode(filePerm)
	hdr.UncompressedSize64 = uint64(max(info.Size(), 0))
	dst, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, f)
	return err
}
