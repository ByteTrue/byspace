package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProviderAddRejectsNULCommandBeforePersistence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BYSPACE_HOME", home)
	var out bytes.Buffer
	err := runProviderAddCmd([]string{"acp", "--id", "fixture-301", "--label", "Fixture", "--", "synthetic-301", "private\x00argument"}, &out)
	if err == nil || !strings.Contains(err.Error(), "providers.fixture-301.command[1]") || strings.Contains(err.Error(), "private") {
		t.Fatalf("invalid command error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("invalid command wrote config: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("invalid command printed success: %q", out.String())
	}
}
