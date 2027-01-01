package storage

// Exported aliases of unexported identifiers for the external test package.
const (
	TempPrefix = tempPrefix
	TrashDir   = trashDir
	// BrokenTrashAge is the age after which incomplete trash entries are
	// removed.
	BrokenTrashAge = brokenTrashAge
)

var (
	MapErr       = mapErr
	SortEntries  = sortEntries
	ZipEntryName = zipEntryName
	// MoveNoReplace exposes the atomic file move used by Move.
	MoveNoReplace = (*Storage).moveNoReplace
)
