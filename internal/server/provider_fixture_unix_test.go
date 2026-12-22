//go:build !windows

package server

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func validateControlledFactoryCommandExecutable(path string, info os.FileInfo) error {
	if info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("executable %q is not executable", path)
	}
	return nil
}

func TestControlledFactoryCommandValidationExecutableBit(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode os.FileMode
		ok   bool
	}{
		{"script without execute permission", 0o600, false},
		{"executable script", 0o700, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := filepath.Join(t.TempDir(), "fixture-script")
			if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), tc.mode); err != nil {
				t.Fatal(err)
			}
			if err := validateControlledFactoryCommand([]string{script}); (err == nil) != tc.ok {
				t.Fatalf("mode %o validation error = %v", tc.mode, err)
			}
		})
	}
}
