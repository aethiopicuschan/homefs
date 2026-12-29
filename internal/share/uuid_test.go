package share_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/share"
)

func TestNewID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		count int
	}{
		{name: "one", count: 1},
		{name: "many", count: 2000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			seen := make(map[string]bool, tt.count)
			for range tt.count {
				id := share.NewID()
				require.True(t, share.ValidID(id), id)
				assert.Equal(t, byte('4'), id[14], "version")
				assert.Contains(t, "89ab", string(id[19]), "variant")
				assert.Equal(t, strings.ToLower(id), id)
				assert.False(t, seen[id], "duplicate id")
				seen[id] = true
			}
		})
	}
}

func TestNewIDBitsVary(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		pos  int
	}{
		{name: "first digit", pos: 0},
		{name: "after version", pos: 15},
		{name: "variant digit varies within 8-b", pos: 19},
		{name: "last digit", pos: 35},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			seen := map[byte]bool{}
			for range 500 {
				seen[share.NewID()[tt.pos]] = true
			}
			assert.Greater(t, len(seen), 2, "digit at %d looks constant", tt.pos)
		})
	}
}

func TestFormatID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   [16]byte
		want string
	}{
		{name: "zero", want: "00000000-0000-0000-0000-000000000000"},
		{
			name: "rfc 9562 example",
			in:   [16]byte{0x91, 0x91, 0x08, 0xf7, 0x52, 0xd1, 0x43, 0x20, 0x9b, 0xac, 0xf8, 0x47, 0xdb, 0x41, 0x48, 0xa8},
			want: "919108f7-52d1-4320-9bac-f847db4148a8",
		},
		{name: "all ones", in: [16]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, want: "ffffffff-ffff-ffff-ffff-ffffffffffff"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, share.FormatID(tt.in))
		})
	}
}

func TestValidID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		id   string
		want bool
	}{
		{name: "valid", id: "919108f7-52d1-4320-9bac-f847db4148a8", want: true},
		{name: "variant 8", id: "919108f7-52d1-4320-8bac-f847db4148a8", want: true},
		{name: "variant a", id: "919108f7-52d1-4320-abac-f847db4148a8", want: true},
		{name: "variant b", id: "919108f7-52d1-4320-bbac-f847db4148a8", want: true},
		{name: "empty", id: ""},
		{name: "uppercase", id: "919108F7-52D1-4320-9BAC-F847DB4148A8"},
		{name: "one uppercase digit", id: "919108f7-52d1-4320-9bac-f847db4148A8"},
		{name: "version 1", id: "919108f7-52d1-1320-9bac-f847db4148a8"},
		{name: "version 7", id: "919108f7-52d1-7320-9bac-f847db4148a8"},
		{name: "variant c", id: "919108f7-52d1-4320-cbac-f847db4148a8"},
		{name: "variant 7", id: "919108f7-52d1-4320-7bac-f847db4148a8"},
		{name: "nil uuid", id: "00000000-0000-0000-0000-000000000000"},
		{name: "no dashes", id: "919108f752d143209bacf847db4148a8"},
		{name: "braces", id: "{919108f7-52d1-4320-9bac-f847db4148a8}"},
		{name: "urn", id: "urn:uuid:919108f7-52d1-4320-9bac-f847db4148a8"},
		{name: "dash moved", id: "919108f752-d1-4320-9bac-f847db4148a8"},
		{name: "too short", id: "919108f7-52d1-4320-9bac-f847db4148a"},
		{name: "too long", id: "919108f7-52d1-4320-9bac-f847db4148a80"},
		{name: "non hex", id: "919108g7-52d1-4320-9bac-f847db4148a8"},
		{name: "traversal", id: "../../../../../../../../../etc/passw"},
		{name: "trailing newline", id: "919108f7-52d1-4320-9bac-f847db4148a\n"},
		{name: "multibyte", id: "919108f7-52d1-4320-9bac-f847db4148é"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, share.ValidID(tt.id))
		})
	}
}
