package storage

// Exported aliases of unexported identifiers for the external test package.
const TempPrefix = tempPrefix

var (
	MapErr       = mapErr
	SortEntries  = sortEntries
	ZipEntryName = zipEntryName
	// MoveNoReplace exposes the atomic file move used by Move.
	MoveNoReplace = (*Storage).moveNoReplace
)
