package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// streamingChiefSession keeps a session looking busy, so a reload refuses to replace it the way it
// does while a turn streams.
type streamingChiefSession struct {
	providers.ManagedSession
}

func (s *streamingChiefSession) GetState(ctx context.Context) (*sdk.SessionState, error) {
	state, err := s.ManagedSession.GetState(ctx)
	if state != nil {
		state.IsStreaming = true
	}
	return state, err
}

func TestChiefTelegramDreamRestoreNamesTheSessionsThatDidNotReload(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	sha := appendDreamMemory(t, workspace, "dream: manual run", "fact to forget")
	mainRec, err := b.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	sideRec, err := b.createSideAgent("chat-9:topic:3", "Side")
	if err != nil {
		t.Fatal(err)
	}
	b.hostServer(t).mu.Lock()
	for _, rec := range []*store.AgentRecord{mainRec, sideRec} {
		b.hostServer(t).agents[rec.ID] = &managedAgent{
			record:  *rec,
			session: &streamingChiefSession{ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd})},
		}
	}
	b.hostServer(t).mu.Unlock()

	if !b.handleTelegramCommand(p, msg, "/dream-restore "+sha) {
		t.Fatal("/dream-restore was not handled")
	}
	reply := p.lastReply()
	// The memory was reverted, and the reload went past the first refusal instead of stopping there.
	for _, want := range []string{"Undid " + sha, "revert: undo " + sha, "have not reloaded yet", "main", "chat-9:topic:3"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("partial reload reply omitted %q:\n%s", want, reply)
		}
	}
	head, err := chief.ShowMemoryCommit(workspace, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if head.Subject() != "revert: undo "+sha {
		t.Fatalf("HEAD subject = %q, want the revert of %s", head.Subject(), sha)
	}
	memory, err := os.ReadFile(filepath.Join(workspace, "memory", "MEMORY.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(memory), "fact to forget") {
		t.Fatalf("memory kept the undone line:\n%s", string(memory))
	}
}

func TestChiefTelegramDreamRestoreRefusesWhileAnotherDreamOperationHoldsTheLock(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	sha := appendDreamMemory(t, workspace, "dream: manual run", "kept fact")
	// A Dream run and a restore take the same lock, so holding it stands for either of them.
	release, err := chief.AcquireDreamLock(workspace)
	if err != nil {
		t.Fatalf("acquire dream lock: %v", err)
	}
	defer release()

	if !b.handleTelegramCommand(p, msg, "/dream-restore "+sha) {
		t.Fatal("/dream-restore was not handled")
	}
	if got := p.lastReply(); !strings.Contains(got, "a Dream run is in progress") {
		t.Fatalf("busy reply = %q", got)
	}
	head, err := chief.ShowMemoryCommit(workspace, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if head.Subject() != "dream: manual run" {
		t.Fatalf("HEAD subject = %q, want the untouched Dream commit", head.Subject())
	}
	memory, err := os.ReadFile(filepath.Join(workspace, "memory", "MEMORY.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(memory), "kept fact") {
		t.Fatalf("a refused restore changed memory:\n%s", string(memory))
	}
}

func TestChiefTelegramDreamLogRespectsTheReplyLengthCap(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	subject := "dream: " + strings.Repeat("a very long consolidation subject ", 14)
	for i := 0; i < telegramDreamHistoryLimit; i++ {
		appendDreamMemory(t, workspace, subject, "fact "+string(rune('a'+i)))
	}

	if !b.handleTelegramCommand(p, msg, "/dream-log") {
		t.Fatal("/dream-log was not handled")
	}
	reply := p.lastReply()
	if runes := []rune(reply); len(runes) > 4096 {
		t.Fatalf("history reply is %d runes, over the Telegram message limit", len(runes))
	}
	if !strings.Contains(reply, "truncated") {
		t.Fatalf("truncated history reply carries no marker:\n%s", reply)
	}
}

func TestChiefTelegramDreamLogShowsTheSharedPolicyText(t *testing.T) {
	b, msg, p, workspace := newChiefDreamFixture(t)
	sha := appendDreamMemory(t, workspace, "dream: manual run", "one remembered fact")
	detail, err := chief.ShowMemoryCommit(workspace, sha)
	if err != nil {
		t.Fatal(err)
	}

	if !b.handleTelegramCommand(p, msg, "/dream-log "+sha) {
		t.Fatal("/dream-log <sha> was not handled")
	}
	if got, want := p.lastReply(), chief.DreamCommitText(detail); got != want {
		t.Fatalf("commit reply = %q, want %q", got, want)
	}
}
