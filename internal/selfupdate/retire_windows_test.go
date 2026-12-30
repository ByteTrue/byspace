package selfupdate

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/updatefixture"
)

func TestVerifiedPromotionPreservesEarlierWorkerImageAndDelaysRetirement(t *testing.T) {
	predecessor := updatefixture.BySpaceBinary(t, "0.38.1")
	successor := updatefixture.BySpaceBinary(t, "0.38.2")

	dir := t.TempDir()
	exe := filepath.Join(dir, "byspace.exe")
	if err := os.WriteFile(exe, predecessor, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe+".old", []byte("earlier-worker-image"), 0o600); err != nil {
		t.Fatal(err)
	}

	rel := serveReleasePayload(t, "0.38.2", successor)
	staged, err := StageVerifiedBinary(context.Background(), rel, exe)
	if err != nil {
		t.Fatalf("StageVerifiedBinary: %v", err)
	}
	if err := InstallVerifiedBinary(context.Background(), staged, exe); err != nil {
		t.Fatalf("InstallVerifiedBinary: %v", err)
	}

	// The verified successor is now installed at exe, the previous image moved to .old-2,
	// and the earlier worker image at .old remains untouched for delayed retirement.
	updatefixture.AssertInstalledProductAndVersion(t, exe, "0.38.2")
	if got, err := os.ReadFile(exe + ".old"); err != nil || string(got) != "earlier-worker-image" {
		t.Fatalf("earlier .old image = %q (%v), want preserved", got, err)
	}
	if got, err := os.ReadFile(exe + ".old-2"); err != nil || !bytes.Equal(got, predecessor) {
		t.Fatalf("predecessor .old-2 missing or altered (%v)", err)
	}

	// A successor daemon snapshots both .old and .old-2 and retires them once ready and idle.
	retire := OldImages(exe)
	if retire == nil || !retire() {
		t.Fatal("OldImages failed to retire delayed Windows predecessors")
	}
	for _, retired := range []string{exe + ".old", exe + ".old-2"} {
		if _, err := os.Stat(retired); !os.IsNotExist(err) {
			t.Fatalf("%s was not retired: %v", filepath.Base(retired), err)
		}
	}
	updatefixture.AssertInstalledProductAndVersion(t, exe, "0.38.2")
}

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
