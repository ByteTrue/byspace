package server

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/store"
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

// A local-isolation scheduled run reuses the project's active local workspace rather than
// minting a duplicate, runs the scheduled agent inside it, and archives only the scheduled agent
// on completion without archiving the workspace itself.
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
	if run.WorkspaceID == nil || *run.WorkspaceID != main.WorkspaceID {
		t.Fatalf("run workspace = %v, want reused local workspace %s", run.WorkspaceID, main.WorkspaceID)
	}

	agent, err := srv.store.GetAgent(*run.AgentID)
	if err != nil || agent == nil {
		t.Fatalf("agent record: %v", err)
	}
	if agent.Provider != "mock" || agent.Config == nil || derefOr(agent.Config.Model, "") != "e2e-fast-stream" ||
		derefOr(agent.Config.ThinkingOptionID, "") != "high" || derefOr(agent.Config.ModeID, "") != "approval-test" {
		t.Fatalf("agent config = provider %s %+v", agent.Provider, agent.Config)
	}
	if derefOr(agent.Title, "") != "Nightly check" || agent.WorkspaceID != main.WorkspaceID {
		t.Fatalf("agent title %v workspace %s", agent.Title, agent.WorkspaceID)
	}
	if agent.Labels["byspace.schedule-id"] != created.ID || agent.Labels["byspace.schedule-run"] != run.ID {
		t.Fatalf("agent labels = %v", agent.Labels)
	}
	if agent.ArchivedAt == nil {
		t.Fatal("the scheduled agent was not archived when archiveOnFinish defaulted to true")
	}

	if mainAfter := workspaceByID(t, srv, main.WorkspaceID); mainAfter.ArchivedAt != nil {
		t.Fatal("the reused local workspace was archived")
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
	srv, project, main := newScheduleTestServer(t)
	keep := false
	created, err := srv.schedules.Create(schedule.CreateInput{
		Prompt:  "Summarize the repository",
		Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"},
		Target: schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{
			Provider: "mock", Cwd: project, Model: "e2e-fast-stream", ArchiveOnFinish: &keep,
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
	if run.Status != "succeeded" || run.WorkspaceID == nil || *run.WorkspaceID != main.WorkspaceID {
		t.Fatalf("run = %+v", run)
	}
	if ws := workspaceByID(t, srv, *run.WorkspaceID); ws.ArchivedAt != nil {
		t.Fatal("the reused workspace was archived although archiveOnFinish is false")
	}
	if agent, err := srv.store.GetAgent(*run.AgentID); err != nil || agent == nil || agent.ArchivedAt != nil {
		t.Fatalf("expected agent to remain unarchived, got %+v (err=%v)", agent, err)
	}
}

// A run whose directory is gone ends the schedule; one whose provider fails keeps it, and protects
// an existing reused local workspace while archiving any newly created run workspace.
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
	if got.Status != "active" || run.Status != "failed" || run.WorkspaceID == nil || *run.WorkspaceID != main.WorkspaceID {
		t.Fatalf("provider failure: %+v", run)
	}
	if ws := workspaceByID(t, srv, main.WorkspaceID); ws.ArchivedAt != nil {
		t.Fatal("a failed local run archived the reused project workspace")
	}

	freshDir := t.TempDir()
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
	freshRun := gotFresh.Runs[0]
	if freshRun.WorkspaceID == nil {
		t.Fatalf("fresh run missing workspace: %+v", freshRun)
	}
	if ws := workspaceByID(t, srv, *freshRun.WorkspaceID); ws.ArchivedAt == nil {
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
