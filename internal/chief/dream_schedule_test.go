package chief

import (
	"testing"
	"time"
)

func dreamTestLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skipf("time zone %s unavailable: %v", name, err)
	}
	return loc
}

// Without a cron expression Dream fires one interval after the last tick.
func TestDreamNextRunWithoutCronUsesTheInterval(t *testing.T) {
	now := time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC)
	ds := NewDreamScheduler(t.TempDir(), DreamConfig{Enabled: true, IntervalHours: 2}, time.UTC, nil)
	if got := ds.nextRun(now); !got.Equal(now.Add(2 * time.Hour)) {
		t.Fatalf("next run = %s, want %s", got, now.Add(2*time.Hour))
	}
}

// A cron expression is evaluated on the Chief timezone's wall clock: 03:00 in Shanghai is 19:00
// UTC the day before, not 03:00 UTC.
func TestDreamNextRunEvaluatesCronInTheChiefTimezone(t *testing.T) {
	loc := dreamTestLocation(t, "Asia/Shanghai")
	now := time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC) // 22:00 in Shanghai
	ds := NewDreamScheduler(t.TempDir(), DreamConfig{Enabled: true, IntervalHours: 2, Cron: "0 3 * * *"}, loc, nil)
	next := ds.nextRun(now)
	if got := next.In(loc).Format("2006-01-02 15:04 -0700"); got != "2026-12-09 03:00 +0800" {
		t.Fatalf("next run = %s, want 2026-12-09 03:00 +0800", got)
	}
}

// A cron expression that does not parse must not stop Dream: it falls back to the interval.
func TestDreamNextRunFallsBackToTheIntervalWhenCronDoesNotParse(t *testing.T) {
	now := time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC)
	ds := NewDreamScheduler(t.TempDir(), DreamConfig{Enabled: true, IntervalHours: 2, Cron: "not a cron"}, time.UTC, nil)
	if got := ds.nextRun(now); !got.Equal(now.Add(2 * time.Hour)) {
		t.Fatalf("next run = %s, want %s", got, now.Add(2*time.Hour))
	}
}

// The loop runs Dream when its timer elapses and stops when asked. The clock and the timer are
// injected, so the test never sleeps.
func TestDreamLoopRunsWhenTheTimerElapses(t *testing.T) {
	workspace := t.TempDir()
	if _, err := EnsureWorkspace(workspace); err != nil {
		t.Fatalf("ensure workspace: %v", err)
	}
	if _, err := AppendCheckpoint(workspace, "s1", "checkpoint", time.Now()); err != nil {
		t.Fatalf("append checkpoint: %v", err)
	}

	fired := make(chan struct{}, 1)
	ds := NewDreamScheduler(workspace, DreamConfig{Enabled: true, IntervalHours: 2}, time.UTC, func(string) (string, error) {
		fired <- struct{}{}
		return "consolidated", nil
	})
	now := time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC)
	ds.now = func() time.Time { return now }
	ticks := make(chan time.Time)
	ds.after = func(time.Duration) <-chan time.Time { return ticks }

	ds.Start()
	defer ds.Stop()
	ticks <- now
	select {
	case <-fired:
	case <-time.After(5 * time.Second):
		t.Fatal("Dream did not run when its timer elapsed")
	}
}

// A disabled scheduler never waits on a timer and stops immediately.
func TestDreamDisabledSchedulerStopsImmediately(t *testing.T) {
	ds := NewDreamScheduler(t.TempDir(), DreamConfig{Enabled: false, IntervalHours: 2}, time.UTC, func(string) (string, error) {
		t.Error("disabled Dream ran the agent")
		return "", nil
	})
	ds.now = func() time.Time { return time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC) }
	ds.after = func(time.Duration) <-chan time.Time {
		t.Error("disabled Dream armed a timer")
		return make(chan time.Time)
	}
	ds.Start()
	ds.Stop()
}
