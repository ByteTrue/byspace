package schedule

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestScheduledReceiptSurvivesUnreachableSuccessor(t *testing.T) {
	for _, status := range []string{"succeeded", "failed"} {
		t.Run(status, func(t *testing.T) {
			h := newHarness(t)
			// In 2006, New York still had a reachable second-Sunday 02:30 in March.
			// Once that slot passes, the newer DST rule skips it every year.
			h.clock.Set(time.Date(2006, time.March, 11, 10, 0, 0, 0, time.UTC))
			cadence := Cadence{Type: "cron", Expression: "30 2 8-14 3 */7", Timezone: "America/New_York"}
			agent := "fixture-agent"
			receipt := "fixture receipt"
			h.execute = func(context.Context, StoredSchedule, RunHandle) (ExecutionResult, error) {
				h.clock.Set(time.Date(2006, time.March, 13, 10, 0, 0, 0, time.UTC))
				if status == "failed" {
					return ExecutionResult{}, errors.New("fixture execution failed")
				}
				return ExecutionResult{AgentID: &agent, Output: &receipt}, nil
			}
			immediate := true
			created := mustCreate(t, h, CreateInput{Cadence: cadence, RunOnCreate: &immediate})

			h.svc.Tick()
			h.waitIdle(t)
			got, err := h.svc.Inspect(created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != "paused" || got.NextRunAt != nil || got.PausedAt == nil || got.LastRunAt == nil {
				t.Errorf("wanted a paused schedule with a terminal timestamp and no successor, got %+v", got)
			}
			if len(got.Runs) != 1 {
				t.Fatalf("runs = %+v, want one terminal receipt", got.Runs)
			}
			run := got.Runs[0]
			if run.Status != status || run.EndedAt == nil || run.ScheduledFor != *created.NextRunAt {
				t.Errorf("terminal receipt = %+v, want status %s for the original slot", run, status)
			}
			if status == "succeeded" && (run.Output == nil || *run.Output != receipt || run.AgentID == nil || *run.AgentID != agent || run.Error != nil) {
				t.Errorf("success receipt = %+v", run)
			}
			if status == "failed" && (run.Error == nil || *run.Error != "fixture execution failed") {
				t.Errorf("failure receipt = %+v", run)
			}

			h.svc.Tick()
			h.waitIdle(t)
			h.svc.Stop()
			h.svc = NewService(h.homeDir, h.svc.hooks)
			h.svc.Start()
			h.svc.Tick()
			h.svc.Stop()
			if count := h.runCount(); count != 1 {
				t.Errorf("fake executions across tick and restart = %d, want 1", count)
			}
			got, err = h.svc.Inspect(created.ID)
			if err != nil || len(got.Runs) != 1 || got.Runs[0].Status != status || got.NextRunAt != nil {
				t.Errorf("reopened receipt = %+v, %v", got, err)
			}
			if _, err := h.svc.Resume(created.ID); err == nil {
				t.Error("resume succeeded for an unreachable cadence")
			}
		})
	}
}

func TestRecoveryPersistsInterruptedRunsWithNoSuccessor(t *testing.T) {
	h := newHarness(t)
	immediate := true
	created := mustCreate(t, h, CreateInput{Cadence: cron("0 0 30 2 *"), RunOnCreate: &immediate})
	due := *created.NextRunAt
	workspace := "disposable-workspace"
	created.Runs = []Run{
		{ID: "legacy-1", ScheduledFor: due, StartedAt: due, Status: "running", WorkspaceID: &workspace},
		{ID: "legacy-2", ScheduledFor: due, StartedAt: due, Status: "running", WorkspaceID: &workspace},
		{ID: "older-receipt", ScheduledFor: due, StartedAt: due, EndedAt: &due, Status: "succeeded"},
	}
	if err := h.svc.files.SaveSchedule(*created); err != nil {
		t.Fatal(err)
	}

	h.svc.Stop()
	h.svc = NewService(h.homeDir, h.svc.hooks)
	h.svc.Start()
	h.svc.Tick()
	h.svc.Stop()

	got, err := h.svc.Inspect(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "paused" || got.NextRunAt != nil || len(got.Runs) != 3 {
		t.Errorf("recovered schedule = %+v", got)
	}
	receipts := make(map[string]Run, len(got.Runs))
	for _, run := range got.Runs {
		receipts[run.ID] = run
	}
	for _, id := range []string{"legacy-1", "legacy-2"} {
		run := receipts[id]
		if run.Status != "failed" || run.EndedAt == nil || run.Error == nil {
			t.Errorf("missing interrupted outcome for %s: %+v", id, run)
		}
	}
	if run := receipts["older-receipt"]; run.Status != "succeeded" || run.EndedAt == nil || *run.EndedAt != due {
		t.Errorf("older receipt was not preserved: %+v", run)
	}
	if h.runCount() != 0 || len(h.archived) != 0 {
		t.Errorf("recovery executed %d times and archived %v", h.runCount(), h.archived)
	}
}

func TestImpossibleNonFinalImmediateCronPausesWithoutDispatch(t *testing.T) {
	two := 2
	for _, tt := range []struct {
		name  string
		limit *int
	}{
		{"unlimited", nil},
		{"finite with more slots left", &two},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			immediate := true
			created := mustCreate(t, h, CreateInput{Cadence: cron("0 0 30 2 *"), RunOnCreate: &immediate, MaxRuns: tt.limit})
			if created.Status != "active" || created.NextRunAt == nil || *created.NextRunAt != "2026-11-02T10:00:00.000Z" {
				t.Fatalf("explicit immediate create did not queue the slot: %+v", created)
			}

			h.svc.Tick()
			h.waitIdle(t)
			h.svc.Tick()
			h.waitIdle(t)
			h.svc.Stop()
			h.svc = NewService(h.homeDir, h.svc.hooks)
			h.svc.Start()
			h.svc.Tick()
			h.svc.Stop()

			got, err := h.svc.Inspect(created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if h.runCount() != 0 || len(got.Runs) != 0 || got.LastRunAt != nil ||
				got.Status != "paused" || got.NextRunAt != nil || got.PausedAt == nil {
				t.Fatalf("unreachable slot after %d fake executions: %+v", h.runCount(), got)
			}
		})
	}
}

func TestImmediateCronWithFinalSlotOrValidSuccessor(t *testing.T) {
	one := 1
	for _, tt := range []struct {
		name, expression, status, next string
		maxRuns                        *int
	}{
		{"finite last slot", "0 0 30 2 *", "completed", "", &one},
		{"valid successor", "0 11 * * *", "active", "2026-11-02T11:00:00.000Z", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.execute = func(_ context.Context, record StoredSchedule, _ RunHandle) (ExecutionResult, error) {
				next := ""
				if record.NextRunAt != nil {
					next = *record.NextRunAt
				}
				if next != tt.next {
					return ExecutionResult{}, fmt.Errorf("successor at dispatch = %q, want %q", next, tt.next)
				}
				return ExecutionResult{}, nil
			}
			immediate := true
			created := mustCreate(t, h, CreateInput{
				Cadence: cron(tt.expression), RunOnCreate: &immediate, MaxRuns: tt.maxRuns,
			})
			if created.NextRunAt == nil || *created.NextRunAt != "2026-11-02T10:00:00.000Z" {
				t.Fatalf("explicit immediate slot = %v", created.NextRunAt)
			}

			h.svc.Tick()
			h.waitIdle(t)
			h.svc.Tick()
			h.waitIdle(t)
			got, err := h.svc.Inspect(created.ID)
			if err != nil {
				t.Fatal(err)
			}
			next := ""
			if got.NextRunAt != nil {
				next = *got.NextRunAt
			}
			if h.runCount() != 1 || len(got.Runs) != 1 || got.Runs[0].Status != "succeeded" ||
				got.Status != tt.status || next != tt.next {
				t.Fatalf("after immediate slot: %+v, fake executions = %d", got, h.runCount())
			}
		})
	}
}

// rejectTerminalWrite delegates receipt claims to the actual disk store, then
// simulates a failed commit at the terminal save boundary.
type rejectTerminalWrite struct {
	scheduleStore
}

func (store rejectTerminalWrite) SaveSchedule(record StoredSchedule) error {
	for _, run := range record.Runs {
		if run.EndedAt != nil {
			return errors.New("fixture terminal storage write failed")
		}
	}
	return store.scheduleStore.SaveSchedule(record)
}

func TestScheduledStorageFailureLeavesUncertainClaimWithoutRedispatch(t *testing.T) {
	h := newHarness(t)
	var diagnostics []string
	h.svc.hooks.Logf = func(format string, args ...any) {
		diagnostics = append(diagnostics, fmt.Sprintf(format, args...))
	}
	h.execute = func(_ context.Context, _ StoredSchedule, handle RunHandle) (ExecutionResult, error) {
		handle.RecordWorkspace("disposable-storage-failure", nil)
		receipt := "not durably recorded"
		return ExecutionResult{Output: &receipt}, nil
	}
	immediate := true
	created := mustCreate(t, h, CreateInput{Cadence: cron("0 11 * * *"), RunOnCreate: &immediate})
	h.svc.files = rejectTerminalWrite{scheduleStore: h.svc.files}

	h.svc.Tick()
	h.waitIdle(t)
	h.svc.Tick()
	h.waitIdle(t)
	h.svc.Stop()
	got, err := h.svc.Inspect(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.runCount() != 1 || len(got.Runs) != 1 || got.Runs[0].Status != "running" ||
		got.Runs[0].Output != nil || got.LastRunAt != nil || got.Status != "active" {
		t.Fatalf("unconfirmed store record = %+v, executions = %d", got, h.runCount())
	}
	if len(diagnostics) != 1 || !strings.Contains(diagnostics[0], "failed to record run outcome: fixture terminal storage write failed") {
		t.Fatalf("diagnostics = %v", diagnostics)
	}

	// A restart cannot report or clean up after an outcome it still cannot save.
	h.svc = NewService(h.homeDir, h.svc.hooks)
	h.svc.files = rejectTerminalWrite{scheduleStore: h.svc.files}
	h.svc.Start()
	h.svc.Tick()
	h.svc.Stop()
	if h.runCount() != 1 || len(h.archived) != 0 || len(diagnostics) != 2 ||
		!strings.Contains(diagnostics[1], "recovery failed: fixture terminal storage write failed") {
		t.Fatalf("failed recovery executed %d times, archived %v and logged %v", h.runCount(), h.archived, diagnostics)
	}

	// Reopen the real store with writes restored. Recovery records that the
	// external result is unknown and advances the original due slot.
	h.svc = NewService(h.homeDir, h.svc.hooks)
	h.svc.Start()
	h.svc.Tick()
	h.svc.Stop()
	got, err = h.svc.Inspect(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.runCount() != 1 || len(got.Runs) != 1 || got.Runs[0].Status != "failed" ||
		got.Runs[0].Error == nil || !strings.Contains(*got.Runs[0].Error, "outcome was recorded") ||
		got.Runs[0].Output != nil || got.NextRunAt == nil || *got.NextRunAt != "2026-11-02T11:00:00.000Z" {
		t.Fatalf("recovered uncertain record = %+v, executions = %d", got, h.runCount())
	}
	if len(h.archived) != 1 || h.archived[0] != "disposable-storage-failure" {
		t.Fatalf("cleanup after durable recovery = %v", h.archived)
	}
}

func TestRecoveryConsumesClaimAfterClockRollback(t *testing.T) {
	h := newHarness(t)
	immediate := true
	created := mustCreate(t, h, CreateInput{Cadence: cron("0 0 30 2 *"), RunOnCreate: &immediate})
	// The same instant as the stored due slot, encoded with a different offset.
	created.Runs = []Run{{
		ID: "claimed-before-rollback", ScheduledFor: "2026-11-02T11:00:00+01:00",
		StartedAt: *created.NextRunAt, Status: "running",
	}}
	if err := h.svc.files.SaveSchedule(*created); err != nil {
		t.Fatal(err)
	}
	claimedAt := h.clock.Now()
	h.svc.Stop()
	h.clock.Set(claimedAt.Add(-time.Hour))
	h.svc = NewService(h.homeDir, h.svc.hooks)
	h.svc.Start()
	h.clock.Set(claimedAt.Add(time.Hour))
	h.svc.Tick()
	h.svc.Stop()
	got, err := h.svc.Inspect(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.runCount() != 0 || len(got.Runs) != 1 || got.Runs[0].Status != "failed" ||
		got.Status != "paused" || got.NextRunAt != nil {
		t.Fatalf("recovered record = %+v, executions = %d", got, h.runCount())
	}
}

func TestRecoveryLeavesAnInFlightManualRunAlone(t *testing.T) {
	h := newHarness(t)
	started := make(chan struct{})
	release := make(chan struct{})
	h.execute = func(ctx context.Context, _ StoredSchedule, _ RunHandle) (ExecutionResult, error) {
		close(started)
		select {
		case <-release:
			return ExecutionResult{}, nil
		case <-ctx.Done():
			return ExecutionResult{}, ctx.Err()
		}
	}
	t.Cleanup(h.svc.Stop)
	created := mustCreate(t, h, CreateInput{Cadence: cron("0 11 * * *")})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := h.svc.RunOnce(ctx, created.ID)
		finished <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("manual run did not enter the fake executor")
	}

	h.svc.Start()
	current, err := h.svc.Inspect(created.ID)
	close(release)
	if err != nil || len(current.Runs) != 1 || current.Runs[0].Status != "running" {
		t.Fatalf("recovery changed the live manual run: %+v, %v", current, err)
	}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("manual run did not complete")
	}
	current, err = h.svc.Inspect(created.ID)
	if err != nil || len(current.Runs) != 1 || current.Runs[0].Status != "succeeded" ||
		current.NextRunAt == nil || *current.NextRunAt != *created.NextRunAt {
		t.Fatalf("manual run changed its cadence: %+v, %v", current, err)
	}
}

func TestScheduledReceiptPreservesOrAdvancesEditedCadence(t *testing.T) {
	for _, tt := range []struct {
		name    string
		elapsed time.Duration
		next    string
	}{
		{"future slot survives", 0, "2026-11-02T11:00:00.000Z"},
		{"elapsed slot is skipped", 2 * time.Hour, "2026-11-03T11:00:00.000Z"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			nextCadence := cron("0 11 * * *")
			h.execute = func(_ context.Context, record StoredSchedule, _ RunHandle) (ExecutionResult, error) {
				_, err := h.svc.Update(UpdateInput{ID: record.ID, Cadence: &nextCadence})
				h.clock.Set(h.clock.Now().Add(tt.elapsed))
				return ExecutionResult{}, err
			}
			immediate := true
			created := mustCreate(t, h, CreateInput{Cadence: cron("0 9 * * *"), RunOnCreate: &immediate})
			h.svc.Tick()
			h.waitIdle(t)
			h.svc.Tick()
			h.waitIdle(t)
			got, err := h.svc.Inspect(created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if h.runCount() != 1 || got.Cadence != nextCadence || got.NextRunAt == nil || *got.NextRunAt != tt.next ||
				got.Status != "active" || len(got.Runs) != 1 || got.Runs[0].Status != "succeeded" {
				t.Fatalf("edited deadline after %d fake executions: %+v, want %s", h.runCount(), got, tt.next)
			}
		})
	}
}

func TestManualAdmissionLeavesUnresolvedClaimForStartupRecovery(t *testing.T) {
	h := newHarness(t)
	immediate := true
	created := mustCreate(t, h, CreateInput{Cadence: cron("0 11 * * *"), RunOnCreate: &immediate})
	due := *created.NextRunAt
	created.Runs = []Run{{ID: "unrecorded", ScheduledFor: due, StartedAt: due, Status: "running"}}
	if err := h.svc.files.SaveSchedule(*created); err != nil {
		t.Fatal(err)
	}

	if _, err := h.svc.RunOnce(t.Context(), created.ID); err == nil || !strings.Contains(err.Error(), "outcome has not been recorded") {
		t.Errorf("manual run with unresolved receipt: %v", err)
	}
	h.svc.Start()
	defer h.svc.Stop()
	if h.runCount() != 0 {
		t.Errorf("unresolved receipt allowed %d fake invocations before recovery", h.runCount())
	}
	got, err := h.svc.RunOnce(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.runCount() != 1 || len(got.Runs) != 2 || got.Runs[0].Status != "failed" ||
		got.Runs[0].EndedAt == nil || got.Runs[1].Status != "succeeded" ||
		got.NextRunAt == nil || *got.NextRunAt != "2026-11-02T11:00:00.000Z" {
		t.Fatalf("after recovery and deliberate manual run: %+v, fake executions=%d", got, h.runCount())
	}
}
func TestRestoredStorageAllowsNextDistinctIntervalSlot(t *testing.T) {
	h := newHarness(t)
	created := mustCreate(t, h, CreateInput{Cadence: every(60_000)})
	disk := h.svc.files
	h.svc.files = rejectTerminalWrite{scheduleStore: disk}
	h.svc.Tick()
	h.waitIdle(t)

	h.svc.files = disk
	h.svc.Tick()
	h.waitIdle(t)
	if count := h.runCount(); count != 1 {
		t.Errorf("restoring writes replayed the original slot: %d executions", count)
	}
	h.clock.Set(h.clock.Now().Add(time.Minute))
	h.svc.Tick()
	h.waitIdle(t)

	got, err := h.svc.Inspect(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.runCount() != 2 || len(got.Runs) != 2 || got.NextRunAt == nil || *got.NextRunAt != "2026-11-02T10:02:00.000Z" {
		t.Fatalf("expected two distinct slots and the 10:02 successor, got %+v, executions=%d", got, h.runCount())
	}
	first, second := got.Runs[0], got.Runs[1]
	if first.Status != "running" || first.ScheduledFor != "2026-11-02T10:00:00.000Z" ||
		second.Status != "succeeded" || second.ScheduledFor != "2026-11-02T10:01:00.000Z" {
		t.Fatalf("old uncertain receipt and fresh terminal receipt: %+v", got.Runs)
	}
}

func TestFiniteLimitReservesUnconfirmedClaims(t *testing.T) {
	for _, raiseLimit := range []bool{false, true} {
		name := "exhausted"
		if raiseLimit {
			name = "raised"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			created := mustCreate(t, h, CreateInput{Cadence: every(60_000), MaxRuns: intPtr(2)})
			inspect := func() *StoredSchedule {
				t.Helper()
				got, err := h.svc.Inspect(created.ID)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			tick := func(at time.Time) {
				t.Helper()
				h.clock.Set(at)
				h.svc.Tick()
				h.waitIdle(t)
			}
			start := h.clock.Now()
			disk := h.svc.files
			h.svc.files = rejectTerminalWrite{scheduleStore: disk}
			tick(start)
			first := inspect().Runs[0]
			if first.Status != "running" || first.Output != nil || first.EndedAt != nil || first.ScheduledFor != isoTime(start) {
				t.Fatalf("uncertain first claim = %+v", first)
			}

			h.svc.files = disk
			tick(start.Add(time.Minute))
			second := inspect()
			if h.runCount() != 2 || len(second.Runs) != 2 || second.Runs[1].Status != "succeeded" ||
				second.Runs[1].ScheduledFor != isoTime(start.Add(time.Minute)) {
				t.Fatalf("after second claim: %+v, executions = %d", second, h.runCount())
			}
			if second.Status != "active" || second.NextRunAt != nil {
				t.Errorf("exhausted budget should have no successor while the first outcome is unknown: %+v", second)
			}
			tick(start.Add(2 * time.Minute))
			if h.runCount() != 2 {
				t.Fatalf("a third automatic dispatch exceeded the limit: %d executions", h.runCount())
			}

			// Replacing the cadence and rolling the clock back must not refill
			// the budget, even when resume computes another due instant.
			h.clock.Set(start.Add(-time.Hour))
			cadence := cron("0 11 * * *")
			if _, err := h.svc.Update(UpdateInput{ID: created.ID, Cadence: &cadence}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.svc.Pause(created.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := h.svc.Resume(created.ID); err != nil {
				t.Fatal(err)
			}
			tick(start.Add(time.Hour))
			if _, err := h.svc.RunOnce(context.Background(), created.ID); err == nil ||
				!strings.Contains(err.Error(), "outcome has not been recorded") {
				t.Fatalf("manual run with an unresolved claim: %v", err)
			}
			if h.runCount() != 2 {
				t.Fatalf("an edit or resume refilled the budget: %d executions", h.runCount())
			}

			if raiseLimit {
				if _, err := h.svc.Pause(created.ID); err != nil {
					t.Fatal(err)
				}
				if _, err := h.svc.Update(UpdateInput{ID: created.ID, MaxRuns: Present(intPtr(3))}); err != nil {
					t.Fatal(err)
				}
				if _, err := h.svc.Resume(created.ID); err != nil {
					t.Fatal(err)
				}
			}
			h.svc.Stop()
			h.svc = NewService(h.homeDir, h.svc.hooks)
			h.svc.Start()
			tick(start.Add(time.Hour))
			recovered := inspect()
			if h.runCount() != 2 || len(recovered.Runs) != 2 ||
				recovered.Runs[0].ID != first.ID || recovered.Runs[0].Status != "failed" ||
				recovered.Runs[0].Error == nil || !strings.Contains(*recovered.Runs[0].Error, "outcome was recorded") ||
				recovered.Runs[0].Output != nil || recovered.Runs[1].ID != second.Runs[1].ID {
				t.Fatalf("restart must settle the original claim once: %+v, executions = %d", recovered, h.runCount())
			}
			tick(start.Add(25 * time.Hour))
			tick(start.Add(49 * time.Hour))
			h.svc.Stop()
			final := inspect()
			wantRuns := 2
			if raiseLimit {
				wantRuns = 3
			}
			if h.runCount() != wantRuns || len(final.Runs) != wantRuns ||
				final.Status != "completed" || final.NextRunAt != nil {
				t.Fatalf("after future ticks: %+v, executions = %d, want %d", final, h.runCount(), wantRuns)
			}
		})
	}
}

func TestRaisedLimitRecoversAfterLatestClaim(t *testing.T) {
	h := newHarness(t)
	created := mustCreate(t, h, CreateInput{Cadence: every(60_000), MaxRuns: intPtr(2)})
	start := h.clock.Now()
	disk := h.svc.files
	h.svc.files = rejectTerminalWrite{scheduleStore: disk}
	h.svc.Tick()
	h.waitIdle(t)
	h.svc.files = disk
	h.clock.Set(start.Add(time.Minute))
	h.svc.Tick()
	h.waitIdle(t)

	updated, err := h.svc.Update(UpdateInput{ID: created.ID, MaxRuns: Present(intPtr(3))})
	if err != nil {
		t.Fatal(err)
	}
	if h.runCount() != 2 || updated.NextRunAt != nil || len(updated.Runs) != 2 ||
		updated.Runs[0].Status != "running" || updated.Runs[1].Status != "succeeded" {
		t.Fatalf("limit-only edit after the two claims: %+v, executions = %d", updated, h.runCount())
	}
	h.svc.Stop()
	h.clock.Set(start.Add(30 * time.Second))
	h.svc = NewService(h.homeDir, h.svc.hooks)
	h.svc.Start()
	defer h.svc.Stop()

	h.clock.Set(start.Add(time.Minute))
	h.svc.Tick()
	h.waitIdle(t)
	if h.runCount() != 2 {
		t.Fatalf("restart redispatched a successful slot after the clock moved back: %d executions", h.runCount())
	}
	h.clock.Set(start.Add(2 * time.Minute))
	h.svc.Tick()
	h.waitIdle(t)
	got, err := h.svc.Inspect(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.runCount() != 3 || got.Status != "completed" || len(got.Runs) != 3 ||
		got.Runs[0].Status != "failed" || got.Runs[1].ID != updated.Runs[1].ID ||
		got.Runs[2].ScheduledFor != isoTime(start.Add(2*time.Minute)) {
		t.Fatalf("expected only the newly eligible slot after restart: %+v, executions = %d", got, h.runCount())
	}
}

func TestRecoveryOfInterruptedFinalSlot(t *testing.T) {
	for _, tt := range []struct {
		name, status, next string
		limit, archives    int
	}{
		{"limit exhausted", "completed", "", 1, 0},
		{"limit raised", "active", "2026-11-02T11:00:00.000Z", 2, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			immediate := true
			created := mustCreate(t, h, CreateInput{
				Cadence: cron("0 11 * * *"), RunOnCreate: &immediate, MaxRuns: &tt.limit,
			})
			due := *created.NextRunAt
			workspace := "disposable-final-workspace"
			created.NextRunAt = nil
			created.Runs = []Run{{
				ID: "unconfirmed-final", ScheduledFor: due, StartedAt: due, Status: "running", WorkspaceID: &workspace,
			}}
			if err := h.svc.files.SaveSchedule(*created); err != nil {
				t.Fatal(err)
			}
			h.svc.Stop()
			h.svc = NewService(h.homeDir, h.svc.hooks)
			h.svc.Start()
			h.svc.Tick()
			h.svc.Stop()
			got, err := h.svc.Inspect(created.ID)
			if err != nil {
				t.Fatal(err)
			}
			next := ""
			if got.NextRunAt != nil {
				next = *got.NextRunAt
			}
			if h.runCount() != 0 || len(got.Runs) != 1 || got.Runs[0].Status != "failed" ||
				got.Status != tt.status || next != tt.next {
				t.Fatalf("recovered final claim = %+v, next = %q, executions=%d", got, next, h.runCount())
			}
			if len(h.archived) != tt.archives || tt.archives == 1 && h.archived[0] != workspace {
				t.Fatalf("archive callbacks = %v, want %d", h.archived, tt.archives)
			}
		})
	}
}

func TestCadenceEditAfterClockRollbackDoesNotRearmClaimedSlot(t *testing.T) {
	h := newHarness(t)
	due := h.clock.Now()
	cadence := cron("0 10 * * *")
	h.execute = func(_ context.Context, record StoredSchedule, _ RunHandle) (ExecutionResult, error) {
		h.clock.Set(due.Add(-time.Hour))
		_, err := h.svc.Update(UpdateInput{ID: record.ID, Cadence: &cadence})
		return ExecutionResult{}, err
	}
	immediate := true
	created := mustCreate(t, h, CreateInput{Cadence: cadence, RunOnCreate: &immediate})
	h.svc.Tick()
	h.waitIdle(t)
	h.clock.Set(due)
	h.svc.Tick()
	h.waitIdle(t)

	got, err := h.svc.Inspect(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.runCount() != 1 || len(got.Runs) != 1 || got.Runs[0].Status != "succeeded" ||
		got.NextRunAt == nil || *got.NextRunAt != "2026-11-03T10:00:00.000Z" {
		t.Fatalf("edit during rollback rearmed the claimed slot: %+v, executions=%d", got, h.runCount())
	}
}
