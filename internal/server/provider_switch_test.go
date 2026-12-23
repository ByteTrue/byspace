package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

// This is the public send boundary; both providers are deterministic built-in peers.
func TestProviderSwitchRetainsChatAndStartsTargetOnlyOnSubmit(t *testing.T) {
	s := newAgentCreateTestServer(t)
	cfg := s.store.LoadDaemonConfig()
	cfg["providers"] = map[string]any{"other": map[string]any{"extends": "mock", "enabled": true}}
	if _, err := s.store.SaveDaemonConfigChecked(cfg); err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{ID: "switch-chat", Provider: "mock", Cwd: t.TempDir(), LastStatus: "idle", Labels: map[string]string{}, Config: &store.AgentConfig{Model: func() *string { v := "e2e-fast-stream"; return &v }()}}
	if err := s.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	send := func(text string, sw any) {
		t.Helper()
		sink := &recordingSink{}
		raw, _ := json.Marshal(map[string]any{"agentId": rec.ID, "text": text, "messageId": text, "providerSwitch": sw})
		s.handleSendAgentMessage(t.Context(), sink, raw)
		p := lastSessionPayload[struct {
			Accepted bool   `json:"accepted"`
			Error    string `json:"error"`
		}](t, sink, "send_agent_message_response")
		if !p.Accepted {
			t.Fatalf("send rejected: %s", p.Error)
		}
	}
	send("first turn", nil)
	mp, err := s.ensureAgentLoaded(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := mp.session.WaitForFinish(t.Context()); err != nil {
		t.Fatal(err)
	}
	send("second turn", map[string]any{"provider": "other"})
	read, err := s.historyForRead(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if read.record.Provider != "other" {
		t.Fatalf("provider = %s", read.record.Provider)
	}
	var text strings.Builder
	for _, row := range read.rows {
		text.WriteString(row.Item.Text)
		text.WriteString(row.Item.Content)
	}
	if !strings.Contains(text.String(), "first turn") || !strings.Contains(text.String(), "second turn") || !strings.Contains(text.String(), "Switched") {
		t.Fatalf("lost chat/marker: %s", text.String())
	}
}
