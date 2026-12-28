//go:build !windows

package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func linkWorkspaceDir(t *testing.T, root, target, link string) {
	t.Helper()
	if err := os.Symlink(filepath.Join(root, target), filepath.Join(root, link)); err != nil {
		t.Fatal(err)
	}
}
