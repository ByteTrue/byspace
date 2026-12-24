package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
)

// Windows won't remove a file held by os.Create. Keep one in the daemon's
// own temporary extraction so the real Server.Close returns a cleanup error.
func TestDaemonReportsServerCloseFailure(t *testing.T) {
	for _, tc := range []struct {
		name             string
		supervised       string
		restart          bool
		blockReplacement bool
		wantExit         int
	}{
		{name: "stop", wantExit: 1},
		// Service managers interpret any non-zero exit as a request to restart.
		{name: "supervised stop", supervised: "1", wantExit: 0},
		// A failed close must not ask the service manager for a replacement either.
		{name: "supervised restart", supervised: "1", restart: true, wantExit: 0},
		// Make the spawn path fail before starting a child, so the test observes an
		// attempted handoff without launching a real replacement process.
		{name: "restart", restart: true, blockReplacement: true, wantExit: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := isolatedDaemonHome(t)
			t.Chdir(home)
			root := t.TempDir()
			t.Setenv("TMP", root)
			t.Setenv("TEMP", root)
			t.Setenv("BYSPACE_SKILLS_DIR", "")
			t.Setenv(daemon.ServiceManagedEnv, tc.supervised)
			t.Setenv("INVOCATION_ID", "")
			addr := freeLoopbackAddr(t)
			var out, errOut bytes.Buffer
			exited := startTheDaemon(t, home, addr, &out, &errOut)
			defer func() {
				if exited != nil {
					askTheDaemonToStop(t, addr)
					awaitExit(t, exited, &errOut)
				}
			}()
			if tc.blockReplacement {
				if err := os.Mkdir(daemon.LogPath(home), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			dirs, err := filepath.Glob(filepath.Join(root, "byspace-bundled-skills-*"))
			if err != nil || len(dirs) != 1 {
				t.Fatalf("expected one temporary skills extraction, got %v (%v)", dirs, err)
			}
			held, err := os.Create(filepath.Join(dirs[0], "busy-skill"))
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			if !daemonControl(addr, "test close failure", tc.restart) {
				t.Fatal("daemon did not acknowledge control request")
			}
			select {
			case code := <-exited:
				exited = nil
				if _, err := os.Stat(held.Name()); err != nil {
					t.Fatalf("expected the locked file to survive cleanup: %v", err)
				}
				if code != tc.wantExit || !strings.Contains(errOut.String(), "close daemon server") || !strings.Contains(errOut.String(), "release embedded skills") || !strings.Contains(errOut.String(), "busy-skill") {
					t.Fatalf("daemon lost its server shutdown failure: exit %d, stderr %q", code, errOut.String())
				}
				if strings.Contains(errOut.String(), "daemon restart") {
					t.Fatalf("a failed server close still started a replacement: %q", errOut.String())
				}
				if strings.Contains(errOut.String(), errRestartUnderSupervisor.Error()) {
					t.Fatalf("a failed server close still asked the service manager to restart: %q", errOut.String())
				}
				if _, alive := daemon.ReadPID(home); alive {
					t.Fatal("a failed restart left the daemon lock behind")
				}
			case <-time.After(20 * time.Second):
				t.Fatal("daemon did not finish shutdown")
			}
		})
	}
}
