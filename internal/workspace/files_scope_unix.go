//go:build !windows

package workspace

import "path/filepath"

func canonicalWorkspacePath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
