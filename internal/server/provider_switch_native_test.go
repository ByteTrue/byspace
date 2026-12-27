package server

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

type switchPeerFixture struct {
	server                                     *Server
	id, home, targetGate, sourceLog, targetLog string
}

func newSwitchPeerFixture(t *testing.T) switchPeerFixture {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../../web/e2e/fixtures/provider-switch.mjs")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	sourceLog, targetLog := filepath.Join(home, "source.log"), filepath.Join(home, "target.log")
	gate := filepath.Join(home, "target.gate")
	config := map[string]any{"providers": map[string]any{}}
	for label, log := range map[string]string{"source": sourceLog, "target": targetLog} {
		g := filepath.Join(home, "source.gate")
		if label == "target" {
			g = gate
		}
		config["providers"].(map[string]any)[label] = map[string]any{"extends": "acp", "command": []any{node, script, label, log, filepath.Join(home, label+".json"), g}}
	}
	if _, err = store.New(home).SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	s := newAgentCreateTestServerAt(t, home)
	rec := createTestAgent(t, s, map[string]any{"config": map[string]any{"provider": "source", "cwd": t.TempDir()}})
	return switchPeerFixture{s, rec.ID, home, gate, sourceLog, targetLog}
}

func (f switchPeerFixture) send(t *testing.T, id, text string, choice any, behavior string) (bool, string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"agentId": f.id, "text": text, "messageId": id, "providerSwitch": choice, "activeTurnBehavior": behavior})
	sink := &recordingSink{}
	f.server.handleSendAgentMessage(t.Context(), sink, raw)
	p := lastSessionPayload[struct {
		Accepted bool   `json:"accepted"`
		Error    string `json:"error"`
	}](t, sink, "agent.message.send.response")
	return p.Accepted, p.Error
}

func (f switchPeerFixture) finish(t *testing.T) {
	t.Helper()
	mp, err := f.server.ensureAgentLoaded(f.id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err = mp.session.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 5*time.Second, func() bool {
		f.server.mu.Lock()
		defer f.server.mu.Unlock()
		return mp.settlingTurns == 0 && mp.recordSnapshot().LastStatus == "idle"
	}, "provider completion callbacks settled")
	// This same persistence barrier is used by archive/reload, not a test-only timeline path.
	if err = f.server.syncPiPersistenceChecked(mp); err != nil {
		t.Fatal(err)
	}
}

func TestProviderSwitchNativeContextAndRecovery(t *testing.T) {
	f := newSwitchPeerFixture(t)
	first := "private source tail " + strings.Repeat("bounded context ", 2000)
	if ok, err := f.send(t, "one", first, nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	if ok, err := f.send(t, "two", "continue here", map[string]any{"provider": "target", "model": "alt", "thinkingOptionId": "high"}, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	read, err := f.server.historyForRead(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if read.record.Provider != "target" {
		t.Fatalf("provider=%s", read.record.Provider)
	}
	if len(read.record.ProviderHistory.Previous) != 1 || read.record.ProviderHistory.Previous[0].Persistence == nil {
		t.Fatal("previous native session was not retained")
	}
	var users, markers int
	for _, row := range dedupeSubmittedPrompts(read.rows) {
		if row.Item.Type == "user_message" {
			users++
			if strings.Contains(row.Item.Text, "chat-history-summary") {
				t.Fatal("handoff leaked into user text")
			}
		}
		if row.Item.CustomType == "byspace-provider-switch" {
			markers++
		}
	}
	if users != 2 || markers != 1 {
		t.Fatalf("users=%d markers=%d", users, markers)
	}
	bytes, err := os.ReadFile(f.targetLog)
	if err != nil {
		t.Fatal(err)
	}
	var prompts []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(bytes)), "\n") {
		var msg map[string]any
		_ = json.Unmarshal([]byte(line), &msg)
		if msg["method"] == "session/prompt" {
			prompts = append(prompts, msg)
		}
	}
	if len(prompts) != 1 {
		t.Fatalf("target prompts=%d", len(prompts))
	}
	blocks := prompts[0]["params"].(map[string]any)["prompt"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("prompt blocks=%#v", blocks)
	}
	handoff := blocks[0].(map[string]any)["resource"].(map[string]any)["text"].(string)
	if len(handoff) > 24000 || !strings.Contains(handoff, "Earlier history omitted") {
		t.Fatalf("handoff not bounded: %d", len(handoff))
	}
	if blocks[1].(map[string]any)["text"] != "continue here" {
		t.Fatal("user prompt changed")
	}
	// A previous native session still belongs to this chat and cannot be imported as another Agent.
	previous := read.record.ProviderHistory.Previous[0]
	sink := &recordingSink{}
	raw, _ := json.Marshal(map[string]any{"provider": previous.Provider, "providerHandleId": previous.Persistence.SessionID, "cwd": read.record.Cwd})
	f.server.handleImportAgent(t.Context(), sink, raw)
	status := lastSessionPayload[struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}](t, sink, "agent.import.response")
	if status.Status != "agent_create_failed" || !strings.Contains(status.Error, "already imported") {
		t.Fatalf("previous session lost ownership: %+v", status)
	}
	// Delivery retry must not switch or run a turn twice.
	if ok, err := f.send(t, "two", "continue here", map[string]any{"provider": "target", "model": "alt", "thinkingOptionId": "high"}, ""); !ok {
		t.Fatal(err)
	}
	// The rewind guard runs before touching the native provider.
	mp, _ := f.server.ensureAgentLoaded(f.id)
	if err := f.server.rewindConversation(t.Context(), mp, "one", "conversation"); err == nil || !strings.Contains(err.Error(), "latest provider switch") {
		t.Fatalf("rewind=%v", err)
	}
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	restored := newAgentCreateTestServerAt(t, f.home)
	read, err = restored.historyForRead(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if read.record.Provider != "target" || len(read.record.ProviderHistory.Previous) != 1 || len(read.rows) < 5 {
		t.Fatalf("reload lost chat: %#v", read)
	}
	f.server = restored
	if ok, err := f.send(t, "resumed", "resume same native target", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	sink = &recordingSink{}
	archiveRequest, _ := json.Marshal(map[string]any{"agentId": f.id})
	restored.handleArchiveAgent(t.Context(), sink, archiveRequest)
	read, err = restored.historyForRead(f.id)
	if err != nil || read.record.ArchivedAt == nil {
		t.Fatalf("archived history unavailable: %v", err)
	}
	if ok, err := f.send(t, "unarchived", "after archive", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	read, err = restored.historyForRead(f.id)
	if err != nil {
		t.Fatal(err)
	}
	markers = 0
	for _, row := range read.rows {
		if row.Item.CustomType == "byspace-provider-switch" {
			markers++
		}
	}
	if markers != 1 {
		t.Fatalf("reload/archive duplicated marker: %d", markers)
	}
}
