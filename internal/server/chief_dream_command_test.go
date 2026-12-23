package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/chief"
)

// The Dream commands answer from the workspace itself, so these fixtures keep a real workspace
// repository and no loaded runtime: reloading Chief sessions must not start a provider here.
func newChiefDreamFixture(t *testing.T) (*chiefBridge, *chief.TelegramMessage, *fakeChiefCommandPlatform, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	workspace := srv.chief.workspaceDir()
	if _, err := chief.EnsureWorkspace(workspace); err != nil {
		t.Fatalf("ensure workspace: %v", err)
	}
	msg := &chief.TelegramMessage{SessionKey: "dream", ReplyCtx: chief.TelegramReplyContext{ChatID: 1}}
	return srv.chief, msg, &fakeChiefCommandPlatform{}, workspace
}

func appendDreamMemory(t *testing.T, workspace, subject, line string) string {
	t.Helper()
	memory := filepath.Join(workspace, "memory", "MEMORY.md")
	raw, err := os.ReadFile(memory)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if err := os.WriteFile(memory, []byte(text+line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sha, changed, err := chief.CommitMemory(workspace, subject)
	if err != nil || !changed {
		t.Fatalf("CommitMemory sha=%q changed=%v err=%v", sha, changed, err)
	}
	return sha
}

func TestChiefTelegramDreamLogListsRecentCommits(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	older := appendDreamMemory(t, workspace, "dream: periodic memory consolidation", "first remembered fact")
	newer := appendDreamMemory(t, workspace, "dream: manual run", "second remembered fact")

	if !b.handleTelegramCommand(p, msg, "/dream-log") {
		t.Fatal("/dream-log was not handled")
	}
	reply := p.lastReply()
	if !strings.Contains(reply, older) || !strings.Contains(reply, newer) {
		t.Fatalf("history omitted a commit:\n%s", reply)
	}
	if !strings.Contains(reply, "dream: manual run") || !strings.Contains(reply, "dream: periodic memory consolidation") {
		t.Fatalf("history omitted a subject:\n%s", reply)
	}
	if strings.Index(reply, newer) > strings.Index(reply, older) {
		t.Fatalf("history is not newest first:\n%s", reply)
	}
	if strings.Contains(reply, "second remembered fact") {
		t.Fatalf("history leaked memory content:\n%s", reply)
	}
	commits, err := chief.ListDreamCommits(workspace, 10)
	if err != nil || len(commits) != 2 {
		t.Fatalf("ListDreamCommits = %+v err=%v", commits, err)
	}
	if !strings.Contains(reply, commits[0].Date) {
		t.Fatalf("history omitted the commit date %q:\n%s", commits[0].Date, reply)
	}
}

func TestChiefTelegramDreamLogOnEmptyHistory(t *testing.T) {
	b, msg, p, _ := newChiefDreamFixture(t)
	if !b.handleTelegramCommand(p, msg, "/dream-log") {
		t.Fatal("/dream-log was not handled")
	}
	if got := p.lastReply(); !strings.Contains(got, "No Dream commits yet.") {
		t.Fatalf("empty history reply = %q", got)
	}
}

func TestChiefTelegramDreamLogShowsOneCommit(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	sha := appendDreamMemory(t, workspace, "dream: manual run", "one remembered fact")

	if !b.handleTelegramCommand(p, msg, "/dream-log "+sha) {
		t.Fatal("/dream-log <sha> was not handled")
	}
	reply := p.lastReply()
	for _, want := range []string{sha, "dream: manual run", "memory/MEMORY.md: +1 -0", "1 file changed"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("commit reply omitted %q:\n%s", want, reply)
		}
	}
}

func TestChiefTelegramDreamLogUnknownCommit(t *testing.T) {
	b, msg, p, _ := newChiefDreamFixture(t)
	if !b.handleTelegramCommand(p, msg, "/dream-log deadbeef") {
		t.Fatal("/dream-log <sha> was not handled")
	}
	if got := p.lastReply(); !strings.Contains(got, "No memory commit matches") {
		t.Fatalf("unknown id reply = %q", got)
	}
}

func TestChiefTelegramDreamRestoreUndoesOneCommit(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	sha := appendDreamMemory(t, workspace, "dream: manual run", "fact to forget")
	if _, err := chief.SyncWorkspaceContext(workspace); err != nil {
		t.Fatal(err)
	}
	agentsBefore, err := os.ReadFile(filepath.Join(workspace, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agentsBefore), "fact to forget") {
		t.Fatal("the context region does not carry the committed memory")
	}

	if !b.handleTelegramCommand(p, msg, "/dream-restore "+sha) {
		t.Fatal("/dream-restore was not handled")
	}
	reply := p.lastReply()
	revert, err := chief.ShowMemoryCommit(workspace, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if revert.Subject() != "revert: undo "+sha {
		t.Fatalf("HEAD subject = %q, want the revert of %s", revert.Subject(), sha)
	}
	for _, want := range []string{sha, revert.SHA, "revert: undo " + sha, "memory/MEMORY.md", "reloaded"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("restore reply omitted %q:\n%s", want, reply)
		}
	}
	memory, err := os.ReadFile(filepath.Join(workspace, "memory", "MEMORY.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(memory), "fact to forget") {
		t.Fatalf("memory kept the undone line:\n%s", string(memory))
	}
	agentsAfter, err := os.ReadFile(filepath.Join(workspace, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(agentsAfter), "fact to forget") {
		t.Fatalf("the context region still carries the undone memory:\n%s", string(agentsAfter))
	}
}

func TestChiefTelegramDreamRestoreRefusesUnknownCommit(t *testing.T) {
	b, msg, p, _ := newChiefDreamFixture(t)
	if !b.handleTelegramCommand(p, msg, "/dream-restore deadbeef") {
		t.Fatal("/dream-restore was not handled")
	}
	if got := p.lastReply(); !strings.Contains(got, "No memory commit matches") {
		t.Fatalf("unknown id reply = %q", got)
	}
}

func TestChiefTelegramDreamRestoreRefusesANonDreamCommit(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	sha := appendDreamMemory(t, workspace, "chore: manual edit", "hand written fact")

	if !b.handleTelegramCommand(p, msg, "/dream-restore "+sha) {
		t.Fatal("/dream-restore was not handled")
	}
	if got := p.lastReply(); !strings.Contains(got, "not a Dream commit") {
		t.Fatalf("non-Dream commit reply = %q", got)
	}
	memory, err := os.ReadFile(filepath.Join(workspace, "memory", "MEMORY.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(memory), "hand written fact") {
		t.Fatalf("a refused restore changed memory:\n%s", string(memory))
	}
}

func TestChiefTelegramDreamRestoreRefusesDirtyMemory(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	sha := appendDreamMemory(t, workspace, "dream: manual run", "committed fact")
	memoryPath := filepath.Join(workspace, "memory", "MEMORY.md")
	raw, err := os.ReadFile(memoryPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(memoryPath, append(raw, []byte("uncommitted fact\n")...), 0o644); err != nil {
		t.Fatal(err)
	}

	if !b.handleTelegramCommand(p, msg, "/dream-restore "+sha) {
		t.Fatal("/dream-restore was not handled")
	}
	if got := p.lastReply(); !strings.Contains(got, "uncommitted changes") {
		t.Fatalf("dirty memory reply = %q", got)
	}
	memory, err := os.ReadFile(memoryPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(memory), "committed fact") || !strings.Contains(string(memory), "uncommitted fact") {
		t.Fatalf("a refused restore changed memory:\n%s", string(memory))
	}
}

func TestChiefTelegramDreamRestoreWithoutArgumentListsHistory(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	sha := appendDreamMemory(t, workspace, "dream: manual run", "remembered fact")

	if !b.handleTelegramCommand(p, msg, "/dream-restore") {
		t.Fatal("/dream-restore was not handled")
	}
	reply := p.lastReply()
	if !strings.Contains(reply, sha) || !strings.Contains(reply, "/dream-restore <sha>") {
		t.Fatalf("restore guide reply = %q", reply)
	}
	memory, err := os.ReadFile(filepath.Join(workspace, "memory", "MEMORY.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(memory), "remembered fact") {
		t.Fatalf("listing restored something:\n%s", string(memory))
	}
}

func TestChiefTelegramDreamPromptShowsTheBundledPrompt(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	if !b.handleTelegramCommand(p, msg, "/dream-prompt") {
		t.Fatal("/dream-prompt was not handled")
	}
	reply := p.lastReply()
	for _, want := range []string{"bundled default", chief.DreamPromptOverridePath(workspace), "You are running Dream."} {
		if !strings.Contains(reply, want) {
			t.Fatalf("bundled prompt reply omitted %q:\n%s", want, reply)
		}
	}
}

func TestChiefTelegramDreamPromptShowsTheWorkspaceOverride(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	if err := os.MkdirAll(filepath.Dir(chief.DreamPromptOverridePath(workspace)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chief.DreamPromptOverridePath(workspace), []byte("House rules: keep the wiki tiny.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if !b.handleTelegramCommand(p, msg, "/dream-prompt") {
		t.Fatal("/dream-prompt was not handled")
	}
	reply := p.lastReply()
	for _, want := range []string{"workspace override", chief.DreamPromptOverridePath(workspace), "House rules: keep the wiki tiny."} {
		if !strings.Contains(reply, want) {
			t.Fatalf("override prompt reply omitted %q:\n%s", want, reply)
		}
	}
	if strings.Contains(reply, "You are running Dream.") {
		t.Fatalf("override prompt reply leaked the bundled prompt:\n%s", reply)
	}
}

func TestChiefTelegramDreamPromptTruncatesALongPrompt(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	if err := os.MkdirAll(filepath.Dir(chief.DreamPromptOverridePath(workspace)), 0o755); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("long prompt line\n", 1000)
	if err := os.WriteFile(chief.DreamPromptOverridePath(workspace), []byte(long), 0o644); err != nil {
		t.Fatal(err)
	}

	if !b.handleTelegramCommand(p, msg, "/dream-prompt") {
		t.Fatal("/dream-prompt was not handled")
	}
	reply := p.lastReply()
	if runes := []rune(reply); len(runes) > 4096 {
		t.Fatalf("prompt reply is %d runes, over the Telegram message limit", len(runes))
	}
	if !strings.Contains(reply, "truncated") {
		t.Fatalf("truncated prompt reply carries no marker:\n%s", reply)
	}
}

func TestChiefTelegramDreamPromptInitWritesTheBundledPromptOnce(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	path := chief.DreamPromptOverridePath(workspace)

	if !b.handleTelegramCommand(p, msg, "/dream-prompt init") {
		t.Fatal("/dream-prompt init was not handled")
	}
	if got := p.lastReply(); !strings.Contains(got, path) {
		t.Fatalf("init reply omitted the path: %q", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("init wrote no override: %v", err)
	}
	if !strings.Contains(string(raw), "You are running Dream.") {
		t.Fatalf("init wrote something else:\n%s", string(raw))
	}

	if err := os.WriteFile(path, []byte("my own Dream rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.reset()
	if !b.handleTelegramCommand(p, msg, "/dream-prompt init") {
		t.Fatal("/dream-prompt init was not handled")
	}
	if got := p.lastReply(); !strings.Contains(got, "already") {
		t.Fatalf("second init reply = %q", got)
	}
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "my own Dream rules\n" {
		t.Fatalf("init overwrote an existing override:\n%s", string(raw))
	}
}

func TestChiefTelegramDreamPromptRejectsAnUnknownArgument(t *testing.T) {
	b, msg, p, _ := newChiefDreamFixture(t)
	if !b.handleTelegramCommand(p, msg, "/dream-prompt bogus") {
		t.Fatal("/dream-prompt bogus was not handled")
	}
	if got := p.lastReply(); !strings.Contains(got, "Usage: /dream-prompt [init]") {
		t.Fatalf("unknown argument reply = %q", got)
	}
}

func TestChiefTelegramCommandsListsTheDreamCommands(t *testing.T) {
	b, _, msg, p := newChiefCommandFixture(t)
	if !b.handleTelegramCommand(p, msg, "/commands") {
		t.Fatal("/commands was not handled")
	}
	reply := p.lastReply()
	for _, want := range []string{"/dream-log", "/dream-restore", "/dream-prompt"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("/commands omitted %q:\n%s", want, reply)
		}
	}
}
