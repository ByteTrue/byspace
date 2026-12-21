package execres

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookupEnvUsesOnlyTheEffectivePath(t *testing.T) {
	root := t.TempDir()
	ambient, selected := filepath.Join(root, "ambient"), filepath.Join(root, "selected")
	const name = "capability-environment-fixture.exe"
	for _, dir := range []string{ambient, selected} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		// Deliberately not executable content: resolution must inspect metadata, never probe.
		if err := os.WriteFile(filepath.Join(dir, name), []byte("metadata only"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", ambient)
	t.Setenv("PATHEXT", ".EXE")
	if got := LookupEnv(name, []string{"PATH=" + selected, "PATHEXT=.EXE"}); got != filepath.Join(selected, name) {
		t.Fatalf("resolved %q, want selected environment", got)
	}
	if got := LookupEnv(name, []string{}); got != "" {
		t.Fatalf("empty environment inherited host executable %q", got)
	}
	if got := LookupEnv(name, nil); got != filepath.Join(ambient, name) {
		t.Fatalf("nil environment resolved %q, want host environment", got)
	}
}

func TestLookupEnvDoesNotInheritHostManagedInstallRoot(t *testing.T) {
	root := t.TempDir()
	const name = "capability-managed-fixture.exe"
	bin := filepath.Join(root, ".pi", "agent", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte("metadata only"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("PATHEXT", ".EXE")
	t.Setenv("PATH", "")
	if got := LookupEnv(name, nil); got != filepath.Join(bin, name) {
		t.Fatalf("managed executable = %q", got)
	}
	if got := LookupEnv(name, []string{}); got != "" {
		t.Fatalf("unset root inherited host managed executable %q", got)
	}
}
