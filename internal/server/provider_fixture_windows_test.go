//go:build windows

package server

import (
	"os"
	"path/filepath"
	"testing"
)

func validateControlledFactoryCommandExecutable(string, os.FileInfo) error {
	return nil
}

func TestControlledFactoryCommandValidationIgnoresExecuteBits(t *testing.T) {
	script := filepath.Join(t.TempDir(), "fixture-script")
	if err := os.WriteFile(script, []byte("presence only"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateControlledFactoryCommand([]string{script}); err != nil {
		t.Fatalf("mode bits rejected on Windows: %v", err)
	}
}
