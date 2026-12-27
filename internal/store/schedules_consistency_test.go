package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveScheduleRefusesToOverwriteDamagedOrMismatchedRecord(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	path := filepath.Join(home, "schedules", "abcd1234.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, original := range []string{"{", `{"id":"other"}`} {
		if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveSchedule(scheduleRecord("abcd1234", "2026-01-01T00:00:00Z")); err == nil {
			t.Fatalf("SaveSchedule overwrote damaged record %q", original)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != original {
			t.Fatalf("damaged record changed: %q -> %q", original, after)
		}
		got, err := st.GetSchedule("abcd1234")
		if err == nil || got != nil {
			t.Fatalf("GetSchedule on %q = %+v, %v; want error", original, got, err)
		}
		list, err := st.ListSchedules()
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 0 {
			t.Fatalf("ListSchedules admitted damaged record %q: %+v", original, list)
		}
	}
}

func TestListSchedulesSkipsMismatchedIDWithoutBlockingHealthyRecords(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	good := scheduleRecord("aaaa1111", "2026-01-01T00:00:00Z")
	if err := st.SaveSchedule(good); err != nil {
		t.Fatal(err)
	}
	mismatched := filepath.Join(home, "schedules", "bbbb2222.json")
	if err := os.WriteFile(mismatched, []byte(`{"id":"cccc3333","prompt":"wrong"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListSchedules()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != good.ID {
		t.Fatalf("list = %+v, want only %q", list, good.ID)
	}
	got, err := st.GetSchedule("bbbb2222")
	if err == nil || got != nil {
		t.Fatalf("mismatched record = %+v, %v; want error", got, err)
	}
}

func TestSaveScheduleAcceptsBOMAndRoundTrips(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	record := scheduleRecord("abcd1234", "2026-01-01T00:00:00Z")
	if err := st.SaveSchedule(record); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "schedules", record.ID+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append([]byte{0xEF, 0xBB, 0xBF}, raw...), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.GetSchedule(record.ID)
	if err != nil || loaded == nil || loaded.ID != record.ID || !strings.Contains(loaded.Prompt, record.ID) {
		t.Fatalf("GetSchedule BOM = %+v, %v", loaded, err)
	}
	if err := st.SaveSchedule(record); err != nil {
		t.Fatalf("saving a readable BOM record failed: %v", err)
	}
}
