// Package update checks GitHub for new HomeFS releases and replaces the
// running binary with a newer release.
package update

import (
	"regexp"
	"strings"
)

// releaseVersion matches a Git release tag such as v1.2.3 or v1.2.3-rc.1.
var releaseVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

// IsRelease reports whether v looks like a release tag such as v1.2.3 or
// v1.2.3-rc.1.
func IsRelease(v string) bool {
	return releaseVersion.MatchString(v)
}

// Compare compares the release versions a and b by semantic versioning
// precedence. It returns -1, 0 or +1, and ok = false if either of them is
// not a release version (see IsRelease).
func Compare(a, b string) (cmp int, ok bool) {
	if !IsRelease(a) || !IsRelease(b) {
		return 0, false
	}
	coreA, preA, _ := strings.Cut(a[1:], "-")
	coreB, preB, _ := strings.Cut(b[1:], "-")
	partsA := strings.Split(coreA, ".")
	partsB := strings.Split(coreB, ".")
	for i := range partsA {
		if c := compareNumeric(partsA[i], partsB[i]); c != 0 {
			return c, true
		}
	}
	return comparePrerelease(preA, preB), true
}

// Newer reports whether latest is a release version with a higher precedence
// than the release version current. It is false if either is not a release
// version (e.g. "dev" or "").
func Newer(latest, current string) bool {
	c, ok := Compare(latest, current)
	return ok && c > 0
}

// comparePrerelease compares prerelease suffixes (without the "-"). A
// version without a prerelease has a higher precedence than one with.
func comparePrerelease(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	idsA := strings.Split(a, ".")
	idsB := strings.Split(b, ".")
	for i := range min(len(idsA), len(idsB)) {
		x, y := idsA[i], idsB[i]
		numX, numY := isNumeric(x), isNumeric(y)
		var c int
		switch {
		case numX && numY:
			c = compareNumeric(x, y)
		case numX:
			// Numeric identifiers have a lower precedence.
			c = -1
		case numY:
			c = 1
		default:
			c = strings.Compare(x, y)
		}
		if c != 0 {
			return c
		}
	}
	switch {
	case len(idsA) < len(idsB):
		return -1
	case len(idsA) > len(idsB):
		return 1
	}
	return 0
}

// compareNumeric compares two strings of ASCII digits by their value,
// without overflowing on long numbers.
func compareNumeric(a, b string) int {
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
