package storage

import (
	"context"
	"io/fs"
	"path"
	"strings"
)

// Search returns entries below directory p whose names contain query
// (case-insensitive), in lexical walk order. At most limit entries are
// returned; limit <= 0 means no limit. Symbolic links to directories are not
// descended into. The walk stops with ctx.Err() once ctx is done.
func (s *Storage) Search(ctx context.Context, p, query string, limit int) ([]Entry, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil, ErrInvalidPath
	}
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
	fsys := s.root.FS()
	entries := []Entry{}
	err = fs.WalkDir(fsys, name, func(p string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			if p != name && skippable(err) {
				return nil
			}
			return mapErr(err)
		}
		if p == name {
			return nil
		}
		if hidden(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.Contains(strings.ToLower(d.Name()), query) {
			return nil
		}
		var info fs.FileInfo
		if d.Type()&fs.ModeSymlink != 0 {
			info, err = fs.Stat(fsys, p)
		} else {
			info, err = d.Info()
		}
		if err != nil || !usable(info) {
			return nil
		}
		entries = append(entries, newEntry(path.Clean(p), info))
		if limit > 0 && len(entries) >= limit {
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}
