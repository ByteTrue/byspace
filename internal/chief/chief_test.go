package chief

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEnsureWorkspaceAndCheckpointJournal(t *testing.T) {
	tmpDir := t.TempDir()
	if _, err := EnsureWorkspace(tmpDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}
	for _, rel := range []string{"AGENTS.md", "SOUL.md", "USER.md", "HEARTBEAT.md", "memory/MEMORY.md", "memory/wiki/index.md", ".agents/skills/cron/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(tmpDir, rel)); err != nil {
			t.Fatalf("expected %s to exist: %v", rel, err)
		}
	}
	agentsRaw, err := os.ReadFile(filepath.Join(tmpDir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agentsRaw), "<!-- BYCHIEF:CONTEXT:START -->") {
		t.Fatalf("expected AGENTS.md to contain synced BYCHIEF context")
	}

	cursor, err := AppendCheckpoint(tmpDir, "main", "Remember my favorite editor is Neovim", time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := ReadJournal(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Cursor != 1 || cursor != 1 {
		t.Fatalf("expected 1 checkpoint with cursor 1, got %d entries / cursor %d / returned %d", len(entries), entries[0].Cursor, cursor)
	}
}

func TestEnsureWorkspaceUsesBySpaceCommandsAndPaths(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}

	for _, rel := range []string{
		"HEARTBEAT.md",
		"USER.md",
		".agents/skills/clawhub/SKILL.md",
		".agents/skills/skill-creator/SKILL.md",
	} {
		raw, err := os.ReadFile(filepath.Join(workspaceDir, rel))
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, obsolete := range []string{"bychief gateway", "bychief memory sync", "~/.bychief"} {
			if strings.Contains(text, obsolete) {
				t.Errorf("%s still contains obsolete command or path %q", rel, obsolete)
			}
		}
	}

	agentsRaw, err := os.ReadFile(filepath.Join(workspaceDir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agentsRaw), "byspace chief memory sync") {
		t.Fatal("the context region does not tell the agent how to sync memory through BySpace")
	}
}

func TestEnsureWorkspaceRepairsObsoleteCommandsWithoutOverwritingCustomization(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatal(err)
	}

	userPath := filepath.Join(workspaceDir, "USER.md")
	customized := "# Custom profile\n\nKeep this paragraph. Run `bychief memory sync` after edits.\n"
	if err := os.WriteFile(userPath, []byte(customized), 0o644); err != nil {
		t.Fatal(err)
	}
	clawhubPath := filepath.Join(workspaceDir, ".agents", "skills", "clawhub", "SKILL.md")
	if err := os.WriteFile(clawhubPath, []byte("install --workdir ~/.bychief/workspace/.agents\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatal(err)
	}
	userRaw, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(userRaw), "Keep this paragraph") {
		t.Fatal("EnsureWorkspace overwrote user customization")
	}
	if strings.Contains(string(userRaw), "bychief memory sync") || !strings.Contains(string(userRaw), "byspace chief memory sync") {
		t.Fatalf("EnsureWorkspace did not repair the memory command: %s", userRaw)
	}
	clawhubRaw, err := os.ReadFile(clawhubPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(clawhubRaw), "~/.bychief") || !strings.Contains(string(clawhubRaw), "--workdir .agents") {
		t.Fatalf("EnsureWorkspace did not repair the skill path: %s", clawhubRaw)
	}
}

func TestCronStoreLifecycle(t *testing.T) {
	tmpDir := t.TempDir()
	cs, err := NewCronStore(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.Add(&CronJob{CronExpr: "0 9 * * *", Prompt: "Good morning", Description: "Morning check", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	jobs := cs.List()
	if len(jobs) != 1 {
		t.Fatalf("expected 1 cron job, got %d", len(jobs))
	}
	id := jobs[0].ID
	if !cs.SetMute(id, true) {
		t.Fatal("SetMute failed")
	}
	if !cs.SetEnabled(id, false) {
		t.Fatal("SetEnabled failed")
	}
	if !cs.Delete(id) {
		t.Fatal("Delete failed")
	}
	if len(cs.List()) != 0 {
		t.Fatal("expected empty cron list after delete")
	}
}

func TestHeartbeatHasActiveTasks(t *testing.T) {
	raw := "# Heartbeat\n\n## Active Tasks\n<!-- comment -->\n\n## Completed\n- done\n"
	has, _ := HeartbeatHasActiveTasks(raw)
	if has {
		t.Fatal("expected no active tasks when section only has comments")
	}
	rawWithTask := "# Heartbeat\n\n## Active Tasks\n- Check PRs\n\n## Completed\n"
	has2, tasks := HeartbeatHasActiveTasks(rawWithTask)
	if !has2 || !strings.Contains(tasks, "Check PRs") {
		t.Fatalf("expected active task, got has=%v tasks=%q", has2, tasks)
	}
}
