//go:build windows

package providers

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestProviderWorkspacePathMissingHistoryUsesPlatformCase(t *testing.T) {
	root := t.TempDir()
	upper, lower := filepath.Join(root, "Missing"), filepath.Join(root, "missing")
	if got := sameProviderPath(upper, lower); !got {
		t.Fatalf("missing workspace case equality = %v on Windows", got)
	}
	if !sameProviderPath(upper, filepath.Join(root, "unused", "..", "Missing")) {
		t.Fatal("lexically equivalent historical workspace paths did not match")
	}
}

func createProviderWorkspaceLink(t *testing.T, target, link string) {
	t.Helper()
	command, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(command) {
		t.Fatal("junction creator must be absolute")
	}
	info, err := os.Stat(command)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("invalid junction creator: %v", err)
	}
	argv := []string{"/d", "/c", "mklink", "/J", link, target}
	for _, arg := range argv {
		if strings.TrimSpace(arg) == "" {
			t.Fatal("blank junction argv")
		}
	}
	if output, err := exec.Command(command, argv...).CombinedOutput(); err != nil {
		t.Fatalf("create owned workspace junction: %v: %s", err, output)
	}
}
