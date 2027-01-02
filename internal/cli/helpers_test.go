package cli_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/aethiopicuschan/homefs/internal/cli"
	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/userdb"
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

// newConfig returns a minimal configuration for dataDir without users, as
// "homefs init" writes it now.
func newConfig(dataDir string, extra string) string {
	return `listen = "127.0.0.1:0"
data_dir = "` + filepath.ToSlash(dataDir) + `"
` + extra
}

// testUsers are the users of validConfig.
func testUsers() []config.User {
	return []config.User{
		{Name: "alice", PasswordHash: testHash()},
		{Name: "guest", PasswordHash: testHash(), ReadOnly: true},
	}
}

// writeUsers creates the users file in dataDir holding users.
func writeUsers(t *testing.T, dataDir string, users ...config.User) string {
	t.Helper()
	require.NoError(t, userdb.Create(dataDir, users))
	return userdb.Path(dataDir)
}

// readUsers returns the users in the users file of dataDir.
func readUsers(t *testing.T, dataDir string) []config.User {
	t.Helper()
	users, err := userdb.Read(userdb.Path(dataDir))
	require.NoError(t, err)
	return users
}

// validConfig returns a minimal valid configuration for dataDir with the
// users alice and guest (read-only) in it, as older versions wrote it; serve
// moves them to the users file.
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

// fakeRelease serves a GitHub API "latest release" answer for tag and the
// release assets of a linux/amd64 binary that is a shell script printing
// "homefs <tag>". It returns the URLs of the API and the downloads and a
// counter of all requests.
func fakeRelease(t *testing.T, tag string) (apiURL, downloadURL string, requests *atomic.Int64) {
	t.Helper()
	return fakeReleases(t, tag, tag)
}

// fakeReleases is like fakeRelease, with latest as the latest release and
// assets for each of tags.
func fakeReleases(t *testing.T, latest string, tags ...string) (apiURL, downloadURL string, requests *atomic.Int64) {
	t.Helper()
	files := map[string][]byte{
		"/releases/latest": fmt.Appendf(nil, `{"tag_name":%q}`, latest),
	}
	for _, tag := range tags {
		name := "homefs_" + tag + "_linux_amd64"
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		tw := tar.NewWriter(zw)
		script := "#!/bin/sh\necho \"homefs " + tag + "\"\n"
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(script))}))
		_, err := tw.Write([]byte(script))
		require.NoError(t, err)
		require.NoError(t, tw.Close())
		require.NoError(t, zw.Close())
		archive := buf.Bytes()
		files["/download/"+tag+"/"+name+".tar.gz"] = archive
		files["/download/"+tag+"/checksums.txt"] = fmt.Appendf(nil, "%x  %s.tar.gz\n", sha256.Sum256(archive), name)
	}
	requests = new(atomic.Int64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/releases/latest", srv.URL + "/download", requests
}

// appendFile appends text to the file at path.
func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString(text)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}
