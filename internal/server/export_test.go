package server

// Exported for tests in package server_test.
var (
	ContentDisposition = contentDisposition
	InlineType         = inlineType
	AttachmentType     = attachmentType
	PruneNested        = pruneNested
	ErrorStatus        = errorStatus
)

// Exported share helpers for tests.
var (
	CountsAsDownload = countsAsDownload
	RangeStart       = rangeStart
	IfRangeMatches   = ifRangeMatches
	RedactPath       = redactPath
	PreviewKind      = previewKind
)

// WithShareHashCost sets the bcrypt cost of share passwords, so that tests
// can use the minimum cost.
func WithShareHashCost(cost int) Option {
	return func(s *Server) {
		s.shareCost = cost
	}
}
