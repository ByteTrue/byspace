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

type ompImportHistoryStub struct {
	*idleStubSession
	loaded bool
}

func (s *ompImportHistoryStub) LoadNativeHistory(context.Context) error {
	s.loaded = true
	s.SeedTimeline([]sdk.TimelineEntry{{Seq: 1, SeqEnd: 1, Timestamp: "2025-02-03T04:05:06Z", Item: sdk.TimelineItem{Type: "user_message", Text: "restored"}}})
	return nil
}

func TestFetchRecentProviderSessionsDiscoversDerivedOMPProvider(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ompHome := filepath.Join(root, "omp")
	t.Setenv("OMP_HOME", ompHome)
	cwd := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(ompHome, "agent", "sessions", "project"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(ompHome, "agent", "sessions", "project", "session.jsonl")
	content := `{"type":"session","version":3,"id":"native-session","cwd":` + string(mustJSONServer(t, cwd)) + `,"title":"Recovered OMP"}` + "\n" +
		`{"type":"message","timestamp":"2025-02-03T04:05:06Z","message":{"role":"user","content":"recover this"}}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := []string{executable, "-test.run=^TestStubFactoryPeer$", "--", "stub-factory", " argument with spaces "}
	srv := newConfiguredFactoryTestServer(t, "omp", command, map[string]any{"BYSPACE_STUB_FACTORY_PEER": "1", "OMP_HOME": ompHome, "PI_CODING_AGENT_SESSION_DIR": ""})
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"derived-omp": map[string]any{"extends": "omp"}}})
	req, _ := json.Marshal(map[string]any{"type": "fetch_recent_provider_sessions_request", "requestId": "omp-discovery", "providers": []string{"derived-omp"}, "cwd": cwd})
	sink := &recordingSink{}
	srv.handleFetchRecentProviderSessions(context.Background(), sink, req)
	if len(sink.texts) == 0 {
		t.Fatal("session discovery produced no response")
	}
	var envelope struct {
		Message struct {
			Payload struct {
				Entries []map[string]any `json:"entries"`
				Errors  []any            `json:"providerErrors"`
			} `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(sink.texts[len(sink.texts)-1]), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Message.Payload.Entries) != 1 || envelope.Message.Payload.Entries[0]["providerId"] != "derived-omp" || envelope.Message.Payload.Entries[0]["providerHandleId"] != path || len(envelope.Message.Payload.Errors) != 0 {
		t.Fatalf("discovery response = %+v", envelope.Message.Payload)
	}
}

func TestImportOMPProviderRestoresNativeHistoryForDerivedID(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	cwd := t.TempDir()
	srv := newStubFactoryTestServer(t, "omp", "")
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"derived-omp": map[string]any{"extends": "omp"}}})
	session := &ompImportHistoryStub{idleStubSession: &idleStubSession{}}
	sessionPath := filepath.Join(t.TempDir(), "imported-omp.jsonl")
	if err := os.WriteFile(sessionPath, []byte(`{"type":"session","version":3,"id":"native-session","cwd":`+string(mustJSONServer(t, cwd))+`}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		if cfg.Provider != "derived-omp" || cfg.SessionHandle != sessionPath {
			t.Fatalf("launch config=%+v", cfg)
		}
		return session, nil
	}
	req, _ := json.Marshal(map[string]any{"type": "import_agent_request", "requestId": "omp-import", "providerId": "derived-omp", "providerHandleId": sessionPath, "cwd": cwd})
	sink := &recordingSink{}
	srv.handleImportAgent(context.Background(), sink, req)
	if !session.loaded {
		t.Fatal("import did not hydrate native OMP history")
	}
	payload := decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
	if payload["status"] != "agent_resumed" {
		t.Fatalf("import response=%+v", payload)
	}
	record, err := srv.store.GetAgent(stringField(payload, "agentId"))
	if err != nil || record == nil || record.Provider != "derived-omp" || record.Persistence == nil || record.Persistence.SessionID != "native-session" || record.Persistence.NativeHandle != sessionPath {
		t.Fatalf("imported record=%+v err=%v", record, err)
	}
}

func TestRestoreDerivedOMPProviderLoadsNativeHistory(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv := newStubFactoryTestServer(t, "omp", "")
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"derived-omp": map[string]any{"extends": "omp"}}})
	cwd := t.TempDir()
	if err := srv.store.UpsertAgent(store.AgentRecord{ID: "agt_omp_restore", Provider: "derived-omp", Cwd: cwd, LastStatus: "idle", Persistence: &store.AgentPersistenceHandle{Provider: "derived-omp", SessionID: "native-session", NativeHandle: "native-session"}}); err != nil {
		t.Fatal(err)
	}
	session := &ompImportHistoryStub{idleStubSession: &idleStubSession{}}
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		if cfg.Provider != "derived-omp" || cfg.SessionHandle != "native-session" {
			t.Fatalf("launch config=%+v", cfg)
		}
		return session, nil
	}
	loaded, err := srv.loadAgent("agt_omp_restore")
	if err != nil {
		t.Fatal(err)
	}
	if !session.loaded || len(loaded.session.Timeline()) != 1 || loaded.session.Timeline()[0].Item.Text != "restored" {
		t.Fatalf("restored session loaded=%t timeline=%+v", session.loaded, loaded.session.Timeline())
	}
}
