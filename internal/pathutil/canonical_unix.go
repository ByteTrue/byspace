//go:build !windows

package pathutil

import "path/filepath"

// CanonicalPath resolves an existing path.
func CanonicalPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
