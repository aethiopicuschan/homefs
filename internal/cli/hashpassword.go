package cli

import (
	"fmt"

	"github.com/aethiopicuschan/homefs/internal/auth"
)

func (a *app) hashPassword(args []string) int {
	fs := a.newFlagSet("hash-password", "", "Read a password and print its bcrypt hash for a [[users]] entry.\n"+
		"The password is read from the terminal, or as one line from standard input.")
	if code, ok := a.parseFlags(fs, args); !ok {
		return code
	}
	pw, err := a.readPassword("Password: ", true)
	if err != nil {
		return a.errorf("hash-password", "%v", err)
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return a.errorf("hash-password", "%v", err)
	}
	fmt.Fprintln(a.stdout, hash)
	return exitOK
}
