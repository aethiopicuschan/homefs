package config

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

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

// ValidateUsers checks a list of users: valid and unique names, usable
// homes and bcrypt password hashes. An empty list is valid.
func ValidateUsers(users []User) error {
	var errs []error
	seen := make(map[string]bool, len(users))
	for i, u := range users {
		nameErr := ValidateUserName(u.Name)
		if nameErr != nil {
			errs = append(errs, fmt.Errorf("users[%d]: %w", i, nameErr))
		} else if seen[u.Name] {
			errs = append(errs, fmt.Errorf("users[%d]: duplicate user name %q", i, u.Name))
		}
		seen[u.Name] = true
		// An invalid name is reported above; only check the home derived
		// from it when the name itself is fine.
		if nameErr == nil || u.Home != "" {
			if err := validateUserHome(u); err != nil {
				errs = append(errs, fmt.Errorf("users[%d]: %w", i, err))
			}
		}
		if !strings.HasPrefix(u.PasswordHash, "$2") {
			errs = append(errs, fmt.Errorf("users[%d]: password_hash must be a bcrypt hash (use `homefs hash-password`)", i))
		}
	}
	return errors.Join(errs...)
}

// FormatUser returns u as a [[users]] TOML table, ending with a newline.
// home and admin are only written when set.
func FormatUser(u User) string {
	var b strings.Builder
	b.WriteString("[[users]]\n")
	b.WriteString("name = " + quote(u.Name) + "\n")
	b.WriteString("password_hash = " + quote(u.PasswordHash) + "\n")
	fmt.Fprintf(&b, "read_only = %t\n", u.ReadOnly)
	if u.Home != "" {
		b.WriteString("home = " + quote(u.Home) + "\n")
	}
	if u.Admin {
		b.WriteString("admin = true\n")
	}
	return b.String()
}

// usersHeader matches the header line of a [[users]] table.
var usersHeader = regexp.MustCompile(`^[ \t]*\[\[[ \t]*users[ \t]*\]\][ \t]*(#.*)?$`)

// tableHeader matches the header line of any table.
var tableHeader = regexp.MustCompile(`^[ \t]*\[`)

// usersComment is the comment that Example wrote above the users before
// they moved to the users file.
const usersComment = "# Users allowed to log in."

// RemoveUsers returns data without its [[users]] tables, keeping everything
// else (including comments) as it is. It also drops the comment lines
// directly above a [[users]] table that older versions of Example wrote
// there. The result is checked to parse to the same configuration without
// users; otherwise, e.g. for users given as an inline array, an error is
// returned and data should be edited by hand.
func RemoveUsers(data []byte, getenv func(string) string) ([]byte, error) {
	before, err := Parse(data, getenv)
	if err != nil {
		return nil, err
	}
	nl := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		nl = "\r\n"
	}
	lines := strings.SplitAfter(string(data), "\n")
	var out []string
	// removed collects the lines of the current [[users]] table; nil
	// outside of one.
	var removed []string
	for _, line := range lines {
		text := strings.TrimRight(line, "\r\n")
		switch {
		case usersHeader.MatchString(text):
			if removed == nil {
				out = dropUsersComment(out)
			}
			removed = []string{}
			continue
		case tableHeader.MatchString(text) && removed != nil:
			// The comments directly above the next table belong to it.
			out = append(out, leadingComments(removed, nl)...)
			removed = nil
		}
		if removed != nil {
			removed = append(removed, line)
		} else {
			out = append(out, line)
		}
	}
	result := strings.Join(out, "")
	// Collapse the blank lines left where tables were removed.
	result = strings.TrimRight(result, "\r\n") + nl
	for strings.Contains(result, nl+nl+nl) {
		result = strings.ReplaceAll(result, nl+nl+nl, nl+nl)
	}
	after, err := Parse([]byte(result), getenv)
	if err != nil {
		return nil, fmt.Errorf("remove users: %w", err)
	}
	before.Users = nil
	if len(after.Users) > 0 || !reflect.DeepEqual(before, after) {
		return nil, errors.New("remove users: the [[users]] entries cannot be removed automatically; delete them by hand")
	}
	return []byte(result), nil
}

// leadingComments returns the comment lines at the end of lines, up to the
// first line that is neither a comment nor blank, with one blank line
// before them.
func leadingComments(lines []string, nl string) []string {
	i := len(lines)
	for i > 0 {
		text := strings.TrimSpace(lines[i-1])
		if text != "" && !strings.HasPrefix(text, "#") {
			break
		}
		i--
	}
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i == len(lines) {
		return nil
	}
	return append([]string{nl}, lines[i:]...)
}

// dropUsersComment removes the comment that Example wrote above the first
// [[users]] table from the end of lines.
func dropUsersComment(lines []string) []string {
	if n := len(lines); n > 0 && strings.HasPrefix(lines[n-1], usersComment) {
		return lines[:n-1]
	}
	return lines
}
