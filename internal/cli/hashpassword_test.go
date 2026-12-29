package cli_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/crypto/bcrypt"

	"github.com/aethiopicuschan/homefs/internal/cli"
)

func TestHashPassword(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		stdin      string
		reader     cli.PasswordReader
		wantCode   int
		wantPass   string
		wantStderr string
	}{
		{name: "stdin line", stdin: "hunter22\n", wantCode: 0, wantPass: "hunter22"},
		{name: "stdin crlf", stdin: "hunter22\r\n", wantCode: 0, wantPass: "hunter22"},
		{name: "stdin without newline", stdin: "pass word", wantCode: 0, wantPass: "pass word"},
		{name: "only first line is used", stdin: "first\nsecond\n", wantCode: 0, wantPass: "first"},
		{name: "empty stdin", stdin: "", wantCode: 1, wantStderr: "no password given"},
		{name: "empty line", stdin: "\n", wantCode: 1, wantStderr: "password must not be empty"},
		{name: "too long", stdin: strings.Repeat("x", 73) + "\n", wantCode: 1, wantStderr: "at most 72 bytes"},
		{
			name: "injected reader asks for confirmation",
			reader: func(prompt string, confirm bool) (string, error) {
				if !confirm || prompt == "" {
					return "", errors.New("confirmation expected")
				}
				return "from-terminal", nil
			},
			wantCode: 0, wantPass: "from-terminal",
		},
		{
			name:       "reader error",
			reader:     func(string, bool) (string, error) { return "", errors.New("passwords do not match") },
			wantCode:   1,
			wantStderr: "homefs hash-password: passwords do not match",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res := run(t, []string{"hash-password"}, tt.stdin, env(nil), cli.Hooks{ReadPassword: tt.reader})
			assert.Equal(t, tt.wantCode, res.code, res.stderr)
			if tt.wantCode != 0 {
				assert.Contains(t, res.stderr, tt.wantStderr)
				assert.Empty(t, res.stdout)
				return
			}
			hash := strings.TrimSuffix(res.stdout, "\n")
			assert.True(t, strings.HasPrefix(hash, "$2"), hash)
			assert.NotContains(t, hash, "\n")
			assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte(tt.wantPass)))
		})
	}
}
