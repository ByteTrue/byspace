package server

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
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

func waitForJournalEntries(t *testing.T, workspaceDir string, want int) []chief.JournalEntry {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		entries, err := chief.ReadJournal(workspaceDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) >= want {
			return entries
		}
		if time.Now().After(deadline) {
			t.Fatalf("journal has %d entries, want %d", len(entries), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// /new leaves a session: the checkpoint of what was said is archived in the background, and the
// new session starts without waiting for the archiver.
func TestChiefNewArchivesPreviousSessionInBackground(t *testing.T) {
	bridge, _, msg, platform, _ := newChiefArchiveFixture(t)
	previous, err := bridge.activeAgentForSessionKey(msg.SessionKey)
	if err != nil || previous == nil {
		t.Fatalf("session agent: %v", err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var promptMu sync.Mutex
	var prompts []string
	bridge.archiveRunner = func(prompt string) (string, error) {
		promptMu.Lock()
		prompts = append(prompts, prompt)
		promptMu.Unlock()
		once.Do(func() { close(started) })
		<-release
		return "[durable] the database is Postgres", nil
	}

	handled := make(chan bool, 1)
	go func() { handled <- bridge.handleTelegramCommand(platform, msg, "/new") }()
	select {
	case ok := <-handled:
		if !ok {
			t.Fatal("/new was not handled")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("/new waited for the archiver")
	}

	next, err := bridge.activeAgentForSessionKey(msg.SessionKey)
	if err != nil || next == nil || next.ID == previous.ID {
		t.Fatalf("/new did not start a new session: %v %v", next, err)
	}

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the previous session was never archived")
	}
	close(release)

	entries := waitForJournalEntries(t, bridge.workspaceDir(), 1)
	if entries[0].Content != "[durable] the database is Postgres" || entries[0].SessionKey != "telegram:1" {
		t.Fatalf("journal = %#v", entries)
	}
	promptMu.Lock()
	defer promptMu.Unlock()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "we decided to use Postgres") {
		t.Fatalf("archived the wrong conversation: %#v", prompts)
	}
}

// A compaction the provider ended on its own threshold or on an overflow is the moment a session
// lost its older context: the checkpoint of what was said is written without anyone asking.
func TestChiefCompactionEndOnThresholdArchivesCheckpoint(t *testing.T) {
	for _, reason := range []string{"threshold", "overflow"} {
		t.Run(reason, func(t *testing.T) {
			bridge, _, msg, _, _ := newChiefArchiveFixture(t)
			rec, err := bridge.activeAgentForSessionKey(msg.SessionKey)
			if err != nil || rec == nil {
				t.Fatalf("session agent: %v", err)
			}
			bridge.archiveRunner = func(string) (string, error) { return "[durable] the database is Postgres", nil }

			bridge.OnAgentStreamItem(*rec, sdk.TimelineItem{Type: "compaction", Status: "completed", Trigger: "auto", CompactionReason: reason})

			entries := waitForJournalEntries(t, bridge.workspaceDir(), 1)
			if entries[0].Content != "[durable] the database is Postgres" || entries[0].SessionKey != "telegram:1" {
				t.Fatalf("journal = %#v", entries)
			}
		})
	}
}

// A manual compaction was archived before it ran, a provider that reports no reason compacted
// nothing the bridge can act on, and a session that is not a Chief session is not ours to
// archive: none of them writes a checkpoint of its own.
func TestChiefCompactionEndWithoutProviderReasonDoesNotArchive(t *testing.T) {
	home, _, msg, _, _ := newChiefArchiveFixture(t)
	rec, err := home.activeAgentForSessionKey(msg.SessionKey)
	if err != nil || rec == nil {
		t.Fatalf("session agent: %v", err)
	}
	other := *rec
	other.ID = "agent-other"
	other.WorkspaceID = "ws-other"
	throwaway := *rec
	throwaway.ID = "agent-throwaway"
	throwaway.Labels = map[string]string{agentlabels.ChiefEphemeralSessionLabel: "true"}
	done := sdk.TimelineItem{Type: "compaction", Status: "completed", Trigger: "auto", CompactionReason: "threshold"}

	for _, tc := range []struct {
		name string
		rec  store.AgentRecord
		item sdk.TimelineItem
	}{
		{"manual", *rec, sdk.TimelineItem{Type: "compaction", Status: "completed", Trigger: "manual", CompactionReason: "manual"}},
		{"no reason", *rec, sdk.TimelineItem{Type: "compaction", Status: "completed", Trigger: "auto"}},
		{"still running", *rec, sdk.TimelineItem{Type: "compaction", Status: "loading", Trigger: "auto", CompactionReason: "threshold"}},
		{"other workspace", other, done},
		{"archiver session", throwaway, done},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bridge, _, _, _, _ := newChiefArchiveFixture(t)
			ran := make(chan struct{}, 1)
			bridge.archiveRunner = func(string) (string, error) {
				ran <- struct{}{}
				return "[durable] the database is Postgres", nil
			}
			bridge.OnAgentStreamItem(tc.rec, tc.item)
			select {
			case <-ran:
				t.Fatalf("%+v started an archive", tc.item)
			case <-time.After(200 * time.Millisecond):
			}
			if _, err := os.Stat(chief.JournalPath(bridge.workspaceDir())); !os.IsNotExist(err) {
				t.Fatalf("%+v journalled something: %v", tc.item, err)
			}
		})
	}
}

// A Chief session may read the journal but never write it: its launch carries the journal and
// its cursors as runtime-owned files, and an agent in another workspace carries none.
func TestChiefSessionLaunchProtectsTheJournalFiles(t *testing.T) {
	bridge, _, _, _, _ := newChiefArchiveFixture(t)
	var captured []providers.LaunchConfig
	original := startProviderSession
	startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		captured = append(captured, cfg)
		return providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd}), nil
	}
	t.Cleanup(func() { startProviderSession = original })

	side, err := bridge.createSideAgent("telegram:2", "side")
	if err != nil || side == nil {
		t.Fatalf("side session: %v", err)
	}
	mp, err := bridge.srv.startOrGetPiAgent(*side)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.srv.discardCreatedAgent(mp, side.ID)

	ws := bridge.workspaceDir()
	want := []string{chief.JournalPath(ws), chief.CursorPath(ws), chief.DreamCursorPath(ws), chief.ArchivePositionPath(ws)}
	if got := captured[len(captured)-1].ProtectedPaths; !slices.Equal(got, want) {
		t.Fatalf("protected paths = %#v, want %#v", got, want)
	}

	other := *side
	other.ID = "agent-other"
	other.WorkspaceID = "ws-other"
	otherMp, err := bridge.srv.startOrGetPiAgent(other)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.srv.discardCreatedAgent(otherMp, other.ID)
	if got := captured[len(captured)-1].ProtectedPaths; len(got) != 0 {
		t.Fatalf("an agent outside the Chief workspace protects %#v", got)
	}
}
