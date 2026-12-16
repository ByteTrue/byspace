package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestChiefSessionHistory(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	srv.chief = newChiefBridge(srv)
	srv.chief.Start()
	defer srv.chief.Close()

	workspace := filepath.Join(srv.homeDir, "chief")
	region := readChiefContextRegion(t, workspace)
	if !strings.Contains(region, "session-history/SKILL.md") {
		t.Fatal("Chief has no workspace skill for finding the original Pi message after compaction")
	}

	if cli := os.Getenv("CHIEF_TEST_PI_JS"); cli != "" {
		cmd := exec.CommandContext(t.Context(), "python", "-I", "testdata/chief_session_history.py", "--pi", cli, workspace)
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
	}
}
