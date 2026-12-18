package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestChiefCronCancellationSurvivesRestart(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, store.HomeWorkspaceDirName)
	const session = "telegram:42:topic:7"
	synctest.Test(t, func(t *testing.T) {
		cron := func(action string, args ...string) string {
			t.Helper()
			code, out, stderr := runChiefCLI(t, append([]string{"cron", action, "--home", home}, args...)...)
			if code != 0 {
				t.Fatalf("chief cron %s %v: %s", action, args, stderr)
			}
			return out
		}
		var first chief.CronJob
		out := cron("add", "--session", "telegram:42:topic:9", "--after", "1m", "--prompt", "Call the venue", "--json")
		if err := json.Unmarshal([]byte(out), &first); err != nil {
			t.Fatal(err)
		}
		cron("add", "--session", session, "--after", "2m", "--desc", "Reception", "--prompt", "Send the invitations")
		if _, err := chief.AppendCheckpoint(workspace, session, "Scheduled reminders: call the venue and send the invitations.", time.Now()); err != nil {
			t.Fatal(err)
		}

		deliveries := make(chan chief.CronJob, 8)
		start := func() *chief.CronScheduler {
			t.Helper()
			jobs, err := chief.NewCronStore(workspace)
			if err != nil {
				t.Fatal(err)
			}
			scheduler := chief.NewCronScheduler(jobs, func(job *chief.CronJob) error {
				deliveries <- *job
				return nil
			}, time.UTC)
			scheduler.Start()
			t.Cleanup(scheduler.Stop)
			return scheduler
		}
		scheduler := start()
		cron("delete", first.ID)
		scheduler.Stop()

		scheduler = start()
		time.Sleep(90 * time.Second)
		synctest.Wait()
		if len(deliveries) != 0 {
			t.Fatalf("delivery before the active reminder was due: %+v", <-deliveries)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		scheduler.Stop()
		if len(deliveries) != 1 {
			t.Fatalf("got %d deliveries, want exactly one", len(deliveries))
		}
		if got := <-deliveries; got.SessionKey != session || got.Description != "Reception" || got.Prompt != "Send the invitations" || got.Mute {
			t.Fatalf("unexpected reminder: %+v", got)
		}

		start()
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(deliveries) != 0 {
			t.Fatalf("reminder replayed on restart: %+v", <-deliveries)
		}
	})
}

func TestChiefCronAddReadsOneShotTimeInTheChiefTimezone(t *testing.T) {
	homeDir := t.TempDir()
	store.New(homeDir).SaveDaemonConfig(map[string]any{
		"chief": map[string]any{"timezone": "America/New_York", "timezoneMode": "manual"},
	})

	var stdout bytes.Buffer
	if err := runChiefCronCmd([]string{"add", "--home", homeDir, "--at", "2026-05-01 15:00", "--prompt", "stand up"}, &stdout); err != nil {
		t.Fatal(err)
	}

	cronStore, err := chief.NewCronStore(filepath.Join(homeDir, store.HomeWorkspaceDirName))
	if err != nil {
		t.Fatal(err)
	}
	jobs := cronStore.List()
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(jobs))
	}
	// 15:00 in America/New_York on May 1 is EDT.
	if jobs[0].RunAt != "2026-05-01T15:00:00-04:00" {
		t.Fatalf("runAt = %q, want 2026-05-01T15:00:00-04:00", jobs[0].RunAt)
	}
}
