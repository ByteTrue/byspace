//go:build !windows

package daemon

import "path/filepath"

func resolveSelection(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
