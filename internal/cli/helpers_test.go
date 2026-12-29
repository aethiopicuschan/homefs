package cli_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/aethiopicuschan/homefs/internal/cli"
)

// syncBuffer is a bytes.Buffer safe for concurrent writers.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// env returns a getenv function backed by vars.
func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

// result is the outcome of one CLI invocation.
type result struct {
	code   int
	stdout string
	stderr string
}

// run invokes the CLI with stdin and getenv.
func run(t *testing.T, args []string, stdin string, getenv func(string) string, hooks cli.Hooks) result {
	t.Helper()
	var stdout, stderr syncBuffer
	code := cli.RunWithHooks(context.Background(), args, strings.NewReader(stdin), &stdout, &stderr, getenv, hooks)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

const testPassword = "s3cret-password"

var testHash = sync.OnceValue(func() string {
	h, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		panic(err)
	}
	return string(h)
})

// writeFile writes content to dir/name and returns its path.
func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

// validConfig returns a minimal valid configuration for dataDir.
func validConfig(dataDir string, extra string) string {
	return `listen = "127.0.0.1:0"
data_dir = "` + filepath.ToSlash(dataDir) + `"
` + extra + `
[[users]]
name = "alice"
password_hash = "` + testHash() + `"

[[users]]
name = "guest"
password_hash = "` + testHash() + `"
read_only = true
`
}
