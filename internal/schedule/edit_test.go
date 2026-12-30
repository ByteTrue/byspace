package schedule

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func editFrom(record *StoredSchedule) *EditPrecondition {
	return &EditPrecondition{HostID: "host", ExpectedRevision: EditRevision("host", record.ID, record.Revision), Allowed: func(Target) bool { return true }}
}

func TestSameTickEditsHaveOneDurableWinner(t *testing.T) {
	h := newHarness(t)
	original, err := h.svc.Create(CreateInput{Prompt: "original", Cadence: every(60000), Target: newAgentTarget(), MaxRuns: intPtr(2), ExpiresAt: stringPtr(isoTime(h.clock.Now().Add(time.Hour)))})
	if err != nil {
		t.Fatal(err)
	}
	h.svc.Tick()
	h.waitIdle(t)
	paused, err := h.svc.Pause(original.ID)
	if err != nil || len(paused.Runs) != 1 {
		t.Fatalf("pause after run: %v %v", paused, err)
	}
	start := make(chan struct{})
	type result struct {
		record *StoredSchedule
		err    error
	}
	done := make(chan result, 2)
	for _, name := range []string{"one", "two"} {
		go func() {
			<-start
			record, err := h.svc.Update(UpdateInput{ID: original.ID, Edit: editFrom(original), Name: Present(&name)})
			done <- result{record, err}
		}()
	}
	close(start)
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, ErrEditConflict) || loser.record != nil {
		t.Fatalf("race results: %+v %+v", winner, loser)
	}
	saved, err := NewService(h.homeDir, Hooks{}).Inspect(original.ID)
	if err != nil || !reflect.DeepEqual(saved, winner.record) || saved.Revision == original.Revision || saved.UpdatedAt != original.UpdatedAt || saved.Name == nil || (*saved.Name != "one" && *saved.Name != "two") {
		t.Fatalf("reopened: %+v, %v", saved, err)
	}
	paused.Name, paused.Revision = saved.Name, saved.Revision
	if !reflect.DeepEqual(paused, saved) || h.runCount() != 1 {
		t.Fatalf("edit changed run state: %+v", saved)
	}
}

func TestNamedRefreshInvalidatesEditor(t *testing.T) {
	h := newHarness(t)
	input := CreateInput{Name: stringPtr("nightly"), Prompt: "before", Cadence: every(60000), Target: newAgentTarget(), MaxRuns: intPtr(2)}
	original, err := h.svc.CreateOrReplace(input)
	if err != nil {
		t.Fatal(err)
	}
	input.Prompt = "new"
	refreshed, err := h.svc.CreateOrReplace(input)
	if err != nil || refreshed.ID != original.ID {
		t.Fatalf("refresh: %+v, %v", refreshed, err)
	}
	for _, tc := range []struct {
		name string
		edit *EditPrecondition
		want error
	}{
		{"stale", editFrom(original), ErrEditConflict},
		{"revoked", &EditPrecondition{ExpectedRevision: editFrom(original).ExpectedRevision, HostID: "host", Allowed: func(Target) bool { return false }}, ErrEditDenied},
		{"other host", &EditPrecondition{ExpectedRevision: editFrom(refreshed).ExpectedRevision, HostID: "another", Allowed: func(Target) bool { return true }}, ErrEditConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.svc.Update(UpdateInput{ID: original.ID, Edit: tc.edit, Prompt: stringPtr("stale"), MaxRuns: Present[int](nil)})
			if !errors.Is(err, tc.want) {
				t.Fatalf("edit: %v, want %v", err, tc.want)
			}
		})
	}
	saved, err := h.svc.Inspect(original.ID)
	if err != nil || !reflect.DeepEqual(saved, refreshed) || h.runCount() != 0 {
		t.Fatalf("after stale edit: %+v, %v", saved, err)
	}
}

func TestRejectedEditCannotRefundAnUnconfirmedClaim(t *testing.T) {
	h := newHarness(t)
	original := mustCreate(t, h, CreateInput{Cadence: every(60000), MaxRuns: intPtr(1), ExpiresAt: stringPtr(isoTime(h.clock.Now().Add(time.Hour)))})
	disk := h.svc.files
	h.svc.files = rejectTerminalWrite{scheduleStore: disk}
	h.svc.Tick()
	h.waitIdle(t)
	h.svc.files = disk
	saved, err := h.svc.Update(UpdateInput{ID: original.ID, Edit: editFrom(original), Prompt: stringPtr("saved")})
	if err != nil || len(saved.Runs) != 1 || saved.Runs[0].Status != "running" || saved.NextRunAt != nil {
		t.Fatalf("missing claim: %+v, %v", saved, err)
	}
	cadence := every(120000)
	_, err = h.svc.Update(UpdateInput{ID: original.ID, Edit: editFrom(original), MaxRuns: Present[int](nil), ExpiresAt: Present[string](nil), Cadence: &cadence})
	if !errors.Is(err, ErrEditConflict) {
		t.Fatal("expected stale edit conflict, got", err)
	}
	h.clock.Set(h.clock.Now().Add(5 * time.Minute))
	h.svc.Tick()
	h.waitIdle(t)
	got, err := h.svc.Inspect(original.ID)
	if err != nil || !reflect.DeepEqual(saved, got) || h.runCount() != 1 {
		t.Fatalf("claim after rejection: %+v, %v, calls: %d", got, err, h.runCount())
	}
}
