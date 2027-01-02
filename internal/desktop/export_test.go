package desktop

import (
	"os"
	"path/filepath"
	"testing"
)

// TempHome creates the owner-only data directory required by New.
func TempHome(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "home")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}
