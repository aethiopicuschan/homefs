package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/aethiopicuschan/homefs/internal/auth"
	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/userdb"
)

const (
	defaultUser    = "admin"
	defaultDataDir = "HomeFS"
)

func (a *app) init(args []string) int {
	fs := a.newFlagSet("init", "[flags]", "Create a configuration file, and a first user (an admin) in data_dir/"+userdb.FileName+".\n"+
		"The password is read from the terminal, or as one line from standard input.")
	cfgFlag := fs.String("config", "", "configuration `file` to write (default $HOMEFS_CONFIG, $XDG_CONFIG_HOME/homefs/config.toml or ~/.config/homefs/config.toml)")
	data := fs.String("data", "", "data `directory` (default ~/"+defaultDataDir+")")
	user := fs.String("user", "", "name of the first user (default $USER, or \""+defaultUser+"\")")
	force := fs.Bool("force", false, "overwrite an existing configuration file")
	if code, ok := a.parseFlags(fs, args); !ok {
		return code
	}

	path := *cfgFlag
	var err error
	if path == "" {
		if path, err = config.UserConfigPath(a.getenv); err != nil {
			return a.errorf("init", "%v", err)
		}
	}
	if path, err = config.ExpandPath(path, a.getenv); err != nil {
		return a.errorf("init", "-config: %v", err)
	}
	dataDir := *data
	if dataDir == "" {
		dataDir = "~/" + defaultDataDir
	}
	if dataDir, err = config.ExpandPath(dataDir, a.getenv); err != nil {
		return a.errorf("init", "-data: %v", err)
	}
	name := *user
	if name == "" {
		name = a.getenv("USER")
	}
	if name == "" {
		name = defaultUser
	}
	if err := config.ValidateUserName(name); err != nil {
		return a.errorf("init", "invalid user name %q: %v", name, err)
	}
	if err := config.ValidateHome(name); err != nil {
		return a.errorf("init", "user name %q cannot be used as a directory name (%v); choose another name with -user", name, err)
	}

	if _, err := os.Lstat(path); err == nil && !*force {
		return a.errorf("init", "%s already exists (use -force to overwrite)", path)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return a.errorf("init", "%v", err)
	}
	// A data directory that has users already (e.g. when the configuration
	// is written again) gets the user added.
	usersPath := userdb.Path(dataDir)
	db, err := userdb.Open(dataDir, nil)
	switch {
	case errors.Is(err, os.ErrNotExist):
		db = nil
	case err != nil:
		return a.errorf("init", "%v", err)
	default:
		if _, ok := db.User(name); ok {
			return a.errorf("init", "user %q already exists in %s (reset its password with \"homefs user passwd\")", name, usersPath)
		}
	}

	pw, err := a.readPassword(fmt.Sprintf("Password for %s: ", name), true)
	if err != nil {
		return a.errorf("init", "%v", err)
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return a.errorf("init", "%v", err)
	}
	content := config.Example(dataDir)
	if _, err := config.Parse([]byte(content), a.getenv); err != nil {
		return a.errorf("init", "%v", err)
	}
	if err := writeConfig(path, []byte(content), *force); err != nil {
		return a.errorf("init", "%v", err)
	}
	u := config.User{Name: name, PasswordHash: hash, Admin: true}
	if db != nil {
		err = db.Add(u)
	} else {
		err = userdb.Create(dataDir, []config.User{u})
	}
	if err != nil {
		return a.errorf("init", "%v", err)
	}

	serveCmd := "homefs"
	if found, err := config.Find(a.getenv, nil); err != nil || found != path {
		serveCmd = "homefs serve -config " + path
	}
	fmt.Fprintf(a.stdout, `Wrote %s
  data directory: %s (each user's files live in %s)
  user:           %s (admin, in %s)

Start the server with:
  %s

Then open http://localhost%s in your browser and sign in as %q.
Add more users with "homefs user add <name>".
`, path, dataDir, filepath.Join(dataDir, "<user>"), name, usersPath, serveCmd, config.DefaultListen, name)
	return exitOK
}

// writeConfig writes data to path with mode 0600, creating the parent
// directory with mode 0700. Unless force is set, an existing file is kept.
func writeConfig(path string, data []byte, force bool) (err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if !force {
		flags |= os.O_EXCL
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s already exists (use -force to overwrite)", path)
	}
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	// An existing file keeps its mode on truncation; tighten it.
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	_, err = f.Write(data)
	return err
}
