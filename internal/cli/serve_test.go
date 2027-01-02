package cli_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/cli"
	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/server"
	"github.com/aethiopicuschan/homefs/internal/update"
	"github.com/aethiopicuschan/homefs/internal/userdb"
)

// writeCert writes a self-signed certificate for 127.0.0.1 into dir.
func writeCert(t *testing.T, dir string) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "homefs test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	certFile = writeFile(t, dir, "cert.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))
	keyFile = writeFile(t, dir, "key.pem", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})))
	return certFile, keyFile
}

// startServe runs serve with args and vars until the returned stop function
// is called. stop returns the exit code and the log output.
func startServe(t *testing.T, args []string, vars map[string]string) (addr net.Addr, stop func() (int, string)) {
	t.Helper()
	addr, _, stop = startServePublic(t, args, vars)
	return addr, stop
}

// startServePublic is like startServe and also returns the address of the
// public listener (nil if there is none).
func startServePublic(t *testing.T, args []string, vars map[string]string) (addr, publicAddr net.Addr, stop func() (int, string)) {
	t.Helper()
	return startServeHooks(t, args, vars, cli.Hooks{})
}

// startServeHooks is like startServePublic with extra hooks (the listen
// hooks are set by it).
func startServeHooks(t *testing.T, args []string, vars map[string]string, hooks cli.Hooks) (addr, publicAddr net.Addr, stop func() (int, string)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	publicc := make(chan net.Addr, 1)
	done := make(chan int, 1)
	var stdout, stderr syncBuffer
	go func() {
		hooks.OnListen = func(a net.Addr) { addrc <- a }
		hooks.OnPublicListen = func(a net.Addr) { publicc <- a }
		done <- cli.RunWithHooks(ctx, args, strings.NewReader(""), &stdout, &stderr, env(vars), hooks)
	}()
	select {
	case addr = <-addrc:
	case code := <-done:
		cancel()
		require.FailNow(t, "serve exited early", "code %d: %s", code, stderr.String())
	case <-time.After(10 * time.Second):
		cancel()
		require.FailNow(t, "serve did not start", stderr.String())
	}
	// The public listener is reported before the main one.
	select {
	case publicAddr = <-publicc:
	default:
	}
	stopped := false
	stop = func() (int, string) {
		t.Helper()
		if !stopped {
			stopped = true
			cancel()
		}
		select {
		case code := <-done:
			assert.Empty(t, stdout.String())
			return code, stderr.String()
		case <-time.After(15 * time.Second):
			require.FailNow(t, "serve did not stop")
		}
		return -1, ""
	}
	t.Cleanup(func() {
		if !stopped {
			_, _ = stop()
		}
	})
	return addr, publicAddr, stop
}

// login signs in to the server at base and returns a client with the session.
func login(t *testing.T, base, user string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	hc := &http.Client{Timeout: 5 * time.Second, Jar: jar}
	req, err := http.NewRequest(http.MethodPost, base+"/api/login", strings.NewReader(`{"username":"`+user+`","password":"`+testPassword+`"}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-HomeFS-Request", "1")
	resp, err := hc.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	return hc
}

// listNames returns the entry names of the root directory as seen by hc.
func listNames(t *testing.T, hc *http.Client, base string) []string {
	t.Helper()
	resp, err := hc.Get(base + "/api/list")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var body struct {
		Entries []struct {
			Name string `json:"name"`
		} `json:"entries"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	names := []string{}
	for _, e := range body.Entries {
		names = append(names, e.Name)
	}
	return names
}

func TestServeRemovesStaleTemp(t *testing.T) {
	t.Parallel()
	// Paths are relative to the data directory; alice and guest have their
	// own homes and viewer shares alice's.
	const viewer = "\n[[users]]\nname = \"viewer\"\npassword_hash = \"%s\"\nread_only = true\nhome = \"alice\"\n"
	tests := []struct {
		name      string
		age       time.Duration
		leftovers []string
		wantGone  bool
		wantLogs  []string
	}{
		{
			name:      "stale in every home",
			age:       48 * time.Hour,
			leftovers: []string{"alice/sub/.homefs-tmp-a", "alice/.homefs-tmp-b", "guest/deep/er/.homefs-tmp-c"},
			wantGone:  true,
			wantLogs: []string{
				"msg=\"removed stale temporary upload files\" home=alice count=2",
				"msg=\"removed stale temporary upload files\" home=guest count=1",
			},
		},
		{
			name:      "recent",
			age:       time.Minute,
			leftovers: []string{"alice/sub/.homefs-tmp-a", "guest/.homefs-tmp-c"},
			wantGone:  false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			data := filepath.Join(dir, "data")
			var paths []string
			for _, rel := range tt.leftovers {
				p := writeFile(t, data, rel, "partial")
				mtime := time.Now().Add(-tt.age)
				require.NoError(t, os.Chtimes(p, mtime, mtime))
				paths = append(paths, p)
			}
			p := writeFile(t, dir, "config.toml", validConfig(data, "")+fmt.Sprintf(viewer, testHash()))

			_, stop := startServe(t, []string{"serve", "-config", p}, nil)
			if tt.wantGone {
				assert.Eventually(t, func() bool {
					for _, p := range paths {
						if _, err := os.Stat(p); !os.IsNotExist(err) {
							return false
						}
					}
					return true
				}, 5*time.Second, 10*time.Millisecond)
			}
			code, logs := stop()
			assert.Equal(t, 0, code, logs)
			// The sweep has finished once serve returned.
			for _, p := range paths {
				_, err := os.Stat(p)
				assert.Equal(t, tt.wantGone, os.IsNotExist(err), p)
			}
			for _, w := range tt.wantLogs {
				assert.Contains(t, logs, w)
			}
			if !tt.wantGone {
				assert.NotContains(t, logs, "removed stale temporary upload files")
			}
		})
	}
}

func TestServeSweepsTrash(t *testing.T) {
	t.Parallel()
	const (
		oldID    = "00000000000000000000000a"
		recentID = "00000000000000000000000b"
	)
	tests := []struct {
		name     string
		extra    string
		wantGone bool
		wantLogs []string
	}{
		{
			name:     "expired items are deleted",
			extra:    "[trash]\nretention_days = 7\n",
			wantGone: true,
			wantLogs: []string{`msg="deleted expired items from the trash" home=alice count=1 retention_days=7`},
		},
		{name: "kept until emptied", extra: "[trash]\nretention_days = 0\n"},
		{name: "longer retention", extra: "[trash]\nretention_days = 30\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			data := filepath.Join(dir, "data")
			for id, age := range map[string]time.Duration{oldID: 10 * 24 * time.Hour, recentID: 24 * time.Hour} {
				info := fmt.Sprintf(`{"path":"%s.txt","deletedAt":%q}`, id, time.Now().Add(-age).UTC().Format(time.RFC3339))
				writeFile(t, data, "alice/.homefs-trash/"+id+"/info.json", info)
				writeFile(t, data, "alice/.homefs-trash/"+id+"/item", "trashed")
			}
			old := filepath.Join(data, "alice", ".homefs-trash", oldID)
			p := writeFile(t, dir, "config.toml", validConfig(data, tt.extra))

			_, stop := startServe(t, []string{"serve", "-config", p}, nil)
			if tt.wantGone {
				assert.Eventually(t, func() bool {
					_, err := os.Stat(old)
					return os.IsNotExist(err)
				}, 5*time.Second, 10*time.Millisecond)
			}
			code, logs := stop()
			assert.Equal(t, 0, code, logs)
			// The sweep has finished once serve returned.
			_, err := os.Stat(old)
			assert.Equal(t, tt.wantGone, os.IsNotExist(err))
			_, err = os.Stat(filepath.Join(data, "alice", ".homefs-trash", recentID, "item"))
			assert.NoError(t, err, "recent items are kept")
			for _, w := range tt.wantLogs {
				assert.Contains(t, logs, w)
			}
			if !tt.wantGone {
				assert.NotContains(t, logs, "deleted expired items from the trash")
			}
		})
	}
}

func TestServeHomes(t *testing.T) {
	t.Parallel()
	const extraUsers = "\n[[users]]\nname = \"viewer\"\npassword_hash = \"%[1]s\"\nread_only = true\nhome = \"alice\"\n" +
		"\n[[users]]\nname = \"a/b\"\npassword_hash = \"%[1]s\"\nhome = \"ab\"\n"
	manyFiles := make([]string, 12)
	for i := range manyFiles {
		manyFiles[i] = fmt.Sprintf("f%02d", i)
	}
	tests := []struct {
		name string
		// existing are files created below the data directory before start.
		existing []string
		// wantHomes are the directories that must exist below data_dir.
		wantHomes []string
		// wantLists maps a user to the root listing it must see.
		wantLists map[string][]string
		// wantWarn lists substrings of the orphan warning; nil means no warning.
		wantWarn []string
		// notWarn lists substrings the logs must not contain.
		notWarn []string
	}{
		{
			name:      "fresh data directory",
			wantHomes: []string{"alice", "guest", "ab"},
			wantLists: map[string][]string{"alice": {}, "guest": {}, "viewer": {}, "a/b": {}},
		},
		{
			name:      "existing homes and shared home",
			existing:  []string{"alice/a.txt", "guest/g.txt", "ab/x.txt", ".homefs-tmp-1", "lost+found/x"},
			wantHomes: []string{"alice", "guest", "ab"},
			wantLists: map[string][]string{
				"alice": {"a.txt"}, "viewer": {"a.txt"}, "guest": {"g.txt"}, "a/b": {"x.txt"},
			},
		},
		{
			name:      "orphan entries from before per-user homes",
			existing:  []string{"alice/a.txt", "old.txt", "photos/cat.jpg", ".homefs-tmp-1"},
			wantHomes: []string{"alice", "guest", "ab"},
			wantLists: map[string][]string{"alice": {"a.txt"}, "guest": {}},
			wantWarn:  []string{"count=2", `entries="old.txt, photos"`, "data_dir/<home>/", "no longer visible"},
			notWarn:   []string{".homefs-tmp-1"},
		},
		{
			name:      "many orphan entries",
			existing:  manyFiles,
			wantHomes: []string{"alice", "guest", "ab"},
			wantWarn:  []string{"count=12", `entries="f00, f01, f02, f03, f04, f05, f06, f07, f08, f09"`},
			notWarn:   []string{"f10", "f11"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			data := filepath.Join(dir, "data")
			for _, rel := range tt.existing {
				writeFile(t, data, rel, rel)
			}
			p := writeFile(t, dir, "config.toml", validConfig(data, "")+fmt.Sprintf(extraUsers, testHash()))

			addr, stop := startServe(t, []string{"serve", "-config", p}, nil)
			for _, home := range tt.wantHomes {
				fi, err := os.Stat(filepath.Join(data, home))
				if assert.NoError(t, err, home) {
					assert.True(t, fi.IsDir(), home)
				}
			}
			_, err := os.Stat(filepath.Join(data, "viewer"))
			assert.True(t, os.IsNotExist(err), "a user with an explicit home gets no directory of its own")
			base := "http://" + addr.String()
			for user, want := range tt.wantLists {
				assert.Equal(t, want, listNames(t, login(t, base, user), base), user)
			}

			code, logs := stop()
			assert.Equal(t, 0, code, logs)
			const warning = "data_dir contains entries that are not the home of any user"
			if tt.wantWarn == nil {
				assert.NotContains(t, logs, warning)
			} else {
				assert.Equal(t, 1, strings.Count(logs, warning), logs)
				before, _, _ := strings.Cut(logs, warning)
				line := logs[strings.LastIndexByte(before, '\n')+1:]
				line = line[:strings.IndexByte(line, '\n')]
				assert.Contains(t, line, "level=WARN")
				for _, w := range tt.wantWarn {
					assert.Contains(t, line, w)
				}
				for _, w := range tt.notWarn {
					assert.NotContains(t, line, w)
				}
			}
		})
	}
}

func TestServe(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup writes the configuration and returns the CLI args and environment.
		setup func(t *testing.T, dir string) (args []string, vars map[string]string)
		tls   bool
		// wantData is the data directory (relative to dir) that must be created.
		wantData string
	}{
		{
			name: "serve command",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				p := writeFile(t, dir, "config.toml", validConfig(filepath.Join(dir, "data"), ""))
				return []string{"serve", "-config", p}, nil
			},
			wantData: "data",
		},
		{
			name: "default command from HOMEFS_CONFIG",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				p := writeFile(t, dir, "config.toml", validConfig(filepath.Join(dir, "data"), ""))
				return nil, map[string]string{"HOMEFS_CONFIG": p}
			},
			wantData: "data",
		},
		{
			name: "default command with flag overrides",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				cfg := strings.Replace(validConfig(filepath.Join(dir, "data"), ""), `listen = "127.0.0.1:0"`, `listen = "invalid:address:x"`, 1)
				writeFile(t, dir, "home/.config/homefs/config.toml", cfg)
				return []string{"-listen", "127.0.0.1:0", "-data", "~/override"}, map[string]string{"HOME": filepath.Join(dir, "home")}
			},
			wantData: "home/override",
		},
		{
			name: "tls",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				cert, key := writeCert(t, dir)
				extra := "[tls]\ncert_file = \"" + filepath.ToSlash(cert) + "\"\nkey_file = \"" + filepath.ToSlash(key) + "\"\n"
				// [tls] must come after top-level keys and before [[users]].
				p := writeFile(t, dir, "config.toml", validConfig(filepath.Join(dir, "data"), extra))
				return []string{"serve", "-config", p}, nil
			},
			tls:      true,
			wantData: "data",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			args, vars := tt.setup(t, dir)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			addrc := make(chan net.Addr, 1)
			done := make(chan int, 1)
			var stdout, stderr syncBuffer
			go func() {
				done <- cli.RunWithHooks(ctx, args, strings.NewReader(""), &stdout, &stderr, env(vars), cli.Hooks{
					OnListen: func(a net.Addr) { addrc <- a },
				})
			}()

			var addr net.Addr
			select {
			case addr = <-addrc:
			case code := <-done:
				require.FailNow(t, "serve exited early", "code %d: %s", code, stderr.String())
			case <-time.After(10 * time.Second):
				require.FailNow(t, "serve did not start", stderr.String())
			}

			scheme := "http"
			hc := &http.Client{Timeout: 5 * time.Second}
			if tt.tls {
				scheme = "https"
				hc.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // self-signed test certificate
			}
			base := scheme + "://" + addr.String()

			resp, err := hc.Get(base + "/api/me")
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

			resp, err = hc.Get(base + "/")
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusOK, resp.StatusCode)

			req, err := http.NewRequest(http.MethodPost, base+"/api/login", strings.NewReader(`{"username":"alice","password":"`+testPassword+`"}`))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-HomeFS-Request", "1")
			resp, err = hc.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusNoContent, resp.StatusCode)
			if tt.tls {
				require.NotEmpty(t, resp.Cookies())
				assert.True(t, resp.Cookies()[0].Secure)
			}

			fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(tt.wantData)))
			require.NoError(t, err)
			assert.True(t, fi.IsDir())

			cancel()
			select {
			case code := <-done:
				assert.Equal(t, 0, code, stderr.String())
			case <-time.After(15 * time.Second):
				require.FailNow(t, "serve did not stop")
			}
			logs := stderr.String()
			assert.Contains(t, logs, "homefs listening")
			assert.Contains(t, logs, "addr="+addr.String())
			assert.Contains(t, logs, "data_dir=")
			assert.Contains(t, logs, "shutting down")
			assert.NotContains(t, logs, testPassword)
			assert.Empty(t, stdout.String())
		})
	}
}

func TestServeErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		setup      func(t *testing.T, dir string) (args []string, vars map[string]string)
		wantStderr string
	}{
		{
			name: "no config file",
			setup: func(_ *testing.T, dir string) ([]string, map[string]string) {
				return nil, map[string]string{"HOMEFS_CONFIG": filepath.Join(dir, "missing.toml")}
			},
			wantStderr: `config file not found`,
		},
		{
			name: "invalid config",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				return []string{"serve", "-config", writeFile(t, dir, "c.toml", "listen = 1\n")}, nil
			},
			wantStderr: "parse config",
		},
		{
			name: "invalid -data",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				p := writeFile(t, dir, "c.toml", validConfig(filepath.Join(dir, "data"), ""))
				return []string{"serve", "-config", p, "-data", "~/x"}, nil
			},
			wantStderr: "-data: cannot expand",
		},
		{
			name: "data dir is a file",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				data := writeFile(t, dir, "data", "file")
				p := writeFile(t, dir, "c.toml", validConfig(data, ""))
				return []string{"serve", "-config", p}, nil
			},
			wantStderr: "move the users to ",
		},
		{
			name: "home is a file",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				data := filepath.Join(dir, "data")
				writeUsers(t, data, testUsers()...)
				writeFile(t, data, "alice", "file")
				return []string{"serve", "-config", writeFile(t, dir, "c.toml", newConfig(data, ""))}, nil
			},
			wantStderr: "open data directory of user alice",
		},
		{
			name: "no users",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				return []string{"serve", "-config", writeFile(t, dir, "c.toml", newConfig(filepath.Join(dir, "data"), ""))}, nil
			},
			wantStderr: filepath.Join("data", userdb.FileName) + ` does not exist); add one with "homefs user add"`,
		},
		{
			name: "empty users file",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				data := filepath.Join(dir, "data")
				writeUsers(t, data)
				return []string{"serve", "-config", writeFile(t, dir, "c.toml", newConfig(data, ""))}, nil
			},
			wantStderr: `has no users; add one with "homefs user add"`,
		},
		{
			name: "broken users file",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				data := filepath.Join(dir, "data")
				writeFile(t, data, userdb.FileName, "[[users]]\nname = 1\n")
				return []string{"serve", "-config", writeFile(t, dir, "c.toml", newConfig(data, ""))}, nil
			},
			wantStderr: userdb.FileName + ": parse users",
		},
		{
			// Port 1 refuses connections; the password stays out of the error.
			name: "redis unreachable",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				p := writeFile(t, dir, "c.toml", validConfig(filepath.Join(dir, "data"), "[redis]\nurl = \"redis://:secret-pw@127.0.0.1:1\"\n"))
				return []string{"serve", "-config", p}, nil
			},
			wantStderr: "redis: connect to redis://:xxxxx@127.0.0.1:1:",
		},
		{
			name: "bad listen address",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				p := writeFile(t, dir, "c.toml", validConfig(filepath.Join(dir, "data"), ""))
				return []string{"serve", "-config", p, "-listen", "invalid:address:x"}, nil
			},
			wantStderr: "homefs serve:",
		},
		{
			name: "missing tls files",
			setup: func(t *testing.T, dir string) ([]string, map[string]string) {
				extra := "[tls]\ncert_file = \"" + filepath.ToSlash(filepath.Join(dir, "c.pem")) + "\"\nkey_file = \"" + filepath.ToSlash(filepath.Join(dir, "k.pem")) + "\"\n"
				p := writeFile(t, dir, "c.toml", validConfig(filepath.Join(dir, "data"), extra))
				return []string{"serve", "-config", p}, nil
			},
			wantStderr: "load TLS certificate",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			args, vars := tt.setup(t, dir)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var stdout, stderr syncBuffer
			code := cli.RunWithHooks(ctx, args, strings.NewReader(""), &stdout, &stderr, env(vars), cli.Hooks{
				OnListen: func(net.Addr) { t.Error("serve must not start listening") },
			})
			assert.Equal(t, 1, code)
			assert.Contains(t, stderr.String(), tt.wantStderr)
			assert.NotContains(t, stderr.String(), "secret-pw")
		})
	}
}

// createShare shares path through the API of base and returns the share ID
// and link.
func createShare(t *testing.T, hc *http.Client, base, path string) (id, link string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/api/shares", strings.NewReader(`{"path":"`+path+`","maxDownloads":5}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-HomeFS-Request", "1")
	resp, err := hc.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	var body struct {
		Share struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"share"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	return body.Share.ID, body.Share.URL
}

// fetch returns the status and body of a GET request.
func fetch(t *testing.T, target string) (int, string) {
	t.Helper()
	hc := &http.Client{Timeout: 5 * time.Second}
	resp, err := hc.Get(target)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(b)
}

func TestServePublic(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// public is the [public] table; "" runs without public listener.
		public      string
		wantPublic  bool
		wantURL     string
		wantWarning bool
		// wantTrustWarning expects the warning about public.trust_proxy.
		wantTrustWarning bool
	}{
		{
			name:       "loopback listener",
			public:     "[public]\nlisten = \"127.0.0.1:0\"\nurl = \"https://share.example.com/\"\ntrust_proxy = true\n",
			wantPublic: true,
			wantURL:    "https://share.example.com/share/",
		},
		{
			name:             "loopback listener without trust_proxy",
			public:           "[public]\nlisten = \"127.0.0.1:0\"\n",
			wantPublic:       true,
			wantURL:          "/share/",
			wantTrustWarning: true,
		},
		{
			name:        "listener on all interfaces",
			public:      "[public]\nlisten = \":0\"\n",
			wantPublic:  true,
			wantURL:     "/share/",
			wantWarning: true,
		},
		{name: "no public listener", wantURL: "/share/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			data := filepath.Join(dir, "data")
			writeFile(t, data, "alice/docs/report.txt", "quarterly numbers")
			p := writeFile(t, dir, "config.toml", validConfig(data, tt.public))

			addr, publicAddr, stop := startServePublic(t, []string{"serve", "-config", p}, nil)
			base := "http://" + addr.String()
			id, link := createShare(t, login(t, base, "alice"), base, "docs/report.txt")
			assert.Equal(t, tt.wantURL+id, link)

			// The main listener serves the UI and the share.
			code, _ := fetch(t, base+"/")
			assert.Equal(t, http.StatusOK, code)
			code, body := fetch(t, base+"/share/"+id+"/download")
			assert.Equal(t, http.StatusOK, code)
			assert.Equal(t, "quarterly numbers", body)

			if tt.wantPublic {
				require.NotNil(t, publicAddr)
				_, port, err := net.SplitHostPort(publicAddr.String())
				require.NoError(t, err)
				pub := "http://127.0.0.1:" + port
				code, body := fetch(t, pub+"/share/"+id+"/download")
				assert.Equal(t, http.StatusOK, code)
				assert.Equal(t, "quarterly numbers", body)
				for _, target := range []string{"/", "/index.html", "/api/me", "/api/list", "/app.js"} {
					code, _ := fetch(t, pub+target)
					assert.Equal(t, http.StatusNotFound, code, target)
				}
			} else {
				assert.Nil(t, publicAddr)
			}

			code, logs := stop()
			assert.Equal(t, 0, code, logs)
			assert.NotContains(t, logs, id, "share IDs must not be logged")
			assert.Equal(t, tt.wantPublic, strings.Contains(logs, "homefs public listener"), logs)
			assert.Equal(t, tt.wantWarning, strings.Contains(logs, "not bound to a loopback address"), logs)
			assert.Equal(t, tt.wantTrustWarning, strings.Contains(logs, "public.trust_proxy is off"), logs)
			if tt.wantPublic {
				assert.Contains(t, logs, "addr="+publicAddr.String())
			}

			// The share survives a restart, with the download counts that
			// are written in batches saved at shutdown.
			fi, err := os.Stat(filepath.Join(data, ".homefs-shares.json"))
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
			saved, err := os.ReadFile(filepath.Join(data, ".homefs-shares.json"))
			require.NoError(t, err)
			wantDownloads := 1
			if tt.wantPublic {
				wantDownloads = 2
			}
			assert.Contains(t, string(saved), fmt.Sprintf(`"downloads": %d`, wantDownloads))
			addr, _, stop = startServePublic(t, []string{"serve", "-config", p}, nil)
			code, body = fetch(t, "http://"+addr.String()+"/share/"+id+"/download")
			assert.Equal(t, http.StatusOK, code)
			assert.Equal(t, "quarterly numbers", body)
			code, logs = stop()
			assert.Equal(t, 0, code, logs)
			// No warning about the share file being an orphan home.
			assert.NotContains(t, logs, "not the home of any user")
		})
	}
}

func TestServePublicErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		setup      func(t *testing.T, dir string) []string
		wantStderr string
	}{
		{
			name: "public address in use",
			setup: func(t *testing.T, dir string) []string {
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				require.NoError(t, err)
				t.Cleanup(func() { _ = ln.Close() })
				p := writeFile(t, dir, "c.toml", validConfig(filepath.Join(dir, "data"), "[public]\nlisten = \""+ln.Addr().String()+"\"\n"))
				return []string{"serve", "-config", p}
			},
			wantStderr: "public listener:",
		},
		{
			name: "invalid public address",
			setup: func(t *testing.T, dir string) []string {
				p := writeFile(t, dir, "c.toml", validConfig(filepath.Join(dir, "data"), "[public]\nlisten = \"invalid:address:x\"\n"))
				return []string{"serve", "-config", p}
			},
			wantStderr: "public listener:",
		},
		{
			name: "public listen equals -listen",
			setup: func(t *testing.T, dir string) []string {
				p := writeFile(t, dir, "c.toml", validConfig(filepath.Join(dir, "data"), "[public]\nlisten = \"127.0.0.1:18081\"\n"))
				return []string{"serve", "-config", p, "-listen", "127.0.0.1:18081"}
			},
			wantStderr: "must differ from listen",
		},
		{
			name: "corrupt share file",
			setup: func(t *testing.T, dir string) []string {
				writeFile(t, dir, "data/.homefs-shares.json", "{")
				p := writeFile(t, dir, "c.toml", validConfig(filepath.Join(dir, "data"), ""))
				return []string{"serve", "-config", p}
			},
			wantStderr: ".homefs-shares.json",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			args := tt.setup(t, dir)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var stdout, stderr syncBuffer
			code := cli.RunWithHooks(ctx, args, strings.NewReader(""), &stdout, &stderr, env(nil), cli.Hooks{
				OnListen:       func(net.Addr) { t.Error("serve must not start listening") },
				OnPublicListen: func(net.Addr) { t.Error("serve must not start the public listener") },
			})
			assert.Equal(t, 1, code)
			assert.Contains(t, stderr.String(), tt.wantStderr)
		})
	}
}

// getJSON decodes the JSON answer of a GET request into a map.
func getJSON(t *testing.T, hc *http.Client, target string) map[string]any {
	t.Helper()
	resp, err := hc.Get(target)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var v map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&v))
	return v
}

func TestServeSelfUpdate(t *testing.T) {
	t.Parallel()
	const (
		oldTag = "v1.3.0"
		newTag = "v1.4.0"
		admin  = "\n[[users]]\nname = \"root\"\npassword_hash = \"%s\"\nadmin = true\n"
	)
	tests := []struct {
		name           string
		extra          string
		wantLatest     string
		wantSelfUpdate bool
		// stop asks serve to stop while it shuts down for the restart.
		stop bool
	}{
		{name: "update and restart", wantLatest: newTag, wantSelfUpdate: true},
		{name: "stop during the restart", wantLatest: newTag, wantSelfUpdate: true, stop: true},
		{name: "checks disabled", extra: "check_updates = false", wantLatest: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			exe := writeFile(t, dir, "bin/homefs", "#!/bin/sh\necho \"homefs "+oldTag+"\"\n")
			require.NoError(t, os.Chmod(exe, 0o755))
			apiURL, downloadURL, requests := fakeRelease(t, newTag)
			p := writeFile(t, dir, "config.toml", validConfig(filepath.Join(dir, "data"), tt.extra)+fmt.Sprintf(admin, testHash()))
			execc := make(chan string, 1)
			restartc := make(chan struct{})
			addr, _, stop := startServeHooks(t, []string{"serve", "-config", p}, nil, cli.Hooks{
				Version:        oldTag,
				CheckerOptions: []update.CheckerOption{update.WithLatestURL(apiURL)},
				UpdateOptions: []update.Option{
					update.WithDownloadURL(downloadURL),
					update.WithPlatform("linux", "amd64"),
					update.WithExecutable(func() (string, error) { return exe, nil }),
					update.WithGetenv(func(string) string { return "" }),
				},
				OnRestart: func(ctx context.Context) {
					close(restartc)
					if tt.stop {
						// Shut down only once the stop arrived.
						<-ctx.Done()
					}
				},
				Exec: func(path string) error {
					execc <- path
					return nil
				},
			})
			base := "http://" + addr.String()
			hc := login(t, base, "root")

			me := getJSON(t, hc, base+"/api/me")
			assert.Equal(t, true, me["admin"])
			assert.Equal(t, tt.wantSelfUpdate, me["selfUpdate"])
			assert.NotContains(t, me, "version")
			version := getJSON(t, hc, base+"/api/version")
			assert.NotEmpty(t, version["instance"])
			delete(version, "instance")
			assert.Equal(t, map[string]any{"current": oldTag, "latest": tt.wantLatest}, version)

			req, err := http.NewRequest(http.MethodPost, base+"/api/update", nil)
			require.NoError(t, err)
			req.Header.Set("X-HomeFS-Request", "1")
			resp, err := hc.Do(req)
			require.NoError(t, err)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			_ = resp.Body.Close()

			if !tt.wantSelfUpdate {
				assert.Equal(t, http.StatusNotImplemented, resp.StatusCode, string(body))
				assert.Contains(t, string(body), "check_updates = false")
				assert.Zero(t, requests.Load(), "no request to GitHub")
				code, logs := stop()
				assert.Equal(t, 0, code)
				assert.Contains(t, logs, "updating from the web UI is unavailable")
				assert.Empty(t, execc)
				return
			}
			require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))
			assert.JSONEq(t, `{"version":"`+newTag+`"}`, string(body))
			select {
			case <-restartc:
			case <-time.After(15 * time.Second):
				require.FailNow(t, "serve did not ask for a restart")
			}

			if tt.stop {
				// The installed binary runs on the next start only.
				code, logs := stop()
				assert.Equal(t, 0, code)
				assert.Contains(t, logs, "not restarting because a stop was requested")
				assert.Empty(t, execc)
				b, err := os.ReadFile(exe)
				require.NoError(t, err)
				assert.Contains(t, string(b), "homefs "+newTag)
				return
			}
			// serve shuts down by itself and executes the new binary.
			want, err := filepath.EvalSymlinks(exe)
			require.NoError(t, err)
			select {
			case got := <-execc:
				assert.Equal(t, want, got)
			case <-time.After(15 * time.Second):
				require.FailNow(t, "serve did not restart")
			}
			code, logs := stop()
			assert.Equal(t, 0, code)
			assert.Contains(t, logs, "restarting to run the new version")
			assert.NotContains(t, logs, "msg=stopped")
			b, err := os.ReadFile(exe)
			require.NoError(t, err)
			assert.Contains(t, string(b), "homefs "+newTag)
		})
	}
}

func TestServeUpdateRequest(t *testing.T) {
	t.Parallel()
	const (
		oldTag = "v1.3.0"
		newTag = "v1.4.0"
		admin  = "\n[[users]]\nname = \"root\"\npassword_hash = \"%s\"\nadmin = true\n"
	)
	tests := []struct {
		name string
		// pending writes a request before serve starts.
		pending    bool
		wantStatus int
		wantBody   string
		wantFile   string
	}{
		{name: "request written", wantStatus: http.StatusAccepted, wantBody: `{"version":"` + newTag + `"}`, wantFile: newTag + "\n"},
		{name: "request pending", pending: true, wantStatus: http.StatusConflict, wantBody: `{"error":"an update is already in progress"}`, wantFile: "v1.3.5\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			dataDir := filepath.Join(dir, "data")
			exe := writeFile(t, dir, "bin/homefs", "#!/bin/sh\necho \"homefs "+oldTag+"\"\n")
			require.NoError(t, os.Chmod(exe, 0o755))
			reqFile := filepath.Join(dataDir, ".homefs-update-request")
			if tt.pending {
				writeFile(t, dataDir, ".homefs-update-request", "v1.3.5\n")
			} else {
				require.NoError(t, os.MkdirAll(dataDir, 0o755))
			}
			if os.Geteuid() != 0 {
				// Only the directory of the request file has to be
				// writable, as with the bundled systemd unit.
				require.NoError(t, os.Chmod(filepath.Dir(exe), 0o555))
				t.Cleanup(func() { _ = os.Chmod(filepath.Dir(exe), 0o755) })
			}
			apiURL, downloadURL, requests := fakeRelease(t, newTag)
			p := writeFile(t, dir, "config.toml", validConfig(dataDir, "")+fmt.Sprintf(admin, testHash()))
			addr, _, stop := startServeHooks(t, []string{"serve", "-config", p}, map[string]string{update.EnvUpdateRequest: reqFile}, cli.Hooks{
				Version:        oldTag,
				CheckerOptions: []update.CheckerOption{update.WithLatestURL(apiURL)},
				UpdateOptions: []update.Option{
					update.WithDownloadURL(downloadURL),
					update.WithPlatform("linux", "amd64"),
					update.WithExecutable(func() (string, error) { return exe, nil }),
				},
				OnRestart: func(context.Context) { t.Error("serve must not restart in request mode") },
				Exec: func(string) error {
					t.Error("serve must not execute a binary in request mode")
					return nil
				},
			})
			base := "http://" + addr.String()
			hc := login(t, base, "root")
			me := getJSON(t, hc, base+"/api/me")
			assert.Equal(t, true, me["selfUpdate"], me["selfUpdateUnavailable"])

			req, err := http.NewRequest(http.MethodPost, base+"/api/update", nil)
			require.NoError(t, err)
			req.Header.Set("X-HomeFS-Request", "1")
			resp, err := hc.Do(req)
			require.NoError(t, err)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(body))
			assert.JSONEq(t, tt.wantBody, string(body))

			b, err := os.ReadFile(reqFile)
			require.NoError(t, err)
			assert.Equal(t, tt.wantFile, string(b))
			// Only the API was asked; nothing was downloaded or replaced.
			assert.Equal(t, int64(1), requests.Load())
			b, err = os.ReadFile(exe)
			require.NoError(t, err)
			assert.Contains(t, string(b), "homefs "+oldTag)
			// The server keeps running until the helper restarts it.
			version := getJSON(t, hc, base+"/api/version")
			delete(version, "instance")
			assert.Equal(t, map[string]any{"current": oldTag, "latest": newTag}, version)

			code, logs := stop()
			assert.Equal(t, 0, code)
			assert.Contains(t, logs, "updates from the web UI are installed by the update helper")
			assert.NotContains(t, logs, "not the home of any user", "the request file is no orphan")
			assert.Contains(t, logs, "msg=stopped")
		})
	}
}

func TestServeRestart(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// stop asks serve to stop while it shuts down for the restart.
		stop     bool
		wantLogs string
	}{
		{name: "restart", wantLogs: "msg=restarting"},
		{name: "stop during the restart", stop: true, wantLogs: "not restarting because a stop was requested"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			data := filepath.Join(dir, "data")
			writeUsers(t, data, config.User{Name: "root", PasswordHash: testHash(), Admin: true})
			p := writeFile(t, dir, "config.toml", newConfig(data, ""))
			execc := make(chan string, 1)
			restartc := make(chan struct{})
			addr, _, stop := startServeHooks(t, []string{"serve", "-config", p}, nil, cli.Hooks{
				OnRestart: func(ctx context.Context) {
					close(restartc)
					if tt.stop {
						<-ctx.Done()
					}
				},
				Exec: func(path string) error {
					execc <- path
					return nil
				},
			})
			base := "http://" + addr.String()
			hc := login(t, base, "root")
			me := getJSON(t, hc, base+"/api/me")
			assert.Equal(t, true, me["restart"])
			assert.Equal(t, "", me["restartUnavailable"])
			instance := getJSON(t, hc, base+"/api/version")["instance"]

			req, err := http.NewRequest(http.MethodPost, base+"/api/restart", nil)
			require.NoError(t, err)
			req.Header.Set("X-HomeFS-Request", "1")
			resp, err := hc.Do(req)
			require.NoError(t, err)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))
			assert.JSONEq(t, fmt.Sprintf(`{"instance":%q}`, instance), string(body))
			select {
			case <-restartc:
			case <-time.After(15 * time.Second):
				require.FailNow(t, "serve did not ask for a restart")
			}
			if tt.stop {
				code, logs := stop()
				assert.Equal(t, 0, code)
				assert.Contains(t, logs, tt.wantLogs)
				assert.Empty(t, execc)
				return
			}
			// serve shuts down by itself and executes itself again.
			want, err := os.Executable()
			require.NoError(t, err)
			select {
			case got := <-execc:
				assert.Equal(t, want, got)
			case <-time.After(15 * time.Second):
				require.FailNow(t, "serve did not restart")
			}
			code, logs := stop()
			assert.Equal(t, 0, code)
			assert.Contains(t, logs, tt.wantLogs)
			assert.Contains(t, logs, "msg=\"restart requested\" user=root")
			assert.NotContains(t, logs, "msg=stopped")
		})
	}
}

func TestServeRestartRefused(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// breakIt breaks the configuration in dir after serve started.
		breakIt func(t *testing.T, config, data string)
		wantErr string
	}{
		{
			name: "unknown config key",
			breakIt: func(t *testing.T, config, _ string) {
				appendFile(t, config, "bogus = 1\n")
			},
			wantErr: "unknown config key(s): bogus",
		},
		{
			name: "invalid configuration",
			breakIt: func(t *testing.T, config, _ string) {
				appendFile(t, config, "session_ttl = \"-1m\"\n")
			},
			wantErr: "session_ttl must be positive",
		},
		{
			name: "users file removed",
			breakIt: func(t *testing.T, _, data string) {
				require.NoError(t, os.Remove(filepath.Join(data, ".homefs-users.toml")))
			},
			wantErr: "no users yet",
		},
		{
			name: "missing TLS certificate",
			breakIt: func(t *testing.T, config, _ string) {
				appendFile(t, config, "[tls]\ncert_file = \"/nonexistent/cert.pem\"\nkey_file = \"/nonexistent/key.pem\"\n")
			},
			wantErr: "load TLS certificate",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			data := filepath.Join(dir, "data")
			writeUsers(t, data, config.User{Name: "root", PasswordHash: testHash(), Admin: true})
			p := writeFile(t, dir, "config.toml", newConfig(data, ""))
			execc := make(chan string, 1)
			addr, _, stop := startServeHooks(t, []string{"serve", "-config", p}, nil, cli.Hooks{
				Exec: func(path string) error {
					execc <- path
					return nil
				},
			})
			base := "http://" + addr.String()
			hc := login(t, base, "root")
			tt.breakIt(t, p, data)

			req, err := http.NewRequest(http.MethodPost, base+"/api/restart", nil)
			require.NoError(t, err)
			req.Header.Set("X-HomeFS-Request", "1")
			resp, err := hc.Do(req)
			require.NoError(t, err)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusConflict, resp.StatusCode, string(body))
			assert.Contains(t, string(body), tt.wantErr)
			// The server keeps running.
			resp, err = hc.Get(base + "/api/version")
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			code, logs := stop()
			assert.Equal(t, 0, code, logs)
			assert.Contains(t, logs, "restart refused")
			assert.Empty(t, execc)
		})
	}
}

func TestServeRestartUnsupported(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
	}{
		{name: "without exec support"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "linux" {
				t.Skip("restarting is supported on Linux")
			}
			dir := t.TempDir()
			data := filepath.Join(dir, "data")
			writeUsers(t, data, config.User{Name: "root", PasswordHash: testHash(), Admin: true})
			p := writeFile(t, dir, "config.toml", newConfig(data, ""))
			addr, stop := startServe(t, []string{"serve", "-config", p}, nil)
			base := "http://" + addr.String()
			me := getJSON(t, login(t, base, "root"), base+"/api/me")
			assert.Equal(t, false, me["restart"], tt.name)
			assert.Contains(t, me["restartUnavailable"], "restarting is not supported on "+runtime.GOOS)
			code, logs := stop()
			assert.Equal(t, 0, code, logs)
		})
	}
}

func TestExecSelf(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
	}{
		{name: "refused outside Linux"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "linux" {
				t.Skip("would replace the test process")
			}
			err := cli.ExecSelf(filepath.Join(t.TempDir(), "homefs"))
			require.ErrorIs(t, err, errors.ErrUnsupported)
		})
	}
}

// TestServeRedis needs a Redis server: set HOMEFS_TEST_REDIS_URL (e.g.
// redis://localhost:6379/15). Keys expire within the session TTL of a
// minute.
func TestServeRedis(t *testing.T) {
	t.Parallel()
	redisURL := os.Getenv("HOMEFS_TEST_REDIS_URL")
	if redisURL == "" {
		t.Skip("HOMEFS_TEST_REDIS_URL is not set")
	}
	tests := []struct {
		name string
		// second starts the server that checks the session, given the
		// server that issued it; it may stop the first one.
		second func(t *testing.T, args []string, stopFirst func() (int, string)) net.Addr
	}{
		{
			name: "sessions survive a restart",
			second: func(t *testing.T, args []string, stopFirst func() (int, string)) net.Addr {
				code, logs := stopFirst()
				require.Equal(t, 0, code, logs)
				assert.Contains(t, logs, "keeping sessions in redis")
				addr, stop := startServe(t, args, nil)
				t.Cleanup(func() { stop() })
				return addr
			},
		},
		{
			name: "servers share sessions",
			second: func(t *testing.T, args []string, _ func() (int, string)) net.Addr {
				addr, stop := startServe(t, args, nil)
				t.Cleanup(func() { stop() })
				return addr
			},
		},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			extra := "session_ttl = \"1m\"\n[redis]\nurl = \"" + redisURL + "\"\nkey_prefix = \"homefs-test-serve-" + strconv.Itoa(i) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36) + ":\"\n"
			p := writeFile(t, dir, "config.toml", validConfig(filepath.Join(dir, "data"), extra))
			args := []string{"serve", "-config", p}
			addr, stop := startServe(t, args, nil)
			stopped := false
			stopFirst := func() (int, string) { stopped = true; return stop() }
			t.Cleanup(func() {
				if !stopped {
					stop()
				}
			})

			hc := &http.Client{Timeout: 5 * time.Second}
			req, err := http.NewRequest(http.MethodPost, "http://"+addr.String()+"/api/login", strings.NewReader(`{"username":"alice","password":"`+testPassword+`"}`))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(server.CSRFHeader, "1")
			resp, err := hc.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusNoContent, resp.StatusCode)
			cookies := resp.Cookies()
			require.NotEmpty(t, cookies)

			other := tt.second(t, args, stopFirst)
			req, err = http.NewRequest(http.MethodGet, "http://"+other.String()+"/api/me", nil)
			require.NoError(t, err)
			for _, c := range cookies {
				req.AddCookie(c)
			}
			resp, err = hc.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusOK, resp.StatusCode)
		})
	}
}
