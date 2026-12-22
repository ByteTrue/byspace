package pi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Set the Pi CLI and extension paths to exercise the real subprocess and bridge.
func TestBackgroundTerminalRPC(t *testing.T) {
	cli := os.Getenv("BYSPACE_TEST_PI_CLI")
	ext := os.Getenv("BYSPACE_TEST_BACKGROUND_TERMINAL")
	if cli == "" || ext == "" {
		t.Skip("set BYSPACE_TEST_PI_CLI and BYSPACE_TEST_BACKGROUND_TERMINAL")
	}
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", "")
	bridge, cleanup, err := WriteIntegrationExtension(ExtensionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	fixture := filepath.Join(dir, "fixture.ts")
	source := `
import { manager } from EXTENSION;
export default function (pi) {
  let ids = [];
  pi.registerCommand("start_fixture", {
    description: "Start test tasks",
    handler: async (_, ctx) => {
      const ops = { exec: (_, __, { signal }) => new Promise((_, reject) => signal.addEventListener("abort", () => reject(new Error("aborted")), { once: true })) };
      const session = ctx.sessionManager.getSessionId();
      ids = [manager.start("first", ctx.cwd, session, { operations: ops }).id,
             manager.start("second", ctx.cwd, session, { operations: ops }).id,
             manager.start("foreign", ctx.cwd, "foreign-session", { operations: ops }).id];
      await manager.clearSession("foreign-session");
    },
  });
}
`
	extPath, _ := json.Marshal(filepath.ToSlash(ext))
	if err := os.WriteFile(fixture, []byte(strings.Replace(source, "EXTENSION", string(extPath), 1)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := func(paths ...string) *Session {
		s, err := StartSession(LaunchOptions{Command: "node", Args: []string{cli, "--no-extensions"}, Cwd: dir, NoSession: true, ExtensionPaths: paths})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	without := start(bridge)
	if roster, err := without.ManageBackgroundTerminal(ctx, ""); err != nil || roster != nil {
		t.Fatalf("unavailable: %+v, %v", roster, err)
	}
	without.Close()
	s := start(bridge, ext, fixture)
	if roster, err := s.ManageBackgroundTerminal(ctx, ""); err != nil || roster == nil || len(roster) != 0 {
		t.Fatalf("empty: %+v, %v", roster, err)
	}
	if _, err := s.proc.Request(ctx, map[string]any{"type": "prompt", "message": "/start_fixture"}); err != nil {
		t.Fatal(err)
	}
	roster, err := s.ManageBackgroundTerminal(ctx, "")
	if err != nil || len(roster) != 2 {
		t.Fatalf("launch: %+v, %v", roster, err)
	}
	if _, err = s.ManageBackgroundTerminal(ctx, "bg_0000000000000000"); err == nil {
		t.Fatal("unknown task was accepted")
	}
	if _, err := s.ManageBackgroundTerminal(ctx, roster[0].ID); err == nil {
		t.Fatal("prompt-only extension advertised a structured stop")
	}
	unchanged, err := s.ManageBackgroundTerminal(ctx, "")
	if err != nil || len(unchanged) != 2 {
		t.Fatalf("read-only roster: %+v, %v", unchanged, err)
	}
	for _, task := range unchanged {
		if task.Status != "running" || task.CanStop {
			t.Fatalf("unsupported stop changed native work: %+v", unchanged)
		}
	}
}

// An extension that updates independently can invent a new status; keep the row visible
// without failing the client's whole-frame enum validation or inventing a stop capability.
func TestBackgroundTerminalStatusNormalization(t *testing.T) {
	s := &Session{}
	s.applyBackgroundTerminalStatusLocked(`not-json`)
	if s.backgroundChecked {
		t.Fatal("malformed statusText must not mark backgroundChecked")
	}
	s.applyBackgroundTerminalStatusLocked(`[{"id":"t1","command":"sleep 9","status":"hibernating"},{"id":"t2","command":"npm run dev","status":"running"}]`)
	tasks, err := s.ManageBackgroundTerminal(context.Background(), "")
	if err != nil || len(tasks) != 2 || tasks[0].Status != "running" || tasks[1].Status != "running" {
		t.Fatalf("normalization: %+v, %v", tasks, err)
	}
}
