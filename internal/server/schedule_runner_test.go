package server

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func newScheduleTestServer(t *testing.T) (*Server, string, store.WorkspaceRecord) {
	t.Helper()
	// The mock provider exists only in a development build.
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv := newTestServer(t, t.TempDir())
	project := t.TempDir()
	_, main, err := srv.store.EnsureWorkspaceForCwd(project)
	if err != nil {
		t.Fatal(err)
	}
	return srv, project, main
}

func workspaceByID(t *testing.T, srv *Server, id string) store.WorkspaceRecord {
	t.Helper()
	record, ok := srv.workspaceRecord(id)
	if !ok {
		t.Fatalf("workspace %s not found", id)
	}
	return record
}

func TestScheduledRunUsesItsOwnWorkspaceAndConfig(t *testing.T) {
	srv, project, main := newScheduleTestServer(t)
	title := "Nightly check"
	created, err := srv.schedules.Create(schedule.CreateInput{
		Prompt:  "Summarize the repository",
		Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"},
		Target: schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{
			Provider:         "mock",
			Cwd:              project,
			Model:            "e2e-fast-stream",
			ThinkingOptionID: "high",
			ModeID:           "approval-test",
			Title:            &title,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	got, err := srv.schedules.RunOnce(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	run := got.Runs[0]
	if run.Status != "succeeded" || run.Error != nil {
		t.Fatalf("run = %+v (error %v)", run, derefOr(run.Error, ""))
	}
	if run.AgentID == nil || !uuidPattern.MatchString(*run.AgentID) {
		t.Fatalf("run agent id = %v, want a UUID", run.AgentID)
	}
	if run.Output == nil || strings.TrimSpace(*run.Output) == "" {
		t.Fatal("the run recorded no output")
	}
	if run.WorkspaceID == nil || *run.WorkspaceID == main.WorkspaceID {
		t.Fatalf("run workspace = %v, want distinct from %s", run.WorkspaceID, main.WorkspaceID)
	}

	agent, err := srv.store.GetAgent(*run.AgentID)
	if err != nil || agent == nil {
		t.Fatalf("agent record: %v", err)
	}
	if agent.Provider != "mock" || agent.Config == nil || derefOr(agent.Config.Model, "") != "e2e-fast-stream" ||
		derefOr(agent.Config.ThinkingOptionID, "") != "high" || derefOr(agent.Config.ModeID, "") != "approval-test" {
		t.Fatalf("agent config = provider %s %+v", agent.Provider, agent.Config)
	}
	if derefOr(agent.Title, "") != "Nightly check" || agent.WorkspaceID != *run.WorkspaceID {
		t.Fatalf("agent title %v workspace %s", agent.Title, agent.WorkspaceID)
	}
	if agent.Labels["byspace.schedule-id"] != created.ID || agent.Labels["byspace.schedule-run"] != run.ID {
		t.Fatalf("agent labels = %v", agent.Labels)
	}
	if ws := workspaceByID(t, srv, *run.WorkspaceID); ws.ScheduledRunID != run.ID || ws.ArchivedAt == nil {
		t.Fatalf("expected archived run workspace: %+v", ws)
	}
	if agent.ArchivedAt == nil {
		t.Fatal("the scheduled agent was not archived when archiveOnFinish defaulted to true")
	}

	if mainAfter := workspaceByID(t, srv, main.WorkspaceID); mainAfter.ArchivedAt != nil {
		t.Fatal("the ordinary local workspace was archived")
	}
	if got.Status != "active" || *got.NextRunAt != *created.NextRunAt {
		t.Fatalf("a manual run moved the schedule: %s %v", got.Status, got.NextRunAt)
	}
}

// Worktree-isolated schedules still create their own isolated worktree workspace and archive it
// when finished without disturbing the project's local workspace.
func TestScheduledWorktreeRunUsesItsOwnWorkspaceAndArchivesIt(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	t.Setenv("BYSPACE_NODE_ENV", "development")
	repo := t.TempDir()
	gitInit(t, repo)
	_, main, err := srv.store.EnsureWorkspaceForCwd(repo)
	if err != nil {
		t.Fatal(err)
	}
	created, err := srv.schedules.Create(schedule.CreateInput{
		Prompt:  "Summarize the repository",
		Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"},
		Target: schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{
			Provider:  "mock",
			Cwd:       repo,
			Model:     "e2e-fast-stream",
			Isolation: "worktree",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	got, err := srv.schedules.RunOnce(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	run := got.Runs[0]
	if run.Status != "succeeded" || run.WorkspaceID == nil || *run.WorkspaceID == main.WorkspaceID {
		t.Fatalf("run = %+v (main=%s)", run, main.WorkspaceID)
	}
	if runWorkspace := workspaceByID(t, srv, *run.WorkspaceID); runWorkspace.ArchivedAt == nil {
		t.Fatal("expected worktree run workspace to be archived")
	}
	if mainAfter := workspaceByID(t, srv, main.WorkspaceID); mainAfter.ArchivedAt != nil {
		t.Fatal("the project's local workspace was archived")
	}
}

// archiveOnFinish false keeps the scheduled agent (and a newly created run workspace) unarchived.
func TestScheduledRunKeepsItsWorkspaceWhenAsked(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home, project := t.TempDir(), t.TempDir()
	srv := newIsolatedTestServer(t, home)
	gitInit(t, project)
	_, main, err := srv.store.CreateWorkspaceForDirectory(project, "")
	if err != nil {
		t.Fatal(err)
	}
	ordinary := store.AgentRecord{
		ID: newAgentID(), WorkspaceID: main.WorkspaceID, Provider: "mock", Cwd: project,
		CreatedAt: main.CreatedAt, UpdatedAt: main.CreatedAt, LastStatus: "idle",
	}
	if err := srv.store.UpsertAgent(ordinary); err != nil {
		t.Fatal(err)
	}
	dirty := filepath.Join(project, "f.txt")
	if err := os.WriteFile(dirty, []byte("unfinished edit"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := workspace.Git(t.Context(), project, "worktree", "list", "--porcelain")
	if err != nil || strings.Count(before, "worktree ") != 1 {
		t.Fatalf("initial checkout %q: %v", before, err)
	}
	archiveOnFinish := false
	created, err := srv.schedules.Create(schedule.CreateInput{
		Prompt:  "Summarize the repository",
		Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"},
		Target: schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{
			Provider: "mock", Cwd: project, Model: "e2e-fast-stream", Isolation: "local", ArchiveOnFinish: &archiveOnFinish,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	db := store.New(home)
	launch := srv.startProviderSession
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		pending, err := db.GetSchedule(created.ID)
		if err != nil || pending == nil || len(pending.Runs) == 0 {
			t.Fatalf("before launch: %+v, %v", pending, err)
		}
		run := pending.Runs[len(pending.Runs)-1]
		awaitingAgent := run.Status == "running" && run.AgentID == nil
		if !awaitingAgent || run.WorkspaceID == nil {
			t.Fatalf("unexpected pending run: %+v", run)
		}
		if workspaceByID(t, srv, *run.WorkspaceID).ScheduledRunID != run.ID {
			t.Fatalf("missing durable ownership before launch: %+v", run)
		}
		return launch(cfg)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for range 2 {
		if _, err := srv.schedules.RunOnce(ctx, created.ID); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := db.GetSchedule(created.ID)
	if err != nil || saved == nil || len(saved.Runs) != 2 {
		t.Fatalf("schedule %+v: %v", saved, err)
	}
	sessions := map[string]string{main.WorkspaceID: ordinary.ID}
	for _, run := range saved.Runs {
		if run.Status != "succeeded" || run.WorkspaceID == nil || run.AgentID == nil {
			t.Fatalf("run %+v: %s", run, derefOr(run.Error, ""))
		}
		ws := workspaceByID(t, srv, *run.WorkspaceID)
		wrongCheckout := ws.ProjectID != main.ProjectID || workspace.CanonicalCwd(ws.Cwd) != workspace.CanonicalCwd(project)
		ownsFiles := ws.IsBySpaceOwnedDirectory || ws.IsBySpaceOwnedWorktree
		if sessions[ws.WorkspaceID] != "" || ws.ScheduledRunID != run.ID {
			t.Fatalf("run %s reused workspace %+v", run.ID, ws)
		}
		if wrongCheckout || ownsFiles {
			t.Fatalf("run %s has wrong checkout or ownership: %+v", run.ID, ws)
		}
		sessions[ws.WorkspaceID] = *run.AgentID
	}
	for id, agentID := range sessions {
		agents, err := db.ListByWorkspace(id)
		if err != nil || len(agents) != 1 {
			t.Fatalf("workspace %s agents: %v, %v", id, agents, err)
		}
		if workspaceByID(t, srv, id).ArchivedAt != nil {
			t.Fatalf("workspace %s archived", id)
		}
		if agents[0].ID != agentID || agents[0].ArchivedAt != nil {
			t.Fatalf("workspace %s expected active agent %s, got %+v: %v", id, agentID, agents, err)
		}
	}
	if data, err := os.ReadFile(dirty); err != nil || string(data) != "unfinished edit" {
		t.Fatalf("dirty file %q: %v", data, err)
	}
	if after, err := workspace.Git(ctx, project, "worktree", "list", "--porcelain"); err != nil || after != before {
		t.Fatalf("checkout changed %q: %v", after, err)
	}
}

func TestScheduledRunRequiresDurableOwnershipBeforeLaunch(t *testing.T) {
	for _, tc := range []struct {
		name    string
		archive bool
	}{
		{name: "keep"}, {name: "archive", archive: true},
	} {
		t.Run("workspace/"+tc.name, func(t *testing.T) {
			run, agents, _ := runWithLostBinding(t, lostBinding{archiveOnFinish: tc.archive})
			if run.WorkspaceID != nil {
				t.Error("failed first binding left a workspace link")
			}
			if len(agents) != 0 {
				t.Error("failed first binding left an Agent")
			}
		})
		t.Run("agent/"+tc.name, func(t *testing.T) {
			run, agents, launched := runWithLostBinding(t, lostBinding{archiveOnFinish: tc.archive, failAgentBinding: true})
			if launched == nil {
				t.Fatal("provider did not launch")
			}
			if launched.closes() != 1 {
				t.Error("unbound provider did not close exactly once")
			}
			if len(agents) != 1 {
				t.Fatalf("got %d run Agents", len(agents))
			}
			if agents[0].ArchivedAt == nil {
				t.Fatal("unbound Agent was not archived")
			}
			if derefOr(run.WorkspaceID, "") != agents[0].WorkspaceID {
				t.Error("lost first binding")
			}
			if agents[0].LastUserMessageAt != nil {
				t.Error("unbound Agent received the scheduled prompt")
			}
		})
	}
}

type lostBinding struct {
	archiveOnFinish  bool
	failAgentBinding bool
}

func runWithLostBinding(t *testing.T, fault lostBinding) (schedule.Run, []store.AgentRecord, *recordingNativeSession) {
	t.Helper()
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home, project := t.TempDir(), t.TempDir()
	srv := newIsolatedTestServer(t, home)
	_, main, err := srv.store.CreateWorkspaceForDirectory(project, "")
	if err != nil {
		t.Fatal(err)
	}
	ordinary := seedArchiveAgent(t, srv, store.AgentRecord{ID: newAgentID(), WorkspaceID: main.WorkspaceID, Cwd: project})
	file := filepath.Join(project, "note")
	if err := os.WriteFile(file, []byte("unfinished"), 0600); err != nil {
		t.Fatal(err)
	}

	// Remove the admission for exactly one binding, then restore its last
	// durable state so RunOnce can record the failure.
	var snapshot *schedule.StoredSchedule
	loseSchedule := func(id string) {
		t.Helper()
		saved, err := srv.store.GetSchedule(id)
		if err != nil {
			t.Fatal(err)
		}
		if saved == nil {
			t.Fatal("missing admission")
		}
		snapshot = saved
		if err := srv.store.DeleteSchedule(id); err != nil {
			t.Fatal(err)
		}
	}
	var launched *recordingNativeSession
	hooks := srv.scheduleHooks()
	hooks.Execute = func(ctx context.Context, sched schedule.StoredSchedule, run schedule.RunHandle) (schedule.ExecutionResult, error) {
		if !fault.failAgentBinding {
			loseSchedule(sched.ID)
		}
		result, err := srv.executeScheduledRun(ctx, sched, run)
		if snapshot == nil {
			t.Fatal("binding failure was not injected")
		}
		if saveErr := srv.store.SaveSchedule(*snapshot); saveErr != nil {
			t.Fatal(saveErr)
		}
		return result, err
	}
	service := schedule.NewService(home, hooks)
	defer service.Stop()
	created, err := service.Create(schedule.CreateInput{
		Prompt: "Do not prompt", Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"},
		Target: schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{
			Cwd: project, Provider: "mock", Model: "e2e-fast-stream", Isolation: "local", ArchiveOnFinish: &fault.archiveOnFinish,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		if !fault.failAgentBinding {
			t.Fatal("provider launched without durable workspace ownership")
		}
		loseSchedule(created.ID)
		launched = newRecordingNativeSession()
		return launched, nil
	}
	got, err := service.RunOnce(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	run := got.Runs[0]
	if run.Status != "failed" {
		t.Fatalf("unexpected status %s", run.Status)
	}
	if run.AgentID != nil {
		t.Fatalf("unexpected run %+v", run)
	}
	if !strings.Contains(derefOr(run.Error, ""), run.ID) {
		t.Fatalf("missing run in error: %s", derefOr(run.Error, ""))
	}
	records, err := srv.store.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("workspaces %+v", records)
	}
	if !workspaceByID(t, srv, main.WorkspaceID).IsActiveOrdinary() {
		t.Fatal("ordinary workspace changed")
	}
	a, err := srv.store.GetAgent(ordinary.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a == nil {
		t.Fatal("missing ordinary Agent")
	}
	if a.ArchivedAt != nil {
		t.Fatal("ordinary Agent archived")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "unfinished" {
		t.Fatalf("shared file %q", data)
	}

	for _, ws := range records {
		if ws.ScheduledRunID != run.ID {
			continue
		}
		ordinaryScope := srv.newScopeChecker(&sessionAccessScope{WorkspaceIDs: []string{main.WorkspaceID}})
		for _, visible := range ordinaryScope.visibleScheduleRuns(got.Runs) {
			if strings.Contains(derefOr(visible.Error, ""), ws.WorkspaceID) {
				t.Error("binding failure exposed its Workspace ID in scoped history")
			}
		}
		if ws.ArchivedAt == nil {
			t.Errorf("run workspace %s not archived for %s", ws.WorkspaceID, run.ID)
		}
		agents, err := srv.store.ListByWorkspace(ws.WorkspaceID)
		if err != nil {
			t.Fatal(err)
		}
		return run, agents, launched
	}
	t.Fatalf("no workspace for run %s", run.ID)
	return schedule.Run{}, nil, nil
}

// A run whose directory is gone ends the schedule; one whose provider fails keeps it, and protects
// an existing ordinary local workspace while archiving any newly created run workspace.
func TestScheduledRunFailures(t *testing.T) {
	srv, project, main := newScheduleTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	gone, err := srv.schedules.Create(schedule.CreateInput{
		Prompt:  "p",
		Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"},
		Target:  schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{Provider: "mock", Cwd: project + "/missing"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := srv.schedules.RunOnce(ctx, gone.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "completed" || got.Runs[0].Status != "failed" || !strings.Contains(derefOr(got.Runs[0].Error, ""), "no longer exists") {
		t.Fatalf("missing cwd: %+v %v", got.Runs[0], derefOr(got.Runs[0].Error, ""))
	}

	failing, err := srv.schedules.Create(schedule.CreateInput{
		Prompt:  "p",
		Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"},
		Target:  schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{Provider: "no-such-provider", Cwd: project}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err = srv.schedules.RunOnce(ctx, failing.ID)
	if err != nil {
		t.Fatal(err)
	}
	run := got.Runs[0]
	if got.Status != "active" || run.Status != "failed" || run.WorkspaceID == nil || *run.WorkspaceID == main.WorkspaceID {
		t.Fatalf("provider failure: %+v", run)
	}
	if ws := workspaceByID(t, srv, *run.WorkspaceID); ws.ScheduledRunID != run.ID || ws.ArchivedAt == nil {
		t.Fatalf("failed launch workspace: %+v", ws)
	}
	if ws := workspaceByID(t, srv, main.WorkspaceID); ws.ArchivedAt != nil {
		t.Fatal("a failed local run archived the ordinary project workspace")
	}

	freshDir := t.TempDir()
	stamp := "2026-01-01T00:00:00Z"
	historical := store.WorkspaceRecord{
		WorkspaceID: store.NewWorkspaceID(), Cwd: freshDir, Kind: "directory", IsBySpaceOwnedDirectory: true,
		CreatedAt: stamp, UpdatedAt: stamp, ArchivedAt: &stamp,
	}
	if err := srv.store.UpsertWorkspace(historical); err != nil {
		t.Fatal(err)
	}
	failingFresh, err := srv.schedules.Create(schedule.CreateInput{
		Prompt:  "p",
		Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"},
		Target:  schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{Provider: "no-such-provider", Cwd: freshDir}},
	})
	if err != nil {
		t.Fatal(err)
	}
	gotFresh, err := srv.schedules.RunOnce(ctx, failingFresh.ID)
	if err != nil {
		t.Fatal(err)
	}
	if prior := workspaceByID(t, srv, historical.WorkspaceID); !prior.IsManagedDirectory() || prior.ArchivedAt == nil {
		t.Fatalf("scheduled creation reassigned archived workspace: %+v", prior)
	}
	freshRun := gotFresh.Runs[0]
	if freshRun.WorkspaceID == nil {
		t.Fatalf("fresh run missing workspace: %+v", freshRun)
	}
	if ws := workspaceByID(t, srv, *freshRun.WorkspaceID); ws.ArchivedAt == nil || ws.ScheduledRunID != freshRun.ID {
		t.Fatal("a failed run that created a fresh workspace without an agent should archive that workspace")
	}
}

// A heartbeat prompts its agent with the fire notice; archiving the agent ends the heartbeat.
func TestHeartbeatPromptsItsAgent(t *testing.T) {
	srv, project, main := newScheduleTestServer(t)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	model := "e2e-fast-stream"
	rec := store.AgentRecord{
		ID: newAgentID(), Provider: "mock", Cwd: project, WorkspaceID: main.WorkspaceID,
		CreatedAt: now, UpdatedAt: now, LastStatus: "idle", Config: &store.AgentConfig{Model: &model},
	}
	mp, err := srv.startNewAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	name := "standup"
	beat, err := srv.schedules.Create(schedule.CreateInput{
		Name:    &name,
		Prompt:  "Post the standup",
		Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"},
		Target:  schedule.Target{Type: "agent", AgentID: rec.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	got, err := srv.schedules.RunOnce(ctx, beat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Runs[0].Status != "succeeded" || derefOr(got.Runs[0].AgentID, "") != rec.ID {
		t.Fatalf("heartbeat run = %+v %v", got.Runs[0], derefOr(got.Runs[0].Error, ""))
	}
	prompted := false
	for _, entry := range mp.session.Timeline() {
		if entry.Item.Type == "user_message" && strings.Contains(entry.Item.Text, `Schedule "standup" fired (id=`+beat.ID) &&
			strings.Contains(entry.Item.Text, "Post the standup") {
			prompted = true
		}
	}
	if !prompted {
		t.Fatal("the agent never received the fire notice")
	}

	srv.noteAgentArchived(rec.ID)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if after, _ := srv.schedules.Inspect(beat.ID); after.Status == "completed" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("archiving the agent did not end its heartbeat")
}

func TestUnreadableAgentDoesNotEndHeartbeat(t *testing.T) {
	srv, project, _ := newScheduleTestServer(t)
	id := newAgentID()
	dir := filepath.Join(srv.homeDir, "agents", store.ProjectDirNameFromCwd(project))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	beat, err := srv.schedules.Create(schedule.CreateInput{Prompt: "check", Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"}, Target: schedule.Target{Type: "agent", AgentID: id}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := srv.schedules.RunOnce(t.Context(), beat.ID)
	if err != nil || got.Status != "active" || len(got.Runs) != 1 || got.Runs[0].Status != "failed" {
		t.Fatalf("heartbeat lost after read error: %+v, %v", got, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	got, err = srv.schedules.RunOnce(t.Context(), beat.ID)
	if err != nil || got.Status != "completed" {
		t.Fatalf("missing target: %+v, %v", got, err)
	}
}

type directorySourceCase struct {
	name        string
	managed     bool
	home        bool
	legacy      bool
	wantProject bool
}

func TestScheduledRunPreservesProjectlessPlacement(t *testing.T) {
	for _, tc := range []directorySourceCase{
		{name: "standalone", managed: true},
		{name: "home", home: true, wantProject: true},
		{name: "relabelled", managed: true, home: true},
		{name: "legacy", legacy: true, home: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BYSPACE_NODE_ENV", "development")
			home := t.TempDir()
			srv := newIsolatedTestServer(t, home)
			source := tc.create(t, srv)
			agent := store.AgentRecord{ID: newAgentID(), WorkspaceID: source.WorkspaceID, Cwd: source.Cwd}
			if tc.home {
				agent.Labels = map[string]string{agentlabels.ChiefMainSessionLabel: "true", agentlabels.ChiefSessionKeyLabel: chief.MainSessionKey}
			}
			ordinary := seedArchiveAgent(t, srv, agent)
			file := filepath.Join(source.Cwd, "unfinished")
			if err := os.WriteFile(file, []byte("preserve"), 0600); err != nil {
				t.Fatal(err)
			}
			before, err := srv.store.ListProjects()
			if err != nil {
				t.Fatal(err)
			}

			kept := runDirectorySchedule(t, srv, directoryRun{cwd: source.Cwd})
			archived := runDirectorySchedule(t, srv, directoryRun{cwd: source.Cwd, archiveOnFinish: true})
			if kept.WorkspaceID == archived.WorkspaceID {
				t.Fatal("run workspace reused")
			}
			if workspaceByID(t, srv, kept.WorkspaceID).ArchivedAt != nil {
				t.Fatal("kept workspace archived")
			}
			after, err := srv.store.ListProjects()
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("projects changed from %+v to %+v", before, after)
			}
			current := workspaceByID(t, srv, source.WorkspaceID)
			if !reflect.DeepEqual(source, current) {
				t.Fatalf("ordinary workspace changed from %+v to %+v", source, current)
			}
			assertDirectorySessions(t, srv, ordinary, kept)
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != "preserve" {
				t.Fatalf("shared file changed %q", data)
			}
		})
	}
}

func assertDirectorySessions(t *testing.T, srv *Server, ordinary store.AgentRecord, kept store.WorkspaceRecord) {
	t.Helper()
	agents, err := srv.store.ListAgentsStrict()
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 3 {
		t.Fatalf("unexpected Agent count %d", len(agents))
	}
	var foundSource, foundKept bool
	for _, a := range agents {
		original := a.ID == ordinary.ID
		wantChief := original && agentlabels.IsChiefMainSession(ordinary.Labels)
		if agentlabels.IsChiefMainSession(a.Labels) != wantChief {
			t.Fatalf("Chief identity changed on %s", a.ID)
		}
		wantKey := ""
		if wantChief {
			wantKey = chief.MainSessionKey
		}
		if a.Labels[agentlabels.ChiefSessionKeyLabel] != wantKey {
			t.Fatalf("Chief session key changed on %s", a.ID)
		}
		if a.ArchivedAt != nil {
			continue
		}
		if original {
			foundSource = a.WorkspaceID == ordinary.WorkspaceID
		}
		if a.WorkspaceID == kept.WorkspaceID {
			foundKept = true
		}
	}
	if !foundSource {
		t.Fatal("ordinary session moved or archived")
	}
	if !foundKept {
		t.Fatal("kept session moved or archived")
	}
}

func (tc directorySourceCase) create(t *testing.T, srv *Server) store.WorkspaceRecord {
	t.Helper()
	dir := filepath.Join(srv.HomeDir(), store.HomeWorkspaceDirName)
	switch {
	case tc.managed:
		result, err := srv.commands().createWorkspace(t.Context(), workspaceCreateInput{Isolation: "managed"})
		if err != nil {
			t.Fatal(err)
		}
		dir = result.Workspace.Cwd
	case tc.legacy:
		stamp := "2026-01-01T00:00:00Z"
		legacy := store.WorkspaceRecord{WorkspaceID: store.NewWorkspaceID(), Kind: "directory", Cwd: dir, DisplayName: "legacy", CreatedAt: stamp, UpdatedAt: stamp}
		if err := srv.store.UpsertWorkspace(legacy); err != nil {
			t.Fatal(err)
		}
	}
	if tc.home {
		if err := srv.store.EnsureHomeWorkspaceAt("test", dir); err != nil {
			t.Fatal(err)
		}
	}
	records, err := srv.store.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("sources %+v", records)
	}
	source := records[0]
	if isHomeWorkspaceRecord(source) != tc.home {
		t.Fatalf("unexpected Home identity %+v", source)
	}
	if (source.ProjectID != "") != tc.wantProject {
		t.Fatalf("unexpected source project %+v", source)
	}
	if source.IsManagedDirectory() != tc.managed {
		t.Fatalf("unexpected managed source %+v", source)
	}
	return source
}

type directoryRun struct {
	cwd             string
	archiveOnFinish bool
}

func runDirectorySchedule(t *testing.T, srv *Server, config directoryRun) store.WorkspaceRecord {
	t.Helper()
	created, err := srv.schedules.Create(schedule.CreateInput{
		Prompt: "Review notes", Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"},
		Target: schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{
			Cwd: config.cwd, Provider: "mock", Model: "e2e-fast-stream", Isolation: "local", ArchiveOnFinish: &config.archiveOnFinish,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := srv.schedules.RunOnce(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Runs) != 1 {
		t.Fatalf("runs %+v", got.Runs)
	}
	run := got.Runs[0]
	if run.Status != "succeeded" {
		t.Fatalf("run failed: %s", derefOr(run.Error, ""))
	}
	ws := workspaceByID(t, srv, derefOr(run.WorkspaceID, ""))
	sameDirectory := workspace.CanonicalCwd(ws.Cwd) == workspace.CanonicalCwd(config.cwd)
	wrongPlacement := ws.ProjectID != "" || !sameDirectory || ws.ScheduledRunID != run.ID
	ownsFiles := ws.IsBySpaceOwnedDirectory || ws.IsBySpaceOwnedWorktree
	invalidRun := wrongPlacement || ownsFiles || len(ws.Labels) != 0
	if invalidRun {
		t.Fatalf("invalid scheduled directory %+v", ws)
	}
	if (ws.ArchivedAt != nil) != config.archiveOnFinish {
		t.Fatalf("unexpected archive %+v", ws)
	}
	agents, err := srv.store.ListByWorkspace(ws.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 {
		t.Fatalf("run agents %+v", agents)
	}
	if agents[0].ID != derefOr(run.AgentID, "") {
		t.Fatal("wrong run Agent")
	}
	if (agents[0].ArchivedAt != nil) != config.archiveOnFinish {
		t.Fatalf("unexpected Agent archive %+v", agents[0])
	}
	return ws
}

func TestScheduledRunArchivedDuringLaunch(t *testing.T) {
	srv, project, ordinary := newScheduleTestServer(t)
	archiveOnFinish := false
	created, err := srv.schedules.Create(schedule.CreateInput{
		Prompt: "Do not prompt", Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 1 1 *"},
		Target: schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{
			Cwd: project, Provider: "mock", Isolation: "local", ArchiveOnFinish: &archiveOnFinish,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	launched := newRecordingNativeSession()
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		pending, err := srv.store.GetSchedule(created.ID)
		if err != nil {
			t.Fatal(err)
		}
		if pending == nil || len(pending.Runs) != 1 || pending.Runs[0].WorkspaceID == nil {
			t.Fatal("missing Workspace binding before provider launch")
		}
		id = *pending.Runs[0].WorkspaceID
		if _, err := srv.archiveWorkspaces(t.Context(), []string{id}, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
		return launched, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	got, err := srv.schedules.RunOnce(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	run := got.Runs[0]
	if run.Status != "failed" || run.AgentID != nil {
		t.Errorf("unexpected archived run: %+v", run)
	}
	if launched.closes() != 1 {
		t.Errorf("provider closed %d times", launched.closes())
	}
	agents, err := srv.store.ListByWorkspace(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		if a.ArchivedAt == nil || a.LastUserMessageAt != nil {
			t.Errorf("archived run prompted or retained a live Agent %s", a.ID)
		}
	}
	if workspaceByID(t, srv, id).ArchivedAt == nil || !workspaceByID(t, srv, ordinary.WorkspaceID).IsActiveOrdinary() {
		t.Fatal("archive changed the wrong Workspace")
	}
}
