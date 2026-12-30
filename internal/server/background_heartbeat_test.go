package server

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/schedule"
)

func createTestHeartbeat(t *testing.T, service *schedule.Service, id string) string {
	t.Helper()
	beat, err := service.Create(schedule.CreateInput{Prompt: "check status", Cadence: schedule.Cadence{Type: "cron", Expression: "0 9 * * *"}, Target: schedule.Target{Type: "agent", AgentID: id}})
	if err != nil {
		t.Fatal(err)
	}
	return beat.ID
}

func TestHeartbeatLeavesPendingApprovalAlone(t *testing.T) {
	s := newIsolatedTestServer(t, t.TempDir())
	rec := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), "target", "mock", time.Now())
	session := &idleStubSession{perms: []map[string]any{{"id": "approval"}}}
	idleTestRegister(t, s, rec, session)
	id := createTestHeartbeat(t, s.schedules, rec.ID)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	got, err := s.schedules.RunOnce(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if prompts := session.promptedTexts(); len(prompts) != 0 {
		t.Fatalf("prompt delivered during approval: %v", prompts)
	}
	if got.Status != "active" || len(got.Runs) != 1 || got.Runs[0].Status != "failed" || got.NextRunAt == nil {
		t.Fatalf("expected temporary failure: %+v", got)
	}
}

func TestHeartbeatDoesNotJoinManualAdmission(t *testing.T) {
	s, session := newInterruptSession(t)
	id := createTestHeartbeat(t, s.schedules, "target")
	session.end()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// The provider has taken the manual prompt but has not published a turn yet.
	entered, release := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	session.promptHook = func() {
		if first.CompareAndSwap(false, true) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.commands().sendAgentMessage(ctx, sendAgentMessageRequest{AgentID: "target", Text: "manual", MessageID: "unique"}, "")
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("manual prompt missing: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	got, err := s.schedules.RunOnce(ctx, id)
	close(release)
	if manualErr := <-done; manualErr != nil {
		t.Fatal(manualErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if prompts := session.promptedTexts(); !slices.Equal(prompts, []string{"manual"}) {
		t.Fatalf("overlapping prompts: %v", prompts)
	}
	if got.Status != "active" || got.Runs[0].Status != "failed" {
		t.Fatalf("busy tick: %+v", got)
	}
}

func TestHeartbeatDeletedBeforeDispatch(t *testing.T) {
	s := newIsolatedTestServer(t, t.TempDir())
	rec := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), "target", "mock", time.Now())
	session := &idleStubSession{}
	idleTestRegister(t, s, rec, session)
	hooks := s.scheduleHooks()
	var service *schedule.Service
	hooks.Execute = func(ctx context.Context, beat schedule.StoredSchedule, run schedule.RunHandle) (schedule.ExecutionResult, error) {
		if err := service.Delete(beat.ID); err != nil {
			t.Fatal(err)
		}
		return s.executeScheduledRun(ctx, beat, run)
	}
	service = schedule.NewService(s.HomeDir(), hooks)
	defer service.Stop()
	id := createTestHeartbeat(t, service, rec.ID)
	if _, err := service.RunOnce(t.Context(), id); err == nil {
		t.Fatal("removed schedule returned")
	}
	if prompts := session.promptedTexts(); len(prompts) != 0 {
		t.Fatalf("deleted heartbeat delivered: %v", prompts)
	}
}

func TestHeartbeatExpiresWhilePreparing(t *testing.T) {
	s := newIsolatedTestServer(t, t.TempDir())
	rec := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), "target", "mock", time.Now())
	session := &idleStubSession{}
	idleTestRegister(t, s, rec, session)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	expires := now.Add(time.Minute).Format(time.RFC3339)
	hooks := s.scheduleHooks()
	hooks.Now = func() time.Time { return now }
	hooks.Execute = func(ctx context.Context, beat schedule.StoredSchedule, run schedule.RunHandle) (schedule.ExecutionResult, error) {
		now = now.Add(time.Minute)
		return s.executeScheduledRun(ctx, beat, run)
	}
	service := schedule.NewService(s.HomeDir(), hooks)
	defer service.Stop()
	beat, err := service.Create(schedule.CreateInput{Prompt: "check status", Cadence: schedule.Cadence{Type: "every", EveryMs: 60000}, Target: schedule.Target{Type: "agent", AgentID: rec.ID}, ExpiresAt: &expires})
	if err != nil {
		t.Fatal(err)
	}
	got, err := service.RunOnce(t.Context(), beat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if prompts := session.promptedTexts(); len(prompts) != 0 {
		t.Fatalf("expired prompt: %v", prompts)
	}
	if got.Status != "completed" || got.NextRunAt != nil {
		t.Fatalf("expired: %+v", got)
	}
}

func TestHeartbeatCanStopAfterIdleSweep(t *testing.T) {
	f := newIdleFixture(t)
	_, session := f.piRuntime(t, "target", 2*time.Hour)
	beat := createTestHeartbeat(t, f.srv.schedules, "target")
	f.srv.idleCleanup.Sweep()
	if session.closeCount() != 1 {
		t.Fatal("Heartbeat prevented idle collection")
	}
	ctx, ws, _ := queueClients(t, f.srv)
	out := localRequest(t, ctx, ws, "schedule.delete.request", map[string]any{"scheduleId": beat, "requestId": "stop"})
	if out["error"] != nil {
		t.Fatal(out)
	}
	if remaining, err := f.srv.schedules.List(); err != nil || len(remaining) != 0 {
		t.Fatal(remaining, err)
	}
}

func TestHeartbeatArchiveBeforePrompt(t *testing.T) {
	s := newIsolatedTestServer(t, t.TempDir())
	rec := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), "target", "mock", time.Now())
	session := &interruptSession{}
	idleTestRegister(t, s, rec, session)
	beat := createTestHeartbeat(t, s.schedules, rec.ID)
	session.beforePrompt = func() {
		session.beforePrompt = nil
		if err := s.archiveAgentByID(t.Context(), rec.ID, "archive"); err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.schedules.RunOnce(t.Context(), beat)
	if err != nil {
		t.Fatal(err)
	}
	if got := session.promptedTexts(); len(got) != 0 {
		t.Fatalf("prompt after archive: %v", got)
	}
	if got, err := s.schedules.Inspect(beat); err != nil || got.Status != "completed" || got.NextRunAt != nil {
		t.Fatal(got, err)
	}
}

func TestHeartbeatStopAfterDispatch(t *testing.T) {
	s := newIsolatedTestServer(t, t.TempDir())
	rec := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), "target", "mock", time.Now())
	session := &idleStubSession{}
	idleTestRegister(t, s, rec, session)
	beat, err := s.schedules.Create(schedule.CreateInput{Prompt: "check", Cadence: schedule.Cadence{Type: "every", EveryMs: 60000}, Target: schedule.Target{Type: "agent", AgentID: rec.ID}})
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	session.promptHook = func() {
		session.setTurn("one")
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
		session.setTurn("")
	}
	s.schedules.Tick()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	current, err := s.schedules.Inspect(beat.ID)
	if err != nil || len(current.Runs) != 1 || derefOr(current.Runs[0].WorkspaceID, "") != rec.WorkspaceID || derefOr(current.Runs[0].AgentID, "") != rec.ID {
		t.Fatal(current, err)
	}
	if err := s.schedules.Delete(beat.ID); err != nil {
		t.Fatal(err)
	}
	if turn, _ := session.ActiveTurn(); turn != "one" || session.closeCount() != 0 {
		t.Fatal("stopped current turn")
	}
	s.schedules.Tick()
	close(release)
	s.schedules.Stop()
	if got := session.promptedTexts(); len(got) != 1 {
		t.Fatal(got)
	}
	if remaining, err := s.schedules.List(); err != nil || len(remaining) != 0 {
		t.Fatal(remaining, err)
	}
}

func TestHeartbeatCannotBypassAStoppedQueue(t *testing.T) {
	s, session := newInterruptSession(t)
	session.abort = func(context.Context) error { session.end(); return nil }
	ctx, desk, phone := queueClients(t, s)
	if out := localRequest(t, ctx, desk, "agent.queue.admit.request", queueRequest("held", "review")); out["seq"] != float64(1) {
		t.Fatal(out)
	}
	if out := localRequest(t, ctx, phone, "agent.cancel.request", map[string]any{"agentId": "target", "requestId": "stop"}); out["error"] != nil {
		t.Fatal(out)
	}
	id := createTestHeartbeat(t, s.schedules, "target")
	got, err := s.schedules.RunOnce(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if prompts := session.promptedTexts(); len(prompts) != 0 {
		t.Fatalf("queued work on hold, got %v", prompts)
	}
	if got.Status != "active" || got.Runs[0].Status != "failed" {
		t.Fatal(got)
	}
	out := localRequest(t, ctx, desk, "agent.queue.list.request", map[string]any{"agentId": "target", "requestId": "list"})
	if out["held"] != true || len(out["items"].([]any)) != 1 {
		t.Fatal(out)
	}
}
