//go:build windows

package selfupdate

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestInstallPathUsesUserProfileLocalBin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	want := filepath.Join(home, ".local", "bin", "byspace.exe")
	if got := installPath(); !samePath(got, want) {
		t.Fatalf("installPath() = %q, want %q", got, want)
	}
}

func TestInstallRegistryPersistenceAndPerPathDeclines(t *testing.T) {
	testKey := fmt.Sprintf(`Software\BySpace\TestInstall-%d`, os.Getpid())
	t.Cleanup(func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, testKey)
	})

	if got := readRegistryString(testKey, installDirValue); got != "" {
		t.Fatalf("readInstallDir before write = %q, want empty", got)
	}
	wantDir := `D:\Apps\BySpace`
	if err := writeRegistryString(testKey, installDirValue, wantDir); err != nil {
		t.Fatalf("writeInstallDir: %v", err)
	}
	if got := readRegistryString(testKey, installDirValue); got != wantDir {
		t.Fatalf("readInstallDir = %q, want %q", got, wantDir)
	}

	firstExe := `D:\Downloads\byspace-windows-amd64.exe`
	secondExe := `E:\Mirror\byspace-windows-arm64.exe`
	if hasDeclinedAt(testKey, firstExe) {
		t.Fatal("firstExe should not be declined initially")
	}
	if err := writeDeclinedAt(testKey, firstExe); err != nil {
		t.Fatalf("writeDeclinedAt(firstExe): %v", err)
	}
	if err := writeDeclinedAt(testKey, secondExe); err != nil {
		t.Fatalf("writeDeclinedAt(secondExe): %v", err)
	}
	if !hasDeclinedAt(testKey, firstExe) || !hasDeclinedAt(testKey, secondExe) {
		t.Fatalf("expected both declined paths to persist independently, got %v", readDeclinedListAt(testKey))
	}
}
