package update

// WithMaxReleaseBody sets the maximum size of the release JSON.
func WithMaxReleaseBody(n int64) CheckerOption {
	return func(c *Checker) {
		c.maxBody = n
	}
}

// WithLimits sets the maximum sizes of checksums.txt, the archive and the
// binary in it.
func WithLimits(checksums, archive, binary int64) Option {
	return func(up *Updater) {
		up.maxChecksums = checksums
		up.maxArchive = archive
		up.maxBinary = binary
	}
}

var (
	FindChecksum = findChecksum
	VerifyBinary = verifyBinary
)
