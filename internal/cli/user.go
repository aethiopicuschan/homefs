package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/aethiopicuschan/homefs/internal/auth"
	"github.com/aethiopicuschan/homefs/internal/config"
)

// user dispatches the "user" command group.
func (a *app) user(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(a.stderr, "homefs user: missing subcommand")
		fmt.Fprintln(a.stderr)
		a.userUsage(a.stderr)
		return exitUsage
	}
	switch sub, rest := args[0], args[1:]; sub {
	case "-h", "-help", "--help", "help":
		a.userUsage(a.stdout)
		return exitOK
	case "add":
		return a.userAdd(rest)
	default:
		fmt.Fprintf(a.stderr, "homefs user: unknown subcommand %q\n\n", sub)
		a.userUsage(a.stderr)
		return exitUsage
	}
}

func (a *app) userUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: homefs user <subcommand> [flags]

Subcommands:
  add  Add a user to the configuration file.

Run "homefs user <subcommand> -h" for the flags of a subcommand.
`)
}

func (a *app) userAdd(args []string) int {
	const cmd = "user add"
	fs := a.newFlagSet(cmd, "[flags] <name>", "Add a user to the configuration file. Flags must come before the name.\n"+
		"The password is read from the terminal, or as one line from standard input.\n"+
		"The file keeps its comments, mode and owner. Restart homefs to apply the change.")
	cfgFlag := fs.String("config", "", "configuration `file` (default: first existing file of the search path)")
	readOnly := fs.Bool("read-only", false, "the user can browse and download, but not change anything")
	admin := fs.Bool("admin", false, "the user can update HomeFS from the web UI")
	home := fs.String("home", "", "home `directory` below data_dir holding the user's files (default: the user name); "+
		"users with the same home share their files")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	switch fs.NArg() {
	case 0:
		fmt.Fprintf(a.stderr, "homefs %s: missing user name\n", cmd)
		fs.Usage()
		return exitUsage
	case 1:
	default:
		hint := "only one user can be added at a time"
		if strings.HasPrefix(fs.Arg(1), "-") {
			hint = "flags must come before the name"
		}
		fmt.Fprintf(a.stderr, "homefs %s: unexpected argument %q (%s)\n", cmd, fs.Arg(1), hint)
		fs.Usage()
		return exitUsage
	}
	name := fs.Arg(0)
	if err := config.ValidateUserName(name); err != nil {
		return a.errorf(cmd, "invalid user name %q: %v", name, err)
	}
	if *home != "" {
		if err := config.ValidateHome(*home); err != nil {
			return a.errorf(cmd, "invalid -home %q: %v", *home, err)
		}
	} else if err := config.ValidateHome(name); err != nil {
		return a.errorf(cmd, "user name %q cannot be used as a directory name (%v); choose a home directory with -home", name, err)
	}

	path, err := a.configPath(*cfgFlag)
	if err != nil {
		return a.errorf(cmd, "%v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return a.errorf(cmd, "read config: %v", err)
	}
	cfg, err := config.Parse(data, a.getenv)
	if err != nil {
		return a.errorf(cmd, "%s: %v", path, err)
	}
	if _, ok := cfg.User(name); ok {
		return a.errorf(cmd, "user %q already exists in %s", name, path)
	}
	// Dry run with a placeholder hash, so that a file the entry cannot be
	// appended to is reported before the password is asked for.
	dry := config.User{Name: name, PasswordHash: placeholderHash, ReadOnly: *readOnly, Home: *home, Admin: *admin}
	if _, err := config.AppendUser(data, dry, a.getenv); err != nil {
		return a.errorf(cmd, "%s: %v", path, err)
	}

	pw, err := a.readPassword(fmt.Sprintf("Password for %s: ", name), true)
	if err != nil {
		return a.errorf(cmd, "%v", err)
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return a.errorf(cmd, "%v", err)
	}
	out, err := config.AppendUser(data, config.User{Name: name, PasswordHash: hash, ReadOnly: *readOnly, Home: *home, Admin: *admin}, a.getenv)
	if err != nil {
		return a.errorf(cmd, "%s: %v", path, err)
	}
	if err := replaceFile(path, out); err != nil {
		return a.errorf(cmd, "%v", err)
	}
	u := config.User{Name: name, Home: *home}
	fmt.Fprintf(a.stdout, "Added user %s to %s\nFiles: %s\nRestart homefs to apply the change.\n",
		name, path, filepath.Join(cfg.DataDir, u.HomeDir()))
	return exitOK
}

// placeholderHash stands in for the real hash in the dry run of userAdd.
const placeholderHash = "$2a$10$placeholderplaceholderplaceholderplaceholderplace"

// replaceFile atomically replaces the contents of the existing file at path
// with data. Symlinks are resolved so that the link itself is kept, and the
// new file gets the permission bits and (where possible) the owner of the
// old one.
func replaceFile(path string, data []byte) (err error) {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	fi, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", target)
	}
	dir := filepath.Dir(target)
	f, err := os.CreateTemp(dir, "."+filepath.Base(target)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if err = f.Chmod(fi.Mode().Perm()); err != nil {
		return err
	}
	if err = keepOwner(f, fi); err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, target); err != nil {
		return err
	}
	syncDir(dir)
	return nil
}

// keepOwner gives f the owner and group of old if they differ, so that a
// config file shared with a service group (e.g. root:homefs 0640) stays
// readable by the service.
func keepOwner(f *os.File, old os.FileInfo) error {
	want, ok := old.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	cur, err := f.Stat()
	if err != nil {
		return err
	}
	have, ok := cur.Sys().(*syscall.Stat_t)
	if !ok || (have.Uid == want.Uid && have.Gid == want.Gid) {
		return nil
	}
	if err := f.Chown(int(want.Uid), int(want.Gid)); err != nil {
		return fmt.Errorf("keep owner %d:%d of the configuration file: %w", want.Uid, want.Gid, err)
	}
	return nil
}

// syncDir flushes the directory entry of a rename; errors are ignored.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}
