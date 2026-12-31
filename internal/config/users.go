package config

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

// ErrUserExists is returned by AppendUser when the user name is taken.
var ErrUserExists = errors.New("user already exists")

// ValidateUserName checks that name is usable as a user name.
func ValidateUserName(name string) error {
	switch {
	case name == "":
		return errors.New("name must not be empty")
	case !utf8.ValidString(name):
		return errors.New("name must be valid UTF-8")
	case len(name) > MaxUserNameLength:
		return fmt.Errorf("name must be at most %d bytes", MaxUserNameLength)
	case strings.ContainsFunc(name, unicode.IsControl):
		return errors.New("name must not contain control characters")
	}
	return nil
}

// ValidateHome checks that home is usable as the name of a user's home
// directory: a single path component below data_dir.
func ValidateHome(home string) error {
	switch {
	case home == "":
		return errors.New("must not be empty")
	case !utf8.ValidString(home):
		return errors.New("must be valid UTF-8")
	case len(home) > MaxUserNameLength:
		return fmt.Errorf("must be at most %d bytes", MaxUserNameLength)
	case strings.ContainsFunc(home, unicode.IsControl):
		return errors.New("must not contain control characters")
	case strings.ContainsAny(home, "/\\"):
		return errors.New(`must be a single directory name without "/" or "\"`)
	case home == "." || home == "..":
		return fmt.Errorf("must not be %q", home)
	case strings.HasPrefix(home, storage.ReservedPrefix):
		return fmt.Errorf("must not start with %q (reserved for homefs)", storage.ReservedPrefix)
	}
	return nil
}

// validateUserHome checks the effective home directory of u. If u has no
// explicit home and its name cannot be used as a directory name, the error
// asks for home to be set.
func validateUserHome(u User) error {
	if u.Home != "" {
		if err := ValidateHome(u.Home); err != nil {
			return fmt.Errorf("home %q %w", u.Home, err)
		}
		return nil
	}
	if err := ValidateHome(u.Name); err != nil {
		return fmt.Errorf("name %q cannot be used as the home directory name (it %w); set home to a directory name for this user", u.Name, err)
	}
	return nil
}

// AppendUser adds u as a new [[users]] entry to the TOML config data and
// returns the new content. data must be a valid config. The entry is
// appended textually, so comments and formatting of data are preserved.
// The result is parsed and validated before it is returned. If a user with
// the same name exists, the error wraps ErrUserExists.
func AppendUser(data []byte, u User, getenv func(string) string) ([]byte, error) {
	cfg, err := Parse(data, getenv)
	if err != nil {
		return nil, err
	}
	if _, ok := cfg.User(u.Name); ok {
		return nil, fmt.Errorf("%w: %q", ErrUserExists, u.Name)
	}
	if err := checkUsersTables(data); err != nil {
		return nil, err
	}

	nl := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		nl = "\r\n"
	}
	var b bytes.Buffer
	b.Grow(len(data) + 128)
	b.Write(data)
	if len(data) > 0 && data[len(data)-1] != '\n' {
		b.WriteString(nl)
	}
	b.WriteString(nl)
	b.WriteString("[[users]]" + nl)
	b.WriteString("name = " + quote(u.Name) + nl)
	b.WriteString("password_hash = " + quote(u.PasswordHash) + nl)
	fmt.Fprintf(&b, "read_only = %t%s", u.ReadOnly, nl)
	if u.Home != "" {
		b.WriteString("home = " + quote(u.Home) + nl)
	}
	if u.Admin {
		b.WriteString("admin = true" + nl)
	}

	out := b.Bytes()
	added, err := Parse(out, getenv)
	if err != nil {
		return nil, fmt.Errorf("add user: %w", err)
	}
	// Guard against the entry being merged into something else, e.g. when
	// the file defines users in a way the appended table does not extend.
	if len(added.Users) != len(cfg.Users)+1 || added.Users[len(added.Users)-1] != u {
		return nil, errors.New("add user: the new [[users]] entry was not read back as expected")
	}
	return out, nil
}

// checkUsersTables reports an error if data defines users in a form that an
// appended [[users]] table cannot extend, e.g. an inline array
// `users = [{...}]`. data must be valid TOML.
func checkUsersTables(data []byte) error {
	var m map[string]any
	md, err := toml.NewDecoder(bytes.NewReader(data)).Decode(&m)
	if err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	if md.IsDefined("users") && md.Type("users") != "ArrayHash" {
		return errors.New("users is defined as an inline array (users = [...]); " +
			"convert it to [[users]] tables to use \"homefs user add\"")
	}
	return nil
}
