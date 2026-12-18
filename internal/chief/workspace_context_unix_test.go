//go:build !windows

package chief

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSyncWorkspaceContextKeepsPrivateInstructionsPrivate(t *testing.T) {
	ws := t.TempDir()
	path := filepath.Join(ws, "AGENTS.md")
	if err := os.WriteFile(path, []byte("Private instructions.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := SyncWorkspaceContext(ws); err != nil || !changed {
		t.Fatalf("sync: changed=%v err=%v", changed, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("private AGENTS.md permissions changed: %v, %v", info, err)
	}
}
