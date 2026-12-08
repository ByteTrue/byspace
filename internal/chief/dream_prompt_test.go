package chief

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// promptForOnePendingRecord runs Dream over a journal holding a single checkpoint and returns the
// prompt the agent was given.
func promptForOnePendingRecord(t *testing.T, workspace string) string {
	t.Helper()
	if _, err := EnsureWorkspace(workspace); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendCheckpoint(workspace, "main", "checkpoint", time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	var prompts []string
	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "consolidated", nil
	})
	if _, err := ds.Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prompts) != 1 {
		t.Fatalf("Dream ran the agent %d times, want 1", len(prompts))
	}
	return prompts[0]
}

func writeDreamPromptOverride(t *testing.T, workspace, content string) {
	t.Helper()
	path := DreamPromptOverridePath(workspace)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The workspace prompt override replaces the bundled Dream prompt. The history range is the
// runtime's own and is always appended, so the override cannot hide the records to read.
func TestDreamPromptOverrideReplacesBundledPrompt(t *testing.T) {
	workspace := t.TempDir()
	want := filepath.Join(workspace, "chief", "prompts", "dream.md")
	if got := DreamPromptOverridePath(workspace); got != want {
		t.Fatalf("DreamPromptOverridePath = %q, want %q", got, want)
	}
	writeDreamPromptOverride(t, workspace, "House rules: keep the wiki tiny.\n")

	prompt := promptForOnePendingRecord(t, workspace)
	if !strings.HasPrefix(prompt, "House rules: keep the wiki tiny.") {
		t.Fatalf("override did not replace the bundled prompt:\n%s", prompt)
	}
	if strings.Contains(prompt, "You are running Dream.") {
		t.Fatalf("bundled prompt survived the override:\n%s", prompt)
	}
	if !strings.Contains(prompt, "Read lines 1-1 (inclusive): 1 pending records, with 0 < cursor <= 1.") {
		t.Fatalf("override dropped the history range:\n%s", prompt)
	}
	if strings.Contains(prompt, "Adapted from nanobot") {
		t.Fatalf("adaptation note reached the agent:\n%s", prompt)
	}
}

// A blank override is no override: Dream falls back to the bundled prompt instead of running
// the agent with an empty instruction.
func TestDreamBlankPromptOverrideFallsBackToBundledPrompt(t *testing.T) {
	workspace := t.TempDir()
	writeDreamPromptOverride(t, workspace, "  \n\n")

	prompt := promptForOnePendingRecord(t, workspace)
	if !strings.HasPrefix(prompt, "You are running Dream.") {
		t.Fatalf("blank override did not fall back to the bundled prompt:\n%s", prompt)
	}
}

// An oversized override is capped at 32,000 characters including the visible truncation marker.
func TestDreamPromptOverrideIsCappedAt32000Characters(t *testing.T) {
	workspace := t.TempDir()
	writeDreamPromptOverride(t, workspace, strings.Repeat("a", 40000))

	prompt := promptForOnePendingRecord(t, workspace)
	dream, _, found := strings.Cut(prompt, "\n\n## Conversation History\n")
	if !found {
		t.Fatalf("prompt carries no history range:\n%s", prompt)
	}
	if got := len([]rune(dream)); got != 32000 {
		t.Fatalf("override part is %d characters, want the 32,000 cap", got)
	}
	if !strings.HasPrefix(dream, strings.Repeat("a", 31900)) {
		t.Fatalf("capped override does not start with the override text")
	}
	if !strings.HasSuffix(dream, "\n... (truncated)") {
		t.Fatalf("capped override carries no visible truncation marker: %q", dream[len(dream)-40:])
	}
}
