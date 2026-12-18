package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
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

func TestChiefCronAddDefaultsToMainAndExposesSession(t *testing.T) {
	home := t.TempDir()
	var stdout bytes.Buffer
	if err := runChiefCronCmd([]string{"add", "--home", home, "--after", "1m", "--prompt", "drink water", "--json"}, &stdout); err != nil {
		t.Fatal(err)
	}
	var job chief.CronJob
	if err := json.Unmarshal(stdout.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	if job.SessionKey != "main" {
		t.Fatalf("default SessionKey = %q, want main", job.SessionKey)
	}

	stdout.Reset()
	if err := runChiefCronCmd([]string{"add", "--home", home, "--session", "telegram:42:topic:7", "--after", "1m", "--prompt", "side", "--json"}, &stdout); err != nil {
		t.Fatal(err)
	}
	var explicit chief.CronJob
	if err := json.Unmarshal(stdout.Bytes(), &explicit); err != nil {
		t.Fatal(err)
	}
	if explicit.SessionKey != "telegram:42:topic:7" {
		t.Fatalf("explicit SessionKey = %q, want telegram:42:topic:7", explicit.SessionKey)
	}

	stdout.Reset()
	if err := runChiefCronCmd([]string{"list", "--home", home}, &stdout); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "Session: main") {
		t.Fatalf("cron list did not show session: %s", stdout.String())
	}

	stdout.Reset()
	if err := runChiefCronCmd([]string{"add", "--help"}, &stdout); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "--session") || !strings.Contains(stdout.String(), "default session: main") {
		t.Fatalf("cron help missing session/default: %s", stdout.String())
	}
}

func TestChiefCronListShowsFailureAndTelegramDefault(t *testing.T) {
	home := t.TempDir()
	store.New(home).SaveDaemonConfig(map[string]any{
		"chief": map[string]any{"telegram": map[string]any{"defaultChatId": 42}},
	})
	cs, err := chief.NewCronStore(filepath.Join(home, store.HomeWorkspaceDirName))
	if err != nil {
		t.Fatal(err)
	}
	failed := &chief.CronJob{ID: "job-failed", RunAt: time.Now().Add(time.Hour).Format(time.RFC3339), Prompt: "Check deploy", Enabled: true}
	if err := cs.Add(failed); err != nil {
		t.Fatal(err)
	}
	cs.MarkRun(failed.ID, errors.New("target session not found"), true)
	legacy := &chief.CronJob{ID: "job-legacy", CronExpr: "0 9 * * *", Prompt: "Morning", Enabled: true}
	if err := cs.Add(legacy); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	if err := runChiefCronCmd([]string{"list", "--home", home}, &stdout); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Error: target session not found", "Session: telegram:42"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("cron list missing %q:\n%s", want, stdout.String())
		}
	}

	var added bytes.Buffer
	if err := runChiefCronCmd([]string{"add", "--home", home, "--after", "1m", "--prompt", "new reminder", "--json"}, &added); err != nil {
		t.Fatal(err)
	}
	var job chief.CronJob
	if err := json.Unmarshal(added.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	if job.SessionKey != "main" {
		t.Fatalf("new job with a Telegram default SessionKey = %q, want main", job.SessionKey)
	}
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
