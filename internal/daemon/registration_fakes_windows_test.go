//go:build windows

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
		body := "@echo off\r\necho ran >> \"" + record + "\"\r\n"
		if err := os.WriteFile(filepath.Join(dir, name+".bat"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return record
}

// writeEnablement makes link start definition, the way a service manager's enable does. Windows
// only hands the privilege to create links to elevated processes, so the file is copied instead;
// what matters to the code under test is what reading the path yields.
func writeEnablement(t *testing.T, link, definition string) {
	t.Helper()
	contents, err := os.ReadFile(definition)
	if err != nil {
		t.Fatal(err)
	}
	writeLegacyFile(t, link, string(contents))
}
