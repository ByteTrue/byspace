//go:build !windows

package server

import (
	"os"
	"testing"
)

func checkoutSymlink(t *testing.T, alias, real string) {
	t.Helper()
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
}
func TestManagedDirectoryRejectsLinkedParent(t *testing.T) {
	testManagedDirectoryRejectsLinkedParent(t, checkoutSymlink)
}
func TestExternalCheckoutSymlink(t *testing.T)   { testExternalCheckoutAlias(t, checkoutSymlink) }
func TestScheduledWorkspaceSymlink(t *testing.T) { testScheduledWorkspaceAlias(t, checkoutSymlink) }
func TestCheckoutAutomationAlias(t *testing.T)   { testCheckoutAutomationAlias(t, checkoutSymlink) }
