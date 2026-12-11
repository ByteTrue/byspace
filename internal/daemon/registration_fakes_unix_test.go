//go:build !windows

package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

// fakePlatformCommands puts stand-ins for the commands that could stop a process on PATH. Each
// one records that it ran, so a test can assert that applying a preference asked the platform for
// nothing. The path of that record is returned.
func fakePlatformCommands(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	record := filepath.Join(t.TempDir(), "ran")
	for _, name := range []string{"launchctl", "systemctl", "taskkill", "kill", "powershell", "reg"} {
		body := "#!/bin/sh\necho ran >> '" + record + "'\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return record
}

// writeEnablement makes link start definition, the way a service manager's enable does.
func writeEnablement(t *testing.T, link, definition string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(filepath.Dir(link), definition)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, link); err != nil {
		t.Fatal(err)
	}
}
