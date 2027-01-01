package server

import (
	"errors"
	"net/http"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

// maxTrashIDs bounds the IDs of one restore or delete request.
const maxTrashIDs = 10000

type trashResponse struct {
	// Enabled reports whether deleting moves files to the trash.
	Enabled bool `json:"enabled"`
	// RetentionDays is the number of days after which items are deleted
	// for good (0: kept until deleted by hand).
	RetentionDays int                 `json:"retentionDays"`
	Items         []storage.TrashItem `json:"items"`
	// Size is the total size of the items.
	Size int64 `json:"size"`
}

type trashItemsResponse struct {
	Items []storage.TrashItem `json:"items"`
}

type trashIDsRequest struct {
	IDs []string `json:"ids"`
}

type emptyTrashResponse struct {
	Deleted int `json:"deleted"`
}

// usageResponse is the capacity of the file system plus what the trash of
// the user's home takes up of it.
type usageResponse struct {
	storage.Usage
	// Low reports whether the space left is low (see storage.Usage.Low).
	Low bool `json:"low"`
	// TrashItems and TrashSize are the number and total size of the items
	// in the trash.
	TrashItems int   `json:"trashItems"`
	TrashSize  int64 `json:"trashSize"`
}

func trashSize(items []storage.TrashItem) int64 {
	var n int64
	for _, it := range items {
		n += it.Size
	}
	return n
}

func (s *Server) handleTrash(w http.ResponseWriter, r *http.Request) {
	items, err := userStorage(r).TrashList()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, trashResponse{
		Enabled:       s.cfg.Trash.Enabled,
		RetentionDays: s.cfg.Trash.RetentionDays,
		Items:         items,
		Size:          trashSize(items),
	})
}

// decodeTrashIDs decodes the IDs of a restore or delete request. It writes
// the error response itself and returns false on failure.
func decodeTrashIDs(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	var req trashIDsRequest
	if !decodeJSON(w, r, &req) {
		return nil, false
	}
	switch {
	case len(req.IDs) == 0:
		writeError(w, http.StatusBadRequest, "no items given")
		return nil, false
	case len(req.IDs) > maxTrashIDs:
		writeError(w, http.StatusBadRequest, "too many items")
		return nil, false
	}
	return req.IDs, true
}

// handleRestore moves trash items back to where they were deleted from. It
// stops at the first item that cannot be restored (e.g. 409 when something
// exists at its path by now); the items before it stay restored.
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	ids, ok := decodeTrashIDs(w, r)
	if !ok {
		return
	}
	st := userStorage(r)
	restored := make([]storage.TrashItem, 0, len(ids))
	for _, id := range ids {
		it, err := st.Restore(id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		restored = append(restored, it)
	}
	writeJSON(w, http.StatusOK, trashItemsResponse{Items: restored})
}

// handleDeleteTrash deletes trash items for good. Items that are gone
// already (e.g. deleted in another tab) are skipped.
func (s *Server) handleDeleteTrash(w http.ResponseWriter, r *http.Request) {
	ids, ok := decodeTrashIDs(w, r)
	if !ok {
		return
	}
	st := userStorage(r)
	for _, id := range ids {
		if err := st.DeleteTrash(id); err != nil && !errors.Is(err, storage.ErrNotFound) {
			s.fail(w, r, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleEmptyTrash(w http.ResponseWriter, r *http.Request) {
	n, err := userStorage(r).EmptyTrash(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, emptyTrashResponse{Deleted: n})
}
