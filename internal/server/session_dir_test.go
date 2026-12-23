package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

func configuredSessionListPayload(t *testing.T, srv *Server, request map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleFetchRecentProviderSessions(context.Background(), sink, raw)
	if len(sink.texts) == 0 {
		t.Fatal("session listing produced no response")
	}
	var envelope struct {
		Message struct {
			Payload map[string]any `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(sink.texts[len(sink.texts)-1]), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Message.Payload
}

func writeConfiguredSessionFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestConfiguredPiSessionDirFeedsListingAndImportIdentity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv := newIsolatedTestServer(t, t.TempDir())
	cwd := t.TempDir()
	sessionsDir := filepath.Join(t.TempDir(), "configured-pi")
	sessionFile := filepath.Join(sessionsDir, "native-pi-id.jsonl")
	writeConfiguredSessionFile(t, sessionFile, `{"type":"session","version":3,"id":"native-pi-id","cwd":`+string(mustJSONServer(t, cwd))+`}`+"\n"+
		`{"type":"session_info","name":"Configured Pi history"}`+"\n"+
		`{"type":"message","id":"u1","message":{"role":"user","content":[{"type":"text","text":"configured pi prompt"}]}}`+"\n")
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"pi":      map[string]any{"enabled": true, "options": map[string]any{"sessionDir": sessionsDir}},
		"pi-work": map[string]any{"extends": "pi", "label": "Configured Pi"},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"pi", "pi-work"} {
		payload := configuredSessionListPayload(t, srv, map[string]any{"providers": []string{provider}, "cwd": cwd})
		entries, _ := payload["entries"].([]any)
		if len(entries) != 1 || len(payload["providerErrors"].([]any)) != 0 {
			t.Fatalf("%s list = %#v", provider, payload)
		}
		row := entries[0].(map[string]any)
		if row["providerId"] != provider || row["providerHandleId"] != sessionFile {
			t.Fatalf("%s row = %#v", provider, row)
		}
	}

	var launched []providers.LaunchConfig
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		launched = append(launched, cfg)
		return &idleStubSession{}, nil
	}
	raw, _ := json.Marshal(map[string]any{"providerId": "pi-work", "providerHandleId": sessionFile, "cwd": cwd})
	sink := &recordingSink{}
	srv.handleImportAgent(context.Background(), sink, raw)
	status := decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
	if status["status"] != "agent_resumed" {
		t.Fatalf("import = %#v", status)
	}
	record, err := srv.store.GetAgent(stringField(status, "agentId"))
	if err != nil || record == nil || record.Provider != "pi-work" || record.Persistence == nil || record.Persistence.Provider != "pi-work" || record.Persistence.NativeHandle != sessionFile || record.Persistence.SessionID != sessionFile {
		t.Fatalf("imported record = %#v, %v", record, err)
	}
	if len(launched) != 1 || launched[0].Provider != "pi-work" || launched[0].SessionHandle != sessionFile {
		t.Fatalf("launches = %#v", launched)
	}
}

func TestConfiguredOMPSessionDirFeedsListingAndImportIdentity(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv := newIsolatedTestServer(t, t.TempDir())
	cwd := t.TempDir()
	sessionsDir := filepath.Join(t.TempDir(), "configured-omp")
	sessionFile := filepath.Join(sessionsDir, "project", "2026-01-02T03-04-05Z_native-omp.jsonl")
	writeConfiguredSessionFile(t, sessionFile, `{"type":"title","title":"Configured OMP history"}`+"\n"+
		`{"type":"session","version":3,"id":"native-omp","cwd":`+string(mustJSONServer(t, cwd))+`}`+"\n"+
		`{"type":"message","timestamp":"2026-01-02T03:04:05Z","message":{"role":"user","content":"configured omp prompt"}}`+"\n")
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"omp":         map[string]any{"enabled": true, "options": map[string]any{"sessionDir": sessionsDir}},
		"derived-omp": map[string]any{"extends": "omp", "label": "Configured OMP"},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"omp", "derived-omp"} {
		payload := configuredSessionListPayload(t, srv, map[string]any{"providers": []string{provider}, "cwd": cwd})
		entries, _ := payload["entries"].([]any)
		if len(entries) != 1 || len(payload["providerErrors"].([]any)) != 0 {
			t.Fatalf("%s list = %#v", provider, payload)
		}
		row := entries[0].(map[string]any)
		if row["providerId"] != provider || row["providerHandleId"] != sessionFile || row["title"] != "Configured OMP history" {
			t.Fatalf("%s row = %#v", provider, row)
		}
	}
	var launched []providers.LaunchConfig
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		launched = append(launched, cfg)
		return &idleStubSession{}, nil
	}
	raw, _ := json.Marshal(map[string]any{"providerId": "derived-omp", "providerHandleId": "native-omp", "cwd": cwd})
	sink := &recordingSink{}
	srv.handleImportAgent(context.Background(), sink, raw)
	status := decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
	if status["status"] != "agent_resumed" {
		t.Fatalf("import = %#v", status)
	}
	record, err := srv.store.GetAgent(stringField(status, "agentId"))
	if err != nil || record == nil || record.Provider != "derived-omp" || record.Persistence == nil || record.Persistence.SessionID != "native-omp" || record.Persistence.NativeHandle != sessionFile || record.Title == nil || *record.Title != "Configured OMP history" {
		t.Fatalf("imported record = %#v, %v", record, err)
	}
	if len(launched) != 1 || launched[0].Provider != "derived-omp" || launched[0].SessionHandle != sessionFile {
		t.Fatalf("launches = %#v", launched)
	}
}

func TestHistoryRootGuardsDoNotReinheritAmbientHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	cwd := t.TempDir()
	writeConfiguredSessionFile(t, filepath.Join(home, ".pi", "agent", "sessions", "ambient.jsonl"),
		`{"type":"session","version":3,"id":"ambient","cwd":`+string(mustJSONServer(t, cwd))+`}`+"\n"+
			`{"type":"message","id":"u1","message":{"role":"user","content":[{"type":"text","text":"ambient decoy"}]}}`+"\n")
	writeConfiguredSessionFile(t, filepath.Join(home, ".omp", "agent", "sessions", "ambient.jsonl"),
		`{"type":"session","version":3,"id":"ambient-omp","cwd":`+string(mustJSONServer(t, cwd))+`}`+"\n"+
			`{"type":"message","timestamp":"2026-01-02T03:04:05Z","message":{"role":"user","content":"ambient omp decoy"}}`+"\n")
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"rootlessPi":  map[string]any{"extends": "pi", "label": "Rootless Pi", "unsetEnv": []any{"HOME", "USERPROFILE", "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR"}},
		"rootlessOmp": map[string]any{"extends": "omp", "label": "Rootless OMP", "unsetEnv": []any{"HOME", "USERPROFILE", "OMP_HOME", "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR", "PI_CONFIG_DIR"}},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"rootlessPi", "rootlessOmp"} {
		payload := configuredSessionListPayload(t, srv, map[string]any{"providers": []string{provider}, "cwd": cwd})
		entries, _ := payload["entries"].([]any)
		errorsList, _ := payload["providerErrors"].([]any)
		if len(entries) != 0 || len(errorsList) != 1 {
			t.Fatalf("%s root guard = %#v", provider, payload)
		}
	}
}
