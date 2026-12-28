//go:build !windows

package server

import (
	"os"
	"testing"
)

func TestScopedExplorerDeletesOnlySymlink(t *testing.T) {
	testScopedDirectoryLinkDeletion(t, os.Symlink)
}
