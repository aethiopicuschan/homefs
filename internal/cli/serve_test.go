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
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aethiopicuschan/homefs/internal/cli"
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
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	publicc := make(chan net.Addr, 1)
	done := make(chan int, 1)
	var stdout, stderr syncBuffer
	go func() {
		done <- cli.RunWithHooks(ctx, args, strings.NewReader(""), &stdout, &stderr, env(vars), cli.Hooks{
			OnListen:       func(a net.Addr) { addrc <- a },
			OnPublicListen: func(a net.Addr) { publicc <- a },
		})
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
			wantStderr: "open data directory of user alice",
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
