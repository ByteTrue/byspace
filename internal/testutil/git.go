package testutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// IsolateFileGit confines Git fixtures to file transport and prevents ambient
// Git configuration, repository-routing variables and templates from reaching them.
func IsolateFileGit(t testing.TB) {
	t.Helper()
	for _, pair := range os.Environ() {
		name, _, _ := strings.Cut(pair, "=")
		if !strings.HasPrefix(strings.ToUpper(name), "GIT_") {
			continue
		}
		// Setenv records the prior value before we remove the key entirely. An
		// empty GIT_DIR or GIT_INDEX_FILE still overrides Git's repository lookup.
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// Git reads git/ignore and git/attributes under XDG_CONFIG_HOME even
	// when GIT_CONFIG_GLOBAL points to an empty file.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_TEMPLATE_DIR", t.TempDir())
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
}
