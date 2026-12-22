//go:build windows

package execres

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookupEnvUsesWindowsCasingAndExtensions(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "scoped-command.fixture")
	if err := os.WriteFile(command, []byte("presence only"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATHEXT", ".EXE")
	if got := LookupEnv("scoped-command", []string{"Path=" + dir, "PathExt=.FIXTURE"}); got != command {
		t.Fatalf("case-insensitive PATH/PATHEXT lookup = %q, want %q", got, command)
	}
}
