//go:build linux

package proc

import (
	"os"
	"testing"
)

func TestProcessIdentityDoesNotRequirePS(t *testing.T) {
	// The distroless container runs without ps or a shell.
	t.Setenv("PATH", t.TempDir())
	pid := os.Getpid()
	identity := CaptureProcessIdentity(pid)
	if identity == "" || !ProcessStillMatches(pid, identity) || ProcessStillMatches(pid, identity+"-previous") {
		t.Fatalf("cannot distinguish process instances without ps: %q", identity)
	}
}
