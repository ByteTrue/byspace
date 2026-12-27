//go:build !windows

package daemon

import (
	"os"
	"testing"
)

func TestWritePIDLockRecordsCurrentUnixUID(t *testing.T) {
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: os.Getpid(), ExeName: testExecutableName(t)}); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadPIDLock(home)
	if !ok {
		t.Fatal("lock missing")
	}
	if info.UID != os.Getuid() {
		t.Fatalf("uid = %d, want %d", info.UID, os.Getuid())
	}
}
