package chief

import (
	"errors"
	"testing"
	"time"
)

func TestParseAtTimeReadsNaiveTimesInTheChiefTimezone(t *testing.T) {
	// 15:00 in Asia/Shanghai is 07:00 UTC, 15:00 in America/New_York is 19:00 UTC.
	for zone, want := range map[string]time.Time{
		"Asia/Shanghai":    time.Date(2026, 5, 1, 7, 0, 0, 0, time.UTC),
		"America/New_York": time.Date(2026, 5, 1, 19, 0, 0, 0, time.UTC),
	} {
		loc := pinnedTo(zone).Location()
		for _, raw := range []string{"2026-05-01 15:00", "2026-05-01 15:00:00", "2026-05-01T15:00", "2026-05-01T15:00:00"} {
			got, err := ParseAtTime(raw, loc)
			if err != nil {
				t.Fatalf("ParseAtTime(%q, %s): %v", raw, zone, err)
			}
			if !got.Equal(want) {
				t.Fatalf("ParseAtTime(%q, %s) = %s, want %s", raw, zone, got, want)
			}
		}
	}
}

func TestResolveCronSessionKey(t *testing.T) {
	tests := []struct {
		name   string
		jobKey string
		cfg    TelegramConfig
		want   string
	}{
		{"explicit wins", "telegram:7:topic:9", TelegramConfig{DefaultSessionKey: "telegram:1", DefaultChatID: 42}, "telegram:7:topic:9"},
		{"trim explicit", " main ", TelegramConfig{}, "main"},
		{"telegram default key", "", TelegramConfig{DefaultSessionKey: "telegram:1"}, "telegram:1"},
		{"telegram default chat", "", TelegramConfig{DefaultChatID: 42}, "telegram:42"},
		{"falls back to main", "", TelegramConfig{}, MainSessionKey},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := ResolveCronSessionKey(test.jobKey, test.cfg); got != test.want {
				t.Fatalf("ResolveCronSessionKey(%q, %+v) = %q, want %q", test.jobKey, test.cfg, got, test.want)
			}
		})
	}
	if MainSessionKey != "main" {
		t.Fatalf("MainSessionKey = %q, want main", MainSessionKey)
	}
}

func TestParseAtTimeKeepsAnExplicitZone(t *testing.T) {
	want := time.Date(2026, 5, 1, 6, 0, 0, 0, time.UTC)
	for _, zone := range []string{"Asia/Shanghai", "America/New_York"} {
		got, err := ParseAtTime("2026-05-01T15:00:00+09:00", pinnedTo(zone).Location())
		if err != nil {
			t.Fatalf("ParseAtTime with Chief zone %s: %v", zone, err)
		}
		if !got.Equal(want) {
			t.Fatalf("ParseAtTime with Chief zone %s = %s, want %s", zone, got, want)
		}
	}
}

func TestCronStoreUpdatePatchesInPlace(t *testing.T) {
	cs, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first := &CronJob{CronExpr: "0 20 * * 0", RunAt: "", Prompt: "old prompt", Description: "old desc", SessionKey: "main", Enabled: true, LastRun: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	second := &CronJob{CronExpr: "0 9 * * *", Prompt: "other", Enabled: true}
	if err := cs.Add(first); err != nil {
		t.Fatal(err)
	}
	if err := cs.Add(second); err != nil {
		t.Fatal(err)
	}
	firstCreatedAt := first.CreatedAt
	firstLastRun := first.LastRun
	runAt := "2026-05-02T11:00:00+08:00"
	prompt := "new prompt"
	desc := "new desc"
	session := "telegram:42"
	mute := true
	updated, ok, err := cs.Update(first.ID, CronJobPatch{
		CronExpr:    ptrString(""),
		RunAt:       &runAt,
		Prompt:      &prompt,
		Description: &desc,
		SessionKey:  &session,
		Mute:        &mute,
	})
	if err != nil || !ok || updated == nil {
		t.Fatalf("Update = (%+v, %v, %v), want found and saved", updated, ok, err)
	}
	if updated.ID != first.ID || updated.CronExpr != "" || updated.RunAt != runAt || updated.Prompt != prompt || updated.Description != desc || updated.SessionKey != session || !updated.Mute {
		t.Fatalf("updated job = %+v", updated)
	}
	if !updated.CreatedAt.Equal(firstCreatedAt) || !updated.LastRun.Equal(firstLastRun) {
		t.Fatalf("Update did not preserve CreatedAt/LastRun: %+v", updated)
	}
	jobs := cs.List()
	if len(jobs) != 2 {
		t.Fatalf("jobs = %d, want 2", len(jobs))
	}
	if jobs[0].ID != first.ID || jobs[0].Prompt != prompt || jobs[1].ID != second.ID || jobs[1].Prompt != "other" || jobs[1].CronExpr != "0 9 * * *" {
		t.Fatalf("persisted jobs = %+v", jobs)
	}
	if _, ok, err := cs.Update("missing", CronJobPatch{Prompt: &prompt}); ok || err != nil {
		t.Fatalf("missing Update = (ok=%v, err=%v), want not found without error", ok, err)
	}
}

func TestCronStoreUpdateClearsFailureAndReenablesFailedOneShotOnScheduleChange(t *testing.T) {
	cs, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	job := &CronJob{RunAt: "2026-05-01T10:00:00+08:00", Prompt: "old", Enabled: true}
	if err := cs.Add(job); err != nil {
		t.Fatal(err)
	}
	cs.MarkRun(job.ID, errors.New("502 bad gateway"), true)
	failed := cs.List()[0]
	if failed.Enabled || failed.LastError == "" {
		t.Fatalf("failed one-shot = %+v, want disabled with error", failed)
	}
	newRunAt := "2026-05-02T10:00:00+08:00"
	updated, ok, err := cs.Update(job.ID, CronJobPatch{RunAt: &newRunAt})
	if err != nil || !ok || updated == nil {
		t.Fatalf("Update = (%+v, %v, %v)", updated, ok, err)
	}
	if !updated.Enabled || updated.LastError != "" || updated.RunAt != newRunAt {
		t.Fatalf("repaired one-shot = %+v, want enabled, cleared error, new time", updated)
	}
	// A failed one-shot whose prompt is edited without fixing its past schedule stays disabled.
	promptOnly := &CronJob{RunAt: "2026-05-01T10:00:00+08:00", Prompt: "old", Enabled: true}
	if err := cs.Add(promptOnly); err != nil {
		t.Fatal(err)
	}
	cs.MarkRun(promptOnly.ID, errors.New("502 bad gateway"), true)
	newPromptOnly := "new prompt only"
	updatedOneShot, _, err := cs.Update(promptOnly.ID, CronJobPatch{Prompt: &newPromptOnly})
	if err != nil || updatedOneShot == nil {
		t.Fatal(err)
	}
	if updatedOneShot.Enabled || updatedOneShot.RunAt != promptOnly.RunAt || updatedOneShot.LastError != "" || updatedOneShot.Prompt != newPromptOnly {
		t.Fatalf("prompt-only edit of failed one-shot = %+v", updatedOneShot)
	}

	// A recurring job that failed, was then deliberately disabled, and finally edited stays off.
	recurring := &CronJob{CronExpr: "0 9 * * *", Prompt: "keep off", Enabled: true}
	if err := cs.Add(recurring); err != nil {
		t.Fatal(err)
	}
	cs.MarkRun(recurring.ID, errors.New("502 bad gateway"), false)
	cs.SetEnabled(recurring.ID, false)
	newPrompt := "edited while off"
	updatedOff, _, err := cs.Update(recurring.ID, CronJobPatch{Prompt: &newPrompt})
	if err != nil {
		t.Fatal(err)
	}
	if updatedOff.Enabled || updatedOff.CronExpr != "0 9 * * *" || updatedOff.Prompt != newPrompt || updatedOff.LastError != "" {
		t.Fatalf("edited disabled recurring job = %+v", updatedOff)
	}
	// Editing only the description preserves the schedule and leaves a deliberately disabled job off.
	newDesc := "just a note"
	updatedDesc, _, err := cs.Update(recurring.ID, CronJobPatch{Description: &newDesc})
	if err != nil {
		t.Fatal(err)
	}
	if updatedDesc.Enabled || updatedDesc.CronExpr != "0 9 * * *" || updatedDesc.Description != newDesc {
		t.Fatalf("description-edited disabled job = %+v", updatedDesc)
	}
}

func ptrString(value string) *string { return &value }
