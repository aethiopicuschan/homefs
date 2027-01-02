package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"

	"github.com/aethiopicuschan/homefs/internal/atomicfile"
	"github.com/aethiopicuschan/homefs/internal/config"
	"github.com/aethiopicuschan/homefs/internal/userdb"
)

// migration is the outcome of moving the [[users]] entries of a
// configuration file to the users file in data_dir.
type migration struct {
	// configPath is the configuration file.
	configPath string
	// usersPath is the users file.
	usersPath string
	// imported is the number of users copied to the users file; 0 if it
	// existed already.
	imported int
	// cleaned reports whether the entries were removed from the
	// configuration file.
	cleaned bool
	// left is why the configuration file still has [[users]] entries (nil
	// if it has none).
	left error
}

// migrateUsers moves the [[users]] entries of the configuration file at path
// (parsed as cfg) to the users file in cfg.DataDir, unless that exists, and
// removes them from the configuration file if homefs may write it.
func (a *app) migrateUsers(path string, cfg *config.Config) (migration, error) {
	m := migration{configPath: path, usersPath: userdb.Path(cfg.DataDir)}
	if len(cfg.Users) == 0 {
		return m, nil
	}
	switch err := userdb.Create(cfg.DataDir, cfg.Users); {
	case err == nil:
		m.imported = len(cfg.Users)
	case !errors.Is(err, fs.ErrExist):
		return m, fmt.Errorf("move the users to %s: %w", m.usersPath, err)
	}
	data, err := os.ReadFile(path)
	if err == nil {
		var out []byte
		if out, err = config.RemoveUsers(data, a.getenv); err == nil {
			err = atomicfile.Replace(path, out)
		}
	}
	if err != nil {
		m.left = err
	} else {
		m.cleaned = true
	}
	return m, nil
}

// log reports m to logger.
func (m migration) log(logger *slog.Logger) {
	if m.imported > 0 {
		logger.Info("moved the users from the configuration file to the users file", "count", m.imported, "config", m.configPath, "users", m.usersPath)
	}
	if m.cleaned {
		logger.Info("removed the [[users]] entries from the configuration file", "config", m.configPath)
	}
	if m.left != nil {
		logger.Warn("the configuration file still has [[users]] entries, which are ignored; "+
			"the users are kept in the users file, delete the entries from the configuration file",
			"config", m.configPath, "users", m.usersPath, "reason", m.left)
	}
}

// print reports m on the standard error of a.
func (m migration) print(a *app) {
	if m.imported > 0 {
		fmt.Fprintf(a.stderr, "Moved %d user(s) from %s to %s\n", m.imported, m.configPath, m.usersPath)
	}
	if m.cleaned {
		fmt.Fprintf(a.stderr, "Removed the [[users]] entries from %s\n", m.configPath)
	}
	if m.left != nil {
		fmt.Fprintf(a.stderr, "warning: %s still has [[users]] entries, which are ignored; delete them (%v)\n", m.configPath, m.left)
	}
}

// openUsers loads the configuration for cmd, moves its users to the users
// file and opens that. With allowMissing, a missing users file is no error
// and db is nil. On failure, it reports the error and returns ok false.
func (a *app) openUsers(cmd, cfgFlag string, allowMissing bool) (cfg *config.Config, db *userdb.File, code int, ok bool) {
	path, err := a.configPath(cfgFlag)
	if err != nil {
		return nil, nil, a.errorf(cmd, "%v", err), false
	}
	if cfg, err = config.Load(path, a.getenv); err != nil {
		return nil, nil, a.errorf(cmd, "%v", err), false
	}
	m, err := a.migrateUsers(path, cfg)
	if err != nil {
		return nil, nil, a.errorf(cmd, "%v", err), false
	}
	m.print(a)
	db, err = userdb.Open(cfg.DataDir, nil)
	switch {
	case errors.Is(err, fs.ErrNotExist) && allowMissing:
		return cfg, nil, exitOK, true
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil, a.errorf(cmd, "no users yet (%s does not exist); add one with \"homefs user add\"", m.usersPath), false
	case err != nil:
		return nil, nil, a.errorf(cmd, "%v", err), false
	}
	return cfg, db, exitOK, true
}
