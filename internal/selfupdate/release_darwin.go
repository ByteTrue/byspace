//go:build darwin

package selfupdate

import (
	"context"
	"os/exec"
)

// unpackAppArchive uses ditto, which preserves the macOS bundle metadata inside the zip.
func unpackAppArchive(ctx context.Context, zipPath, outDir string) ([]byte, error) {
	return exec.CommandContext(ctx, "ditto", "-x", "-k", zipPath, outDir).CombinedOutput()
}
