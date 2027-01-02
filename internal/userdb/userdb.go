// Package userdb keeps the accounts allowed to log in. They live in the
// users file, data_dir/.homefs-users.toml, which homefs can write (unlike
// the configuration file, which is often read-only for the service), so
// that users can change their passwords in the web UI.
//
// The file has the [[users]] tables that the configuration file had before.
// It is written by "homefs init", "homefs user add", "homefs user passwd"
// and the web UI, and may be edited by hand; a running server picks up the
// changes when it next looks a user up.
package userdb

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/aethiopicuschan/homefs/internal/atomicfile"
	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/storage"
)

// FileName is the name of the users file in data_dir.
const FileName = storage.ReservedPrefix + "users.toml"

// fileMode is the mode of a new users file.
const fileMode = 0o600

var (
	// ErrNotFound is returned for an unknown user name.
	ErrNotFound = errors.New("user not found")
	// ErrExists is returned when adding a user whose name is taken.
	ErrExists = errors.New("user already exists")
	// ErrChanged is returned by SetPassword when the password is no longer
	// the one it was asked to replace.
	ErrChanged = errors.New("the password was changed meanwhile")
)

// DB looks up and updates users. Implementations are safe for concurrent
// use.
type DB interface {
	// User returns the user with the given name.
	User(name string) (config.User, bool)
	// All returns every user, in file order.
	All() []config.User
	// SetPassword sets the password hash of the user name to newHash. If
	// oldHash is not empty, the user's hash must still be oldHash, or
	// ErrChanged is returned.
	SetPassword(name, oldHash, newHash string) error
}

// Path returns the path of the users file in dataDir.
func Path(dataDir string) string {
	return filepath.Join(dataDir, FileName)
}

// Memory is a DB that is not stored anywhere (e.g. for tests).
type Memory struct {
	mu    sync.Mutex
	users []config.User
}

var _ DB = (*Memory)(nil)

// NewMemory returns a Memory DB holding a copy of users.
func NewMemory(users []config.User) *Memory {
	return &Memory{users: slices.Clone(users)}
}

// User implements DB.
func (m *Memory) User(name string) (config.User, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return find(m.users, name)
}

// All implements DB.
func (m *Memory) All() []config.User {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.users)
}

// SetPassword implements DB.
func (m *Memory) SetPassword(name, oldHash, newHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return setPassword(m.users, name, oldHash, newHash)
}

// File is the DB of a users file. It caches the users and reads the file
// again when it changes.
type File struct {
	path   string
	logger *slog.Logger

	mu    sync.Mutex
	users []config.User
	// stamp identifies the version of the file that users were read from.
	stamp stamp
	// bad is the version of the file that failed to load, so that the
	// failure is logged once.
	bad stamp
}

var _ DB = (*File)(nil)

// Open reads the users file in dataDir. A missing file is reported with an
// error wrapping fs.ErrNotExist. logger (slog.Default() if nil) gets a
// warning when a later version of the file cannot be read; the users read
// before stay in use then.
func Open(dataDir string, logger *slog.Logger) (*File, error) {
	if logger == nil {
		logger = slog.Default()
	}
	f := &File{path: Path(dataDir), logger: logger}
	st, err := statFile(f.path)
	if err != nil {
		return nil, err
	}
	users, err := Read(f.path)
	if err != nil {
		return nil, err
	}
	f.users, f.stamp = users, st
	return f, nil
}

// Path returns the path of the file.
func (f *File) Path() string {
	return f.path
}

// User implements DB.
func (f *File) User(name string) (config.User, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refresh()
	return find(f.users, name)
}

// All implements DB.
func (f *File) All() []config.User {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refresh()
	return slices.Clone(f.users)
}

// SetPassword implements DB. The file is read again first, so that changes
// made to it meanwhile are kept.
func (f *File) SetPassword(name, oldHash, newHash string) error {
	return f.update(func(users []config.User) ([]config.User, error) {
		return users, setPassword(users, name, oldHash, newHash)
	})
}

// Add adds u, which must be valid, as a new user.
func (f *File) Add(u config.User) error {
	return f.update(func(users []config.User) ([]config.User, error) {
		if _, ok := find(users, u.Name); ok {
			return nil, fmt.Errorf("%w: %q", ErrExists, u.Name)
		}
		return append(users, u), nil
	})
}

// update applies change to the current contents of the file and writes the
// result.
func (f *File) update(change func([]config.User) ([]config.User, error)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	users, err := Read(f.path)
	if err != nil {
		return err
	}
	if users, err = change(users); err != nil {
		return err
	}
	if err := write(f.path, users); err != nil {
		return err
	}
	// The next lookup reads the file again; use the new users until then.
	f.users = users
	return nil
}

// refresh reads the file again if it changed since it was last read.
func (f *File) refresh() {
	st, err := statFile(f.path)
	if err == nil {
		if st == f.stamp || st == f.bad {
			return
		}
		var users []config.User
		if users, err = Read(f.path); err == nil {
			f.users, f.stamp, f.bad = users, st, stamp{}
			return
		}
	} else if f.bad == missing {
		return
	} else {
		st = missing
	}
	f.logger.Warn("reading the users file failed; the users read before stay in use", "path", f.path, "error", err)
	f.bad = st
}

// stamp identifies a version of a file.
type stamp struct {
	mod        time.Time
	size       int64
	dev, inode uint64
}

// missing is the stamp of a file that cannot be found.
var missing = stamp{size: -1}

func statFile(path string) (stamp, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return stamp{}, err
	}
	st := stamp{mod: fi.ModTime(), size: fi.Size()}
	if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
		st.dev, st.inode = uint64(sys.Dev), sys.Ino
	}
	return st, nil
}

// fileContents is the structure of the users file.
type fileContents struct {
	Users []config.User `toml:"users"`
}

// Read reads and validates the users file at path.
func Read(path string) ([]config.User, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read users: %w", err)
	}
	users, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return users, nil
}

// Parse decodes and validates the contents of a users file.
func Parse(data []byte) ([]config.User, error) {
	var c fileContents
	md, err := toml.NewDecoder(bytes.NewReader(data)).Decode(&c)
	if err != nil {
		return nil, fmt.Errorf("parse users: %w", err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("unknown key(s): %s", strings.Join(keys, ", "))
	}
	if err := config.ValidateUsers(c.Users); err != nil {
		return nil, err
	}
	return c.Users, nil
}

// header starts every users file that homefs writes.
const header = `# HomeFS users. Add users with "homefs user add" and reset passwords with
# "homefs user passwd"; users change their own passwords in the web UI.
# The file may also be edited by hand; restart homefs after adding a user.
`

// Format returns the contents of a users file holding users.
func Format(users []config.User) []byte {
	var b strings.Builder
	b.WriteString(header)
	for _, u := range users {
		b.WriteString("\n")
		b.WriteString(config.FormatUser(u))
	}
	return []byte(b.String())
}

// Create writes a new users file holding users to dataDir, creating dataDir
// if needed. It fails with an error wrapping fs.ErrExist if the file exists.
func Create(dataDir string, users []config.User) error {
	if err := config.ValidateUsers(users); err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	path := Path(dataDir)
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("create users: %s: %w", path, fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return write(path, users)
}

// write validates users and writes them to path.
func write(path string, users []config.User) error {
	data := Format(users)
	// Guard against writing a file that cannot be read back.
	if _, err := Parse(data); err != nil {
		return err
	}
	if err := atomicfile.Write(path, data, fileMode); err != nil {
		return fmt.Errorf("write users: %w", err)
	}
	return nil
}

func find(users []config.User, name string) (config.User, bool) {
	for _, u := range users {
		if u.Name == name {
			return u, true
		}
	}
	return config.User{}, false
}

func setPassword(users []config.User, name, oldHash, newHash string) error {
	for i := range users {
		if users[i].Name != name {
			continue
		}
		if oldHash != "" && users[i].PasswordHash != oldHash {
			return ErrChanged
		}
		users[i].PasswordHash = newHash
		return nil
	}
	return fmt.Errorf("%w: %q", ErrNotFound, name)
}
