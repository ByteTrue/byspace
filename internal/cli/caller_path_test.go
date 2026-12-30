package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCLICallerPathPreservesHostPathsAndLiteralSeparators(t *testing.T) {
	t.Chdir(t.TempDir())
	caller, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{
		".":              caller,
		"./subdir":       filepath.Join(caller, "subdir"),
		"/remote/work":   "/remote/work",
		"C:/remote/work": "C:/remote/work",
		`C:\remote\work`: `C:\remote\work`,
		`\\remote\share`: `\\remote\share`,
		"~/remote/work":  "~/remote/work",
		"~":              "~",
	}
	if runtime.GOOS != "windows" {
		paths[`sub\dir`] = filepath.Join(caller, `sub\dir`)
		paths["sub/dir"] = filepath.Join(caller, "sub", "dir")
	}
	for input, want := range paths {
		got, err := resolveCallerPath(input)
		if err != nil || got != want {
			t.Errorf("%q resolved to %q, want %q (error %v)", input, got, want, err)
		}
	}
}

func TestCLIScheduleCreateStoresCallerRelativeDirectory(t *testing.T) {
	target := agentCLIDaemon(t, nil)
	t.Chdir(t.TempDir())
	caller, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	args := []string{"schedule", "create", "--addr", target.addr, "--cwd", "child", "--provider", "mock", "--every", "1d", "--json", "synthetic prompt"}
	if code := Main("test", args, &stdout, &stderr); code != 0 {
		t.Fatalf("schedule create exit %d: %s", code, &stderr)
	}
	var schedule struct {
		Target struct {
			Config struct {
				Cwd string
			}
		}
	}
	if err := json.Unmarshal(stdout.Bytes(), &schedule); err != nil || schedule.Target.Config.Cwd != filepath.Join(caller, "child") {
		t.Fatalf("expected caller-relative schedule cwd: %s (%v)", &stdout, err)
	}
}

func TestCLITerminalCreateReportsHostFailure(t *testing.T) {
	target := agentCLIDaemon(t, nil)
	missing := filepath.Join(t.TempDir(), "missing-terminal-directory")
	var stdout, stderr bytes.Buffer
	code := Main("test", []string{"terminal", "create", "--addr", target.addr, "--cwd", missing}, &stdout, &stderr)
	if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "missing-terminal-directory") {
		t.Fatalf("terminal create exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}
