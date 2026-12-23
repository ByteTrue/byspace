package providers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestAGYControlledFixturesAnswerVersionWithoutOpeningTranscripts(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, peer := range []struct{ test, env string }{
		{"TestAGYFixtureProcess", "BYSPACE_AGY_FIXTURE=1"},
		{"TestAntigravityPeer", "BYSPACE_AGY_SCRIPT=" + filepath.Join(t.TempDir(), "nonexistent.json")},
		{"TestAGYReplayProcess", "BYSPACE_AGY_REPLAY_DIR=" + t.TempDir()},
	} {
		t.Run(peer.test, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^"+peer.test+"$", "--version")
			cmd.Dir = t.TempDir()
			cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "HOME=" + cmd.Dir, "USERPROFILE=" + cmd.Dir, peer.env}
			output, err := cmd.CombinedOutput()
			if err != nil || string(output) != "1.5.25\n" {
				t.Fatalf("controlled version probe = %q, %v", output, err)
			}
		})
	}
}
