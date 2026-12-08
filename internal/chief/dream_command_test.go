package chief

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Dream prompt a run would use is readable without running Dream: the command surfaces show
// it and say whether it comes from the workspace override or from the bundled default.
func TestDreamPromptStateReportsTheBundledPrompt(t *testing.T) {
	workspace := t.TempDir()

	state := DreamPromptState(workspace)
	if state.Override {
		t.Fatalf("a workspace without an override file reported an override: %+v", state)
	}
	if state.Path != DreamPromptOverridePath(workspace) {
		t.Fatalf("state path = %q, want %q", state.Path, DreamPromptOverridePath(workspace))
	}
	if state.Prompt != BundledDreamPrompt(workspace) {
		t.Fatalf("the bundled state prompt differs from BundledDreamPrompt")
	}
	if !strings.HasPrefix(state.Prompt, "You are running Dream.") {
		t.Fatalf("bundled prompt = %q, want the bundled Dream instruction", state.Prompt)
	}
	if strings.Contains(state.Prompt, "{{") {
		t.Fatalf("bundled prompt kept an unresolved placeholder: %q", state.Prompt)
	}
}

func TestDreamPromptStateReportsTheWorkspaceOverride(t *testing.T) {
	workspace := t.TempDir()
	writeDreamPromptOverride(t, workspace, "House rules: keep the wiki tiny.\n")

	state := DreamPromptState(workspace)
	if !state.Override {
		t.Fatalf("a workspace override was not reported: %+v", state)
	}
	if state.Prompt != "House rules: keep the wiki tiny." {
		t.Fatalf("state prompt = %q, want the override text", state.Prompt)
	}
}

// init writes the bundled prompt into a missing override file, and never overwrites an override
// that already has content.
func TestInitializeDreamPromptOverrideWritesTheBundledPromptOnce(t *testing.T) {
	workspace := t.TempDir()

	created, err := InitializeDreamPromptOverride(workspace)
	if err != nil || !created {
		t.Fatalf("InitializeDreamPromptOverride created=%v err=%v", created, err)
	}
	path := DreamPromptOverridePath(workspace)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("override file was not written: %v", err)
	}
	if want := BundledDreamPrompt(workspace) + "\n"; string(raw) != want {
		t.Fatalf("override file = %q, want the bundled prompt", string(raw))
	}
	if state := DreamPromptState(workspace); !state.Override || state.Prompt != strings.TrimRight(string(raw), "\n") {
		t.Fatalf("the written file is not the effective prompt: %+v", state)
	}

	if err := os.WriteFile(path, []byte("my own Dream rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	created, err = InitializeDreamPromptOverride(workspace)
	if err != nil || created {
		t.Fatalf("a second init created=%v err=%v, want no write", created, err)
	}
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "my own Dream rules\n" {
		t.Fatalf("init overwrote an existing override: %q", string(raw))
	}
}

func TestInitializeDreamPromptOverrideFillsABlankFile(t *testing.T) {
	workspace := t.TempDir()
	writeDreamPromptOverride(t, workspace, "  \n\n")

	created, err := InitializeDreamPromptOverride(workspace)
	if err != nil || !created {
		t.Fatalf("InitializeDreamPromptOverride created=%v err=%v", created, err)
	}
	raw, err := os.ReadFile(DreamPromptOverridePath(workspace))
	if err != nil {
		t.Fatal(err)
	}
	if want := BundledDreamPrompt(workspace) + "\n"; string(raw) != want {
		t.Fatalf("blank override was not filled with the bundled prompt: %q", string(raw))
	}
}

// One commit is shown from the repository itself: who it is, and the memory it changed.
func TestShowMemoryCommitSummarizesTheMemoryItChanged(t *testing.T) {
	workspace := newMemoryRepo(t)
	memory := filepath.Join(workspace, "memory", "MEMORY.md")
	original, err := os.ReadFile(memory)
	if err != nil {
		t.Fatal(err)
	}
	base := string(original)
	if !strings.HasSuffix(base, "\n") {
		base += "\n"
	}
	if err := os.WriteFile(memory, []byte(base+"first new line\nsecond new line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sha, changed, err := CommitMemory(workspace, dreamCommitManual)
	if err != nil || !changed {
		t.Fatalf("CommitMemory sha=%q changed=%v err=%v", sha, changed, err)
	}

	detail, err := ShowMemoryCommit(workspace, sha)
	if err != nil {
		t.Fatalf("ShowMemoryCommit: %v", err)
	}
	if detail.SHA != sha {
		t.Fatalf("detail sha = %q, want %q", detail.SHA, sha)
	}
	if detail.Subject() != dreamCommitManual {
		t.Fatalf("detail subject = %q, want %q", detail.Subject(), dreamCommitManual)
	}
	if detail.Date == "" {
		t.Fatal("detail carries no date")
	}
	if len(detail.Files) != 1 {
		t.Fatalf("detail files = %+v, want only memory/MEMORY.md", detail.Files)
	}
	file := detail.Files[0]
	if file.Path != "memory/MEMORY.md" || file.Added != 2 || file.Removed != 0 || file.Binary {
		t.Fatalf("detail file = %+v, want memory/MEMORY.md +2 -0", file)
	}
	if !strings.Contains(detail.Summary, "memory/MEMORY.md: +2 -0") {
		t.Fatalf("summary omits the per-file change: %q", detail.Summary)
	}
	if !strings.Contains(detail.Summary, "1 file changed") {
		t.Fatalf("summary omits the totals: %q", detail.Summary)
	}
}

func TestShowMemoryCommitRejectsAnUnknownCommit(t *testing.T) {
	workspace := newMemoryRepo(t)
	if _, err := ShowMemoryCommit(workspace, "deadbeef"); err == nil {
		t.Fatal("ShowMemoryCommit accepted an unknown commit")
	}
}

// The listing shows the subject, so the body of a Dream commit never leaks into a list line.
func TestDreamCommitSubjectIsTheFirstLineOfTheMessage(t *testing.T) {
	commit := DreamCommit{Message: BuildDreamCommitMessage(dreamCommitPeriodic, "memory/MEMORY.md: +1 -0\n\n 1 file changed, 1 insertion(+)")}
	if got := commit.Subject(); got != dreamCommitPeriodic {
		t.Fatalf("Subject() = %q, want %q", got, dreamCommitPeriodic)
	}
}
