package server

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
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
		wrongCheckout := ws.ProjectID != main.ProjectID || ws.Cwd != project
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
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home, project := t.TempDir(), t.TempDir()
	srv := newIsolatedTestServer(t, home)
	_, main, err := srv.store.CreateWorkspaceForDirectory(project, "")
	if err != nil {
		t.Fatal(err)
	}
	hooks := srv.scheduleHooks()
	// Lose the admitted record during the ownership write, then restore it
	// so RunOnce can persist the failure.
	hooks.Execute = func(ctx context.Context, sched schedule.StoredSchedule, run schedule.RunHandle) (schedule.ExecutionResult, error) {
		if err := srv.store.DeleteSchedule(sched.ID); err != nil {
			t.Fatal(err)
		}
		result, err := srv.executeScheduledRun(ctx, sched, run)
		if saveErr := srv.store.SaveSchedule(sched); saveErr != nil {
			t.Fatal(saveErr)
		}
		return result, err
	}
	service := schedule.NewService(home, hooks)
	defer service.Stop()
	created, err := service.Create(schedule.CreateInput{
		Prompt: "Do not launch", Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"},
		Target: schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{Cwd: project, Provider: "mock", Model: "e2e-fast-stream"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := service.RunOnce(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	run := got.Runs[0]
	if agents, err := srv.store.ListAgentsStrict(); err != nil || len(agents) != 0 {
		t.Fatalf("agents after lost ownership: %v, %v", agents, err)
	}
	if run.Status != "failed" || run.AgentID != nil || !strings.Contains(derefOr(run.Error, ""), run.ID) {
		t.Fatalf("run %+v: %s", run, derefOr(run.Error, ""))
	}
	if !workspaceByID(t, srv, main.WorkspaceID).IsActiveOrdinary() {
		t.Fatal("ordinary workspace changed")
	}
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
