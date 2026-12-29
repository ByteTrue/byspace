package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsolateFileGitIgnoresUserExcludes(t *testing.T) {
	for _, source := range []string{"home", "xdg"} {
		t.Run(source, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			config := filepath.Join(home, ".config")
			t.Setenv("XDG_CONFIG_HOME", "")
			if source == "xdg" {
				config = t.TempDir()
				t.Setenv("XDG_CONFIG_HOME", config)
			}
			if err := os.MkdirAll(filepath.Join(config, "git"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(config, "git", "ignore"), []byte("visible.txt\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			IsolateFileGit(t)
			repo := t.TempDir()
			git := func(args ...string) string {
				t.Helper()
				cmd := exec.Command("git", args...)
				cmd.Dir = repo
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			git("init", "-q")
			if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("local.txt\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := git("check-ignore", "local.txt", "visible.txt"); got != "local.txt" {
				t.Fatalf("ignored paths = %q, want only local.txt", got)
			}
		})
	}
}
