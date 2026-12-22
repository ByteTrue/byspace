package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// A read-only request must never start a provider process: opening the history of an agent whose
// runtime was collected has to cost nothing. The stub fails the test when a launch happens.
func forbidProviderLaunch(t *testing.T, srv *Server) {
	t.Helper()
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		t.Error("a read-only request started a provider process")
		return nil, errors.New("unexpected provider launch")
	}
}

// writePersistedPiSession writes a Pi session file holding one exchange, the only history a
// collected runtime leaves behind.
func writePersistedPiSession(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pi-session.jsonl")
	rows := []string{
		`{"type":"message","id":"m1","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":[{"type":"text","text":"remember the launch code"}]}}`,
		`{"type":"message","id":"m2","timestamp":"2026-01-01T00:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"the launch code is 4411"}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// storedAgent writes one agent record that has no runtime, the state a collected agent is in.
func storedAgent(t *testing.T, srv *Server, id, provider, sessionPath string) store.AgentRecord {
	t.Helper()
	rec := store.AgentRecord{
		ID:             id,
		Provider:       provider,
		Cwd:            t.TempDir(),
		WorkspaceID:    "ws_reads",
		CreatedAt:      "2026-01-01T00:00:00Z",
		UpdatedAt:      "2026-01-01T00:00:00Z",
		LastActivityAt: "2026-01-01T00:00:00Z",
		LastStatus:     "closed",
		Labels:         map[string]string{},
	}
	if sessionPath != "" {
		rec.Persistence = &store.AgentPersistenceHandle{Provider: provider, SessionID: sessionPath, NativeHandle: sessionPath}
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// responsePayload decodes the single response a handler wrote to the sink.
func responsePayload(t *testing.T, sink *recordingSink) map[string]any {
	t.Helper()
	if sink.count() != 1 {
		t.Fatalf("expected one response, got %d", sink.count())
	}
	var frame struct {
		Message struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(sink.texts[0]), &frame); err != nil {
		t.Fatal(err)
	}
	return frame.Message.Payload
}

func responseWindow(t *testing.T, payload map[string]any) (float64, float64, float64) {
	t.Helper()
	window, ok := payload["window"].(map[string]any)
	if !ok {
		t.Fatalf("response has no window: %v", payload)
	}
	minSeq, _ := window["minSeq"].(float64)
	maxSeq, _ := window["maxSeq"].(float64)
	nextSeq, _ := window["nextSeq"].(float64)
	return minSeq, maxSeq, nextSeq
}

func entryItem(t *testing.T, entry any) map[string]any {
	t.Helper()
	row, ok := entry.(map[string]any)
	if !ok {
		t.Fatalf("entry is not an object: %v", entry)
	}
	item, ok := row["item"].(map[string]any)
	if !ok {
		t.Fatalf("entry has no item: %v", row)
	}
	return item
}

func request(t *testing.T, fields map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Opening the history of a collected Pi agent answers from the session file on disk. The runtime
// stays closed and no provider process is started.
func TestFetchAgentTimelineReadsPersistedHistoryWithoutStartingAProvider(t *testing.T) {
	srv := newStubFactoryTestServer(t, "pi", "")
	forbidProviderLaunch(t, srv)
	rec := storedAgent(t, srv, "agent_collected", "pi", writePersistedPiSession(t))

	sink := &recordingSink{}
	srv.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{"requestId": "r1", "agentId": rec.ID}))

	payload := responsePayload(t, sink)
	if payload["error"] != nil {
		t.Fatalf("error = %v, want none", payload["error"])
	}
	agent, _ := payload["agent"].(map[string]any)
	if agent == nil || agent["id"] != rec.ID {
		t.Fatalf("agent = %v, want the stored snapshot", payload["agent"])
	}
	minSeq, maxSeq, nextSeq := responseWindow(t, payload)
	if minSeq != 1 || maxSeq != 2 || nextSeq != 3 {
		t.Fatalf("window = %v/%v/%v, want 1/2/3", minSeq, maxSeq, nextSeq)
	}
	entries, _ := payload["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("entries = %v, want the two persisted rows", entries)
	}
	if item := entryItem(t, entries[0]); item["type"] != "user_message" || item["text"] != "remember the launch code" {
		t.Fatalf("first entry = %v", item)
	}
	if item := entryItem(t, entries[1]); item["type"] != "assistant_message" || item["text"] != "the launch code is 4411" {
		t.Fatalf("second entry = %v", item)
	}
	if payload["epoch"] != srv.epoch {
		t.Fatalf("epoch = %v, want %q", payload["epoch"], srv.epoch)
	}
}

// A provider whose history only its own process can read has nothing to answer with while the
// runtime is collected: the response is an empty window, not an error.
func TestFetchAgentTimelineWithoutAReadableSessionFileReturnsAnEmptyWindow(t *testing.T) {
	srv := newStubFactoryTestServer(t, "codex", "")
	forbidProviderLaunch(t, srv)
	rec := storedAgent(t, srv, "agent_codex", "codex", writePersistedPiSession(t))

	sink := &recordingSink{}
	srv.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{"requestId": "r1", "agentId": rec.ID}))

	payload := responsePayload(t, sink)
	if payload["error"] != nil {
		t.Fatalf("error = %v, want none", payload["error"])
	}
	agent, _ := payload["agent"].(map[string]any)
	if agent == nil || agent["id"] != rec.ID {
		t.Fatalf("agent = %v, want the stored snapshot", payload["agent"])
	}
	minSeq, maxSeq, nextSeq := responseWindow(t, payload)
	if minSeq != 0 || maxSeq != 0 || nextSeq != 0 {
		t.Fatalf("window = %v/%v/%v, want an empty window", minSeq, maxSeq, nextSeq)
	}
	if entries, _ := payload["entries"].([]any); len(entries) != 0 {
		t.Fatalf("entries = %v, want none", entries)
	}
}

// An agent that cannot be resumed keeps saying why: unknown and archived agents report an error
// with no snapshot, exactly as they did when a fetch loaded them.
func TestFetchAgentTimelineKeepsReportingAgentsThatCannotBeResumed(t *testing.T) {
	srv := newStubFactoryTestServer(t, "pi", "")
	forbidProviderLaunch(t, srv)
	archived := storedAgent(t, srv, "agent_archived", "pi", writePersistedPiSession(t))
	stamp := "2026-01-02T00:00:00Z"
	archived.ArchivedAt = &stamp
	if err := srv.store.UpsertAgent(archived); err != nil {
		t.Fatal(err)
	}

	for name, agentID := range map[string]string{"unknown": "missing", "archived": archived.ID} {
		t.Run(name, func(t *testing.T) {
			sink := &recordingSink{}
			srv.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{"requestId": "r1", "agentId": agentID}))

			payload := responsePayload(t, sink)
			if payload["agent"] != nil {
				t.Fatalf("agent = %v, want none", payload["agent"])
			}
			if msg, _ := payload["error"].(string); msg == "" {
				t.Fatalf("the error must say why: %v", payload)
			}
		})
	}
}

// A collection that is closing the runtime holds a gate. The read waits for the release and then
// answers from disk instead of resurrecting the runtime that was on its way out.
func TestFetchAgentTimelineWaitsForACollectionInFlightAndNeverResumes(t *testing.T) {
	srv := newStubFactoryTestServer(t, "pi", "")
	forbidProviderLaunch(t, srv)
	rec := storedAgent(t, srv, "agent_collecting", "pi", writePersistedPiSession(t))

	gate := make(chan struct{})
	srv.mu.Lock()
	if srv.idleGates == nil {
		srv.idleGates = make(map[string]chan struct{})
	}
	srv.idleGates[rec.ID] = gate
	srv.mu.Unlock()

	sink := &recordingSink{}
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		srv.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{"requestId": "r1", "agentId": rec.ID}))
	}()
	select {
	case <-answered:
		t.Fatal("the read answered while a collection was closing the runtime")
	case <-time.After(100 * time.Millisecond):
	}

	srv.releaseIdleGate(rec.ID, gate)
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("the read never answered after the collection released the runtime")
	}

	payload := responsePayload(t, sink)
	if payload["error"] != nil {
		t.Fatalf("error = %v, want none", payload["error"])
	}
	if entries, _ := payload["entries"].([]any); len(entries) != 2 {
		t.Fatalf("entries = %v, want the two persisted rows", entries)
	}
}

// The composer's command list is a read: a collected agent answers with no provider commands
// rather than launching its provider to ask.
func TestListCommandsDoesNotResumeACollectedRuntime(t *testing.T) {
	srv := newStubFactoryTestServer(t, "pi", "")
	forbidProviderLaunch(t, srv)
	rec := storedAgent(t, srv, "agent_collected", "pi", writePersistedPiSession(t))

	commands, errText := srv.listCommands(context.Background(), rec.ID, nil)
	if errText != nil {
		t.Fatalf("error = %v, want none", errText)
	}
	if len(commands) != 0 {
		t.Fatalf("commands = %v, want none", commands)
	}

	if _, errText := srv.listCommands(context.Background(), "missing", nil); errText == nil {
		t.Fatal("an unknown agent still has to report why")
	}
}

func TestProviderSubagentsListDoesNotResumeACollectedRuntime(t *testing.T) {
	srv := newStubFactoryTestServer(t, "pi", "")
	forbidProviderLaunch(t, srv)
	rec := storedAgent(t, srv, "agent_collected", "pi", writePersistedPiSession(t))

	sink := &recordingSink{}
	srv.handleProviderSubagentsList(context.Background(), sink, request(t, map[string]any{"requestId": "r1", "parentAgentId": rec.ID}))

	payload := responsePayload(t, sink)
	if payload["error"] != nil {
		t.Fatalf("error = %v, want none", payload["error"])
	}
	if subagents, _ := payload["subagents"].([]any); len(subagents) != 0 {
		t.Fatalf("subagents = %v, want none", subagents)
	}

	sink = &recordingSink{}
	srv.handleProviderSubagentsList(context.Background(), sink, request(t, map[string]any{"requestId": "r2", "parentAgentId": "missing"}))
	if msg, _ := responsePayload(t, sink)["error"].(string); msg == "" {
		t.Fatal("an unknown parent still has to report why")
	}
}

func TestProviderSubagentTimelineDoesNotResumeACollectedRuntime(t *testing.T) {
	srv := newStubFactoryTestServer(t, "pi", "")
	forbidProviderLaunch(t, srv)
	rec := storedAgent(t, srv, "agent_collected", "pi", writePersistedPiSession(t))

	sink := &recordingSink{}
	srv.handleProviderSubagentTimeline(context.Background(), sink, request(t, map[string]any{
		"requestId": "r1", "parentAgentId": rec.ID, "subagentId": "sub_1",
	}))

	payload := responsePayload(t, sink)
	if payload["error"] != nil {
		t.Fatalf("error = %v, want none", payload["error"])
	}
	if rows, _ := payload["rows"].([]any); len(rows) != 0 {
		t.Fatalf("rows = %v, want none", rows)
	}
	minSeq, maxSeq, nextSeq := responseWindow(t, payload)
	if minSeq != 0 || maxSeq != 0 || nextSeq != 0 {
		t.Fatalf("window = %v/%v/%v, want an empty window", minSeq, maxSeq, nextSeq)
	}
}

func TestListTimelinePromptsDoesNotResumeACollectedRuntime(t *testing.T) {
	srv := newStubFactoryTestServers(t, "pi", "codex")
	forbidProviderLaunch(t, srv)
	rec := storedAgent(t, srv, "agent_collected", "pi", writePersistedPiSession(t))
	other := storedAgent(t, srv, "agent_codex", "codex", writePersistedPiSession(t))

	sink := &recordingSink{}
	srv.handleAgentParityOps(context.Background(), sink, "agent.timeline.list_prompts.request", request(t, map[string]any{
		"requestId": "r1", "agentId": rec.ID,
	}))
	payload := responsePayload(t, sink)
	if payload["error"] != nil {
		t.Fatalf("error = %v, want none", payload["error"])
	}
	prompts, _ := payload["prompts"].([]any)
	if len(prompts) != 1 {
		t.Fatalf("prompts = %v, want the one persisted user message", prompts)
	}
	first, _ := prompts[0].(map[string]any)
	if preview, _ := first["preview"].(string); !strings.Contains(preview, "remember the launch code") {
		t.Fatalf("preview = %v", first["preview"])
	}

	sink = &recordingSink{}
	srv.handleAgentParityOps(context.Background(), sink, "agent.timeline.list_prompts.request", request(t, map[string]any{
		"requestId": "r2", "agentId": other.ID,
	}))
	payload = responsePayload(t, sink)
	if payload["error"] != nil {
		t.Fatalf("error = %v, want none", payload["error"])
	}
	if prompts, _ := payload["prompts"].([]any); len(prompts) != 0 {
		t.Fatalf("prompts = %v, want none", prompts)
	}
}

func TestForkContextDoesNotResumeACollectedRuntime(t *testing.T) {
	srv := newStubFactoryTestServers(t, "pi", "codex")
	forbidProviderLaunch(t, srv)
	rec := storedAgent(t, srv, "agent_collected", "pi", writePersistedPiSession(t))
	other := storedAgent(t, srv, "agent_codex", "codex", writePersistedPiSession(t))

	sink := &recordingSink{}
	srv.handleAgentParityOps(context.Background(), sink, "agent.fork_context.request", request(t, map[string]any{
		"requestId": "r1", "agentId": rec.ID,
	}))
	payload := responsePayload(t, sink)
	if payload["error"] != nil {
		t.Fatalf("error = %v, want none", payload["error"])
	}
	if count, _ := payload["itemCount"].(float64); count != 2 {
		t.Fatalf("itemCount = %v, want 2", payload["itemCount"])
	}
	attachment, _ := payload["attachment"].(map[string]any)
	text, _ := attachment["text"].(string)
	if !strings.Contains(text, "remember the launch code") || !strings.Contains(text, "the launch code is 4411") {
		t.Fatalf("attachment lost the persisted history: %v", attachment)
	}

	sink = &recordingSink{}
	srv.handleAgentParityOps(context.Background(), sink, "agent.fork_context.request", request(t, map[string]any{
		"requestId": "r2", "agentId": other.ID,
	}))
	// A fork that silently carried no history would hand the new agent an empty conversation the
	// user believes is the old one, so an unreadable history is reported instead.
	if msg, _ := responsePayload(t, sink)["error"].(string); msg == "" {
		t.Fatal("a fork without readable history has to report why")
	}
}

// Leaving a collected Chief session archives what its session file still holds, without waking the
// provider to read the transcript.
func TestChiefBackgroundArchiveDoesNotResumeACollectedRuntime(t *testing.T) {
	home := t.TempDir()
	configureStubFactoryProvider(t, home, "pi", "")
	srv := newTestServer(t, home)
	forbidProviderLaunch(t, srv)
	bridge := newChiefBridge(srv)
	srv.chief = bridge
	rec, err := bridge.createSideAgent("telegram:1", "Collected")
	if err != nil {
		t.Fatal(err)
	}
	sessionPath := writePersistedPiSession(t)
	rec.Persistence = &store.AgentPersistenceHandle{Provider: "pi", SessionID: sessionPath, NativeHandle: sessionPath}
	// The idle collector is what closes a runtime, and it stamps the closed status on the stored
	// record. A read must not resume a runtime that was collected; one that was merely never opened
	// still has to be, because its history may live only in its provider.
	rec.LastStatus = "closed"
	if err := srv.store.UpsertAgent(*rec); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var archived []string
	bridge.archiveRunner = func(prompt string) (string, error) {
		mu.Lock()
		archived = append(archived, prompt)
		mu.Unlock()
		return "[durable] the launch code is 4411", nil
	}

	bridge.archiveSessionInBackground("telegram:1")

	deadline := time.Now().Add(5 * time.Second)
	for {
		entries, readErr := chief.ReadJournal(bridge.workspaceDir())
		if readErr == nil && len(entries) == 1 {
			if entries[0].Content != "[durable] the launch code is 4411" || entries[0].SessionKey != "telegram:1" {
				t.Fatalf("journal = %#v", entries)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no checkpoint was journalled: %v", readErr)
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(archived) != 1 {
		t.Fatalf("archiver ran %d times, want 1", len(archived))
	}
	if !strings.Contains(archived[0], "remember the launch code") || !strings.Contains(archived[0], "the launch code is 4411") {
		t.Fatalf("archiver prompt lost what was said: %s", archived[0])
	}
}

// coldProviderSession is a provider session whose history only exists inside its process: nothing
// on disk can answer for it.
type coldProviderSession struct {
	*idleStubSession
}

func (s *coldProviderSession) StreamSeq() int {
	rows := s.Timeline()
	if len(rows) == 0 {
		return 0
	}
	return rows[len(rows)-1].SeqEnd
}

func (s *coldProviderSession) GetCommands(context.Context) ([]sdk.SlashCommand, error) {
	return []sdk.SlashCommand{{Name: "cold"}}, nil
}

// coldAgent stores an agent that has no runtime because the daemon has not opened it yet — after a
// restart, say — and not because its runtime was collected.
func coldAgent(t *testing.T, srv *Server, id, provider string) store.AgentRecord {
	t.Helper()
	rec := storedAgent(t, srv, id, provider, "")
	rec.LastStatus = "idle"
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// resumeProvider replaces the launch seam with a session that holds one exchange in memory, and
// counts how often a request started it.
func resumeProvider(t *testing.T, srv *Server) *int {
	t.Helper()
	launches := 0
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		launches++
		sess := &coldProviderSession{idleStubSession: &idleStubSession{}}
		sess.SeedTimeline([]sdk.TimelineEntry{
			{Seq: 1, SeqEnd: 1, Timestamp: "2026-01-01T00:00:00Z", Item: sdk.TimelineItem{Type: "user_message", Text: "remember the launch code"}},
			{Seq: 2, SeqEnd: 2, Timestamp: "2026-01-01T00:00:01Z", Item: sdk.TimelineItem{Type: "assistant_message", Text: "the launch code is 4411"}},
		})
		return sess, nil
	}
	return &launches
}

// An agent without a runtime because the daemon never opened it is not a collected agent: its
// provider may be the only place its history exists, so opening its history still loads it.
func TestFetchAgentTimelineResumesAnAgentThatWasNotCollected(t *testing.T) {
	srv := newStubFactoryTestServer(t, "codex", "")
	launches := resumeProvider(t, srv)
	rec := coldAgent(t, srv, "agent_cold", "codex")

	sink := &recordingSink{}
	srv.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{"requestId": "r1", "agentId": rec.ID}))

	payload := responsePayload(t, sink)
	if payload["error"] != nil {
		t.Fatalf("error = %v, want none", payload["error"])
	}
	entries, _ := payload["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("entries = %v, want the history the provider holds", entries)
	}
	if item := entryItem(t, entries[1]); item["text"] != "the launch code is 4411" {
		t.Fatalf("second entry = %v", item)
	}
	if *launches != 1 {
		t.Fatalf("provider launches = %d, want 1", *launches)
	}
}

func TestListCommandsResumesAnAgentThatWasNotCollected(t *testing.T) {
	srv := newStubFactoryTestServer(t, "codex", "")
	launches := resumeProvider(t, srv)
	rec := coldAgent(t, srv, "agent_cold", "codex")

	commands, errMsg := srv.listCommands(context.Background(), rec.ID, nil)
	if errMsg != nil {
		t.Fatalf("error = %v, want none", errMsg)
	}
	if len(commands) != 1 || commands[0].Name != "cold" {
		t.Fatalf("commands = %v, want the provider's own", commands)
	}
	if *launches != 1 {
		t.Fatalf("provider launches = %d, want 1", *launches)
	}
}

func TestProviderSubagentsListResumesAnAgentThatWasNotCollected(t *testing.T) {
	srv := newStubFactoryTestServer(t, "codex", "")
	launches := resumeProvider(t, srv)
	rec := coldAgent(t, srv, "agent_cold", "codex")

	sink := &recordingSink{}
	srv.handleProviderSubagentsList(context.Background(), sink, request(t, map[string]any{"requestId": "r1", "parentAgentId": rec.ID}))

	payload := responsePayload(t, sink)
	if payload["error"] != nil {
		t.Fatalf("error = %v, want none", payload["error"])
	}
	if *launches != 1 {
		t.Fatalf("provider launches = %d, want 1", *launches)
	}
}

func TestForkContextResumesAnAgentThatWasNotCollected(t *testing.T) {
	srv := newStubFactoryTestServer(t, "codex", "")
	launches := resumeProvider(t, srv)
	rec := coldAgent(t, srv, "agent_cold", "codex")

	sink := &recordingSink{}
	srv.handleAgentParityOps(context.Background(), sink, "agent.fork_context.request", request(t, map[string]any{"requestId": "r1", "agentId": rec.ID}))

	payload := responsePayload(t, sink)
	if payload["error"] != nil {
		t.Fatalf("error = %v, want none", payload["error"])
	}
	if count, _ := payload["itemCount"].(float64); count != 2 {
		t.Fatalf("itemCount = %v, want 2", payload["itemCount"])
	}
	if *launches != 1 {
		t.Fatalf("provider launches = %d, want 1", *launches)
	}
}

func TestChiefBackgroundArchiveResumesASessionThatWasNotCollected(t *testing.T) {
	home := t.TempDir()
	configureStubFactoryProvider(t, home, "pi", "")
	srv := newTestServer(t, home)
	launches := resumeProvider(t, srv)
	bridge := newChiefBridge(srv)
	srv.chief = bridge
	rec, err := bridge.createSideAgent("side:1", "Cold")
	if err != nil {
		t.Fatal(err)
	}
	rec.LastStatus = "idle"
	if err := srv.store.UpsertAgent(*rec); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var archived []string
	bridge.archiveRunner = func(prompt string) (string, error) {
		mu.Lock()
		archived = append(archived, prompt)
		mu.Unlock()
		return "[durable] the launch code is 4411", nil
	}

	bridge.archiveSessionInBackground("side:1")

	deadline := time.Now().Add(5 * time.Second)
	for {
		entries, readErr := chief.ReadJournal(bridge.workspaceDir())
		if readErr == nil && len(entries) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no checkpoint was journalled: %v", readErr)
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(archived) != 1 {
		t.Fatalf("archiver ran %d times, want 1", len(archived))
	}
	if !strings.Contains(archived[0], "remember the launch code") || !strings.Contains(archived[0], "the launch code is 4411") {
		t.Fatalf("archiver prompt lost what was said: %s", archived[0])
	}
	if *launches != 1 {
		t.Fatalf("provider launches = %d, want 1", *launches)
	}
}
