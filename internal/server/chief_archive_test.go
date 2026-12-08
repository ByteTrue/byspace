package server

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
)

// orderingChiefSession records when compaction happens relative to archiving.
type orderingChiefSession struct {
	*fakeChiefCommandSession
	order *[]string
}

func (s *orderingChiefSession) Compact(ctx context.Context, instructions string) error {
	*s.order = append(*s.order, "compact")
	return s.fakeChiefCommandSession.Compact(ctx, instructions)
}

func newChiefArchiveFixture(t *testing.T) (*chiefBridge, *orderingChiefSession, *chief.TelegramMessage, *fakeChiefCommandPlatform, *[]string) {
	t.Helper()
	bridge, session, msg, platform := newChiefCommandFixture(t)
	order := &[]string{}
	ordered := &orderingChiefSession{fakeChiefCommandSession: session, order: order}
	bridge.srv.mu.Lock()
	for _, mp := range bridge.srv.agents {
		mp.session = ordered
	}
	bridge.srv.mu.Unlock()
	ordered.SeedTimeline([]sdk.TimelineEntry{
		{Seq: 1, SeqEnd: 1, Item: sdk.TimelineItem{Type: "user_message", Text: "we decided to use Postgres"}},
		{Seq: 2, SeqEnd: 2, Item: sdk.TimelineItem{Type: "assistant_message", Text: "noted: Postgres it is"}},
		{Seq: 3, SeqEnd: 3, Item: sdk.TimelineItem{Type: "tool_call", Name: "bash", Detail: "ls -la"}},
	})
	return bridge, ordered, msg, platform, order
}

func TestChiefCompactArchivesBeforeCompacting(t *testing.T) {
	bridge, session, msg, platform, order := newChiefArchiveFixture(t)
	var prompts []string
	bridge.archiveRunner = func(prompt string) (string, error) {
		*order = append(*order, "archive")
		prompts = append(prompts, prompt)
		return "[durable] the database is Postgres", nil
	}

	if !bridge.handleTelegramCommand(platform, msg, "/compact keep the migration decisions") {
		t.Fatal("compact command was not handled")
	}
	if len(*order) != 2 || (*order)[0] != "archive" || (*order)[1] != "compact" {
		t.Fatalf("order = %v, want archive then compact", *order)
	}
	if len(session.compactInstructions) != 1 || session.compactInstructions[0] != "keep the migration decisions" {
		t.Fatalf("compact instructions = %q", session.compactInstructions)
	}

	entries, err := chief.ReadJournal(bridge.workspaceDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Content != "[durable] the database is Postgres" || entries[0].SessionKey != "telegram:1" {
		t.Fatalf("journal = %#v", entries)
	}
	if !strings.Contains(prompts[0], "we decided to use Postgres") || !strings.Contains(prompts[0], "noted: Postgres it is") {
		t.Fatalf("archiver prompt lost what was said:\n%s", prompts[0])
	}
	if strings.Contains(prompts[0], "ls -la") {
		t.Fatalf("tool calls reached the archiver:\n%s", prompts[0])
	}
}

func TestChiefCompactSkipsNothingCheckpoint(t *testing.T) {
	bridge, session, msg, platform, _ := newChiefArchiveFixture(t)
	bridge.archiveRunner = func(string) (string, error) { return chief.NothingCheckpoint, nil }

	if !bridge.handleTelegramCommand(platform, msg, "/compact") {
		t.Fatal("compact command was not handled")
	}
	if len(session.compactInstructions) != 1 {
		t.Fatalf("a nothing checkpoint blocked compaction: %q", session.compactInstructions)
	}
	if _, err := os.Stat(chief.JournalPath(bridge.workspaceDir())); !os.IsNotExist(err) {
		t.Fatalf("a nothing checkpoint was journalled: %v", err)
	}
}

func TestChiefCompactFailureDoesNotCompact(t *testing.T) {
	bridge, session, msg, platform, _ := newChiefArchiveFixture(t)
	bridge.archiveRunner = func(string) (string, error) { return "", errors.New("archiver down") }

	if !bridge.handleTelegramCommand(platform, msg, "/compact") {
		t.Fatal("compact command was not handled")
	}
	if len(session.compactInstructions) != 0 {
		t.Fatalf("compacted after a failed archive: %q", session.compactInstructions)
	}
	if !strings.Contains(platform.lastReply(), "archiver down") {
		t.Fatalf("reply does not report the archive failure: %q", platform.lastReply())
	}
	if _, err := os.Stat(chief.JournalPath(bridge.workspaceDir())); !os.IsNotExist(err) {
		t.Fatalf("a failed archive journalled something: %v", err)
	}
}

func TestChiefCompactArchivesOnlyWhatWasNotArchived(t *testing.T) {
	bridge, session, msg, platform, _ := newChiefArchiveFixture(t)
	var prompts []string
	bridge.archiveRunner = func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "[ephemeral] working state", nil
	}

	if !bridge.handleTelegramCommand(platform, msg, "/compact") {
		t.Fatal("first compact was not handled")
	}
	session.AppendTimelineItem(sdk.TimelineItem{Type: "user_message", Text: "also keep the migration order"})
	if !bridge.handleTelegramCommand(platform, msg, "/compact") {
		t.Fatal("second compact was not handled")
	}
	if len(prompts) != 2 {
		t.Fatalf("archiver ran %d times, want 2", len(prompts))
	}
	if !strings.Contains(prompts[1], "also keep the migration order") || strings.Contains(prompts[1], "we decided to use Postgres") {
		t.Fatalf("second archive is not the delta:\n%s", prompts[1])
	}
	entries, err := chief.ReadJournal(bridge.workspaceDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Cursor != 1 || entries[1].Cursor != 2 {
		t.Fatalf("journal = %#v", entries)
	}
}

// Prompts and replies no longer append raw messages to the journal: history is checkpoints.
func TestChiefPromptPathsWriteNoJournal(t *testing.T) {
	bridge, _, msg, platform, _ := newChiefArchiveFixture(t)
	rec, err := bridge.activeAgentForSessionKey(msg.SessionKey)
	if err != nil || rec == nil {
		t.Fatalf("session agent: %v", err)
	}
	msg.Content = "hello from telegram"
	bridge.OnWebPromptSubmitted(*rec, "remember my editor is Neovim")
	bridge.handleTelegramText(platform, msg, false)
	bridge.OnAgentTurnCompleted(*rec, "assistant reply")

	for _, path := range []string{chief.JournalPath(bridge.workspaceDir()), bridge.workspaceDir() + "/memory/.journal.jsonl"} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("a raw message reached the journal at %s: %v", path, err)
		}
	}
}

func TestChiefArchiverLaunchesToollessPiInEmptyDirectory(t *testing.T) {
	bridge, _, _, _, _ := newChiefArchiveFixture(t)
	var captured providers.LaunchConfig
	original := startProviderSession
	startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		captured = cfg
		return providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd}), nil
	}
	t.Cleanup(func() { startProviderSession = original })

	rec, cleanup, err := bridge.newArchiverAgent()
	if err != nil {
		t.Fatal(err)
	}
	if cleanup == nil {
		t.Fatal("archiver agent has no cleanup")
	}
	defer cleanup()
	if rec.Labels[agentlabels.ChiefNoToolsLabel] != "true" || rec.Labels[agentlabels.ChiefEphemeralSessionLabel] != "true" {
		t.Fatalf("archiver labels = %#v", rec.Labels)
	}
	if rec.Provider != "pi" {
		t.Fatalf("archiver provider = %q, want pi", rec.Provider)
	}
	if rec.Cwd == bridge.workspaceDir() {
		t.Fatal("archiver runs inside the Chief workspace")
	}
	entries, err := os.ReadDir(rec.Cwd)
	if err != nil {
		t.Fatalf("archiver working directory: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("archiver working directory is not empty: %v", entries)
	}
	if len(rec.Config.MCPServers) != 0 || (rec.Config.SystemPrompt != nil && strings.TrimSpace(*rec.Config.SystemPrompt) != "") {
		t.Fatalf("archiver record carries MCP servers or a system prompt: %#v", rec.Config)
	}

	mp, err := bridge.srv.startOrGetPiAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.srv.discardCreatedAgent(mp, rec.ID)
	if !captured.DisableTools || !captured.NoSession {
		t.Fatalf("launch config = DisableTools %v NoSession %v", captured.DisableTools, captured.NoSession)
	}
	if len(captured.MCPServers) != 0 || strings.TrimSpace(captured.SystemPrompt) != "" {
		t.Fatalf("launch config carries MCP servers or a system prompt: %#v", captured)
	}
	if captured.Cwd != rec.Cwd {
		t.Fatalf("launch cwd = %q, want the archiver's empty directory %q", captured.Cwd, rec.Cwd)
	}
}
