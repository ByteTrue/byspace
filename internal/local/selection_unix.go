//go:build !windows

package local

import "path/filepath"

func resolveSelection(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
