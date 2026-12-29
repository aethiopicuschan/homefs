package share

import "crypto/rand"

// idLength is the length of a canonical UUID string.
const idLength = 36

// NewID returns a random (version 4) UUID as defined by RFC 9562 in its
// canonical lowercase form, e.g. "f47ac10b-58cc-4372-a567-0e02b2c3d479".
// 122 of its 128 bits come from crypto/rand, so share IDs cannot be guessed.
// Time-based versions (1, 6, 7) are deliberately not used: they leak the
// creation time (and possibly a MAC address) and carry less randomness.
func NewID() string {
	var b [16]byte
	// crypto/rand.Read never returns an error; it crashes the program if the
	// operating system cannot provide randomness.
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40 // version 4
	b[8] = b[8]&0x3f | 0x80 // variant 10 (RFC 9562)
	return formatID(b)
}

func formatID(b [16]byte) string {
	const hex = "0123456789abcdef"
	var out [idLength]byte
	j := 0
	for i, c := range b {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out[j] = '-'
			j++
		}
		out[j] = hex[c>>4]
		out[j+1] = hex[c&0x0f]
		j += 2
	}
	return string(out[:])
}

// ValidID reports whether id is a version 4 UUID in canonical lowercase form
// (8-4-4-4-12 hex digits, version digit 4, variant digit 8, 9, a or b). Any
// other string, including the uppercase or braced forms of a valid UUID, is
// rejected so that each share has exactly one URL.
func ValidID(id string) bool {
	if len(id) != idLength {
		return false
	}
	for i := range len(id) {
		c := id[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		case 14:
			if c != '4' {
				return false
			}
		case 19:
			if c != '8' && c != '9' && c != 'a' && c != 'b' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
	}
	return true
}
