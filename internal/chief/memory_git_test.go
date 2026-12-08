package chief

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func newMemoryRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	workspace := t.TempDir()
	if _, err := EnsureWorkspace(workspace); err != nil {
		t.Fatalf("ensure workspace: %v", err)
	}
	return workspace
}

// The workspace repository tracks the memory and nothing else: SOUL, the user profile, long-term
// memory, the memory wiki and the Dream cursor. The journal, its cursor, the archive position,
// AGENTS.md, HEARTBEAT.md and the skills stay untracked even when they change.
func TestWorkspaceRepositoryTracksMemoryOnly(t *testing.T) {
	workspace := newMemoryRepo(t)
	if _, err := AppendCheckpoint(workspace, "main", "checkpoint", time.Now()); err != nil {
		t.Fatalf("append checkpoint: %v", err)
	}

	committed := strings.Fields(runWorkspaceGit(t, workspace, "ls-tree", "-r", "--name-only", "HEAD"))
	sort.Strings(committed)
	want := []string{"SOUL.md", "USER.md", "memory/MEMORY.md", "memory/wiki/index.md"}
	if strings.Join(committed, " ") != strings.Join(want, " ") {
		t.Fatalf("committed paths = %v, want %v", committed, want)
	}
	status := runWorkspaceGit(t, workspace, "status", "--porcelain", "-uall")
	for _, rel := range []string{"AGENTS.md", "HEARTBEAT.md", "memory/history.jsonl", ".agents/skills/skill-creator/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(workspace, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("%s is not on disk: %v", rel, err)
		}
		if !strings.Contains(status, "?? "+rel) {
			t.Fatalf("%s is not left untracked: %s", rel, status)
		}
	}
}

// A memory commit stages the tracked memory paths only, and its body is a machine-generated
// summary of exactly what was staged.
func TestCommitMemoryStagesOnlyMemoryAndSummarizesTheStagedDiff(t *testing.T) {
	workspace := newMemoryRepo(t)
	before := runWorkspaceGit(t, workspace, "rev-parse", "HEAD")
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
	if err := os.WriteFile(filepath.Join(workspace, "AGENTS.md"), []byte("rewritten\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "notes.md"), []byte("scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendCheckpoint(workspace, "main", "checkpoint", time.Now()); err != nil {
		t.Fatalf("append checkpoint: %v", err)
	}

	sha, changed, err := CommitMemory(workspace, dreamCommitManual)
	if err != nil || !changed {
		t.Fatalf("CommitMemory sha=%q changed=%v err=%v", sha, changed, err)
	}
	if head := runWorkspaceGit(t, workspace, "rev-parse", "HEAD"); head == before {
		t.Fatal("CommitMemory left HEAD where it was")
	}
	if files := runWorkspaceGit(t, workspace, "show", "--name-only", "--format=", "HEAD"); files != "memory/MEMORY.md" {
		t.Fatalf("commit touched %q, want memory/MEMORY.md only", files)
	}
	message := runWorkspaceGit(t, workspace, "log", "-1", "--format=%B", "HEAD")
	want := dreamCommitManual + "\n\nmemory/MEMORY.md: +2 -0\n\n1 file changed, 2 insertions(+)"
	if strings.TrimSpace(message) != want {
		t.Fatalf("commit message =\n%q\nwant\n%q", strings.TrimSpace(message), want)
	}
	if author := runWorkspaceGit(t, workspace, "log", "-1", "--format=%an <%ae>", "HEAD"); author != "bychief <bychief@local>" {
		t.Fatalf("commit author = %q", author)
	}
	status := runWorkspaceGit(t, workspace, "status", "--porcelain")
	for _, untracked := range []string{"AGENTS.md", "notes.md", "memory/history.jsonl"} {
		if !strings.Contains(status, "?? "+untracked) {
			t.Fatalf("%s is not left untracked: %s", untracked, status)
		}
	}
}

// A run that changed no memory commits nothing.
func TestCommitMemoryWithoutChangeCommitsNothing(t *testing.T) {
	workspace := newMemoryRepo(t)
	before := runWorkspaceGit(t, workspace, "rev-parse", "HEAD")
	if _, err := AppendCheckpoint(workspace, "main", "checkpoint", time.Now()); err != nil {
		t.Fatalf("append checkpoint: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "AGENTS.md"), []byte("rewritten\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sha, changed, err := CommitMemory(workspace, dreamCommitManual)
	if err != nil {
		t.Fatalf("CommitMemory: %v", err)
	}
	if changed || sha != "" {
		t.Fatalf("CommitMemory committed %q (changed=%v) with no memory change", sha, changed)
	}
	if head := runWorkspaceGit(t, workspace, "rev-parse", "HEAD"); head != before {
		t.Fatal("a commit with nothing to record moved HEAD")
	}
}

// A repository that still tracks paths outside the memory drops them from the index in the next
// memory commit. The files stay on disk.
func TestCommitMemoryUntracksPathsOutsideTheMemory(t *testing.T) {
	workspace := newMemoryRepo(t)
	agents := filepath.Join(workspace, "AGENTS.md")
	agentsBefore, err := os.ReadFile(agents)
	if err != nil {
		t.Fatal(err)
	}
	runWorkspaceGit(t, workspace, "add", "-f", "AGENTS.md", ".agents/skills/skill-creator/SKILL.md")
	runWorkspaceGit(t, workspace, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "legacy: track everything")
	if err := os.WriteFile(filepath.Join(workspace, "memory", "wiki", "page.md"), []byte("page\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sha, changed, err := CommitMemory(workspace, dreamCommitManual)
	if err != nil || !changed || sha == "" {
		t.Fatalf("CommitMemory sha=%q changed=%v err=%v", sha, changed, err)
	}
	tracked := strings.Fields(runWorkspaceGit(t, workspace, "ls-files"))
	sort.Strings(tracked)
	want := []string{"SOUL.md", "USER.md", "memory/MEMORY.md", "memory/wiki/index.md", "memory/wiki/page.md"}
	if strings.Join(tracked, " ") != strings.Join(want, " ") {
		t.Fatalf("tracked paths = %v, want %v", tracked, want)
	}
	if agentsNow, err := os.ReadFile(agents); err != nil || string(agentsNow) != string(agentsBefore) {
		t.Fatalf("AGENTS.md was not left on disk untouched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workspace, ".agents", "skills", "skill-creator", "SKILL.md")); err != nil {
		t.Fatalf("the skill file was removed from disk: %v", err)
	}
}

// The Dream history is the dream: commits, newest first, with sha, message and date.
func TestListDreamCommitsReturnsDreamCommitsNewestFirst(t *testing.T) {
	workspace := newMemoryRepo(t)
	memory := filepath.Join(workspace, "memory", "MEMORY.md")
	for _, content := range []string{"one\n", "two\n"} {
		if err := os.WriteFile(memory, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, changed, err := CommitMemory(workspace, dreamCommitManual); err != nil || !changed {
			t.Fatalf("CommitMemory changed=%v err=%v", changed, err)
		}
	}

	commits, err := ListDreamCommits(workspace, 0)
	if err != nil {
		t.Fatalf("ListDreamCommits: %v", err)
	}
	if len(commits) != 2 {
		t.Fatalf("commits = %#v, want the two Dream commits", commits)
	}
	if !strings.HasPrefix(commits[0].Message, dreamCommitManual) || !strings.Contains(commits[0].Message, "memory/MEMORY.md: +1 -1") {
		t.Fatalf("newest commit = %#v, want the manual run with its diff summary", commits[0])
	}
	if !strings.HasPrefix(commits[1].Message, dreamCommitManual) {
		t.Fatalf("second commit = %#v", commits[1])
	}
	if commits[0].SHA == "" || commits[0].SHA == commits[1].SHA {
		t.Fatalf("commits carry no distinct sha: %#v", commits)
	}
	if _, err := time.Parse(time.RFC3339, commits[0].Date); err != nil {
		t.Fatalf("commit date %q: %v", commits[0].Date, err)
	}
}

// Reverting a Dream commit restores the memory to the state it had before it, records that as
// "revert: undo <sha>", and touches nothing outside the tracked memory.
func TestRevertDreamCommitRestoresTheMemoryBeforeIt(t *testing.T) {
	workspace := newMemoryRepo(t)
	memory := filepath.Join(workspace, "memory", "MEMORY.md")
	soul := filepath.Join(workspace, "SOUL.md")
	original, err := os.ReadFile(memory)
	if err != nil {
		t.Fatal(err)
	}
	wikiPage := filepath.Join(workspace, "memory", "wiki", "page.md")
	if err := os.WriteFile(wikiPage, []byte("page\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(memory, []byte("consolidated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(soul, []byte("changed soul\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sha, changed, err := CommitMemory(workspace, dreamCommitManual)
	if err != nil || !changed {
		t.Fatalf("CommitMemory changed=%v err=%v", changed, err)
	}
	agents := filepath.Join(workspace, "AGENTS.md")
	if err := os.WriteFile(agents, []byte("left alone\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	revertSHA, err := RevertDreamCommit(workspace, sha)
	if err != nil || revertSHA == "" {
		t.Fatalf("RevertDreamCommit sha=%q err=%v", revertSHA, err)
	}
	if got := runWorkspaceGit(t, workspace, "log", "-1", "--format=%s", "HEAD"); got != "revert: undo "+sha {
		t.Fatalf("revert commit subject = %q, want revert: undo %s", got, sha)
	}
	if now, err := os.ReadFile(memory); err != nil || string(now) != string(original) {
		t.Fatalf("memory was not restored: %q err=%v", now, err)
	}
	if _, err := os.Stat(wikiPage); !os.IsNotExist(err) {
		t.Fatalf("the wiki page the commit added is still there: %v", err)
	}
	if files := runWorkspaceGit(t, workspace, "show", "--name-only", "--format=", "HEAD"); !strings.Contains(files, "SOUL.md") || strings.Contains(files, "AGENTS.md") {
		t.Fatalf("revert touched %q", files)
	}
	if now, err := os.ReadFile(agents); err != nil || string(now) != "left alone\n" {
		t.Fatalf("revert changed an untracked file: %q err=%v", now, err)
	}
	// The undo is part of the history, so it is visible where it happened.
	commits, err := ListDreamCommits(workspace, 0)
	if err != nil || len(commits) != 2 || commits[0].SHA != revertSHA || commits[1].SHA != sha {
		t.Fatalf("history after the revert = %#v err=%v", commits, err)
	}
	if !strings.HasPrefix(commits[0].Message, "revert: undo "+sha) {
		t.Fatalf("newest history entry = %#v, want the revert of %s", commits[0], sha)
	}
}

// Memory with uncommitted changes cannot be reverted: the revert fails and leaves the workspace
// exactly as it was, with nothing half applied.
func TestRevertDreamCommitRefusesDirtyMemory(t *testing.T) {
	workspace := newMemoryRepo(t)
	memory := filepath.Join(workspace, "memory", "MEMORY.md")
	if err := os.WriteFile(memory, []byte("consolidated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sha, _, err := CommitMemory(workspace, dreamCommitManual)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(memory, []byte("work in progress\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	head := runWorkspaceGit(t, workspace, "rev-parse", "HEAD")

	if _, err := RevertDreamCommit(workspace, sha); err == nil {
		t.Fatal("RevertDreamCommit reverted over uncommitted memory")
	}
	if now := runWorkspaceGit(t, workspace, "rev-parse", "HEAD"); now != head {
		t.Fatalf("the refused revert moved HEAD to %s", now)
	}
	if now, err := os.ReadFile(memory); err != nil || string(now) != "work in progress\n" {
		t.Fatalf("the refused revert changed memory: %q err=%v", now, err)
	}
	if status := runWorkspaceGit(t, workspace, "status", "--porcelain", "-uno"); !strings.HasSuffix(status, "M memory/MEMORY.md") {
		t.Fatalf("the refused revert left the working tree in another state: %q", status)
	}
	if staged := runWorkspaceGit(t, workspace, "diff", "--cached", "--name-only"); staged != "" {
		t.Fatalf("the refused revert staged %q", staged)
	}
	if _, err := RevertDreamCommit(workspace, "deadbeef"); err == nil {
		t.Fatal("RevertDreamCommit accepted an unknown commit")
	}
}

// The scratchpad is a session's own notes, not memory: a memory commit never stages or records
// it, and it stays untracked even when something else put it in the index.
func TestCommitMemoryLeavesTheScratchpadUntracked(t *testing.T) {
	workspace := newMemoryRepo(t)
	writeWorkspaceFile(t, workspace, "memory/scratchpad.md", "temporary note\n")
	writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "durable\n")
	runWorkspaceGit(t, workspace, "add", "memory/scratchpad.md")

	if _, changed, err := CommitMemory(workspace, dreamCommitManual); err != nil || !changed {
		t.Fatalf("CommitMemory changed=%v err=%v, want a memory commit", changed, err)
	}

	if files := runWorkspaceGit(t, workspace, "show", "--name-only", "--format=", "HEAD"); strings.Contains(files, "scratchpad") {
		t.Fatalf("the memory commit recorded the scratchpad: %q", files)
	}
	if tracked := runWorkspaceGit(t, workspace, "ls-files", "memory/scratchpad.md"); tracked != "" {
		t.Fatalf("the scratchpad is in the index: %q", tracked)
	}
	if status := runWorkspaceGit(t, workspace, "status", "--porcelain", "-uall", "--", "memory/scratchpad.md"); status != "?? memory/scratchpad.md" {
		t.Fatalf("scratchpad status = %q, want it untracked", status)
	}
	if now := readWorkspaceFile(t, workspace, "memory/scratchpad.md"); now != "temporary note\n" {
		t.Fatalf("scratchpad = %q, want the notes untouched", now)
	}
}
