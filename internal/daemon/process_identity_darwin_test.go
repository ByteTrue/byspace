//go:build darwin

package daemon

import (
	"testing"
)

// Stop verifies the recorded start identity while holding the PID file lock. That path must not
// depend on an external ps found on PATH.
func TestStopRunningVerifiesIdentityUnderLockWithoutPATH(t *testing.T) {
	name := standInFileName("byspace")
	_, cmd := startDaemonStandIn(t, name)
	home := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	if err := WritePIDLock(home, PIDLockInfo{PID: cmd.Process.Pid, ExeName: name}); err != nil {
		t.Fatal(err)
	}
	requireStopped(t, home, cmd)
}
