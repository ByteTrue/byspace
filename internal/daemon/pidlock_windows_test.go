//go:build windows

package daemon

import "testing"

func TestWritePIDLockRecordsWindowsUIDAsZero(t *testing.T) {
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: 50123}); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadPIDLock(home)
	if !ok {
		t.Fatal("lock missing")
	}
	if info.UID != 0 {
		t.Fatalf("uid = %d, want 0 on Windows (os.Getuid reports -1)", info.UID)
	}
}
