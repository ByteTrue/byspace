package workspace

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// forgeStubRule describes one controlled response from a fake forge CLI. The fake binary itself
// is compiled from Go so the fixture works on every platform a Go test can run on, without shell
// scripts, real credentials, or network access.
type forgeStubRule struct {
	Args   string
	Mode   string // "" (exact), "prefix", or "contains"
	Stdout string
	Stderr string
	Exit   int
}

func stubForgeCLI(t *testing.T, name string, rules []forgeStubRule) {
	t.Helper()
	dir := t.TempDir()
	sourceDir := filepath.Join(dir, "src")
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, "go.mod"), []byte("module forgestub\n\ngo 1.20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const program = `package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

type Rule struct {
	Args   string
	Mode   string
	Stdout string
	Stderr string
	Exit   int
}

func main() {
	raw, err := os.ReadFile(os.Getenv("BYSPACE_TEST_FORGE_FIXTURE"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	var rules []Rule
	if err := json.Unmarshal(raw, &rules); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	args := strings.Join(os.Args[1:], " ")
	for _, rule := range rules {
		matched := false
		switch rule.Mode {
		case "prefix":
			matched = strings.HasPrefix(args, rule.Args)
		case "contains":
			matched = strings.Contains(args, rule.Args)
		default:
			matched = args == rule.Args
		}
		if !matched {
			continue
		}
		if rule.Stdout != "" {
			io.WriteString(os.Stdout, rule.Stdout)
		}
		if rule.Stderr != "" {
			io.WriteString(os.Stderr, rule.Stderr)
		}
		os.Exit(rule.Exit)
	}
	fmt.Fprintf(os.Stderr, "unexpected args: %s\n", args)
	os.Exit(1)
}
`
	if err := os.WriteFile(filepath.Join(sourceDir, "main.go"), []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	fixture, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	fixturePath := filepath.Join(dir, "fixture.json")
	if err := os.WriteFile(fixturePath, fixture, 0o644); err != nil {
		t.Fatal(err)
	}
	exeName := name
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	exePath := filepath.Join(binDir, exeName)
	cmd := exec.Command("go", "build", "-o", exePath, ".")
	cmd.Dir = sourceDir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build forge stub %s: %v\n%s", name, err, out)
	}
	t.Setenv("BYSPACE_TEST_FORGE_FIXTURE", fixturePath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func checkDetailsGitRepo(t *testing.T, origin, branch string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", branch},
		{"remote", "add", "origin", origin},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}
