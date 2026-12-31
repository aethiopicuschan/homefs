package cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/homefs/internal/cli"
)

func TestHelp(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		args      []string
		vars      map[string]string
		wantPaths []string
	}{
		{name: "help", args: []string{"help"}, vars: map[string]string{"HOME": "/home/u"}, wantPaths: []string{"/home/u/.config/homefs/config.toml", "/etc/homefs/config.toml"}},
		{name: "-h", args: []string{"-h"}, vars: map[string]string{"HOME": "/home/u", "XDG_CONFIG_HOME": "/xdg"}, wantPaths: []string{"/xdg/homefs/config.toml", "/home/u/.config/homefs/config.toml", "/etc/homefs/config.toml"}},
		{name: "--help", args: []string{"--help"}, vars: map[string]string{}, wantPaths: []string{"/etc/homefs/config.toml"}},
		{name: "env override", args: []string{"-help"}, vars: map[string]string{"HOMEFS_CONFIG": "/config/config.toml", "HOME": "/home/u"}, wantPaths: []string{"$HOMEFS_CONFIG is set", "/config/config.toml"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res := run(t, tt.args, "", env(tt.vars), cli.Hooks{})
			assert.Equal(t, 0, res.code)
			assert.Empty(t, res.stderr)
			for _, cmd := range []string{"serve", "init", "user add", "hash-password", "check-config", "update", "version", "help"} {
				assert.Contains(t, res.stdout, "  "+cmd)
			}
			for _, p := range tt.wantPaths {
				assert.Contains(t, res.stdout, p)
			}
			if tt.vars["HOMEFS_CONFIG"] != "" {
				assert.NotContains(t, res.stdout, "/etc/homefs/config.toml")
			}
		})
	}
}

func TestUnknownCommand(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args []string
	}{
		{name: "typo", args: []string{"serv"}},
		{name: "positional", args: []string{"files", "-x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res := run(t, tt.args, "", env(nil), cli.Hooks{})
			assert.Equal(t, 2, res.code)
			assert.Contains(t, res.stderr, `unknown command "`+tt.args[0]+`"`)
			assert.Contains(t, res.stderr, "Commands:")
			assert.Empty(t, res.stdout)
		})
	}
}

func TestSubcommandFlags(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
	}{
		{name: "serve help", args: []string{"serve", "-h"}, wantCode: 0, wantStderr: "Usage: homefs serve"},
		{name: "flag first runs serve", args: []string{"-listen", ":1", "-h"}, wantCode: 0, wantStderr: "-listen"},
		{name: "init help", args: []string{"init", "-h"}, wantCode: 0, wantStderr: "-force"},
		{name: "hash-password help", args: []string{"hash-password", "-h"}, wantCode: 0, wantStderr: "Usage: homefs hash-password"},
		{name: "check-config help", args: []string{"check-config", "-help"}, wantCode: 0, wantStderr: "-config"},
		{name: "user add help", args: []string{"user", "add", "-h"}, wantCode: 0, wantStderr: "Usage: homefs user add"},
		{name: "version help", args: []string{"version", "-h"}, wantCode: 0, wantStderr: "Usage: homefs version"},
		{name: "unknown flag", args: []string{"serve", "-nope"}, wantCode: 2, wantStderr: "flag provided but not defined: -nope"},
		{name: "unknown flag as default command", args: []string{"-nope"}, wantCode: 2, wantStderr: "-nope"},
		{name: "extra argument", args: []string{"check-config", "extra"}, wantCode: 2, wantStderr: `unexpected argument "extra"`},
		{name: "version extra argument", args: []string{"version", "x"}, wantCode: 2, wantStderr: `unexpected argument "x"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res := run(t, tt.args, "", env(nil), cli.Hooks{})
			assert.Equal(t, tt.wantCode, res.code)
			assert.Contains(t, res.stderr, tt.wantStderr)
		})
	}
}

func TestRunNilGetenv(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args []string
	}{
		{name: "help", args: []string{"help"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res := run(t, tt.args, "", nil, cli.Hooks{})
			assert.Equal(t, 0, res.code)
			assert.Contains(t, res.stdout, "/etc/homefs/config.toml")
		})
	}
}
