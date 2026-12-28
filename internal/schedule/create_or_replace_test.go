package schedule

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// A model re-running "set up a nightly check" must not accumulate one schedule per call.
func TestCreateOrReplaceUpdatesInPlace(t *testing.T) {
	h := newHarness(t)
	name := "nightly"

	first, err := h.svc.CreateOrReplace(CreateInput{
		Name: &name, Prompt: "check the build", Cadence: every(60000), Target: newAgentTarget(), MaxRuns: intPtr(5),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.svc.Tick()
	h.waitIdle(t)
	recorded, err := h.svc.Inspect(first.ID)
	if err != nil || len(recorded.Runs) != 1 || recorded.Runs[0].Status != "succeeded" {
		t.Fatalf("initial run: %+v, %v", recorded, err)
	}
	if _, err := h.svc.Pause(first.ID); err != nil {
		t.Fatal(err)
	}

	second, err := h.svc.CreateOrReplace(CreateInput{
		Name: &name, Prompt: "check the build and the tests", Cadence: every(120000), Target: newAgentTarget(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID {
		t.Fatalf("a same-name same-target call created a second schedule: %q vs %q", second.ID, first.ID)
	}
	// Refresh resumes a paused schedule and retains omitted limits.
	if second.Prompt != "check the build and the tests" || second.Cadence.EveryMs != 120000 ||
		second.Status != "active" || second.PausedAt != nil || second.MaxRuns == nil || *second.MaxRuns != 5 {
		t.Fatalf("replaced schedule: %+v", second)
	}
	if len(second.Runs) != 1 || second.Runs[0].ID != recorded.Runs[0].ID ||
		second.Runs[0].Status != "succeeded" || second.CreatedAt != recorded.CreatedAt {
		t.Fatalf("replacement changed original history: %+v", second)
	}
	all, _ := h.svc.List()
	if len(all) != 1 {
		t.Fatalf("%d schedules for one name", len(all))
	}
}

// The identity is the name plus the whole target: another agent, or a new agent configured
// differently, is different work.
func TestCreateOrReplaceKeepsDifferentTargets(t *testing.T) {
	h := newHarness(t)
	name := "nightly"
	targets := []Target{
		{Type: "agent", AgentID: "66666666-6666-4666-8666-666666666666"},
		{Type: "agent", AgentID: "77777777-7777-4777-8777-777777777777"},
		{Type: "new-agent", Config: &TargetConfig{Provider: "mock", Cwd: "/tmp/a"}},
		{Type: "new-agent", Config: &TargetConfig{Provider: "claude", Cwd: "/tmp/a"}},
	}
	for _, target := range targets {
		if _, err := h.svc.CreateOrReplace(CreateInput{Name: &name, Prompt: "p", Cadence: every(60000), Target: target}); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := h.svc.List()
	if len(all) != len(targets) {
		t.Fatalf("expected %d schedules, got %d", len(targets), len(all))
	}
}

// An unnamed schedule has no identity to match on, so each call is a new one.
func TestCreateOrReplaceWithNoNameAlwaysCreates(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < 2; i++ {
		if _, err := h.svc.CreateOrReplace(CreateInput{Prompt: "p", Cadence: every(60000), Target: newAgentTarget()}); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := h.svc.List()
	if len(all) != 2 {
		t.Fatalf("expected two unnamed schedules, got %d", len(all))
	}
}

// A completed schedule is finished business: a repeat call starts a fresh one.
func TestCreateOrReplaceAfterCompletionCreatesNew(t *testing.T) {
	h := newHarness(t)
	name := "once"
	first, err := h.svc.CreateOrReplace(CreateInput{Name: &name, Prompt: "p", Cadence: every(60000), Target: newAgentTarget(), MaxRuns: intPtr(1)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunOnce(context.Background(), first.ID); err != nil {
		t.Fatal(err)
	}
	h.svc.Tick()
	h.waitIdle(t)
	if got, _ := h.svc.Inspect(first.ID); got.Status != "completed" {
		t.Fatalf("status = %s", got.Status)
	}

	second, err := h.svc.CreateOrReplace(CreateInput{Name: &name, Prompt: "p2", Cadence: every(60000), Target: newAgentTarget()})
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID || second.Status != "active" {
		t.Fatalf("second = %+v", second)
	}
}

func TestCreateOrReplaceConcurrentlyMatchesEquivalentTargets(t *testing.T) {
	h := newHarness(t)
	name := "nightly"
	inputs := []string{
		`{"type":"new-agent","config":{"provider":"mock","cwd":"/tmp/project","providerOptions":{"alpha":1,"beta":{"left":2,"right":3}}}}`,
		`{"config":{"providerOptions":{"beta":{"right":3,"left":2},"alpha":1},"cwd":"/tmp/project","provider":"mock"},"type":"new-agent"}`,
	}
	type result struct {
		record *StoredSchedule
		err    error
	}
	results := make(chan result, len(inputs))
	start := make(chan struct{})
	for _, data := range inputs {
		var target Target
		if err := json.Unmarshal([]byte(data), &target); err != nil {
			t.Fatal(err)
		}
		go func() {
			<-start
			record, err := h.svc.CreateOrReplace(CreateInput{Name: &name, Prompt: "p", Cadence: every(60_000), Target: target})
			results <- result{record, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("concurrent creates: %v; %v", first.err, second.err)
	}
	all, err := h.svc.List()
	if err != nil || len(all) != 1 || first.record.ID != second.record.ID || all[0].ID != first.record.ID {
		t.Fatalf("equivalent targets have different records: %v, %+v, IDs %q and %q", err, all, first.record.ID, second.record.ID)
	}
}

func TestCreateOrReplaceArchivePolicyPreservesExistingSchedules(t *testing.T) {
	h := newHarness(t)
	name := "nightly"
	input := func(archive *bool) CreateInput {
		target := newAgentTarget()
		target.Config.ArchiveOnFinish = archive
		return CreateInput{Name: &name, Prompt: "p", Cadence: every(60_000), Target: target}
	}
	kept := mustCreate(t, h, input(boolPtr(false)))

	replace := func(archive *bool, wantID string, wantArchive *bool) {
		t.Helper()
		after, err := h.svc.CreateOrReplace(input(archive))
		if err != nil {
			t.Fatal(err)
		}
		gotArchive := after.Target.Config.ArchiveOnFinish
		if after.ID != wantID || (gotArchive == nil) != (wantArchive == nil) ||
			gotArchive != nil && *gotArchive != *wantArchive {
			t.Fatalf("replacement = %q, archive = %v, want ID %q, archive = %v", after.ID, gotArchive, wantID, wantArchive)
		}
	}
	replace(nil, kept.ID, boolPtr(false))
	replace(boolPtr(true), kept.ID, boolPtr(true))
	replace(boolPtr(false), kept.ID, boolPtr(false))

	// Ordinary create can hold several same-name schedules with different policies.
	h.clock.Set(h.clock.Now().Add(time.Minute))
	archived := mustCreate(t, h, input(boolPtr(true)))
	h.clock.Set(h.clock.Now().Add(time.Minute))
	omitted := mustCreate(t, h, input(nil))
	replace(nil, omitted.ID, nil)
	replace(boolPtr(true), archived.ID, boolPtr(true))
	replace(boolPtr(false), kept.ID, boolPtr(false))
	all, err := h.svc.List()
	if err != nil || len(all) != 3 {
		t.Fatalf("legacy siblings: %+v, %v", all, err)
	}
}

func TestScheduledRunKeepsPausedEditAndHistory(t *testing.T) {
	h := newHarness(t)
	target := newAgentTarget()
	target.Config.ArchiveOnFinish = boolPtr(true)
	cadence := cron("0 5 * * *")
	cadence.Timezone = "America/New_York"
	created := mustCreate(t, h, CreateInput{Cadence: cadence, Target: target, RunOnCreate: boolPtr(true)})
	h.execute = func(_ context.Context, record StoredSchedule, _ RunHandle) (ExecutionResult, error) {
		if _, err := h.svc.Pause(record.ID); err != nil {
			return ExecutionResult{}, err
		}
		edit := cron("0 12 * * *")
		_, err := h.svc.Update(UpdateInput{ID: record.ID, Cadence: &edit,
			NewAgentConfig: &NewAgentConfigPatch{ArchiveOnFinish: boolPtr(false)}})
		return ExecutionResult{Output: stringPtr("fixture receipt")}, err
	}
	h.svc.Tick()
	h.waitIdle(t)
	h.svc.Tick()
	h.waitIdle(t)
	got, err := h.svc.Inspect(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	archive := got.Target.Config.ArchiveOnFinish
	if h.runCount() != 1 || got.Status != "paused" || got.NextRunAt != nil ||
		got.Cadence.Timezone != cadence.Timezone || got.Cadence.Expression != "0 12 * * *" ||
		archive == nil || *archive || len(got.Runs) != 1 || got.Runs[0].Status != "succeeded" ||
		got.Runs[0].Output == nil || *got.Runs[0].Output != "fixture receipt" {
		t.Fatalf("paused in-flight edit lost state: %+v, executions = %d", got, h.runCount())
	}
	resumed, err := h.svc.Resume(created.ID)
	if err != nil || resumed.NextRunAt == nil || *resumed.NextRunAt != "2026-11-02T17:00:00.000Z" ||
		len(resumed.Runs) != 1 || resumed.Runs[0].ID != got.Runs[0].ID {
		t.Fatalf("resume lost edited zone or history: %+v, %v", resumed, err)
	}
}

func TestLimitOnlyEditDoesNotReopenCompletedSchedule(t *testing.T) {
	h := newHarness(t)
	created := mustCreate(t, h, CreateInput{Cadence: every(60_000), MaxRuns: intPtr(1)})
	h.svc.Tick()
	h.waitIdle(t)
	raised, err := h.svc.Update(UpdateInput{ID: created.ID, MaxRuns: Present(intPtr(2))})
	if err != nil || raised.Status != "completed" || raised.NextRunAt != nil || len(raised.Runs) != 1 {
		t.Fatalf("limit-only edit reopened a completed schedule: %+v, %v", raised, err)
	}
	if _, err := h.svc.Resume(created.ID); err == nil {
		t.Fatal("resume reopened a completed schedule")
	}
	h.clock.Set(h.clock.Now().Add(time.Minute))
	h.svc.Tick()
	h.waitIdle(t)
	if h.runCount() != 1 {
		t.Fatalf("cap-only edit caused %d fake executions", h.runCount())
	}
}

func TestCreateOrReplaceKeepsConsumedCapacity(t *testing.T) {
	h := newHarness(t)
	name := "finite"
	target := newAgentTarget()
	input := CreateInput{Name: &name, Prompt: "p", Cadence: every(60_000), Target: target, MaxRuns: intPtr(1)}
	first, err := h.svc.CreateOrReplace(input)
	if err != nil {
		t.Fatal(err)
	}
	disk := h.svc.files
	h.svc.files = rejectTerminalWrite{scheduleStore: disk}
	h.svc.Tick()
	h.waitIdle(t)
	h.svc.files = disk
	h.clock.Set(h.clock.Now().Add(time.Minute))
	target.Config.ArchiveOnFinish = boolPtr(false)
	input.MaxRuns = nil
	replaced, err := h.svc.CreateOrReplace(input)
	if err != nil {
		t.Fatal(err)
	}
	h.svc.Tick()
	h.waitIdle(t)
	if replaced.ID != first.ID || replaced.MaxRuns == nil || *replaced.MaxRuns != 1 || replaced.NextRunAt != nil || len(replaced.Runs) != 1 || replaced.Runs[0].Status != "running" ||
		h.runCount() != 1 {
		t.Fatalf("replacing schedule forgot a durable claim: %+v, executions = %d", replaced, h.runCount())
	}

	input.MaxRuns = intPtr(2)
	raised, err := h.svc.CreateOrReplace(input)
	if err != nil || raised.ID != first.ID || raised.Status != "active" || len(raised.Runs) != 1 {
		t.Fatalf("explicit cap increase lost its existing claim: %+v, %v", raised, err)
	}
	h.svc.Tick()
	h.waitIdle(t)
	h.clock.Set(h.clock.Now().Add(time.Minute))
	h.svc.Tick()
	h.waitIdle(t)
	if h.runCount() != 2 {
		t.Fatalf("raised cap should allow exactly one more dispatch, got %d total", h.runCount())
	}
}

func TestCreateOrReplaceSkipsRecordedSlotAfterClockRollback(t *testing.T) {
	h := newHarness(t)
	name := "nightly"
	input := CreateInput{
		Name: &name, Prompt: "p", Cadence: cron("0 11 * * *"), Target: newAgentTarget(), MaxRuns: intPtr(2),
	}
	first, err := h.svc.CreateOrReplace(input)
	if err != nil {
		t.Fatal(err)
	}
	due := h.clock.Now().Add(time.Hour)
	h.clock.Set(due)
	h.svc.Tick()
	h.waitIdle(t)
	h.clock.Set(due.Add(-5 * time.Minute))
	replaced, err := h.svc.CreateOrReplace(input)
	if err != nil {
		t.Fatal(err)
	}

	h.clock.Set(due)
	h.svc.Tick()
	h.waitIdle(t)
	if h.runCount() != 1 {
		t.Fatalf("retry dispatched the recorded slot again: %d executions", h.runCount())
	}
	tomorrow := due.AddDate(0, 0, 1)
	if replaced.ID != first.ID || replaced.NextRunAt == nil || *replaced.NextRunAt != isoTime(tomorrow) ||
		len(replaced.Runs) != 1 || replaced.Runs[0].Status != "succeeded" {
		t.Fatalf("replacement should retain history and prepare the next fresh slot: %+v", replaced)
	}

	h.clock.Set(tomorrow)
	h.svc.Tick()
	h.waitIdle(t)
	final, err := h.svc.Inspect(first.ID)
	if err != nil || h.runCount() != 2 || final.Status != "completed" || len(final.Runs) != 2 ||
		final.Runs[1].ScheduledFor != isoTime(tomorrow) {
		t.Fatalf("replacement should spend its remaining capacity on the fresh slot: %+v, %v", final, err)
	}
}

func TestCreateOrReplaceSkipsInvalidStatus(t *testing.T) {
	h := newHarness(t)
	name := "same name"
	input := CreateInput{Name: &name, Prompt: "first", Cadence: every(60_000), Target: newAgentTarget()}
	damaged := mustCreate(t, h, input)
	damaged.Status = "unknown"
	if err := h.svc.files.SaveSchedule(*damaged); err != nil {
		t.Fatal(err)
	}
	h.clock.Set(h.clock.Now().Add(time.Minute))
	eligible := mustCreate(t, h, input)
	input.Prompt = "revised"
	got, err := h.svc.CreateOrReplace(input)
	if err != nil || got.ID != eligible.ID || got.Prompt != input.Prompt {
		t.Fatalf("replacement selected the wrong record: %+v, %v", got, err)
	}
	unchanged, err := h.svc.Inspect(damaged.ID)
	if err != nil || unchanged.Status != "unknown" || unchanged.Prompt != "first" {
		t.Fatalf("replacement changed a damaged record: %+v, %v", unchanged, err)
	}
}

func TestCreateOrReplaceKeepsScheduleIneligibleAtExpiry(t *testing.T) {
	for _, tt := range []struct {
		name, expression string
		elapsed          time.Duration
	}{
		{"already expired", "0 11 * * *", time.Minute},
		{"slot at expiry", "1 10 * * *", 0},
		{"slot after expiry", "0 11 * * *", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			name := "expiring"
			expiry := isoTime(h.clock.Now().Add(time.Minute))
			input := CreateInput{Name: &name, Prompt: "p", Cadence: every(60_000),
				Target: newAgentTarget(), ExpiresAt: &expiry}
			first := mustCreate(t, h, input)
			if _, err := h.svc.Pause(first.ID); err != nil {
				t.Fatal(err)
			}
			h.clock.Set(h.clock.Now().Add(tt.elapsed))
			input.Cadence = cron(tt.expression)
			input.ExpiresAt = nil
			for range 2 {
				refreshed, err := h.svc.CreateOrReplace(input)
				if err != nil || refreshed.ID != first.ID || refreshed.Status != "paused" ||
					refreshed.NextRunAt != nil || refreshed.ExpiresAt == nil || *refreshed.ExpiresAt != expiry {
					t.Fatalf("refresh of expired schedule = %+v, %v", refreshed, err)
				}
			}
			h.svc.Tick()
			h.waitIdle(t)
			if h.runCount() != 0 {
				t.Fatalf("expired schedule dispatched %d times", h.runCount())
			}
			renewedExpiry := isoTime(h.clock.Now().Add(2 * time.Hour))
			input.ExpiresAt = &renewedExpiry
			renewed, err := h.svc.CreateOrReplace(input)
			if err != nil || renewed.ID != first.ID || renewed.Status != "active" ||
				renewed.NextRunAt == nil || renewed.ExpiresAt == nil || *renewed.ExpiresAt != renewedExpiry {
				t.Fatalf("explicit renewal = %+v, %v", renewed, err)
			}
		})
	}
}
