package pi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadTimelineFromJSONLUsesActivePiBranch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := []string{
		`{"type":"session","version":3,"id":"session","cwd":"/repo"}`,
		`{"type":"message","id":"root","parentId":null,"timestamp":"2026-11-01T10:00:00Z","message":{"role":"user","content":"shared prompt"}}`,
		`{"type":"message","id":"old-branch","parentId":"root","timestamp":"2026-11-01T10:00:01Z","message":{"role":"user","content":"abandoned prompt"}}`,
		`{"type":"message","id":"active-branch","parentId":"root","timestamp":"2026-11-01T10:00:02Z","message":{"role":"user","content":"active prompt"}}`,
		`{"type":"message","id":"active-answer","parentId":"active-branch","timestamp":"2026-11-01T10:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"active answer"}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := LoadTimelineFromJSONL(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("timeline has %d entries, want shared prompt plus active turn: %+v", len(entries), entries)
	}
	if entries[0].Item.Text != "shared prompt" || entries[1].Item.Text != "active prompt" || entries[2].Item.Text != "active answer" {
		t.Fatalf("timeline included an abandoned branch or lost active history: %+v", entries)
	}
}

func TestParseSessionFileUsesActivePiBranch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := []string{
		`{"type":"session","version":3,"id":"session","cwd":"/repo","timestamp":"2026-11-01T09:59:00Z"}`,
		`{"type":"session_info","name":"Explicit session title"}`,
		`{"type":"message","id":"root","parentId":null,"timestamp":"2026-11-01T10:00:00Z","message":{"role":"user","content":"shared prompt"}}`,
		`{"type":"message","id":"old-branch","parentId":"root","timestamp":"2026-11-01T10:00:04Z","message":{"role":"user","content":"abandoned prompt"}}`,
		`{"type":"message","id":"active-branch","parentId":"root","timestamp":"2026-11-01T10:00:02Z","message":{"role":"user","content":"active prompt"}}`,
		`{"type":"message","id":"active-answer","parentId":"active-branch","timestamp":"2026-11-01T10:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"active answer"}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	session, err := ParseSessionFile(path, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if session == nil || session.Title == nil || *session.Title != "Explicit session title" || session.MessageCount != 3 || session.FirstPromptPreview == nil || session.LastPromptPreview == nil {
		t.Fatalf("session summary = %+v", session)
	}
	if *session.FirstPromptPreview != "shared prompt" || *session.LastPromptPreview != "active prompt" {
		t.Fatalf("prompt previews include an abandoned branch: %+v", session)
	}
	if session.LastActivityAt != "2026-11-01T10:00:03Z" {
		t.Fatalf("last activity = %q, want active-branch timestamp", session.LastActivityAt)
	}
}

func TestLoadTimelineFromJSONLFallsBackToLinearLegacyTranscript(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.jsonl")
	rows := []string{
		`{"type":"session","id":"session","cwd":"/repo"}`,
		`{"type":"message","timestamp":"2026-11-01T10:00:00Z","message":{"role":"user","content":"first"}}`,
		`{"type":"message","timestamp":"2026-11-01T10:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"second"}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := LoadTimelineFromJSONL(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("legacy transcript has %d entries, want 2: %+v", len(entries), entries)
	}
}
