//go:build !windows

package server

import (
	"os"
	"testing"
)

func TestScopedExplorerDeletesOnlySymlink(t *testing.T) {
	testScopedDirectoryLinkDeletion(t, os.Symlink)
}

func TestSessionScopeAgentMutations(t *testing.T) { testScopedAgentMutations(t, checkoutSymlink) }
