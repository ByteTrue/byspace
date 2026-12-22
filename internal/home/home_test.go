package home

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestHomeServerIDAndKeyPairPersistence(t *testing.T) {
	tmp := t.TempDir()
	h, err := Resolve(tmp)
	if err != nil {
		t.Fatal(err)
	}

	id1, err := GetOrCreateServerID(h)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(id1, "srv_") || len(id1) != 16 {
		t.Fatalf("unexpected serverId format: %q", id1)
	}
	id2, err := GetOrCreateServerID(h)
	if err != nil || id1 != id2 {
		t.Fatalf("expected stable serverId, got %q vs %q (%v)", id1, id2, err)
	}

	kp1, pub1, err := LoadOrCreateKeyPair(h)
	if err != nil {
		t.Fatal(err)
	}
	kp2, pub2, err := LoadOrCreateKeyPair(h)
	if err != nil {
		t.Fatal(err)
	}
	if pub1 != pub2 || kp1.PublicKey != kp2.PublicKey || kp1.SecretKey != kp2.SecretKey {
		t.Fatal("expected persisted keypair to reload identically")
	}

	info, err := os.Stat(filepath.Join(h, KeyPairFilename))
	if err != nil {
		t.Fatal(err)
	}
	// 0600 is meaningless on Windows, which models only the read-only bit.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 keypair file mode, got %o", info.Mode().Perm())
	}

	vk1, err := LoadOrCreateVAPIDKeys(h)
	if err != nil || vk1.PublicKey == "" || vk1.PrivateKey == "" {
		t.Fatalf("expected valid VAPID keys, got %+v (%v)", vk1, err)
	}
	vk2, err := LoadOrCreateVAPIDKeys(h)
	if err != nil || vk1 != vk2 {
		t.Fatalf("expected persisted VAPID keys to reload identically")
	}
}

func TestWriteAtomicRemovesTempFileWhenRenameFails(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	const original = "keep existing target"
	if err := os.WriteFile(filepath.Join(target, "marker"), []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := WriteAtomic(target, []byte("replacement"), 0o600); err == nil {
		t.Fatal("expected rename onto a directory to fail")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".tmp-") {
			t.Errorf("WriteAtomic left temp file behind: %s", entry.Name())
		}
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		t.Fatalf("target changed: mode %v", info.Mode())
	}
	data, err := os.ReadFile(filepath.Join(target, "marker"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Fatalf("original target changed: %q", data)
	}
}
