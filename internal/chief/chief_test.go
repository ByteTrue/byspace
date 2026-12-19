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

func TestEnsureWorkspaceKeepsHistoricalExamplesInUserFiles(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	const example = "\r\nOn the old host I ran `bychief gateway` and `bychief memory sync` in ~/.bychief/workspace/.agents.\r\n"
	files := map[string]string{}
	for _, path := range []string{
		"USER.md", "SOUL.md", "HEARTBEAT.md", "memory/MEMORY.md", "memory/wiki/index.md",
		".agents/skills/clawhub/SKILL.md", ".agents/skills/github/SKILL.md", ".agents/skills/skill-creator/SKILL.md",
	} {
		files[path] = readWorkspaceFile(t, ws, path) + example
		writeWorkspaceFile(t, ws, path, files[path])
	}
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	for path, want := range files {
		if readWorkspaceFile(t, ws, path) != want {
			t.Errorf("reopening rewrote a historical example in %s", path)
		}
	}
}

func TestEnsureWorkspaceUpgradesPristineByChiefTemplates(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	// Reconstruct the installed 9df16408 skills with ByChief's absolute paths.
	const clawhub = ".agents/skills/clawhub/SKILL.md"
	const creator = ".agents/skills/skill-creator/SKILL.md"
	original := strings.NewReplacer(
		"BySpace Chief", "ByChief",
		"--workdir .agents", "--workdir ~/.bychief/workspace/.agents",
		"into `.agents/skills/`", "into `~/.bychief/workspace/.agents/skills/`",
		"--path .agents/skills", "--path ~/.bychief/workspace/.agents/skills",
	)
	for _, path := range []string{clawhub, creator} {
		writeWorkspaceFile(t, ws, path, original.Replace(readWorkspaceFile(t, ws, path)))
	}
	writeWorkspaceFile(t, ws, "HEARTBEAT.md", "# Heartbeat Tasks\n\nThis file is checked periodically by your ByChief agent. When `bychief gateway` runs with heartbeat enabled, it periodically checks this file and executes any active tasks below.\n\nAdd tasks below that you want the agent to work on periodically. If this section has no active tasks, the agent will skip the heartbeat check.\n\n## Active Tasks\n\n<!-- Add your periodic tasks below this line -->\n\n## Completed\n\n<!-- Move completed tasks here or delete them -->\n")
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{clawhub, creator, "HEARTBEAT.md"} {
		if strings.Contains(readWorkspaceFile(t, ws, path), "bychief") {
			t.Errorf("obsolete ByChief instructions remain in %s", path)
		}
	}
}

const previousLongTermIndex = "# Long-term Memory\n\nThis index is automatically updated by BySpace Chief. Keep one entry per lasting conclusion. Leave one-time exceptions in the daily notes.\n\n## Facts\n\n## Preferences\n\n## Standing agreements\n\n## Details\n\nLink to [the wiki](wiki/index.md) when a topic needs its own page.\n"

func TestChiefReopensPreviousLongTermIndex(t *testing.T) {
	const index = "memory/MEMORY.md"
	for _, tc := range []struct{ name, content, expected string }{
		{"unchanged", previousLongTermIndex, ""},
		{"Windows", strings.ReplaceAll(previousLongTermIndex, "\n", "\r\n"), ""},
		{"personal", previousLongTermIndex + "\nReview releases on Fridays.\n", "Review releases on Fridays."},
		{"custom text", "My policy: Leave one-time exceptions in the daily notes.", "My policy: Leave one-time exceptions in the daily notes."},
		{"whitespace edit", previousLongTermIndex + " ", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			if err := os.MkdirAll(filepath.Join(ws, "memory"), 0700); err != nil {
				t.Fatal(err)
			}
			writeWorkspaceFile(t, ws, index, tc.content)
			if _, err := EnsureWorkspace(ws); err != nil {
				t.Fatal(err)
			}
			if changed, err := EnsureWorkspace(ws); err != nil || changed {
				t.Fatalf("second initialization: %v %v", changed, err)
			}
			region := readContextRegion(t, ws)
			if readWorkspaceFile(t, ws, index) != tc.content {
				t.Error("changed stored memory during upgrade")
			}
			if tc.expected == "" && strings.Contains(region, "# Long-term Memory") {
				t.Error("empty legacy template became resident")
			}
			if tc.expected != "" && strings.Count(region, tc.expected) != 1 {
				t.Error("missing or duplicated user instructions")
			}
			if tc.name != "custom text" && strings.Contains(region, "Leave one-time exceptions in the daily notes.") {
				t.Error("generated context revives retired Daily guidance")
			}
		})
	}
}

func TestChiefCanUndoDreamImmediatelyAfterUpgrade(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, ws, "memory/MEMORY.md", previousLongTermIndex)
	writeWorkspaceFile(t, ws, "USER.md", "My original preference.\n")
	if _, _, err := CommitMemory(ws, "save prior workspace"); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, ws, "USER.md", "My revised preference.\n")
	sha, changed, err := CommitMemory(ws, "dream: update preference")
	if err != nil || !changed {
		t.Fatalf("save dream: %v %v", changed, err)
	}
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if _, err := RevertDreamCommit(ws, sha); err != nil {
		t.Fatalf("upgrade blocked restore: %v", err)
	}
	if readWorkspaceFile(t, ws, "USER.md") != "My original preference.\n" || readWorkspaceFile(t, ws, "memory/MEMORY.md") != previousLongTermIndex {
		t.Fatal("restoring Dream changed the wrong memory")
	}
}

func TestEnsureWorkspaceUpgradesOnlyBundledSessionHistory(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	const history = ".agents/skills/session-history/SKILL.md"
	const helper = ".agents/skills/session-history/history.mjs"
	const other = ".agents/skills/memory/SKILL.md"
	current := readWorkspaceFile(t, ws, history)
	check := func(t *testing.T, before, want string) {
		t.Helper()
		writeWorkspaceFile(t, ws, history, before)
		writeWorkspaceFile(t, ws, other, before)
		if err := os.Remove(filepath.Join(ws, helper)); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureWorkspace(ws); err != nil {
			t.Fatal(err)
		}
		if readWorkspaceFile(t, ws, history) != want {
			t.Error("unexpected session-history instructions after reopening workspace")
		}
		if readWorkspaceFile(t, ws, other) != before {
			t.Error("changed an unrelated skill")
		}
		if readWorkspaceFile(t, ws, helper) == "" {
			t.Error("missing history helper")
		}
	}
	check(t, "My custom instructions", "My custom instructions")
	t.Run("standing rule guidance", func(t *testing.T) {
		previous := readWorkspaceFile(t, "testdata", "session-history-861bf53d.md")
		check(t, previous, current)
		custom := previous + "\nMy own example.\n"
		check(t, custom, custom)
	})
	for _, version := range []string{"2f10bd79", "679c75ff", "bc346e70", "3ae4b486"} {
		t.Run(version, func(t *testing.T) {
			old := strings.ReplaceAll(readWorkspaceFile(t, "testdata", "session-history-"+version+".md"), "\r\n", "\n")
			check(t, old, current)
			check(t, strings.ReplaceAll(old, "\n", "\r\n"), current)
			check(t, old+" ", old+" ")
		})
	}
}

func TestEnsureWorkspaceUpgradesOnlyBundledCronSkill(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	const path = ".agents/skills/cron/SKILL.md"
	current := readWorkspaceFile(t, ws, path)
	check := func(t *testing.T, before, want string) {
		t.Helper()
		writeWorkspaceFile(t, ws, path, before)
		if _, err := EnsureWorkspace(ws); err != nil {
			t.Fatal(err)
		}
		if got := readWorkspaceFile(t, ws, path); got != want {
			t.Errorf("cron skill after reopen = %q, want %q", got, want)
		}
	}
	for _, fixture := range []string{"cron-90ed5513.md", "cron-66743a62.md", "cron-d13cf825.md"} {
		t.Run(fixture, func(t *testing.T) {
			previous := strings.ReplaceAll(readWorkspaceFile(t, "testdata", fixture), "\r\n", "\n")
			if previous == current {
				t.Fatal("cron fixture matches current bundled skill")
			}
			check(t, previous, current)
			check(t, strings.ReplaceAll(previous, "\n", "\r\n"), current)
			custom := previous + "\nMy own cron rule.\n"
			check(t, custom, custom)
			check(t, previous+" ", previous+" ")
		})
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

func TestEnsureWorkspaceInstallsWeeklyReviewSkill(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	content := readWorkspaceFile(t, ws, ".agents/skills/weekly-review/SKILL.md")
	for _, want := range []string{"memory/handoffs.jsonl", "memory/handoffs/<agentId>.md", "previousSessionFile", "handoffFile", "$BYSPACE_HOME/daemon.log", "agent-credentials"} {
		if !strings.Contains(content, want) {
			t.Fatalf("weekly-review skill missing %q", want)
		}
	}
	// A workspace that already customized the skill must not be overwritten.
	writeWorkspaceFile(t, ws, ".agents/skills/weekly-review/SKILL.md", "My custom review.\n")
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if got := readWorkspaceFile(t, ws, ".agents/skills/weekly-review/SKILL.md"); got != "My custom review.\n" {
		t.Fatalf("custom weekly-review modified: %q", got)
	}
}
