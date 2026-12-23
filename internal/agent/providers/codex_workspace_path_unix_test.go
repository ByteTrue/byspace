//go:build !windows

package providers

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProviderWorkspacePathKeepsDistinctPOSIXCase(t *testing.T) {
	root := t.TempDir()
	upper, lower := filepath.Join(root, "Workspace"), filepath.Join(root, "workspace")
	for _, dir := range []string{upper, lower} {
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			t.Fatal(err)
		}
	}
	upperInfo, err := os.Stat(upper)
	if err != nil {
		t.Fatal(err)
	}
	lowerInfo, err := os.Stat(lower)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(upperInfo, lowerInfo) {
		t.Skip("filesystem is case-insensitive")
	}
	if sameProviderPath(upper, lower) {
		t.Fatal("distinct case-sensitive workspace directories matched")
	}
}

func TestProviderWorkspacePathMissingHistoryUsesPlatformCase(t *testing.T) {
	root := t.TempDir()
	upper, lower := filepath.Join(root, "Missing"), filepath.Join(root, "missing")
	if got := sameProviderPath(upper, lower); got {
		t.Fatalf("missing workspace case equality = %v on POSIX", got)
	}
	if !sameProviderPath(upper, filepath.Join(root, "unused", "..", "Missing")) {
		t.Fatal("lexically equivalent historical workspace paths did not match")
	}
}

func createProviderWorkspaceLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
