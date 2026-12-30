package server

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/schedule"
)

func TestScheduleCleanupReceipt(t *testing.T) {
	for _, fail := range []bool{true, false} {
		name := "clean"
		if fail {
			name = "teardown failure"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("BYSPACE_NODE_ENV", "development")
			home, repo := t.TempDir(), t.TempDir()
			gitInit(t, repo)
			if fail {
				if err := os.WriteFile(filepath.Join(repo, "byspace.json"), []byte(`{"worktree":{"teardown":["exit 7"]}}`), 0600); err != nil {
					t.Fatal(err)
				}
				runGitOut(t, repo, "add", "byspace.json")
				runGitOut(t, repo, "commit", "-m", "fixture")
			}
			srv := newIsolatedTestServer(t, home)
			_, main, err := srv.store.EnsureWorkspaceForCwd(repo)
			if err != nil {
				t.Fatal(err)
			}
			limit, immediate := 2, false
			created, err := srv.schedules.Create(schedule.CreateInput{
				Prompt: "Report", MaxRuns: &limit, RunOnCreate: &immediate,
				Cadence: schedule.Cadence{Type: "every", EveryMs: 86400000},
				Target: schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{
					Provider: "mock", Model: "e2e-fast-stream", Cwd: repo, Isolation: "worktree",
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			got, err := srv.schedules.RunOnce(t.Context(), created.ID)
			if err != nil {
				t.Fatal(err)
			}
			run := got.Runs[0]
			if run.WorkspaceID == nil || run.AgentID == nil || run.Output == nil || *run.Output == "" {
				t.Fatalf("missing run details: %+v", run)
			}
			read := func(s *Server) {
				t.Helper()
				host := httptest.NewServer(s)
				defer host.Close()
				ctx := t.Context()
				ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(host.URL, "http")+"/ws", "reader")
				query := func(op string) map[string]any {
					sendSessionFrame(t, ctx, ws, map[string]any{"type": "schedule." + op + ".request", "requestId": op, "scheduleId": created.ID})
					return readSessionResponseForRequest(t, ctx, ws, "schedule."+op+".response", op)
				}
				inspected := query("inspect")["schedule"].(map[string]any)
				logs := query("logs")["runs"].([]any)
				if len(logs) != 1 || !reflect.DeepEqual(inspected["runs"], logs) || inspected["nextRunAt"] != *created.NextRunAt || inspected["maxRuns"] != float64(2) || inspected["status"] != "active" {
					t.Fatalf("inspection %v logs %v", inspected, logs)
				}
				row := logs[0].(map[string]any)
				if row["id"] != run.ID || row["workspaceId"] != *run.WorkspaceID || row["agentId"] != *run.AgentID || row["status"] != "succeeded" || row["error"] != nil || row["output"] != *run.Output {
					t.Fatalf("execution changed: %v", row)
				}
				cleanup, _ := row["cleanupError"].(string)
				t.Logf("run %s workspace %s status %s cleanup %q", run.ID, *run.WorkspaceID, run.Status, cleanup)
				if fail && (!strings.Contains(cleanup, "teardown") || !strings.Contains(cleanup, *run.WorkspaceID) || strings.Contains(cleanup, "exit 7")) {
					t.Errorf("missing or unsafe cleanup diagnostic: %v", row)
				}
				if !fail && cleanup != "" {
					t.Errorf("unexpected cleanup outcome: %v", row)
				}
				runWorkspace := workspaceByID(t, s, *run.WorkspaceID)
				_, statErr := os.Stat(runWorkspace.Cwd)
				if runWorkspace.ArchivedAt == nil || (fail && statErr != nil) || (!fail && !os.IsNotExist(statErr)) {
					t.Fatalf("run checkout after archive: archived=%v, stat=%v", runWorkspace.ArchivedAt, statErr)
				}
				if workspaceByID(t, s, main.WorkspaceID).ArchivedAt != nil {
					t.Fatal("archived sibling")
				}
			}
			read(srv)
			if err := srv.Close(); err != nil {
				t.Fatal(err)
			}
			read(newIsolatedTestServer(t, home))
		})
	}
}
