// Command gen writes internal/licenses/generated/licenses.json, the licenses
// of the software compiled into HomeFS. Run it with "go generate
// ./internal/licenses" from anywhere inside the module.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/aethiopicuschan/homefs/internal/licenses"
)

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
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
	return os.WriteFile(filepath.Join(root, "internal", "licenses", "generated", "licenses.json"), data, 0o644)
}
