package desktop

import (
	"github.com/ByteTrue/byspace/internal/local"
	"path/filepath"
	"testing"
)

// TempHome creates the owner-only data directory required by New.
func TempHome(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "home")
	if err := local.MkdirPrivate(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}
