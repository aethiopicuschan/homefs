package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/aethiopicuschan/homefs/internal/auth"
	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/userdb"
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
	case "passwd":
		return a.userPasswd(rest)
	default:
		fmt.Fprintf(a.stderr, "homefs user: unknown subcommand %q\n\n", sub)
		a.userUsage(a.stderr)
		return exitUsage
	}
}

func (a *app) userUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: homefs user <subcommand> [flags]

Subcommands:
  add     Add a user.
  passwd  Set the password of a user, e.g. a forgotten one.

The users are kept in data_dir/`+userdb.FileName+`.
Run "homefs user <subcommand> -h" for the flags of a subcommand.
`)
}

// userName parses the flags of a user subcommand and returns its single
// name argument.
func (a *app) userName(cmd string, fs *flag.FlagSet, args []string) (string, int, bool) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return "", exitOK, false
		}
		return "", exitUsage, false
	}
	switch fs.NArg() {
	case 0:
		fmt.Fprintf(a.stderr, "homefs %s: missing user name\n", cmd)
		fs.Usage()
		return "", exitUsage, false
	case 1:
		return fs.Arg(0), exitOK, true
	default:
		hint := "only one user at a time"
		if strings.HasPrefix(fs.Arg(1), "-") {
			hint = "flags must come before the name"
		}
		fmt.Fprintf(a.stderr, "homefs %s: unexpected argument %q (%s)\n", cmd, fs.Arg(1), hint)
		fs.Usage()
		return "", exitUsage, false
	}
}

func (a *app) userAdd(args []string) int {
	const cmd = "user add"
	fs := a.newFlagSet(cmd, "[flags] <name>", "Add a user to data_dir/"+userdb.FileName+". Flags must come before the name.\n"+
		"The password is read from the terminal, or as one line from standard input.\n"+
		"Restart homefs to let the new user log in.")
	cfgFlag := fs.String("config", "", "configuration `file` (default: first existing file of the search path)")
	readOnly := fs.Bool("read-only", false, "the user can browse and download, but not change anything")
	admin := fs.Bool("admin", false, "the user can update HomeFS from the web UI")
	home := fs.String("home", "", "home `directory` below data_dir holding the user's files (default: the user name); "+
		"users with the same home share their files")
	name, code, ok := a.userName(cmd, fs, args)
	if !ok {
		return code
	}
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

	cfg, db, code, ok := a.openUsers(cmd, *cfgFlag, true)
	if !ok {
		return code
	}
	path := userdb.Path(cfg.DataDir)
	if db != nil {
		if _, ok := db.User(name); ok {
			return a.errorf(cmd, "user %q already exists in %s", name, path)
		}
	}

	pw, err := a.readPassword(fmt.Sprintf("Password for %s: ", name), true)
	if err != nil {
		return a.errorf(cmd, "%v", err)
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return a.errorf(cmd, "%v", err)
	}
	u := config.User{Name: name, PasswordHash: hash, ReadOnly: *readOnly, Home: *home, Admin: *admin}
	if db != nil {
		err = db.Add(u)
	} else {
		err = userdb.Create(cfg.DataDir, []config.User{u})
	}
	if err != nil {
		return a.errorf(cmd, "%v", err)
	}
	fmt.Fprintf(a.stdout, "Added user %s to %s\nFiles: %s\nRestart homefs to let %s log in.\n",
		name, path, filepath.Join(cfg.DataDir, u.HomeDir()), name)
	return exitOK
}

func (a *app) userPasswd(args []string) int {
	const cmd = "user passwd"
	fs := a.newFlagSet(cmd, "[flags] <name>", "Set the password of a user in data_dir/"+userdb.FileName+", e.g. a forgotten one.\n"+
		"Flags must come before the name. The password is read from the terminal, or as one line\n"+
		"from standard input. A running homefs applies it at once and signs the user out everywhere.")
	cfgFlag := fs.String("config", "", "configuration `file` (default: first existing file of the search path)")
	name, code, ok := a.userName(cmd, fs, args)
	if !ok {
		return code
	}
	cfg, db, code, ok := a.openUsers(cmd, *cfgFlag, false)
	if !ok {
		return code
	}
	path := userdb.Path(cfg.DataDir)
	if _, ok := db.User(name); !ok {
		return a.errorf(cmd, "no user %q in %s", name, path)
	}
	pw, err := a.readPassword(fmt.Sprintf("New password for %s: ", name), true)
	if err != nil {
		return a.errorf(cmd, "%v", err)
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return a.errorf(cmd, "%v", err)
	}
	if err := db.SetPassword(name, "", hash); err != nil {
		return a.errorf(cmd, "%v", err)
	}
	fmt.Fprintf(a.stdout, "Changed the password of %s in %s\nA running homefs applies it at once; %s is signed out everywhere.\n",
		name, path, name)
	return exitOK
}
