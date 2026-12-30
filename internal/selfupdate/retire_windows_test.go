package selfupdate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFailedPromotionPreservesEarlierWorkerImage(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "byspace.exe")
	for name, content := range map[string]string{exe: "serving", exe + ".old": "worker"} {
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := InstallBinary(exe+".missing", exe); err == nil {
		t.Fatal("promoted missing stage")
	}
	for name, want := range map[string]string{exe: "serving", exe + ".old": "worker"} {
		if got, err := os.ReadFile(name); err != nil || string(got) != want {
			t.Fatalf("%s after rollback: %q %v", filepath.Base(name), got, err)
		}
	}
}

func TestOldImagesCannotRetireLaterRollback(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "byspace.exe")
	write := func(name string) {
		if err := os.WriteFile(name, []byte("image"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{exe, exe + ".old", exe + ".old-2", exe + ".old-other"} {
		write(name)
	}
	retire := OldImages(exe)
	if err := os.Rename(exe+".old", exe+".moved"); err != nil {
		t.Fatal(err)
	}
	write(exe + ".old")
	write(exe + ".old-3")
	if retire == nil || !retire() {
		t.Fatal("failed to retire old image")
	}
	if _, err := os.Stat(exe + ".old-2"); !os.IsNotExist(err) {
		t.Fatal("old image left behind", err)
	}
	retire = OldImages(exe)
	if err := os.Rename(exe, exe+".old-4"); err != nil {
		t.Fatal(err)
	}
	write(exe)
	if retire == nil || !retire() {
		t.Fatal("cleanup did not stop at a new generation")
	}
	for _, name := range []string{exe, exe + ".old", exe + ".old-3", exe + ".old-4", exe + ".old-other"} {
		if _, err := os.Stat(name); err != nil {
			t.Fatal(err)
		}
	}
}
