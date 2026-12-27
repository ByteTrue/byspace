//go:build darwin

package proc

import (
	"os"
	"testing"
)

func TestProcessIdentityDoesNotRequirePS(t *testing.T) {
	// Identity queries run under the PID file lock and must not spawn a helper found on PATH.
	t.Setenv("PATH", t.TempDir())
	pid := os.Getpid()
	identity := CaptureProcessIdentity(pid)
	if identity == "" || !ProcessStillMatches(pid, identity) || ProcessStillMatches(pid, identity+"-previous") {
		t.Fatalf("cannot distinguish process instances without ps: %q", identity)
	}
}
