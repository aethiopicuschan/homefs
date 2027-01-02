// Command gen writes internal/licenses/generated/licenses.json, the licenses
// of the software compiled into HomeFS. Run it with "go generate
// ./internal/licenses" from anywhere inside the module.
//
// With -check it writes nothing and fails when the file is out of date; the
// pre-commit hook and CI run it that way.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/aethiopicuschan/homefs/internal/licenses"
)

func main() {
	check := flag.Bool("check", false, "fail when the generated file is out of date instead of writing it")
	flag.Parse()
	if err := run(context.Background(), *check); err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, check bool) error {
	root, err := licenses.FindModuleRoot(".")
	if err != nil {
		return err
	}
	mods, err := licenses.Collect(ctx, root)
	if err != nil {
		return err
	}
	data, err := licenses.Marshal(mods)
	if err != nil {
		return err
	}
	path := filepath.Join(root, "internal", "licenses", "generated", "licenses.json")
	if !check {
		return os.WriteFile(path, data, 0o644)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, data) {
		return errors.New("internal/licenses/generated/licenses.json is out of date: run `go generate ./internal/licenses`")
	}
	return nil
}
