package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/store"
)

// Exit inside Execute so neither normal runner cleanup nor a terminal receipt
// can run. The parent owns the disposable home and reopens it twice.
func TestInterruptedLocalRun(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	if root := os.Getenv("TEST_INTERRUPTED_RUN_HOME"); root != "" {
		interruptLocalRun(t, root)
		return
	}
	for _, tc := range []interruptionCase{
		{"before association", "", false, false, true},
		{"after association", "", true, true, true},
		{"keep associated", "", true, false, false},
		{"edited keep", "enable archive", true, false, false},
		{"edited isolation", "switch isolation", true, true, true},
		{"ordinary", "ordinary", false, false, false},
		{"sibling", "sibling", false, false, false},
		{"foreign session", "foreign session", true, true, false},
		{"duplicate ownership", "duplicate binding", false, false, false},
	} {
		t.Run(tc.name, tc.verify)
	}
}

type interruptionCase struct {
	name, change                            string
	associate, archiveOnFinish, wantArchive bool
}

func (tc interruptionCase) verify(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	_, ordinary := seedKeptLocalRuns(t, root, dir)
	db := store.New(root)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	addSession := func(id, workspaceID string) {
		check(db.UpsertAgent(store.AgentRecord{
			ID: id, WorkspaceID: workspaceID, Cwd: dir, Provider: "mock", LastStatus: "idle",
			CreatedAt: ordinary.CreatedAt, UpdatedAt: ordinary.CreatedAt,
		}))
	}
	addSession("ordinary", ordinary.WorkspaceID)
	file := filepath.Join(dir, "unfinished")
	check(os.WriteFile(file, []byte("shared edits"), 0600))
	kept, err := db.GetSchedule("synthetic")
	check(err)
	due := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	check(db.SaveSchedule(store.StoredSchedule{
		ID: "abcd1234", Status: "active", Prompt: "Review notes", NextRunAt: &due,
		Cadence: store.Cadence{Type: "every", EveryMs: 3600000},
		Target: store.Target{Type: "new-agent", Config: &store.TargetConfig{
			Cwd: dir, Provider: "mock", Model: "e2e-fast-stream", Isolation: "local", ArchiveOnFinish: &tc.archiveOnFinish,
		}},
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := proc.CommandContext(ctx, os.Args[0], "-test.run=^TestInterruptedLocalRun$")
	cmd.Env = append(os.Environ(), "TEST_INTERRUPTED_RUN_HOME="+root)
	if tc.associate {
		cmd.Env = append(cmd.Env, "TEST_ASSOCIATE_AGENT=1")
	}
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 48 {
		t.Fatalf("interruption failed: %v %s", err, out)
	}
	saved, err := db.GetSchedule("abcd1234")
	check(err)
	if len(saved.Runs) != 1 {
		t.Fatalf("claim count: %d", len(saved.Runs))
	}
	claim := saved.Runs[0]
	associated := claim.AgentID != nil
	if claim.Status != "running" || claim.WorkspaceID == nil || associated != tc.associate {
		t.Fatalf("claim: %+v", saved.Runs)
	}

	owned := *claim.WorkspaceID
	switch tc.change {
	case "enable archive":
		enabled := true
		saved.Target.Config.ArchiveOnFinish = &enabled
	case "switch isolation":
		saved.Target.Config.Isolation = "worktree"
	case "ordinary":
		saved.Runs[0].WorkspaceID = &ordinary.WorkspaceID
	case "sibling":
		saved.Runs[0].WorkspaceID = kept.Runs[0].WorkspaceID
	case "duplicate binding":
		records, err := db.ListWorkspaces()
		check(err)
		for i := range records {
			if records[i].WorkspaceID == *kept.Runs[0].WorkspaceID {
				records[i].ScheduledRunID = claim.ID
			}
		}
		check(home.WriteJSONFile(filepath.Join(root, home.WorkspacesFile), records, 0600))
	case "foreign session":
		addSession("foreign", owned)
	}
	check(db.SaveSchedule(*saved))
	agents, err := db.ListAgentsStrict()
	check(err)
	workspaces, err := db.ListWorkspaces()
	check(err)
	var first *store.StoredSchedule
	var firstWorkspace store.WorkspaceRecord
	for boot := 1; boot <= 2; boot++ {
		srv := newIsolatedTestServer(t, root)
		srv.schedules.Tick()
		check(srv.Close())
		got, err := db.GetSchedule(saved.ID)
		check(err)
		sameSlot := len(got.Runs) == 1 && got.Runs[0].ID == claim.ID && reflect.DeepEqual(saved.NextRunAt, got.NextRunAt)
		if !sameSlot || got.Runs[0].Status != "failed" || got.Runs[0].EndedAt == nil || got.Runs[0].WorkspacePolicy != nil {
			t.Fatalf("restart %d: %+v", boot, got)
		}
		if boot == 2 && !reflect.DeepEqual(first, got) {
			t.Error("second restart changed settlement")
		}
		first = got
		history, err := db.GetSchedule(kept.ID)
		check(err)
		if !reflect.DeepEqual(kept, history) {
			t.Error("kept history changed")
		}
		current, err := db.ListWorkspaces()
		check(err)
		sessions, err := db.ListAgentsStrict()
		check(err)
		if len(current) != 4 || len(sessions) != len(agents) {
			t.Fatal("unexpected Workspace or Agent count")
		}
		for _, before := range workspaces {
			ws := workspaceByID(t, srv, before.WorkspaceID)
			if before.WorkspaceID != owned && !reflect.DeepEqual(before, ws) {
				t.Errorf("changed sibling %s", ws.WorkspaceID)
			}
			if before.WorkspaceID != owned {
				continue
			}
			if boot == 2 && !reflect.DeepEqual(firstWorkspace, ws) {
				t.Error("second restart changed Workspace")
			}
			firstWorkspace = ws
			t.Logf("boot=%d run=%s workspace=%s archived=%v want=%t", boot, claim.ID, owned, derefOr(ws.ArchivedAt, "active"), tc.wantArchive)
			if ws.ScheduledRunID != claim.ID || (ws.ArchivedAt != nil) != tc.wantArchive {
				t.Error("owned Workspace archive mismatch")
			}
		}
		for _, before := range agents {
			a, err := db.GetAgent(before.ID)
			check(err)
			want := tc.wantArchive && claim.AgentID != nil && before.ID == *claim.AgentID
			sameSession := a != nil && a.WorkspaceID == before.WorkspaceID && reflect.DeepEqual(a.Persistence, before.Persistence)
			if !sameSession || (a.ArchivedAt != nil) != want {
				t.Errorf("Agent %s archive mismatch, want archived=%t", before.ID, want)
			}
		}
		data, err := os.ReadFile(file)
		check(err)
		if string(data) != "shared edits" {
			t.Error("shared file changed")
		}
	}
}

func interruptLocalRun(t *testing.T, root string) {
	srv := newIsolatedTestServer(t, root)
	srv.schedules.Stop()
	hooks := srv.scheduleHooks()
	hooks.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	done := make(chan struct{})
	hooks.Execute = func(ctx context.Context, sched schedule.StoredSchedule, run schedule.RunHandle) (schedule.ExecutionResult, error) {
		defer close(done)
		cfg := *sched.Target.Config
		ws, err := srv.createScheduleRunWorkspace(ctx, cfg, sched.Prompt, run.ID)
		if err != nil {
			return schedule.ExecutionResult{}, err
		}
		if err := run.RecordWorkspace(ws.WorkspaceID, nil); err != nil {
			return schedule.ExecutionResult{}, err
		}
		if os.Getenv("TEST_ASSOCIATE_AGENT") == "1" {
			mp, err := srv.startScheduledAgent(sched, run.ID, cfg, ws)
			if err != nil {
				return schedule.ExecutionResult{}, err
			}
			id := mp.recordSnapshot().ID
			if err := run.RecordWorkspace(ws.WorkspaceID, &id); err != nil {
				return schedule.ExecutionResult{}, err
			}
		}
		os.Exit(48)
		return schedule.ExecutionResult{}, nil
	}
	svc := schedule.NewService(root, hooks)
	svc.Tick()
	<-done
	svc.Stop()
	got, err := srv.store.GetSchedule("abcd1234")
	t.Fatalf("missed interruption: %+v %v", got, err)
}

func TestInterruptedLocalRunArchiveTransaction(t *testing.T) {
	root := t.TempDir()
	srv := newIsolatedTestServer(t, root)
	dir := createTestWorktree(t, srv)
	_, ordinary, err := srv.store.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.adoptWorktreePlacement(t.Context(), &ordinary); err != nil {
		t.Fatal(err)
	}
	ws, err := srv.store.CreateScheduledLocalWorkspace(dir, "interrupted")
	if err != nil {
		t.Fatal(err)
	}
	agent := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "scheduled", WorkspaceID: ws.WorkspaceID, Cwd: dir,
		Labels: map[string]string{"byspace.schedule-run": ws.ScheduledRunID, "byspace.schedule-id": "abcd1234"},
	})
	archive := srv.scheduleHooks().ArchiveWorkspace
	claim := schedule.InterruptedWorkspace{ScheduleID: "abcd1234", RunID: ws.ScheduledRunID, WorkspaceID: ordinary.WorkspaceID, Isolation: "local", AgentID: &agent.ID}
	if err := archive(claim); err != nil {
		t.Fatal(err)
	}
	if workspaceByID(t, srv, ordinary.WorkspaceID).ArchivedAt != nil {
		t.Fatal("local receipt archived ordinary worktree")
	}
	claim.WorkspaceID = ws.WorkspaceID
	registry := filepath.Join(root, home.WorkspacesFile)
	original, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	records, err := srv.store.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	for i := range records {
		if records[i].WorkspaceID == ws.WorkspaceID {
			records[i].ScheduledRunID = "different-run"
		}
	}
	swapped := false
	srv.store.SetAtomicWriter(func(path string, data []byte, mode os.FileMode) error {
		if !swapped && filepath.Base(path) == agent.ID+".json" {
			swapped = true
			if err := home.WriteJSONFile(registry, records, 0600); err != nil {
				return err
			}
		}
		return home.WriteAtomic(path, data, mode)
	})
	if err := archive(claim); !swapped || !errors.Is(err, store.ErrArchiveChanged) {
		t.Fatalf("ownership changed=%t archive error=%v", swapped, err)
	}
	saved, err := srv.store.GetAgent(agent.ID)
	if err != nil || saved == nil || saved.ArchivedAt != nil || workspaceByID(t, srv, ws.WorkspaceID).ArchivedAt != nil {
		t.Fatalf("partial archive: %+v %v", saved, err)
	}
	srv.store.SetAtomicWriter(home.WriteAtomic)
	if err := home.WriteAtomic(registry, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := archive(claim); err != nil {
		t.Fatal(err)
	}
	if workspaceByID(t, srv, ws.WorkspaceID).ArchivedAt == nil {
		t.Fatal("retry failed")
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
}
