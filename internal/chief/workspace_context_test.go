package chief

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	startMarker = "<!-- BYCHIEF:CONTEXT:START -->"
	endMarker   = "<!-- BYCHIEF:CONTEXT:END -->"
)

// readContextRegion returns the text between the region markers in the workspace's AGENTS.md.
func readContextRegion(t *testing.T, workspaceDir string) string {
	t.Helper()
	agents := readWorkspaceFile(t, workspaceDir, "AGENTS.md")
	start := strings.Index(agents, startMarker)
	end := strings.Index(agents, endMarker)
	if start < 0 || end < start {
		t.Fatalf("AGENTS.md has no context region:\n%s", agents)
	}
	return agents[start:end]
}

func TestNewChiefWorkspaceUsesOnlyResidentProfiles(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if changed, err := EnsureWorkspace(ws); err != nil || changed {
		t.Fatalf("reopening changed context: %v, %v", changed, err)
	}
	region := readContextRegion(t, ws)
	for _, name := range []string{"IDENTITY.md", "PROACTIVITY.md", "TOOLS.md"} {
		if _, err := os.Lstat(filepath.Join(ws, name)); !os.IsNotExist(err) {
			t.Errorf("unexpected legacy profile %s: %v", name, err)
		}
		if strings.Contains(region, name) {
			t.Errorf("fresh context directs Chief to %s", name)
		}
	}
}

func TestChiefSkipsPristineLegacyProfilesAcrossLineEndings(t *testing.T) {
	ws := t.TempDir()
	profiles := []string{"IDENTITY.md", "PROACTIVITY.md", "TOOLS.md"}
	for _, name := range profiles {
		body := strings.ReplaceAll(MustReadEmbeddedTemplate(name), "\n", "\r\n")
		writeWorkspaceFile(t, ws, name, body)
	}
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	region := readContextRegion(t, ws)
	for _, name := range profiles {
		if strings.Contains(region, name) {
			t.Errorf("unused %s appears in context", name)
		}
	}
}

func TestChiefWorkspaceRoutesNewMemoriesConsistently(t *testing.T) {
	ws := t.TempDir()
	dream := promptForOnePendingRecord(t, ws)
	for source, instructions := range map[string]string{
		"Chief":  readContextRegion(t, ws),
		"Dream":  dream,
		"memory": readWorkspaceFile(t, ws, ".agents/skills/memory/SKILL.md"),
	} {
		for path, topic := range map[string]string{"SOUL.md": "name", "USER.md": "quiet hours", "memory/wiki/": "tool", "memory/MEMORY.md": "agreements"} {
			found := false
			for _, line := range strings.Split(instructions, "\n") {
				if strings.Contains(line, path) && strings.Contains(line, topic) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s does not associate %s with %s", source, topic, path)
			}
		}
		if strings.Contains(instructions, "memory/daily/") {
			t.Errorf("%s still directs readers to daily notes", source)
		}
	}
}

func TestChiefUpgradesOnlyPristineMemorySkill(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	const path = ".agents/skills/memory/SKILL.md"
	current := readWorkspaceFile(t, ws, path)
	old := strings.ReplaceAll(readWorkspaceFile(t, "testdata", "memory-861bf53d.md"), "\r\n", "\n")
	custom := old + "\nUse my project index. Run `bychief memory sync` after edits.\n"
	for _, tc := range []struct{ before, want string }{
		{old, current},
		{strings.ReplaceAll(old, "\n", "\r\n"), current},
		{old + " ", old + " "},
		{custom, custom},
	} {
		writeWorkspaceFile(t, ws, path, tc.before)
		if _, err := EnsureWorkspace(ws); err != nil {
			t.Fatal(err)
		}
		if readWorkspaceFile(t, ws, path) != tc.want {
			t.Errorf("unexpected memory skill after reopening (pristine: %v)", tc.want == current)
		}
	}
}

func TestChiefKeepsLegacyProfileCorrectionsInPlace(t *testing.T) {
	ws := t.TempDir()
	const handwritten = "I used `bychief memory sync` on the previous host.\r\n\r\n"
	writeWorkspaceFile(t, ws, "AGENTS.md", handwritten)
	writeWorkspaceFile(t, ws, "IDENTITY.md", "My name is Kite.")
	writeWorkspaceFile(t, ws, "PROACTIVITY.md", "Quiet before noon.")
	writeWorkspaceFile(t, ws, "TOOLS.md", "Use port 8102.")
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, ws, "PROACTIVITY.md", "Quiet before ten.")
	if _, err := SyncWorkspaceContext(ws); err != nil {
		t.Fatal(err)
	}
	if changed, err := EnsureWorkspace(ws); err != nil || changed {
		t.Fatalf("reopening after correction: changed=%v err=%v", changed, err)
	}
	if !strings.HasPrefix(readWorkspaceFile(t, ws, "AGENTS.md"), handwritten) {
		t.Error("bootstrap rewrote the user's instructions")
	}
	region := readContextRegion(t, ws)
	if strings.Contains(region, "Quiet before noon.") || strings.Count(region, "Quiet before ten.") != 1 {
		t.Error("contact correction did not replace the earlier preference")
	}
	if !strings.Contains(region, "precedence") || !strings.Contains(region, "in place") {
		t.Error("legacy profiles need explicit precedence and correction guidance")
	}
}

func TestChiefRestoreKeepsLearnedSkillAndLegacyProfiles(t *testing.T) {
	ws := newMemoryRepo(t)
	writeWorkspaceFile(t, ws, "IDENTITY.md", "Call yourself Kite.")
	before := readWorkspaceFile(t, ws, "USER.md")
	if _, err := AppendCheckpoint(ws, "main", "Confirmed the weekly export procedure again.", fixedClock()); err != nil {
		t.Fatal(err)
	}
	scheduler := NewDreamScheduler(ws, DefaultConfig().Dream, time.UTC, func(prompt string) (string, error) {
		writeWorkspaceFile(t, ws, "USER.md", "Prefer brief updates.")
		if err := os.MkdirAll(filepath.Join(ws, ".agents/skills/export/scripts"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeWorkspaceFile(t, ws, ".agents/skills/export/SKILL.md", "---\nname: export\ndescription: Weekly export\n---\nRun scripts/export.py")
		writeWorkspaceFile(t, ws, ".agents/skills/export/scripts/export.py", "print('export')")
		return "Saved preference and export procedure.", nil
	})
	if _, err := scheduler.Run(true); err != nil {
		t.Fatal(err)
	}
	commits, err := ListDreamCommits(ws, 1)
	if err != nil || len(commits) != 1 || readWorkspaceFile(t, ws, "USER.md") != "Prefer brief updates." {
		t.Fatalf("expected a successful Dream edit: %v, %v", commits, err)
	}
	if _, err := RestoreDreamCommit(ws, commits[0].SHA); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if readWorkspaceFile(t, ws, "USER.md") != before {
		t.Error("restore did not undo the profile edit")
	}
	region := readContextRegion(t, ws)
	if strings.Count(region, "Call yourself Kite.") != 1 || !strings.Contains(region, "Weekly export") {
		t.Error("restore lost the custom identity or learned skill")
	}
	if readWorkspaceFile(t, ws, ".agents/skills/export/scripts/export.py") != "print('export')" {
		t.Error("restore changed the learned script")
	}
}

func TestChiefPersonalWorkspaceSurvivesReopening(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	jobs, err := NewCronStore(ws)
	if err != nil {
		t.Fatal(err)
	}
	friday := CronJob{ID: "weekly", CronExpr: "0 9 * * 5", Prompt: "Weekly draft", Enabled: true, CreatedAt: fixedClock()}
	if err := jobs.Add(&friday); err != nil {
		t.Fatal(err)
	}
	profile := map[string]string{
		"IDENTITY.md":      "Call yourself Kite.",
		"SOUL.md":          "Speak plainly.",
		"TOOLS.md":         "Local preview runs on port 8201.",
		"USER.md":          "My name is June.",
		"PROACTIVITY.md":   "Only interrupt for failed builds.",
		"memory/MEMORY.md": "Send the weekly draft on Friday.",
	}
	for name, note := range profile {
		writeWorkspaceFile(t, ws, name, note)
	}
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if changed, err := EnsureWorkspace(ws); err != nil || changed {
		t.Fatalf("reinitialization changed the workspace context: %v, %v", changed, err)
	}
	region := readContextRegion(t, ws)
	for name, note := range profile {
		if strings.Count(region, note) != 1 {
			t.Errorf("expected one copy of %s in standing instructions", name)
		}
	}
	if got := jobs.List(); len(got) != 1 || *got[0] != friday {
		t.Fatalf("weekly schedule changed on reopen: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(ws, "MEMORY.md")); !os.IsNotExist(err) {
		t.Fatal("unexpected second long-term memory file")
	}
}

func TestSyncWorkspaceContextOrdersSectionsLikeNanobot(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workspaceDir, "USER.md"), []byte("# User Profile\n\nThe user lives in Berlin.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspaceDir, "memory", "MEMORY.md"), []byte("# Long-term Memory\n\nThe user ships releases on Fridays.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := SyncWorkspaceContext(workspaceDir); err != nil {
		t.Fatalf("SyncWorkspaceContext failed: %v", err)
	}

	// The platform policy text is nanobot v0.5.0's template for the host OS.
	wantPolicy := "- Prefer UTF-8 and standard shell tools."
	if runtime.GOOS == "windows" {
		wantPolicy = "- Do not assume GNU tools like `grep`, `sed`, or `awk` exist."
	}
	region := readContextRegion(t, workspaceDir)
	ordered := []string{
		"## Runtime",
		wantPolicy,
		"## SOUL.md",
		"## USER.md",
		"The user lives in Berlin.",
		"# Tool Usage Notes",
		"The user ships releases on Fridays.",
		"# Skills",
	}
	last := -1
	for _, needle := range ordered {
		idx := strings.Index(region, needle)
		if idx < 0 {
			t.Fatalf("region is missing %q:\n%s", needle, region)
		}
		if idx <= last {
			t.Fatalf("%q is out of order in the region:\n%s", needle, region)
		}
		last = idx
	}
}

func TestSyncWorkspaceContextSkipsUnchangedDefaultsAndRuntimeFiles(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}
	// Files only the runtime reads must never reach the region, whatever they contain.
	if err := os.WriteFile(filepath.Join(workspaceDir, "HEARTBEAT.md"), []byte("# Heartbeat Tasks\n\n## Active Tasks\n\n- Watch the deploy pipeline\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendCheckpoint(workspaceDir, "main", "journal marker 9f3a", time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if err := SaveDreamCursor(workspaceDir, 7); err != nil {
		t.Fatal(err)
	}

	if _, err := SyncWorkspaceContext(workspaceDir); err != nil {
		t.Fatalf("SyncWorkspaceContext failed: %v", err)
	}

	region := readContextRegion(t, workspaceDir)
	if strings.Contains(region, "## USER.md") {
		t.Errorf("the bundled user profile must stay out of the region until it is customised:\n%s", region)
	}
	if strings.Contains(region, "# Long-term Memory") {
		t.Errorf("the bundled long-term memory must stay out of the region until it is customised:\n%s", region)
	}
	if !strings.Contains(region, "## SOUL.md") {
		t.Errorf("SOUL.md is always part of the region:\n%s", region)
	}
	for _, runtimeOnly := range []string{"Watch the deploy pipeline", "journal marker 9f3a", ".cursor", ".dream_cursor"} {
		if strings.Contains(region, runtimeOnly) {
			t.Errorf("region contains %q from a runtime-only file:\n%s", runtimeOnly, region)
		}
	}
}

func TestSyncWorkspaceContextSkipsEmptyFiles(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workspaceDir, "SOUL.md"), []byte("  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspaceDir, "USER.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := SyncWorkspaceContext(workspaceDir); err != nil {
		t.Fatalf("SyncWorkspaceContext failed: %v", err)
	}

	region := readContextRegion(t, workspaceDir)
	for _, heading := range []string{"## SOUL.md", "## USER.md"} {
		if strings.Contains(region, heading) {
			t.Errorf("an empty file must not get a %q section:\n%s", heading, region)
		}
	}
}

func TestSyncWorkspaceContextFollowsTheUserProfile(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}
	userPath := filepath.Join(workspaceDir, "USER.md")
	bundled, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatal(err)
	}

	changed, err := SyncWorkspaceContext(workspaceDir)
	if err != nil {
		t.Fatalf("SyncWorkspaceContext failed: %v", err)
	}
	if changed {
		t.Fatal("a sync of unchanged files must report no change")
	}

	if err := os.WriteFile(userPath, append(bundled, []byte("\n- **Name**: Ada\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err = SyncWorkspaceContext(workspaceDir)
	if err != nil {
		t.Fatalf("SyncWorkspaceContext failed: %v", err)
	}
	if !changed {
		t.Fatal("editing the user profile must report a change")
	}
	region := readContextRegion(t, workspaceDir)
	if !strings.Contains(region, "## USER.md") || !strings.Contains(region, "- **Name**: Ada") {
		t.Errorf("the customised profile is missing from the region:\n%s", region)
	}

	if err := os.WriteFile(userPath, bundled, 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err = SyncWorkspaceContext(workspaceDir)
	if err != nil {
		t.Fatalf("SyncWorkspaceContext failed: %v", err)
	}
	if !changed {
		t.Fatal("reverting the user profile must report a change")
	}
	if region := readContextRegion(t, workspaceDir); strings.Contains(region, "## USER.md") {
		t.Errorf("the reverted profile is still in the region:\n%s", region)
	}

	changed, err = SyncWorkspaceContext(workspaceDir)
	if err != nil {
		t.Fatalf("SyncWorkspaceContext failed: %v", err)
	}
	if changed {
		t.Fatal("a second sync after the revert must report no change")
	}
}

func TestSyncWorkspaceContextKeepsContentOutsideTheRegion(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}
	agents := readWorkspaceFile(t, workspaceDir, "AGENTS.md")
	start := strings.Index(agents, startMarker)
	end := strings.Index(agents, endMarker) + len(endMarker)
	note := "# Workspace Instructions\n\nRun the linter before committing.\n\n"
	trailing := "\n\n## Notes\n\nKeep this trailing note.\n"
	agentsPath := filepath.Join(workspaceDir, "AGENTS.md")
	if err := os.WriteFile(agentsPath, []byte(note+agents[start:end]+trailing), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspaceDir, "USER.md"), []byte("# User Profile\n\nThe user lives in Berlin.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := SyncWorkspaceContext(workspaceDir); err != nil {
		t.Fatalf("SyncWorkspaceContext failed: %v", err)
	}

	updated := readWorkspaceFile(t, workspaceDir, "AGENTS.md")
	if !strings.Contains(updated[:strings.Index(updated, startMarker)], "Run the linter before committing.") {
		t.Errorf("content above the region markers was lost:\n%s", updated)
	}
	if !strings.Contains(updated[strings.Index(updated, endMarker):], "Keep this trailing note.") {
		t.Errorf("content below the region markers was lost:\n%s", updated)
	}
	if strings.Count(updated, startMarker) != 1 || strings.Count(updated, endMarker) != 1 {
		t.Errorf("expected exactly one region:\n%s", updated)
	}
}

func TestChiefWorkspaceContextDocumentsRuntimeRules(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	region := readContextRegion(t, ws)
	for _, tc := range []struct {
		name  string
		wants []string
	}{
		{"scheduled trigger", []string{
			"⏰ Scheduled reminder",
			"Do not create another cron job for the same task unless the user asks to reschedule",
		}},
		{"provider lookup", []string{
			"byspace provider ls",
			"byspace provider models <provider>",
			"Do not inspect BySpace source code or local catalog/config files for model names",
		}},
		{"worktree cleanup", []string{
			"byspace worktree archive <branch-or-name> --cwd <repo>",
			"Do not run raw `git worktree remove` on BySpace-owned worktrees first",
			"do not inspect BySpace source, daemon logs, or OS process tables",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, want := range tc.wants {
				if !strings.Contains(region, want) {
					t.Errorf("Chief context missing rule %q", want)
				}
			}
		})
	}
}

func TestChiefWorkspaceDelegation(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	region := readContextRegion(t, ws)
	const reference = "references/delegation.md"
	if strings.Count(region, reference) != 1 || strings.Contains(region, "delegate-development") {
		t.Fatal("expected one direct Chief workspace delegation route")
	}
	source, err := os.ReadFile(filepath.Join("..", "server", "skills", "byspace", reference))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(ws, reference)); err != nil || string(got) != string(source) {
		t.Fatalf("workspace lacks the shipped BySpace delegation reference: %v", err)
	}
	for _, rule := range []string{"Never run project checks yourself", "byspace chief inbox --json", "session-history", "byspace chief adopt", "launch receipt"} {
		if !strings.Contains(region, rule) {
			t.Errorf("missing Chief-specific guidance: %s", rule)
		}
	}
}

func TestChiefWorkspaceDelegationUpgrade(t *testing.T) {
	stock := strings.ReplaceAll(readWorkspaceFile(t, "testdata", "delegate-development-861bf53d.md"), "\r\n", "\n")
	const legacy = ".agents/skills/delegate-development/SKILL.md"
	for _, tc := range []struct {
		name, content, route string
	}{
		{"stock", strings.ReplaceAll(stock, "\n", "\r\n"), "references/delegation.md"},
		{"custom", stock + "\nUse our team checklist.\n", legacy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			path := filepath.Join(ws, legacy)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			writeWorkspaceFile(t, ws, "AGENTS.md", "Keep my instructions.\n")
			if _, err := EnsureWorkspace(ws); err != nil {
				t.Fatal(err)
			}
			if changed, err := EnsureWorkspace(ws); err != nil || changed {
				t.Fatalf("reopening changed the context: %v, %v", changed, err)
			}
			region := readContextRegion(t, ws)
			if strings.Count(region, tc.route) != 1 || !strings.Contains(readWorkspaceFile(t, ws, "AGENTS.md"), "Keep my instructions.") {
				t.Fatalf("expected route %s and original user instructions", tc.route)
			}
			got := readWorkspaceFile(t, ws, legacy)
			if tc.route == legacy {
				if got != tc.content || strings.Contains(region, "references/delegation.md") {
					t.Fatal("custom delegation must take precedence and stay untouched")
				}
			} else if strings.Contains(got, "byspace run") || strings.Contains(region, "delegate-development") {
				t.Fatal("old stock still advertises a competing workflow")
			}
			if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
				t.Fatalf("lost skill or changed permissions: %v, %v", info, err)
			}
		})
	}
}

func TestChiefWorkspaceDelegationConflict(t *testing.T) {
	ws := t.TempDir()
	const ref = "references/delegation.md"
	const legacy = ".agents/skills/delegate-development/SKILL.md"
	for _, file := range []string{ref, legacy} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(ws, file)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeWorkspaceFile(t, ws, ref, "Unrelated user notes")
	writeWorkspaceFile(t, ws, legacy, readWorkspaceFile(t, "testdata", "delegate-development-861bf53d.md"))
	writeWorkspaceFile(t, ws, "USER.md", "Call me June.")
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	region := readContextRegion(t, ws)
	if !strings.Contains(region, "delegation is unavailable") || strings.Contains(region, ref) || strings.Contains(region, legacy) || !strings.Contains(region, "Call me June.") {
		t.Fatal("expected explicit unavailability and working personal context")
	}
	for _, invalid := range []string{
		"---\nname: delegate-development\n---\n",
		"\ufeff---\r\nname: delegate-development\r\ndescription: unfinished\r\n",
		"---\nname: delegate-development\n---\n\x00",
	} {
		writeWorkspaceFile(t, ws, legacy, invalid)
		if _, err := SyncWorkspaceContext(ws); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(readContextRegion(t, ws), "delegation is unavailable") {
			t.Errorf("unusable skill advertised as a route: %q", invalid)
		}
	}
	writeWorkspaceFile(t, ws, legacy, "Use my team checklist.")
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	region = readContextRegion(t, ws)
	if !strings.Contains(region, legacy) || strings.Contains(region, ref) || readWorkspaceFile(t, ws, ref) != "Unrelated user notes" {
		t.Fatal("custom skill should work despite a conflicting reference")
	}
}

func TestSyncWorkspaceContextListsEveryWorkspaceSkill(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}
	region := readContextRegion(t, workspaceDir)

	entries, err := os.ReadDir(filepath.Join(workspaceDir, ".agents", "skills"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.Contains(region, "- **"+name+"** — ") {
			t.Errorf("skills summary does not list %q:\n%s", name, region)
		}
		if !strings.Contains(region, "`"+name+"/SKILL.md`") {
			t.Errorf("skills summary does not give the relative path of %q:\n%s", name, region)
		}
	}
	for _, name := range []string{"clawhub", "github", "memory", "skill-creator", "summarize", "tmux", "weather", "cron", "my", "session-history", "weekly-review"} {
		if !strings.Contains(region, "- **"+name+"** — ") {
			t.Errorf("missing bundled skill %q", name)
		}
	}
	// The memory skill's line carries the description from its SKILL.md frontmatter.
	want := "- **memory** — Recall stored knowledge, search past conversations, and update memory on request or when you learn a confirmed, lasting preference, correction, or fact.  `memory/SKILL.md`"
	if !strings.Contains(region, want) {
		t.Errorf("skills summary line for the memory skill is wrong:\n%s", region)
	}
}

func TestBundledTemplatesFollowNanobotV050(t *testing.T) {
	// Chief's own guidance lives in the generated region, so the base stays nanobot's two lines.
	wantAgents := "# Workspace Instructions\n\nAdd project-specific instructions here, such as how to run tests or which files not to edit. Put preferences that apply across workspaces in `USER.md`.\n"
	if got := MustReadEmbeddedTemplate("AGENTS.md"); got != wantAgents {
		t.Errorf("AGENTS.md template is not nanobot's base:\n%s", got)
	}
	// The assistant's name is the one adaptation in the workspace files: the copy names BySpace Chief.
	if got := MustReadEmbeddedTemplate("SOUL.md"); !strings.Contains(got, "I am BySpace Chief, a personal AI assistant.") || strings.Contains(got, "nanobot") {
		t.Errorf("SOUL.md template is not nanobot's copy under BySpace Chief's name:\n%s", got)
	}
	user := MustReadEmbeddedTemplate("USER.md")
	if strings.Contains(strings.ToLower(user), "onboarding") {
		t.Errorf("USER.md template still carries an onboarding block:\n%s", user)
	}
	// The emphasis markers around this line are the repository formatter's choice, so match the sentence.
	if !strings.Contains(user, "Edit this file to customize BySpace Chief's behavior for your needs.") || strings.Contains(user, "nanobot") {
		t.Errorf("USER.md template is not nanobot's copy under BySpace Chief's name:\n%s", user)
	}
	if got := MustReadEmbeddedTemplate("memory/MEMORY.md"); !strings.Contains(got, "automatically updated by BySpace Chief") || strings.Contains(got, "nanobot") {
		t.Errorf("MEMORY.md template is not nanobot's copy under BySpace Chief's name:\n%s", got)
	}
	if got := MustReadEmbeddedTemplate("skills/memory/SKILL.md"); !strings.Contains(got, "memory/history.jsonl") {
		t.Errorf("memory skill does not point at the journal:\n%s", got)
	}
	// Heartbeat reads only "Active Tasks", so the template must not invite a completed list.
	if got := MustReadEmbeddedTemplate("HEARTBEAT.md"); strings.Contains(got, "## Completed") {
		t.Errorf("HEARTBEAT.md template must not have a completed section:\n%s", got)
	}
}

func TestAdaptationNotesMarkTemplatesWithoutReachingTheAgent(t *testing.T) {
	for _, name := range []string{"agent/identity.md", "agent/platform_policy.md", "agent/tool_contract.md", "agent/skills_section.md"} {
		if note := MustReadEmbeddedTemplate(name); !strings.Contains(note, "Adapted from nanobot v0.5.0") {
			t.Errorf("%s does not mark how it deviates from nanobot v0.5.0:\n%s", name, note)
		}
	}
	// These files are written into the workspace and reach the agent, so a note would land in its context.
	for _, name := range []string{"AGENTS.md", "SOUL.md", "USER.md", "memory/MEMORY.md", "skills/memory/SKILL.md", "agent/_snippets/untrusted_content.md"} {
		if note := MustReadEmbeddedTemplate(name); strings.Contains(note, "Adapted from nanobot") {
			t.Errorf("%s must carry no adaptation note:\n%s", name, note)
		}
	}

	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}
	if region := readContextRegion(t, workspaceDir); strings.Contains(region, "Adapted from nanobot") {
		t.Errorf("adaptation notes must not reach the agent:\n%s", region)
	}
}

// The my skill ships in the workspace, is listed in the skills summary with the description its
// frontmatter gives, and reaches the agent without the note that marks how it deviates from
// nanobot.
func TestMySkillIsListedInTheContextRegion(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}

	skill, err := os.ReadFile(filepath.Join(workspaceDir, ".agents", "skills", "my", "SKILL.md"))
	if err != nil {
		t.Fatalf("the workspace has no my skill: %v", err)
	}
	if !strings.Contains(string(skill), "name: my") {
		t.Errorf("the my skill does not declare its name:\n%s", skill)
	}
	if strings.Contains(string(skill), "Adapted from nanobot") {
		t.Errorf("the workspace copy of the my skill carries an adaptation note:\n%s", skill)
	}
	if bundled := MustReadEmbeddedTemplate("skills/my/SKILL.md"); !strings.Contains(bundled, "Adapted from nanobot v0.5.0") {
		t.Errorf("the bundled my skill does not mark how it deviates from nanobot v0.5.0:\n%s", bundled)
	}

	want := "- **my** — Inspect or troubleshoot the agent's runtime state, adjust runtime settings, or keep temporary session notes.  `my/SKILL.md`"
	if region := readContextRegion(t, workspaceDir); !strings.Contains(region, want) {
		t.Errorf("skills summary line for the my skill is wrong:\n%s", region)
	}
}

// The scratchpad is a session's own notes: it never becomes part of the workspace context.
func TestScratchpadNeverReachesTheContextRegion(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}
	const marker = "scratchpad-only-note-7f3a"
	if err := os.WriteFile(ScratchpadPath(workspaceDir), []byte(marker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := SyncWorkspaceContext(workspaceDir); err != nil {
		t.Fatalf("SyncWorkspaceContext failed: %v", err)
	}

	agents := readWorkspaceFile(t, workspaceDir, "AGENTS.md")
	if strings.Contains(agents, marker) {
		t.Errorf("the scratchpad's notes reached AGENTS.md:\n%s", agents)
	}
	if region := readContextRegion(t, workspaceDir); strings.Contains(region, "scratchpad") {
		t.Errorf("the context region mentions the scratchpad:\n%s", region)
	}
}
