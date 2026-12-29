package licenses

import "context"

// Runner runs the go command; see runner.
type Runner = runner

// CollectWith is Collect with a replacement for the go command.
func CollectWith(ctx context.Context, moduleRoot string, run Runner) ([]Module, error) {
	return collect(ctx, moduleRoot, run)
}
