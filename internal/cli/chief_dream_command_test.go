package cli

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// newDreamCommandHome prepares a home whose Chief workspace is an initialised memory repository.
func newDreamCommandHome(t *testing.T) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	home := t.TempDir()
	workspace := filepath.Join(home, store.HomeWorkspaceDirName)
	if _, err := chief.EnsureWorkspace(workspace); err != nil {
		t.Fatalf("EnsureWorkspace: %v", err)
	}
	return home, workspace
}

// commitDreamMemory appends one line to MEMORY.md and records it under subject.
func commitDreamMemory(t *testing.T, workspace, subject, line string) string {
	t.Helper()
	path := filepath.Join(workspace, "memory", "MEMORY.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read MEMORY.md: %v", err)
	}
	if err := os.WriteFile(path, append(data, []byte(line+"\n")...), 0o644); err != nil {
		t.Fatalf("write MEMORY.md: %v", err)
	}
	sha, committed, err := chief.CommitMemory(workspace, subject)
	if err != nil {
		t.Fatalf("CommitMemory(%q): %v", subject, err)
	}
	if !committed {
		t.Fatalf("CommitMemory(%q) committed nothing", subject)
	}
	return sha
}

func readWorkspaceFile(t *testing.T, workspace, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(data)
}

// unusedDaemonAddr returns an address nothing listens on.
func unusedDaemonAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return addr
}

func TestChiefDreamLogListsDreamCommits(t *testing.T) {
	home, workspace := newDreamCommandHome(t)
	commitDreamMemory(t, workspace, "dream: periodic memory consolidation", "- first note")
	newest := commitDreamMemory(t, workspace, "dream: manual run", "- second note")

	code, stdout, stderr := runChiefCLI(t, "dream", "log", "--home", home)
	if code != 0 {
		t.Fatalf("dream log failed: code=%d stderr=%s", code, stderr)
	}
	for _, want := range []string{newest, "dream: periodic memory consolidation", "dream: manual run"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("dream log output missing %q: %s", want, stdout)
		}
	}
	if strings.Contains(stdout, "chore: initialize bychief workspace") {
		t.Fatalf("dream log listed a commit Dream did not make: %s", stdout)
	}
	if strings.Index(stdout, "dream: manual run") > strings.Index(stdout, "dream: periodic memory consolidation") {
		t.Fatalf("dream log is not newest first: %s", stdout)
	}

	code, stdout, stderr = runChiefCLI(t, "dream", "log", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("dream log --json failed: code=%d stderr=%s", code, stderr)
	}
	var commits []chief.DreamCommit
	if err := json.Unmarshal([]byte(stdout), &commits); err != nil {
		t.Fatalf("dream log --json is not a commit array (%v): %s", err, stdout)
	}
	if len(commits) != 2 || commits[0].SHA != newest || !strings.HasPrefix(commits[0].Message, "dream: manual run") {
		t.Fatalf("unexpected dream log --json: %s", stdout)
	}
}

func TestChiefDreamLogReportsAnEmptyHistory(t *testing.T) {
	home, _ := newDreamCommandHome(t)

	code, stdout, stderr := runChiefCLI(t, "dream", "log", "--home", home)
	if code != 0 {
		t.Fatalf("dream log failed: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "No Dream commits yet.") {
		t.Fatalf("empty history needs a clear message: %s", stdout)
	}

	code, stdout, stderr = runChiefCLI(t, "dream", "log", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("dream log --json failed: code=%d stderr=%s", code, stderr)
	}
	if strings.TrimSpace(stdout) != "[]" {
		t.Fatalf("empty history --json = %q, want []", stdout)
	}
}

func TestChiefDreamLogShowsOneCommit(t *testing.T) {
	home, workspace := newDreamCommandHome(t)
	sha := commitDreamMemory(t, workspace, "dream: manual run", "- keep the deploy runbook")

	code, stdout, stderr := runChiefCLI(t, "dream", "log", sha, "--home", home)
	if code != 0 {
		t.Fatalf("dream log <sha> failed: code=%d stderr=%s", code, stderr)
	}
	for _, want := range []string{sha, "dream: manual run", "memory/MEMORY.md: +1 -0", "1 file changed"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("dream log <sha> output missing %q: %s", want, stdout)
		}
	}

	code, stdout, stderr = runChiefCLI(t, "dream", "log", sha, "--home", home, "--json")
	if code != 0 {
		t.Fatalf("dream log <sha> --json failed: code=%d stderr=%s", code, stderr)
	}
	var detail chief.MemoryCommitDetail
	if err := json.Unmarshal([]byte(stdout), &detail); err != nil {
		t.Fatalf("dream log <sha> --json is not a commit detail (%v): %s", err, stdout)
	}
	if detail.SHA != sha || len(detail.Files) != 1 || detail.Files[0].Path != "memory/MEMORY.md" || detail.Files[0].Added != 1 {
		t.Fatalf("unexpected commit detail: %s", stdout)
	}
}

func TestChiefDreamLogReportsAnUnknownCommit(t *testing.T) {
	home, _ := newDreamCommandHome(t)

	code, stdout, stderr := runChiefCLI(t, "dream", "log", "deadbee", "--home", home)
	if code != 0 {
		t.Fatalf("an unknown id must not be an error: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "No memory commit matches deadbee") {
		t.Fatalf("unknown id needs a clear message: %s", stdout)
	}
}

func TestChiefDreamRestoreRevertsMemoryAndReloads(t *testing.T) {
	home, workspace := newDreamCommandHome(t)
	sha := commitDreamMemory(t, workspace, "dream: periodic memory consolidation", "- keep the deploy runbook")
	if _, err := chief.SyncWorkspaceContext(workspace); err != nil {
		t.Fatalf("SyncWorkspaceContext: %v", err)
	}
	if !strings.Contains(readWorkspaceFile(t, workspace, "AGENTS.md"), "keep the deploy runbook") {
		t.Fatalf("AGENTS.md does not carry the Dream memory yet")
	}

	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		if req["type"] != "chief.trigger.request" || req["action"] != "reload" {
			t.Fatalf("restore reload request = %+v, want chief.trigger reload", req)
		}
		return mockChiefResponse{MessageType: "chief.trigger.response", Payload: map[string]any{
			"requestId": req["requestId"], "accepted": true, "message": "Chief providers reloaded.",
		}}
	})

	code, stdout, stderr := runChiefCLI(t, "dream", "restore", sha, "--home", home, "--addr", mock.addr)
	if code != 0 {
		t.Fatalf("dream restore failed: code=%d stderr=%s", code, stderr)
	}
	for _, want := range []string{
		"Undid " + sha,
		"dream: periodic memory consolidation",
		"memory/MEMORY.md: +1 -0",
		"revert: undo " + sha,
		"reloaded",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("dream restore output missing %q: %s", want, stdout)
		}
	}
	if strings.Contains(readWorkspaceFile(t, workspace, "memory/MEMORY.md"), "keep the deploy runbook") {
		t.Fatalf("dream restore left the undone memory in MEMORY.md")
	}
	if strings.Contains(readWorkspaceFile(t, workspace, "AGENTS.md"), "keep the deploy runbook") {
		t.Fatalf("dream restore left the undone memory in AGENTS.md")
	}

	second := commitDreamMemory(t, workspace, "dream: manual run", "- keep the incident checklist")
	code, stdout, stderr = runChiefCLI(t, "dream", "restore", second, "--home", home, "--addr", mock.addr, "--json")
	if code != 0 {
		t.Fatalf("dream restore --json failed: code=%d stderr=%s", code, stderr)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("dream restore --json is not an object (%v): %s", err, stdout)
	}
	if result["reverted"] != second || result["reloaded"] != true {
		t.Fatalf("unexpected restore result: %s", stdout)
	}
	if commit, _ := result["commit"].(string); commit == "" {
		t.Fatalf("restore result has no new commit: %s", stdout)
	}
	if files, _ := result["files"].([]any); len(files) != 1 {
		t.Fatalf("restore result has no reverted files: %s", stdout)
	}
}

func TestChiefDreamRestoreWithoutADaemonStillRestores(t *testing.T) {
	home, workspace := newDreamCommandHome(t)
	sha := commitDreamMemory(t, workspace, "dream: manual run", "- keep the deploy runbook")

	code, stdout, stderr := runChiefCLI(t, "dream", "restore", sha, "--home", home, "--addr", unusedDaemonAddr(t))
	if code != 0 {
		t.Fatalf("an unreachable daemon must not fail the restore: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "revert: undo "+sha) {
		t.Fatalf("restore reply has no new commit: %s", stdout)
	}
	if !strings.Contains(stdout, "byspace chief reload") {
		t.Fatalf("restore reply has no reload hint: %s", stdout)
	}
	if strings.Contains(readWorkspaceFile(t, workspace, "memory/MEMORY.md"), "keep the deploy runbook") {
		t.Fatalf("dream restore left the undone memory in MEMORY.md")
	}
}

func TestChiefDreamRestoreReportsRefusals(t *testing.T) {
	home, workspace := newDreamCommandHome(t)

	code, stdout, stderr := runChiefCLI(t, "dream", "restore", "deadbee", "--home", home)
	if code != 0 {
		t.Fatalf("an unknown id must not be an error: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "No memory commit matches deadbee") {
		t.Fatalf("unknown id needs a clear message: %s", stdout)
	}

	notDream := commitDreamMemory(t, workspace, "chore: manual edit", "- edited by hand")
	code, stdout, stderr = runChiefCLI(t, "dream", "restore", notDream, "--home", home)
	if code != 0 {
		t.Fatalf("a non-Dream commit must not be an error: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "not a Dream commit") {
		t.Fatalf("non-Dream commit needs a clear message: %s", stdout)
	}

	sha := commitDreamMemory(t, workspace, "dream: manual run", "- keep the deploy runbook")
	path := filepath.Join(workspace, "memory", "MEMORY.md")
	if err := os.WriteFile(path, []byte(readWorkspaceFile(t, workspace, "memory/MEMORY.md")+"- uncommitted note\n"), 0o644); err != nil {
		t.Fatalf("dirty MEMORY.md: %v", err)
	}
	code, stdout, stderr = runChiefCLI(t, "dream", "restore", sha, "--home", home)
	if code != 0 {
		t.Fatalf("dirty memory must not be an error: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "uncommitted changes") {
		t.Fatalf("dirty memory needs a clear message: %s", stdout)
	}
	if !strings.Contains(readWorkspaceFile(t, workspace, "memory/MEMORY.md"), "keep the deploy runbook") {
		t.Fatalf("a refused restore still changed memory")
	}
}

func TestChiefDreamRestoreWithoutShaListsHistory(t *testing.T) {
	home, workspace := newDreamCommandHome(t)
	commitDreamMemory(t, workspace, "dream: manual run", "- keep the deploy runbook")

	code, stdout, stderr := runChiefCLI(t, "dream", "restore", "--home", home)
	if code != 0 {
		t.Fatalf("dream restore without a sha failed: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "dream: manual run") || !strings.Contains(stdout, "byspace chief dream restore <sha>") {
		t.Fatalf("dream restore without a sha must list what there is to undo: %s", stdout)
	}
}

func TestChiefDreamPromptReportsTheBundledDefault(t *testing.T) {
	home, workspace := newDreamCommandHome(t)
	path := chief.DreamPromptOverridePath(workspace)

	code, stdout, stderr := runChiefCLI(t, "dream", "prompt", "--home", home)
	if code != 0 {
		t.Fatalf("dream prompt failed: code=%d stderr=%s", code, stderr)
	}
	for _, want := range []string{"bundled default", path, "You are running Dream."} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("dream prompt output missing %q: %s", want, stdout)
		}
	}

	code, stdout, stderr = runChiefCLI(t, "dream", "prompt", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("dream prompt --json failed: code=%d stderr=%s", code, stderr)
	}
	var info chief.DreamPromptInfo
	if err := json.Unmarshal([]byte(stdout), &info); err != nil {
		t.Fatalf("dream prompt --json is not a prompt state (%v): %s", err, stdout)
	}
	if info.Override || info.Path != path || !strings.HasPrefix(info.Prompt, "You are running Dream.") {
		t.Fatalf("unexpected prompt state: %s", stdout)
	}
}

func TestChiefDreamPromptReportsTheWorkspaceOverride(t *testing.T) {
	home, workspace := newDreamCommandHome(t)
	path := chief.DreamPromptOverridePath(workspace)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir prompts: %v", err)
	}
	if err := os.WriteFile(path, []byte("Custom Dream prompt.\n"), 0o644); err != nil {
		t.Fatalf("write override: %v", err)
	}

	code, stdout, stderr := runChiefCLI(t, "dream", "prompt", "--home", home)
	if code != 0 {
		t.Fatalf("dream prompt failed: code=%d stderr=%s", code, stderr)
	}
	for _, want := range []string{"workspace override", path, "Custom Dream prompt."} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("dream prompt output missing %q: %s", want, stdout)
		}
	}
	if strings.Contains(stdout, "You are running Dream.") {
		t.Fatalf("dream prompt showed the bundled prompt beside the override: %s", stdout)
	}
}

func TestChiefDreamPromptInitWritesTheBundledPromptOnce(t *testing.T) {
	home, workspace := newDreamCommandHome(t)
	path := chief.DreamPromptOverridePath(workspace)

	code, stdout, stderr := runChiefCLI(t, "dream", "prompt", "init", "--home", home)
	if code != 0 {
		t.Fatalf("dream prompt init failed: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "Wrote the bundled Dream prompt") || !strings.Contains(stdout, path) {
		t.Fatalf("dream prompt init output missing the path: %s", stdout)
	}
	written := readWorkspaceFile(t, workspace, filepath.Join("prompts", "dream.md"))
	if !strings.Contains(written, "You are running Dream.") {
		t.Fatalf("dream prompt init wrote no bundled prompt: %q", written)
	}

	if err := os.WriteFile(path, []byte("Custom Dream prompt.\n"), 0o644); err != nil {
		t.Fatalf("write override: %v", err)
	}
	code, stdout, stderr = runChiefCLI(t, "dream", "prompt", "init", "--home", home)
	if code != 0 {
		t.Fatalf("dream prompt init on an existing override failed: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "already has a prompt") {
		t.Fatalf("a second init must report the existing override: %s", stdout)
	}
	if got := readWorkspaceFile(t, workspace, filepath.Join("prompts", "dream.md")); got != "Custom Dream prompt.\n" {
		t.Fatalf("dream prompt init overwrote the override: %q", got)
	}

	code, stdout, stderr = runChiefCLI(t, "dream", "prompt", "init", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("dream prompt init --json failed: code=%d stderr=%s", code, stderr)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("dream prompt init --json is not an object (%v): %s", err, stdout)
	}
	if result["created"] != false || result["path"] != path {
		t.Fatalf("unexpected init result: %s", stdout)
	}
}

func TestChiefDreamPromptRejectsAnUnknownArgument(t *testing.T) {
	home, _ := newDreamCommandHome(t)

	code, _, stderr := runChiefCLI(t, "dream", "prompt", "bogus", "--home", home)
	if code == 0 {
		t.Fatalf("dream prompt bogus must be a usage error")
	}
	if !strings.Contains(stderr, "usage: byspace chief dream prompt [init]") {
		t.Fatalf("dream prompt bogus needs the usage line: %s", stderr)
	}
}

func TestChiefDreamUsageListsTheDreamCommands(t *testing.T) {
	code, stdout, stderr := runChiefCLI(t, "--help")
	if code != 0 {
		t.Fatalf("chief --help failed: code=%d stderr=%s", code, stderr)
	}
	for _, want := range []string{"dream log", "dream restore", "dream prompt"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("chief usage does not list %q: %s", want, stdout)
		}
	}
}
