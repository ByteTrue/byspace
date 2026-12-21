// Package providerfixture supplies explicit native-provider isolation for daemon tests.
package providerfixture

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// InstallSentinels puts controlled native executables ahead of host installations.
// The returned assertion must run after the fixture closes and joins discovery.
func InstallSentinels(t *testing.T) func() {
	t.Helper()
	dir := t.TempDir()
	_, source, _, _ := runtime.Caller(0)
	binary := filepath.Join(dir, "sentinel")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", binary, filepath.Join(filepath.Dir(source), "testdata", "sentinel.go"))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build provider sentinel: %v\n%s", err, output)
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range strings.Fields("opencode claude codex pi omp muse") {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(dir, "invocations.jsonl")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("BYSPACE_PROVIDER_SENTINEL_LOG", log)
	t.Setenv("OPENCODE_SERVER_URL", "")
	return func() {
		t.Helper()
		data, err := os.ReadFile(log)
		if os.IsNotExist(err) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var args []string
			if err := json.Unmarshal([]byte(line), &args); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(args, "serve") {
				t.Errorf("ordinary fixture launched host OpenCode serve: %v", args)
			}
		}
	}
}
