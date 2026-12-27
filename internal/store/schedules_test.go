package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func scheduleRecord(id, createdAt string) StoredSchedule {
	return StoredSchedule{
		ID:        id,
		Prompt:    "check " + id,
		Cadence:   Cadence{Type: "every", EveryMs: 60_000},
		Target:    Target{Type: "new-agent", Config: &TargetConfig{Provider: "mock", Cwd: "/tmp/project"}},
		Status:    "active",
		CreatedAt: createdAt,
		UpdatedAt: createdAt,
	}
}

func TestStoreScheduleDomainRoundTripAndFailurePaths(t *testing.T) {
	home := t.TempDir()
	st := New(home)

	older := scheduleRecord("aaaa1111", "2026-01-01T00:00:00.000Z")
	newer := scheduleRecord("bbbb2222", "2026-01-02T00:00:00.000Z")
	if err := st.SaveSchedule(newer); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSchedule(older); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListSchedules()
	if err != nil || len(list) != 2 || list[0].ID != older.ID || list[1].ID != newer.ID {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if list[0].Runs == nil {
		t.Fatal("nil runs were not normalized to an empty list")
	}
	got, err := st.GetSchedule(older.ID)
	if err != nil || got == nil || got.Prompt != older.Prompt {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if missing, err := st.GetSchedule("missing"); err != nil || missing != nil {
		t.Fatalf("missing = %+v, %v", missing, err)
	}
	if invalid, err := st.GetSchedule("../escape"); err != nil || invalid != nil {
		t.Fatalf("invalid id = %+v, %v", invalid, err)
	}

	if err := st.SaveSchedule(StoredSchedule{ID: "../escape"}); err == nil {
		t.Fatal("saving a path-traversal id succeeded")
	}
	blocked := scheduleRecord("cccc3333", "2026-01-03T00:00:00.000Z")
	if err := os.MkdirAll(filepath.Join(home, "schedules", blocked.ID+".json", "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSchedule(blocked); err == nil {
		t.Fatal("saving over a directory succeeded")
	}
	if _, err := st.GetSchedule(blocked.ID); err == nil {
		t.Fatal("reading a directory as a schedule succeeded")
	}

	if err := os.WriteFile(filepath.Join(home, "schedules", "broken.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSchedule(older.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSchedule(older.ID); err != nil {
		t.Fatalf("deleting a missing schedule: %v", err)
	}
	if err := st.DeleteSchedule("../escape"); err != nil {
		t.Fatalf("deleting an invalid id: %v", err)
	}
}

func TestScheduleStoreConcurrentAccessStaysReadable(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	const writers = 12
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := range writers {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			id := "sched" + string(rune('a'+index))
			rec := scheduleRecord(id, "2026-01-01T00:00:00.000Z")
			if err := st.SaveSchedule(rec); err != nil {
				errs <- err
				return
			}
			if _, err := st.GetSchedule(id); err != nil {
				errs <- err
			}
			if _, err := st.ListSchedules(); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	list, err := st.ListSchedules()
	if err != nil || len(list) != writers {
		t.Fatalf("list after concurrent writes = %d, %v", len(list), err)
	}
	entries, err := os.ReadDir(filepath.Join(home, "schedules"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(home, "schedules", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(string(raw), "\n") || !json.Valid(raw) {
			t.Fatalf("schedule %s is not valid JSON: %q", entry.Name(), raw)
		}
	}
}
