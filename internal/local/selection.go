package local

import (
	"os"
	"path/filepath"
)

// SelectedDirectory resolves a user-selected directory once, before registering
// it or looking it up by cwd. Preserve missing paths for command-specific errors.
// Never use this for stored roots or for paths inside a workspace.
func SelectedDirectory(raw string) (string, error) {
	path, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return path, nil
	}
	return resolveSelection(path)
}
