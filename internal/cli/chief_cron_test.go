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

func TestChiefCronEditUpdatesJobInPlace(t *testing.T) {
	home := t.TempDir()
	store.New(home).SaveDaemonConfig(map[string]any{
		"chief": map[string]any{"timezone": "America/New_York", "timezoneMode": "manual"},
	})
	workspace := filepath.Join(home, store.HomeWorkspaceDirName)
	code, out, stderr := runChiefCLI(t, "cron", "add", "--home", home, "--at", "2026-05-01 10:00", "--prompt", "old prompt", "--desc", "old desc", "--json")
	if code != 0 {
		t.Fatalf("add failed: %s", stderr)
	}
	var created chief.CronJob
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatal(err)
	}
	cs, err := chief.NewCronStore(workspace)
	if err != nil {
		t.Fatal(err)
	}
	cs.MarkRun(created.ID, errors.New("502 bad gateway"), true)

	code, out, stderr = runChiefCLI(t, "cron", "edit", created.ID, "--home", home,
		"--at", "2026-05-02 11:30", "--prompt", "new prompt", "--desc", "new desc", "--session", "telegram:42", "--mute", "--json")
	if code != 0 {
		t.Fatalf("edit failed: %s", stderr)
	}
	var edited chief.CronJob
	if err := json.Unmarshal([]byte(out), &edited); err != nil {
		t.Fatalf("edit JSON: %v\n%s", err, out)
	}
	if edited.ID != created.ID || edited.RunAt != "2026-05-02T11:30:00-04:00" || edited.CronExpr != "" || edited.Prompt != "new prompt" || edited.Description != "new desc" || edited.SessionKey != "telegram:42" || !edited.Mute || !edited.Enabled || edited.LastError != "" {
		t.Fatalf("edited job = %+v", edited)
	}
	if !edited.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("CreatedAt changed: %v -> %v", created.CreatedAt, edited.CreatedAt)
	}

	code, listOut, stderr := runChiefCLI(t, "cron", "list", "--home", home)
	if code != 0 {
		t.Fatalf("list failed: %s", stderr)
	}
	for _, want := range []string{created.ID, "Session: telegram:42", "Desc: new desc", "Prompt: new prompt"} {
		if !strings.Contains(listOut, want) {
			t.Errorf("cron list missing %q:\n%s", want, listOut)
		}
	}
	if strings.Contains(listOut, "old prompt") || strings.Contains(listOut, "old desc") || strings.Contains(listOut, "Error:") {
		t.Errorf("cron list kept stale content:\n%s", listOut)
	}

	// Editing a recurring expression clears the one-shot time and can unmute with --mute=false.
	code, out, stderr = runChiefCLI(t, "cron", "edit", created.ID, "--home", home, "--cron", "0 21 * * 0", "--mute=false", "--json")
	if code != 0 {
		t.Fatalf("edit cron failed: %s", stderr)
	}
	var recurring chief.CronJob
	if err := json.Unmarshal([]byte(out), &recurring); err != nil {
		t.Fatal(err)
	}
	if recurring.CronExpr != "0 21 * * 0" || recurring.RunAt != "" || recurring.Mute || recurring.ID != created.ID {
		t.Fatalf("edited recurring job = %+v", recurring)
	}

	// Switching to a relative one-shot time clears the recurring expression.
	code, out, stderr = runChiefCLI(t, "cron", "edit", created.ID, "--home", home, "--after", "30m", "--json")
	if code != 0 {
		t.Fatalf("edit after failed: %s", stderr)
	}
	var relative chief.CronJob
	if err := json.Unmarshal([]byte(out), &relative); err != nil {
		t.Fatal(err)
	}
	if relative.CronExpr != "" || relative.RunAt == "" || relative.ID != created.ID {
		t.Fatalf("edited relative one-shot job = %+v", relative)
	}
	if parsed, err := time.Parse(time.RFC3339, relative.RunAt); err != nil || !parsed.After(time.Now()) {
		t.Fatalf("edited relative RunAt = %q, want future RFC3339: %v", relative.RunAt, err)
	}
}

func TestChiefCronEditValidationAndHelp(t *testing.T) {
	home := t.TempDir()
	code, out, stderr := runChiefCLI(t, "cron", "add", "--home", home, "--after", "5m", "--prompt", "ping", "--json")
	if code != 0 {
		t.Fatalf("add failed: %s", stderr)
	}
	var job chief.CronJob
	if err := json.Unmarshal([]byte(out), &job); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing id", []string{"cron", "edit", "--home", home, "--prompt", "x"}, "usage: byspace chief cron edit <id>"},
		{"no fields", []string{"cron", "edit", job.ID, "--home", home}, "at least one field"},
		{"invalid cron", []string{"cron", "edit", job.ID, "--home", home, "--cron", "not a cron"}, "invalid --cron"},
		{"cron and at", []string{"cron", "edit", job.ID, "--home", home, "--cron", "0 9 * * *", "--at", "2026-05-01 10:00"}, "cannot combine"},
		{"at and after", []string{"cron", "edit", job.ID, "--home", home, "--at", "2026-05-01 10:00", "--after", "5m"}, "cannot combine"},
		{"invalid after", []string{"cron", "edit", job.ID, "--home", home, "--after", "soon"}, "invalid --after duration"},
		{"empty prompt", []string{"cron", "edit", job.ID, "--home", home, "--prompt", ""}, "--prompt cannot be empty"},
		{"empty session", []string{"cron", "edit", job.ID, "--home", home, "--session", ""}, "--session cannot be empty"},
		{"unknown job", []string{"cron", "edit", "missing", "--home", home, "--prompt", "x"}, "not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, _, errOut := runChiefCLI(t, tc.args...)
			if code == 0 || !strings.Contains(errOut, tc.want) {
				t.Fatalf("exit=%d stderr=%q, want %q", code, errOut, tc.want)
			}
		})
	}

	// Adding or editing an invalid cron expression is rejected without saving.
	code, _, errOut := runChiefCLI(t, "cron", "add", "--home", home, "--cron", "not a cron", "--prompt", "x")
	if code == 0 || !strings.Contains(errOut, "invalid --cron") {
		t.Fatalf("invalid add exit=%d stderr=%q, want invalid --cron", code, errOut)
	}
	code, listBefore, stderr := runChiefCLI(t, "cron", "list", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("list before invalid edit failed: %s", stderr)
	}
	code, _, errOut = runChiefCLI(t, "cron", "edit", job.ID, "--home", home, "--cron", "not a cron")
	if code == 0 || !strings.Contains(errOut, "invalid --cron") {
		t.Fatalf("invalid edit exit=%d stderr=%q, want invalid --cron", code, errOut)
	}
	code, listAfter, stderr := runChiefCLI(t, "cron", "list", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("list after invalid edit failed: %s", stderr)
	}
	if listAfter != listBefore {
		t.Fatalf("rejected edit changed stored jobs:\nbefore=%s\nafter=%s", listBefore, listAfter)
	}

	// Both forms of group-level help are valid commands and print usage instead of failing.
	for _, args := range [][]string{{"cron", "--help"}, {"cron", "-h"}} {
		code, out, errOut := runChiefCLI(t, args...)
		if code != 0 {
			t.Fatalf("%v exit=%d stderr=%s", args, code, errOut)
		}
		if !strings.Contains(out, "cron edit") || !strings.Contains(out, "chief cron") {
			t.Fatalf("%v help missing cron edit/usage:\n%s", args, out)
		}
	}
}
