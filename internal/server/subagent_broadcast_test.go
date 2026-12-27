package server

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

type subagentStubSession struct {
	providers.ManagedSession
	mu            sync.Mutex
	emit          func(map[string]any)
	subagents     []sdk.SubagentDescriptor
	listCallCount int
}

func (s *subagentStubSession) GetState(context.Context) (*sdk.SessionState, error) {
	return &sdk.SessionState{}, nil
}

func (s *subagentStubSession) OnEvent(fn func(map[string]any)) func() {
	s.mu.Lock()
	s.emit = fn
	s.mu.Unlock()
	return func() {}
}

func (s *subagentStubSession) ListSubagents(string) []sdk.SubagentDescriptor {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listCallCount++
	return append([]sdk.SubagentDescriptor(nil), s.subagents...)
}

func (s *subagentStubSession) listCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listCallCount
}

func (s *subagentStubSession) setSubagents(list ...sdk.SubagentDescriptor) {
	s.mu.Lock()
	s.subagents = append([]sdk.SubagentDescriptor(nil), list...)
	s.mu.Unlock()
}

func (s *subagentStubSession) emitEvent(ev map[string]any) {
	s.mu.Lock()
	fn := s.emit
	s.mu.Unlock()
	fn(ev)
}

type subagentBroadcastFixture struct {
	srv  *Server
	mp   *managedAgent
	stub *subagentStubSession
	sink *recordingSink
	rec  store.AgentRecord
}

func newSubagentBroadcastFixture(t *testing.T, id, provider string) *subagentBroadcastFixture {
	t.Helper()
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		provider: map[string]any{"enabled": true},
	}}); err != nil {
		t.Fatal(err)
	}
	stub := &subagentStubSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: t.TempDir()}),
	}
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		return stub, nil
	}
	rec := store.AgentRecord{ID: id, Cwd: t.TempDir(), Provider: provider, LastStatus: "running"}
	if err := srv.Store().UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := srv.ensureAgentLoaded(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.mu.Lock()
	srv.connections[sink] = true
	srv.mu.Unlock()
	return &subagentBroadcastFixture{srv: srv, mp: mp, stub: stub, sink: sink, rec: rec}
}

func subagentBroadcastUpdates(t *testing.T, sink *recordingSink) []map[string]any {
	t.Helper()
	sink.mu.Lock()
	texts := append([]string(nil), sink.texts...)
	sink.mu.Unlock()
	var updates []map[string]any
	for _, raw := range texts {
		var env struct {
			Type    string `json:"type"`
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(raw), &env); err != nil {
			t.Fatalf("unmarshal frame: %v", err)
		}
		if env.Type == "session" && env.Message.Type == "agent.provider_subagents.update" {
			updates = append(updates, env.Message.Payload)
		}
	}
	return updates
}

func TestSubagentBroadcastDeduplicatesUnchangedDescriptors(t *testing.T) {
	f := newSubagentBroadcastFixture(t, "parent-1", "pi")

	title := "Explore repo"
	sub := sdk.SubagentDescriptor{
		ID:            "sub-1",
		ParentAgentID: f.rec.ID,
		Provider:      "pi",
		Title:         &title,
		Status:        "running",
		CreatedAt:     "2026-12-22T01:00:00Z",
		UpdatedAt:     "2026-12-22T01:00:00Z",
	}

	// Repeated identical upserts and batch syncs must emit only once.
	for i := 0; i < 5; i++ {
		f.stub.emitEvent(map[string]any{"type": "subagent_upsert", "subagent": sub})
	}
	f.srv.publishSubagents(f.mp, f.rec.ID, []sdk.SubagentDescriptor{sub})
	if got := len(subagentBroadcastUpdates(t, f.sink)); got != 1 {
		t.Fatalf("got %d subagent updates for unchanged descriptor, want 1", got)
	}

	// Real status change must propagate once.
	sub.Status = "completed"
	sub.UpdatedAt = "2026-12-22T01:00:05Z"
	f.stub.emitEvent(map[string]any{"type": "subagent_upsert", "subagent": sub})
	f.srv.publishSubagents(f.mp, f.rec.ID, []sdk.SubagentDescriptor{sub})

	// Real UpdatedAt-only change must still propagate for live panel refreshes.
	sub.UpdatedAt = "2026-12-22T01:00:06Z"
	f.stub.emitEvent(map[string]any{"type": "subagent_upsert", "subagent": sub})

	// Clearing after a failed idle-close remove broadcast must re-publish unchanged rows.
	f.mp.clearPublishedSubagents()
	f.srv.publishSubagents(f.mp, f.rec.ID, []sdk.SubagentDescriptor{sub})

	updates := subagentBroadcastUpdates(t, f.sink)
	if len(updates) != 4 {
		t.Fatalf("got %d subagent updates, want 4", len(updates))
	}
	second, _ := updates[1]["subagent"].(map[string]any)
	if second["status"] != "completed" {
		t.Fatalf("second update status = %v, want completed", second["status"])
	}
}

func TestNonPiStreamTimelineDoesNotPollListSubagents(t *testing.T) {
	f := newSubagentBroadcastFixture(t, "parent-claude", "claude")

	f.stub.emitEvent(map[string]any{
		"type":   "byspace_stream_timeline",
		"seq":    1,
		"turnId": "t1",
		"item":   sdk.TimelineItem{Type: "assistant_message", Text: "streaming token"},
	})
	if got := f.stub.listCalls(); got != 0 {
		t.Fatalf("non-Pi byspace_stream_timeline called ListSubagents %d times, want 0", got)
	}

	title := "Child"
	f.stub.setSubagents(sdk.SubagentDescriptor{
		ID:            "sub-claude-1",
		ParentAgentID: f.rec.ID,
		Provider:      "claude",
		Title:         &title,
		Status:        "running",
		CreatedAt:     "2026-12-22T01:00:00Z",
		UpdatedAt:     "2026-12-22T01:00:00Z",
	})
	f.stub.emitEvent(map[string]any{"type": "tool_execution_start"})
	f.stub.emitEvent(map[string]any{"type": "tool_execution_end"})
	if got := f.stub.listCalls(); got != 2 {
		t.Fatalf("non-Pi tool execution events called ListSubagents %d times, want 2", got)
	}
	if got := len(subagentBroadcastUpdates(t, f.sink)); got != 1 {
		t.Fatalf("non-Pi tool execution events emitted %d subagent updates for unchanged descriptor, want 1", got)
	}
}
