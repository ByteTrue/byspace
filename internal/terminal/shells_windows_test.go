package terminal

import (
	"testing"
)

func TestDetectInstalledShellsLiveWindowsSmoke(t *testing.T) {
	shells := DetectInstalledShells()
	if len(shells) < 2 {
		t.Fatalf("expected multiple Windows shells (PowerShell/CMD), got %+v", shells)
	}
	if !shells[0].IsDefault {
		t.Fatalf("expected first shell to be default, got %+v", shells[0])
	}
	sess, err := StartSession(StartOptions{Cwd: t.TempDir(), Rows: 24, Cols: 80, private: true})
	if err != nil {
		t.Fatalf("StartSession with default Windows shell failed: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	if got := sess.Command(); got != shells[0].Path {
		t.Fatalf("StartSession command = %q, want default shell %q", got, shells[0].Path)
	}
}
