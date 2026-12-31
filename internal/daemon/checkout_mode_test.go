package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCheckoutModeRequiresGit(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "notes")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		p := result{"projectKind": "non_git", "projectRootPath": child}
		identifyCheckout(p, child)
		if p["projectKind"] != want || p["projectRootPath"] != child {
			t.Fatalf("want %s at unchanged path, got %v", want, p)
		}
	}
	check("non_git")
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("git"); err == nil {
		check("git")
	}
	t.Setenv("PATH", t.TempDir())
	check("non_git")
}
