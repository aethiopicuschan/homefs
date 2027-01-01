package server

import (
	"net/http"
	"slices"
	"strings"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

type listResponse struct {
	Path    string          `json:"path"`
	Entries []storage.Entry `json:"entries"`
}

type searchResponse struct {
	Entries   []storage.Entry `json:"entries"`
	Truncated bool            `json:"truncated"`
}

type entryResponse struct {
	Entry storage.Entry `json:"entry"`
}

type entriesResponse struct {
	Entries []storage.Entry `json:"entries"`
}

type pathRequest struct {
	Path string `json:"path"`
}

type moveRequest struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type deleteRequest struct {
	Paths []string `json:"paths"`
}

// entryPath converts a cleaned os.Root name into an API path ("" for root).
func entryPath(name string) string {
	if name == "." {
		return ""
	}
	return name
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	st := userStorage(r)
	p := r.URL.Query().Get("path")
	name, err := storage.Clean(p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	entries, err := st.List(name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if entries == nil {
		entries = []storage.Entry{}
	}
	writeJSON(w, http.StatusOK, listResponse{Path: entryPath(name), Entries: entries})
}

// handleStat returns the entry at path. The UI uses it to detect upload
// conflicts before sending a large body: a 409 answered mid-upload may never
// reach the browser, because the server closes the connection while the
// client is still sending.
func (s *Server) handleStat(w http.ResponseWriter, r *http.Request) {
	st := userStorage(r)
	e, err := st.Stat(r.URL.Query().Get("path"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, entryResponse{Entry: e})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	st := userStorage(r)
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	if query == "" {
		writeError(w, http.StatusBadRequest, "missing search query")
		return
	}
	entries, err := st.Search(r.Context(), q.Get("path"), query, SearchLimit+1)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	resp := searchResponse{Entries: entries}
	if len(entries) > SearchLimit {
		resp.Entries = entries[:SearchLimit]
		resp.Truncated = true
	}
	if resp.Entries == nil {
		resp.Entries = []storage.Entry{}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	st := userStorage(r)
	u, err := st.Usage()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := st.TrashList()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, usageResponse{
		Usage:      u,
		Low:        u.Low(),
		TrashItems: len(items),
		TrashSize:  trashSize(items),
	})
}

func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request) {
	st := userStorage(r)
	var req pathRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := st.Mkdir(req.Path); err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := st.Stat(req.Path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, entryResponse{Entry: e})
}

func (s *Server) handleMove(w http.ResponseWriter, r *http.Request) {
	st := userStorage(r)
	var req moveRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := st.Move(req.From, req.To); err != nil {
		s.fail(w, r, err)
		return
	}
	// Share links follow the file (or the files below a moved directory).
	// Move succeeded, so both paths are valid.
	from, _ := storage.Clean(req.From)
	to, _ := storage.Clean(req.To)
	s.sharesChanged(r, s.shares.Moved(currentUser(r).HomeDir(), from, to))
	e, err := st.Stat(req.To)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, entryResponse{Entry: e})
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	st := userStorage(r)
	var req deleteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Paths) == 0 {
		writeError(w, http.StatusBadRequest, "no paths given")
		return
	}
	names := make([]string, 0, len(req.Paths))
	for _, p := range req.Paths {
		name, err := storage.Clean(p)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if name == "." {
			s.fail(w, r, storage.ErrIsRoot)
			return
		}
		names = append(names, name)
	}
	// With the trash, the response lists the trashed items so that the UI
	// can undo the deletion.
	trashed := make([]storage.TrashItem, 0, len(names))
	for _, name := range pruneNested(names) {
		if s.cfg.Trash.Enabled {
			it, err := st.Trash(name, s.now())
			if err != nil {
				s.fail(w, r, err)
				return
			}
			trashed = append(trashed, it)
		} else if err := st.Remove(name); err != nil {
			s.fail(w, r, err)
			return
		}
		// Share links end with the deletion, also when the item is
		// restored later.
		s.sharesChanged(r, s.shares.Removed(currentUser(r).HomeDir(), name))
	}
	if !s.cfg.Trash.Enabled {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, trashItemsResponse{Items: trashed})
}

// pruneNested sorts and deduplicates names and drops every name that lies
// inside another one, since removing the ancestor removes it too.
func pruneNested(names []string) []string {
	names = slices.Clone(names)
	slices.Sort(names)
	names = slices.Compact(names)
	out := names[:0]
	for _, n := range names {
		// After sorting, an ancestor "a" precedes every "a/..." entry, but
		// unrelated names such as "a-b" may sit between them, so check all
		// kept names.
		nested := slices.ContainsFunc(out, func(kept string) bool {
			return strings.HasPrefix(n, kept+"/")
		})
		if !nested {
			out = append(out, n)
		}
	}
	return out
}
