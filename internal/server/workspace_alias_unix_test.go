//go:build !windows

package server

import (
	"os"
	"testing"
)

func TestManagedDirectoryRejectsLinkedParent(t *testing.T) {
	testManagedDirectoryRejectsLinkedParent(t, func(t *testing.T, alias, real string) {
		if err := os.Symlink(real, alias); err != nil {
			t.Fatal(err)
		}
	})
}

func TestExternalCheckoutSymlink(t *testing.T) {
	testExternalCheckoutAlias(t, func(t *testing.T, alias, real string) {
		if err := os.Symlink(real, alias); err != nil {
			t.Fatalf("directory symlink unavailable: %v", err)
		}
	})
}

func TestScheduledWorkspaceSymlink(t *testing.T) {
	testScheduledWorkspaceAlias(t, func(t *testing.T, alias, real string) {
		if err := os.Symlink(real, alias); err != nil {
			t.Fatal(err)
		}
	})
}
