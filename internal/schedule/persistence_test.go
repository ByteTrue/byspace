package schedule

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestServiceReadsUTF8BOMScheduleFiles(t *testing.T) {
	home := t.TempDir()
	record := StoredSchedule{
		ID:        "abc12345",
		Prompt:    "check the build",
		Cadence:   Cadence{Type: "every", EveryMs: 60_000},
		Target:    Target{Type: "new-agent", Config: &TargetConfig{Provider: "mock", Cwd: t.TempDir()}},
		Status:    "active",
		CreatedAt: "2026-01-01T00:00:00.000Z",
		UpdatedAt: "2026-01-01T00:00:00.000Z",
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "schedules", record.ID+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append([]byte{0xEF, 0xBB, 0xBF}, raw...), 0o600); err != nil {
		t.Fatal(err)
	}

	svc := NewService(home, Hooks{})
	list, err := svc.List()
	if err != nil || len(list) != 1 || list[0].ID != record.ID || list[0].Prompt != record.Prompt {
		t.Fatalf("list = %+v, %v", list, err)
	}
	inspected, err := svc.Inspect(record.ID)
	if err != nil || inspected == nil || inspected.ID != record.ID || inspected.Runs == nil {
		t.Fatalf("inspect = %+v, %v", inspected, err)
	}
}
