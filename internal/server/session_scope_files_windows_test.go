package server

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
)

func TestScopedExplorerDeletesOnlySymlink(t *testing.T) {
	testScopedDirectoryLinkDeletion(t, func(target, link string) error {
		err := os.Symlink(target, link)
		if errors.Is(err, syscall.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skipf("symlink privilege unavailable: %v", err)
		}
		return err
	})
}

func TestScopedExplorerDeletesOnlyJunction(t *testing.T) {
	testScopedDirectoryLinkDeletion(t, func(target, link string) error {
		cmd := proc.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", filepath.Base(link), filepath.Base(target))
		cmd.Dir = filepath.Dir(link)
		return cmd.Run()
	})
}

func TestSessionScopeAgentMutations(t *testing.T) { testScopedAgentMutations(t, checkoutJunction) }
