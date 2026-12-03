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
	})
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
