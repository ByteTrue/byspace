package home_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/home"
)

func TestResolveInheritedHome(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("BYSPACE_HOME", "state")
	for range 2 {
		cwd := t.TempDir()
		t.Chdir(cwd)
		if _, err := home.Resolve(""); err == nil || !strings.Contains(err.Error(), "BYSPACE_HOME") || !strings.Contains(err.Error(), "absolute") {
			t.Errorf("relative inherited home: %v", err)
		}
		if entries, err := os.ReadDir(cwd); err != nil || len(entries) != 0 {
			t.Errorf("unexpected state %v %v", entries, err)
		}
		if got, err := home.Resolve("explicit"); err != nil || got != filepath.Join(cwd, "explicit") {
			t.Errorf("explicit: %q %v", got, err)
		}
	}
	for env, want := range map[string]string{root: root, "": filepath.Join(root, ".byspace")} {
		t.Setenv("BYSPACE_HOME", env)
		if got, err := home.Resolve(""); err != nil || got != want {
			t.Errorf("home: %q %v", got, err)
		}
	}
}
