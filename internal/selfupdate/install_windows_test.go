//go:build windows

package selfupdate

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestInstallRegistryPersistence(t *testing.T) {
	origKey := installKey
	testKey := fmt.Sprintf(`Software\BySpace\TestInstall-%d`, os.Getpid())
	installKey = testKey
	t.Cleanup(func() {
		installKey = origKey
		_ = registry.DeleteKey(registry.CURRENT_USER, testKey)
	})

	if got := readInstallDir(); got != "" {
		t.Fatalf("readInstallDir before write = %q, want empty", got)
	}
	wantDir := `D:\Apps\BySpace`
	if err := writeInstallDir(wantDir); err != nil {
		t.Fatalf("writeInstallDir: %v", err)
	}
	if got := readInstallDir(); got != wantDir {
		t.Fatalf("readInstallDir = %q, want %q", got, wantDir)
	}

	if got := readDeclined(); got != "" {
		t.Fatalf("readDeclined before write = %q, want empty", got)
	}
	wantExe := `D:\Downloads\byspace-windows-amd64.exe`
	if err := writeDeclined(wantExe); err != nil {
		t.Fatalf("writeDeclined: %v", err)
	}
	if got := readDeclined(); got != wantExe {
		t.Fatalf("readDeclined = %q, want %q", got, wantExe)
	}
}
