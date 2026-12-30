// Package forgefixture runs checkout requests against temporary repositories and
// controlled forge CLIs, without an account, network connection or host config.
package forgefixture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
)

type Rule struct {
	Args                    string
	Prefix                  bool
	Stdout, Stderr          string
	NextStdout, ThirdStdout string
	Exit                    int
}

func Install(t *testing.T, name string, rules []Rule) string {
	t.Helper()
	dir := t.TempDir()
	data, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rules.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	_, source, _, _ := runtime.Caller(0)
	cmd := proc.Command("go", "build", "-o", filepath.Join(dir, name), filepath.Join(filepath.Dir(source), "testdata", "cli.go"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", name, err, out)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return filepath.Join(dir, "calls.jsonl")
}

func Repo(t *testing.T, origin, branch string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	for _, args := range [][]string{{"init", "-q", "-b", branch}, {"remote", "add", "origin", origin}} {
		cmd := proc.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}
