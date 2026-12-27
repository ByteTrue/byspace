package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func archivedSwitchFixture(t *testing.T) (switchPeerFixture, store.AgentRecord) {
	t.Helper()
	f := newSwitchPeerFixture(t)
	if ok, err := f.send(t, "source", "source history", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	if ok, err := f.send(t, "target", "target history", map[string]any{"provider": "target"}, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	raw, _ := json.Marshal(map[string]any{"agentId": f.id})
	f.server.handleArchiveAgent(t.Context(), &recordingSink{}, raw)
	rec, err := f.server.store.GetAgent(f.id)
	if err != nil || rec.ArchivedAt == nil {
		t.Fatal("not archived", err)
	}
	return f, rec.Clone()
}

func TestProviderSwitchArchivedHistoricalImportCannotResumeCurrentSegment(t *testing.T) {
	f, before := archivedSwitchFixture(t)
	previous := before.ProviderHistory.Previous[0]
	if !f.server.providerSessionAlreadyImported(previous.Provider, previous.Persistence.SessionID) {
		t.Error("archived historical native handle lost ownership")
	}
	if f.server.archivedProviderSession(previous.Provider, previous.Persistence.SessionID) != nil {
		t.Error("historical identity selected the current archived segment")
	}
	raw, _ := json.Marshal(map[string]any{"provider": previous.Provider, "providerHandleId": previous.Persistence.SessionID, "cwd": before.Cwd})
	sink := &recordingSink{}
	f.server.handleImportAgent(t.Context(), sink, raw)
	status := lastSessionPayload[struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}](t, sink, "agent.import.response")
	if status.Status != "agent_create_failed" || !strings.Contains(status.Error, "already imported") {
		t.Fatalf("historical import resumed wrong session: %+v", status)
	}
	after, err := f.server.store.GetAgent(f.id)
	if err != nil || !reflect.DeepEqual(before, *after) {
		t.Fatal("historical import changed original record", err)
	}
}

func TestProviderSwitchArchivedImportFailureRestoresOriginalRecord(t *testing.T) {
	f, before := archivedSwitchFixture(t)
	raw, _ := json.Marshal(map[string]any{"provider": before.Provider, "providerHandleId": before.Persistence.SessionID, "cwd": before.Cwd, "overrides": map[string]any{"thinkingOptionId": "not-supported"}})
	sink := &recordingSink{}
	f.server.handleImportAgent(t.Context(), sink, raw)
	status := lastSessionPayload[struct {
		Status string `json:"status"`
	}](t, sink, "agent.import.response")
	if status.Status != "agent_create_failed" {
		t.Fatalf("expected refused override: %+v", status)
	}
	after, err := f.server.store.GetAgent(f.id)
	if err != nil || !reflect.DeepEqual(before, *after) {
		t.Fatal("failed import did not restore archived owner", err)
	}
	f.server.mu.Lock()
	loaded := f.server.agents[f.id] != nil
	f.server.mu.Unlock()
	if loaded {
		t.Fatal("failed import leaked reopened runtime")
	}
}
