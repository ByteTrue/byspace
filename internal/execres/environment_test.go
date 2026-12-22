package execres

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLookupEnvDoesNotExecuteOrUseAmbientPath(t *testing.T) {
	dir := t.TempDir()
	name := "scoped-command"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	command := filepath.Join(dir, name)
	if err := os.WriteFile(command, []byte("not an executable image"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if got := LookupEnv(name, []string{}); got != "" {
		t.Fatalf("empty environment resolved ambient command %q", got)
	}
	if got := LookupEnv(name, nil); got != command {
		t.Fatalf("inherited lookup = %q, want %q", got, command)
	}
	if got := LookupEnv(name, []string{"PATH=" + dir}); got != command {
		t.Fatalf("resolved lookup = %q, want %q", got, command)
	}
}

func TestLookupEnvUsesWindowsCasingAndExtensions(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows executable lookup")
	}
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

func TestAppendStandardDirsDoesNotReinheritEmptyEnvironment(t *testing.T) {
	t.Setenv("SCOPED_AMBIENT_ONLY", "must-not-inherit")
	for _, entry := range AppendStandardDirs([]string{}) {
		if strings.HasPrefix(entry, "SCOPED_AMBIENT_ONLY=") {
			t.Fatalf("reintroduced ambient value %q", entry)
		}
	}
}
