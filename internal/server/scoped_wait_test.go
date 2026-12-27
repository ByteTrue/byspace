package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

type scopedWaitSession struct{ idleStubSession }

func (s *scopedWaitSession) RewindCapabilities() providers.RewindCapabilities {
	return providers.RewindCapabilities{Conversation: true}
}
func (s *scopedWaitSession) TreeEntryForMessage(id string) (string, bool)     { return id, true }
func (s *scopedWaitSession) RewindConversation(context.Context, string) error { return nil }
func (s *scopedWaitSession) SeedTimeline(rows []sdk.TimelineEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timeline = rows
}

func TestScopedWaitAcrossRestart(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := []string{binary, "-test.run=^TestScopedPiProcess$", "--", "scoped-wait-fixture", " argument with spaces "}
	peerLog := filepath.Join(t.TempDir(), "unexpected-peer-launches")
	srv := newConfiguredFactoryTestServer(t, "pi", command, map[string]any{"BYSPACE_SCOPED_PI": "1", "BYSPACE_SCOPED_PI_LOG": peerLog, "SCOPED_PI_MODEL": "fixture"})
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		requireConfiguredFactoryLaunch(t, cfg, "pi", command)
		return &scopedWaitSession{}, nil
	}
	rec := store.AgentRecord{ID: "worker", Provider: "pi", Cwd: t.TempDir(), LastStatus: "idle"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := srv.ensureAgentLoaded(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	request := func(kind string, turn map[string]string) map[string]any {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"type": kind + ".request", "requestId": "cli", "agentId": rec.ID, "turn": turn, "timeoutMs": 100})
		if err != nil {
			t.Fatal(err)
		}
		sink := &recordingSink{}
		srv.handleSessionMessage(t.Context(), sink, raw)
		return decodeLastSessionPayload(t, sink, kind+".response")
	}
	// ACP numbers turns from one in every new process, even when history is retained.
	complete := func(mp *managedAgent, message string) string {
		t.Helper()
		session := mp.session.(*scopedWaitSession)
		session.emit(map[string]any{"type": "byspace_turn_started", "turnId": "turn_1"})
		session.SeedTimeline(append(session.Timeline(),
			sdk.TimelineEntry{TurnID: "turn_1", Item: sdk.TimelineItem{Type: "user_message", MessageID: message, OptimisticMessageID: message}},
			sdk.TimelineEntry{TurnID: "turn_1", Item: sdk.TimelineItem{Type: "assistant_message", Text: message + " answer"}},
		))
		session.emit(map[string]any{"type": "byspace_turn_completed", "turnId": "turn_1"})
		id, _ := request("agent.get", nil)["turnId"].(string)
		got := request("agent.wait_for_finish", map[string]string{"turnId": id})
		if id == "" || got["turnId"] != id || got["state"] != "completed" || got["lastMessage"] != message+" answer" {
			t.Fatalf("wait for inspected turn %q: %v", id, got)
		}
		return id
	}
	old := complete(mp, "old")
	next, err := srv.restartAgentSession(t.Context(), mp)
	if err != nil {
		t.Fatal(err)
	}
	fresh := complete(next, "fresh")
	if got := request("agent.wait_for_finish", map[string]string{"messageId": "old"}); got["state"] != "unknown" || got["lastMessage"] != nil {
		t.Errorf("retained message returned %v: %v", got["state"], got["lastMessage"])
	}
	if got := request("agent.wait_for_finish", map[string]string{"messageId": "fresh"}); got["state"] != "completed" || got["turnId"] != fresh {
		t.Errorf("fresh message: %v", got)
	}
	if old == fresh {
		t.Errorf("inspect reused %q after restart", old)
	}
	for _, target := range []string{old, "turn_1"} {
		got := request("agent.wait_for_finish", map[string]string{"turnId": target})
		if got["state"] != "unknown" || got["lastMessage"] != nil {
			t.Errorf("stale or ambiguous turn %q: %v", target, got)
		}
	}
	silent, err := srv.restartAgentSession(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	session := silent.session.(*scopedWaitSession)
	session.emit(map[string]any{"type": "byspace_turn_started", "turnId": "turn_1"})
	session.emit(map[string]any{"type": "byspace_turn_completed", "turnId": "turn_1"})
	if got := request("agent.wait_for_finish", map[string]string{}); got["state"] != "completed" || got["lastMessage"] != nil {
		t.Errorf("turn without an answer returned %v: %v", got["state"], got["lastMessage"])
	}
	// Rewinding into the restored prefix must not hide subsequent live rows.
	rewound, err := srv.restartAgentSession(t.Context(), silent)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.rewindConversation(t.Context(), rewound, "old", "conversation"); err != nil {
		t.Fatal(err)
	}
	complete(rewound, "replacement")
	if data, err := os.ReadFile(peerLog); !os.IsNotExist(err) {
		t.Fatalf("in-memory factory unexpectedly launched a provider: %s (%v)", data, err)
	}
}
