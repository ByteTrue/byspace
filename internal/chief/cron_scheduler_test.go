package chief

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestCronSchedulerDoesNotOverlapRecurringJob(t *testing.T) {
	store, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	job := &CronJob{ID: "recurring", CronExpr: "* * * * *", Prompt: "run", Enabled: true}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var runs atomic.Int32
	scheduler := NewCronScheduler(store, func(*CronJob) error {
		runs.Add(1)
		started <- struct{}{}
		<-release
		return nil
	}, time.UTC)
	firstDone := make(chan struct{})
	go func() {
		scheduler.fire(job, false)
		close(firstDone)
	}()
	<-started
	secondDone := make(chan struct{})
	go func() {
		scheduler.fire(job, false)
		close(secondDone)
	}()
	select {
	case <-secondDone:
	case <-time.After(time.Second):
		t.Fatal("overlapping fire did not return")
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("runner calls = %d, want 1 while the first run is active", got)
	}
	close(release)
	<-firstDone
}

func TestCronOneShotFailureIsRecordedAndDisabled(t *testing.T) {
	store, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	job := &CronJob{ID: "once", RunAt: time.Now().Add(-time.Minute).Format(time.RFC3339), Prompt: "run", Enabled: true}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	store.MarkRun(job.ID, errors.New("provider failed"), true)
	jobs := store.List()
	if len(jobs) != 1 {
		t.Fatalf("failed one-shot jobs = %d, want the failed job retained", len(jobs))
	}
	if jobs[0].Enabled {
		t.Fatal("failed one-shot remained enabled and will be retried by every reload")
	}
	if jobs[0].LastError != "provider failed" {
		t.Fatalf("last error = %q", jobs[0].LastError)
	}
}

func TestRecurringJobFiresInTheChiefTimezone(t *testing.T) {
	scheduler := newSchedulerWithJob(t, "0 9 * * *", pinnedTo("America/New_York"))

	engineZone := scheduler.cronEngine.Location()
	if engineZone.String() != "America/New_York" {
		t.Fatalf("engine zone = %q, want America/New_York", engineZone)
	}
	entries := scheduler.cronEngine.Entries()
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	// The engine evaluates a naive expression in its own zone, so 09:00 New York is 14:00 UTC in January.
	reference := time.Date(2026, 1, 1, 12, 30, 0, 0, time.UTC)
	want := time.Date(2026, 1, 1, 14, 0, 0, 0, time.UTC)
	if got := entries[0].Schedule.Next(reference.In(engineZone)); !got.Equal(want) {
		t.Fatalf("next fire = %s, want %s", got, want)
	}
}

func TestRecurringJobKeepsAnExplicitZone(t *testing.T) {
	scheduler := newSchedulerWithJob(t, "CRON_TZ=Asia/Tokyo 0 9 * * *", pinnedTo("America/New_York"))

	entries := scheduler.cronEngine.Entries()
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	// 09:00 in Asia/Tokyo is 00:00 UTC.
	reference := time.Date(2025, 12, 31, 23, 30, 0, 0, time.UTC)
	want := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := entries[0].Schedule.Next(reference); !got.Equal(want) {
		t.Fatalf("next fire = %s, want %s", got, want)
	}
}

func newSchedulerWithJob(t *testing.T, cronExpr string, cfg Config) *CronScheduler {
	t.Helper()
	store, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	job := &CronJob{ID: "morning", CronExpr: cronExpr, Prompt: "run", Enabled: true}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	scheduler := NewCronScheduler(store, func(*CronJob) error { return nil }, cfg.Location())
	scheduler.Reload()
	return scheduler
}
