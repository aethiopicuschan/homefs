package server

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

// maxPathField bounds the size of the "path" text part of an upload.
const maxPathField = 8 << 10

// trackingReader remembers the first read error of the request body, so that
// client-side failures (aborted or malformed uploads) can be told apart from
// storage failures.
type trackingReader struct {
	r   io.Reader
	err error
}

func (t *trackingReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && t.err == nil {
		t.err = err
	}
	return n, err
}

// handleUpload streams multipart/form-data uploads into the directory given
// by the "path" query parameter. For each file, an optional preceding text
// part named "path" carries the file's path relative to that directory (used
// for folder uploads, because browsers' filenames lose the directory part);
// otherwise the part's file name is used.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	st := userStorage(r)
	q := r.URL.Query()
	dir := q.Get("path")
	overwrite := q.Get("overwrite") == "1"

	if limit := s.cfg.MaxUploadSize; limit > 0 {
		if r.ContentLength > limit {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
	}
	// Check the target directory before reading the body.
	if e, err := st.Stat(dir); err != nil {
		s.fail(w, r, err)
		return
	} else if !e.IsDir {
		s.fail(w, r, storage.ErrNotDir)
		return
	}
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "expected multipart/form-data")
		return
	}

	entries := []storage.Entry{}
	relPath := ""
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			s.uploadFail(w, r, err, true)
			return
		}
		fileName := part.FileName()
		switch {
		case fileName == "" && part.FormName() == "path":
			b, err := io.ReadAll(io.LimitReader(part, maxPathField+1))
			if err != nil {
				s.uploadFail(w, r, err, true)
				return
			}
			if len(b) > maxPathField {
				writeError(w, http.StatusBadRequest, storage.ErrInvalidPath.Error())
				return
			}
			relPath = string(b)
		case fileName != "" || part.FormName() == "file":
			name := relPath
			relPath = ""
			if strings.Trim(name, "/") == "" {
				name = fileName
			}
			body := &trackingReader{r: part}
			e, err := st.Save(dir, name, body, overwrite)
			if err != nil {
				s.uploadFail(w, r, err, body.err != nil && errors.Is(err, body.err))
				return
			}
			entries = append(entries, e)
		}
		_ = part.Close()
	}
	if len(entries) == 0 {
		writeError(w, http.StatusBadRequest, "no files in upload")
		return
	}
	writeJSON(w, http.StatusOK, entriesResponse{Entries: entries})
}

// uploadFail reports an upload error. clientErr marks errors caused by
// reading the request body.
func (s *Server) uploadFail(w http.ResponseWriter, r *http.Request, err error, clientErr bool) {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	if clientErr {
		writeError(w, http.StatusBadRequest, "malformed or interrupted upload")
		return
	}
	s.fail(w, r, err)
}
