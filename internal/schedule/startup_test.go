package schedule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func checkManualOverlap(t *testing.T, svc *Service, id string) {
	t.Helper()
	duplicate := manualRequest(t, svc, id)
	select {
	case err := <-duplicate:
		rejected := err != nil && strings.Contains(err.Error(), "already running")
		if !rejected {
			t.Errorf("duplicate request: %v", err)
		}
	default:
		t.Error("duplicate request queued")
	}
}

func manualRequest(t *testing.T, svc *Service, id string) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := svc.RunOnce(t.Context(), id)
		done <- err
	}()
	synctest.Wait()
	return done
}

func requestDuringTargetCheck(t *testing.T) (*harness, *StoredSchedule, chan struct{}, <-chan error) {
	t.Helper()
	h := newHarness(t)
	created := mustCreate(t, h, CreateInput{
		Target:  Target{Type: "agent", AgentID: "11111111-1111-4111-8111-111111111111"},
		Cadence: cron("0 11 * * *"), MaxRuns: intPtr(2),
	})
	checking, release := make(chan struct{}), make(chan struct{})
	h.svc.hooks.AgentLive = func(string) (bool, error) {
		close(checking)
		<-release
		return true, nil
	}
	go h.svc.Start()
	<-checking

	done := manualRequest(t, h.svc, created.ID)
	if h.runCount() != 0 {
		t.Error("manual request dispatched during startup")
	}
	if len(done) != 0 {
		t.Error("manual request returned during startup")
	}
	checkManualOverlap(t, h.svc, created.ID)
	return h, created, release, done
}

func reopenManualSchedule(t *testing.T, h *harness, created *StoredSchedule) *StoredSchedule {
	t.Helper()
	h.svc.Stop()
	got, err := NewService(h.homeDir, Hooks{}).Inspect(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	unchanged := got.Status == "active" && reflect.DeepEqual(got.NextRunAt, created.NextRunAt) && reflect.DeepEqual(got.MaxRuns, created.MaxRuns)
	if !unchanged {
		t.Fatalf("saved schedule: %+v", got)
	}
	return got
}

func TestManualRunDuringStartupStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, created, release, done := requestDuringTargetCheck(t)
		go h.svc.Stop()
		synctest.Wait()
		if len(done) != 1 {
			t.Error("stop did not release the waiting request")
		}
		close(release)
		err := <-done
		got := reopenManualSchedule(t, h, created)
		noHistory := len(got.Runs) == 0 && got.LastRunAt == nil
		if !errors.Is(err, context.Canceled) {
			t.Errorf("stop: %v", err)
		}
		if h.runCount() != 0 {
			t.Error("stopped request dispatched")
		}
		if !noHistory {
			t.Fatalf("stopped request changed history: %+v", got)
		}
	})
}

func TestManualRunDuringStartupWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, created, release, done := requestDuringTargetCheck(t)
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		got := reopenManualSchedule(t, h, created)
		ranOnce := h.runCount() == 1 && len(got.Runs) == 1 && got.Runs[0].Status == "succeeded"
		if !ranOnce {
			t.Fatalf("manual dispatch after startup: %+v", got)
		}
	})
}

func TestInterruptedManualRunAcrossRestart(t *testing.T) {
	t.Run("before association", func(t *testing.T) { checkInterruptedRun(t, nil) })
	t.Run("after association", func(t *testing.T) { checkInterruptedRun(t, stringPtr("33333333-3333-4333-8333-333333333333")) })
}

func checkInterruptedRun(t *testing.T, agent *string) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		created := mustCreate(t, h, CreateInput{Cadence: every(60_000), MaxRuns: intPtr(2), RunOnCreate: boolPtr(false)})
		invalid := mustCreate(t, h, CreateInput{Cadence: every(60_000)})
		invalid.Cadence = every(0)
		if err := h.svc.files.SaveSchedule(*invalid); err != nil {
			t.Fatal(err)
		}
		// Lose the terminal write at shutdown, leaving the actual saved claim.
		h.svc.files = rejectTerminalWrite{h.svc.files}
		h.execute = func(ctx context.Context, _ StoredSchedule, run RunHandle) (ExecutionResult, error) {
			run.RecordWorkspace("wks_test", agent)
			<-ctx.Done()
			return ExecutionResult{}, ctx.Err()
		}

		done := manualRequest(t, h.svc, created.ID)
		checkManualOverlap(t, h.svc, created.ID)
		h.svc.Stop()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		before, err := h.svc.Logs(created.ID)
		if err != nil {
			t.Fatal(err)
		}
		saved := len(before) == 1 && before[0].Status == "running"
		if !saved {
			t.Fatalf("saved claim: %+v", before)
		}
		broken := filepath.Join(h.homeDir, "schedules", "bad0bad0.json")
		if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		h.clock.Set(h.clock.Now().Add(5 * time.Minute))
		h.execute = nil
		h.svc = NewService(h.homeDir, h.svc.hooks)
		checkedOverlap := false
		h.svc.hooks.ArchiveWorkspace = func(InterruptedWorkspace) error {
			checkManualOverlap(t, h.svc, created.ID)
			checkedOverlap = true
			return nil
		}
		h.svc.Start()
		defer h.svc.Stop()
		if !checkedOverlap {
			t.Fatal("did not exercise manual admission during recovery")
		}
		h.svc.Tick()
		synctest.Wait()
		got, err := h.svc.Inspect(created.ID)
		if err != nil {
			t.Fatal(err)
		}
		noReplay := len(got.Runs) == 1 && h.runCount() == 1
		freshSlot := got.NextRunAt != nil && *got.NextRunAt == "2026-11-02T10:06:00.000Z"
		if !noReplay {
			t.Fatalf("replayed on restart: %+v", got)
		}
		if !freshSlot {
			t.Fatalf("stale slot after restart: %+v", got)
		}
		run := got.Runs[0]
		failed := run.Status == "failed" && run.EndedAt != nil && run.Error != nil && run.Output == nil
		if !failed {
			t.Fatalf("recovered receipt: %+v", run)
		}
		if run.ID != before[0].ID {
			t.Fatal("receipt replaced")
		}
		if !reflect.DeepEqual(run.AgentID, agent) {
			t.Fatal("agent association changed")
		}
		if !reflect.DeepEqual(run.WorkspaceID, stringPtr("wks_test")) {
			t.Fatal("workspace association lost")
		}
		h.clock.Set(h.clock.Now().Add(time.Minute))
		h.svc.Tick()
		synctest.Wait()
		h.svc.Stop()
		final, err := NewService(h.homeDir, Hooks{}).Inspect(created.ID)
		if err != nil {
			t.Fatal(err)
		}
		exhausted := final.Status == "completed" && final.NextRunAt == nil && reflect.DeepEqual(final.MaxRuns, intPtr(2))
		if !exhausted {
			t.Fatalf("saved cap: %+v", final)
		}
		twoRuns := h.runCount() == 2 && len(final.Runs) == 2
		if !twoRuns {
			t.Fatalf("unexpected executions: %+v", final.Runs)
		}
		if !reflect.DeepEqual(final.Runs[0], run) {
			t.Fatal("interrupted receipt changed")
		}
		fired := final.Runs[1].ScheduledFor == *got.NextRunAt && final.Runs[1].Status == "succeeded"
		if !fired {
			t.Fatalf("next distinct slot: %+v", final.Runs[1])
		}
	})
}
