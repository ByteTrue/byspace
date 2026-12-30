package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func sessionListPayload(t *testing.T, srv *Server, request map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleFetchRecentProviderSessions(context.Background(), sink, raw)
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

type importHistorySession struct{ *idleStubSession }

func (s *importHistorySession) SeedTimeline(entries []sdk.TimelineEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timeline = append([]sdk.TimelineEntry(nil), entries...)
}

func TestSessionImportKeepsDerivedFileProviderIdentity(t *testing.T) {
	for _, base := range []string{"claude", "pi"} {
		t.Run(base, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			root, cwd := t.TempDir(), t.TempDir()
			id := "work-" + base
			handle, prompt := "native-session", "restore configured "+base
			env := map[string]any{}
			var file string
			if base == "claude" {
				env["CLAUDE_CONFIG_DIR"] = root
				file = filepath.Join(root, "projects", "fixture", handle+".jsonl")
				writeRepoFile(t, filepath.Dir(file), filepath.Base(file), `{"type":"user","sessionId":"native-session","cwd":`+string(mustJSONServer(t, cwd))+`,"message":{"role":"user","content":"`+prompt+`"}}`+"\n")
			} else {
				env["PI_CODING_AGENT_DIR"] = root
				env["PI_CODING_AGENT_SESSION_DIR"] = ""
				file = filepath.Join(root, "custom-history", "native-session.jsonl")
				writeRepoFile(t, root, "settings.json", `{"sessionDir":`+string(mustJSONServer(t, filepath.Dir(file)))+`}`)
				writeRepoFile(t, filepath.Dir(file), filepath.Base(file), `{"type":"session","version":3,"id":"native-session","cwd":`+string(mustJSONServer(t, cwd))+`}`+"\n"+`{"type":"message","id":"user-1","message":{"role":"user","content":[{"type":"text","text":"`+prompt+`"}]}}`+"\n")
				handle = file
			}
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			command := []string{executable, "-test.run=^TestStubFactoryPeer$", "--", "stub-factory", " argument with spaces "}
			if err := validateControlledFactoryCommand(command); err != nil {
				t.Fatal(err)
			}
			config := map[string]any{"enabled": true, "extends": base, "label": "Work " + base, "env": env, "command": command}
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{id: config}}); err != nil {
				t.Fatal(err)
			}
			response := sessionListPayload(t, srv, map[string]any{"providers": []string{id}, "cwd": cwd})
			entries := response["entries"].([]any)
			if len(entries) != 1 || len(response["providerErrors"].([]any)) != 0 {
				t.Fatalf("list = %#v", response)
			}
			row := entries[0].(map[string]any)
			if row["providerId"] != id || row["providerLabel"] != "Work "+base || row["providerHandleId"] != handle {
				t.Fatalf("row = %#v", row)
			}
			var launches []providers.LaunchConfig
			srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
				launches = append(launches, cfg)
				return &importHistorySession{idleStubSession: &idleStubSession{}}, nil
			}
			raw, _ := json.Marshal(map[string]any{"providerId": id, "providerHandleId": handle, "cwd": cwd})
			sink := &recordingSink{}
			srv.handleImportAgent(context.Background(), sink, raw)
			status := decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
			if status["status"] != "agent_resumed" {
				t.Fatalf("import = %#v", status)
			}
			agentID := stringField(status, "agentId")
			record, err := srv.store.GetAgent(agentID)
			if err != nil || record == nil || record.Provider != id || record.Persistence.Provider != id || record.Persistence.NativeHandle != handle {
				t.Fatalf("record = %#v, %v", record, err)
			}
			mp, err := srv.ensureAgentLoaded(agentID)
			if err != nil {
				t.Fatal(err)
			}
			if len(mp.session.Timeline()) != 1 || mp.session.Timeline()[0].Item.Text != prompt {
				t.Fatalf("history = %#v", mp.session.Timeline())
			}
			filtered := sessionListPayload(t, srv, map[string]any{"providers": []string{id}})
			if len(filtered["entries"].([]any)) != 0 || filtered["filteredAlreadyImportedCount"] != float64(1) {
				t.Fatalf("filtered = %#v", filtered)
			}
			if err := srv.detachAndCloseRuntime(agentID, mp); err != nil {
				t.Fatal(err)
			}
			if _, err := srv.ensureAgentLoaded(agentID); err != nil {
				t.Fatal(err)
			}
			if len(launches) != 2 {
				t.Fatalf("launches = %d", len(launches))
			}
			for _, cfg := range launches {
				if cfg.Provider != id || cfg.SessionHandle != handle || cfg.ProviderConfig["label"] != "Work "+base {
					t.Fatalf("launch = %#v", cfg)
				}
			}
			if _, err := os.Stat(file); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestSessionListingUsesConfiguredNativeCommandTail(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	node, err = filepath.Abs(node)
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(filepath.Join("testdata", "session-list.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{node, script} {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			t.Fatal("native listing fixture is not a regular file")
		}
	}
	for _, arg := range []string{node, script, "configured-wrapper"} {
		if strings.TrimSpace(arg) == "" {
			t.Fatal("blank native listing fixture argument")
		}
	}
	for _, base := range []string{"codex", "opencode"} {
		t.Run(base, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			cwd := t.TempDir()
			id := "work-" + base
			_, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{id: map[string]any{
				"extends": base, "label": "Work native", "command": []any{node, script, "configured-wrapper"},
				"env": map[string]any{"BYSPACE_LIST_FIXTURE": base, "BYSPACE_LIST_CWD": cwd, "OPENCODE_SERVER_URL": "", "OPENCODE_SERVER_PASSWORD": ""},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			payload := sessionListPayload(t, srv, map[string]any{"providers": []string{id}, "cwd": cwd, "limit": 1})
			rows := payload["entries"].([]any)
			if len(rows) != 1 || len(payload["providerErrors"].([]any)) != 0 {
				t.Fatalf("list = %#v", payload)
			}
			row := rows[0].(map[string]any)
			if row["providerId"] != id || row["providerHandleId"] != "configured-session" || row["providerLabel"] != "Work native" {
				t.Fatalf("row = %#v", row)
			}
		})
	}
}

func TestSessionListingDistinguishesUnreadableHistoryFromEmpty(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	for _, base := range []string{"claude", "pi"} {
		t.Run(base, func(t *testing.T) {
			root := t.TempDir()
			id := "history-" + base
			blocked := filepath.Join(root, "not-a-directory")
			if err := os.WriteFile(blocked, []byte("not a directory"), 0600); err != nil {
				t.Fatal(err)
			}
			env := map[string]any{"CLAUDE_CONFIG_DIR": blocked, "PI_CODING_AGENT_SESSION_DIR": blocked}
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{id: map[string]any{"extends": base, "env": env}}}); err != nil {
				t.Fatal(err)
			}
			payload := sessionListPayload(t, srv, map[string]any{"providers": []string{id}})
			if len(payload["entries"].([]any)) != 0 || len(payload["providerErrors"].([]any)) != 1 {
				t.Fatalf("unreadable = %#v", payload)
			}
			if err := os.Remove(blocked); err != nil {
				t.Fatal(err)
			}
			payload = sessionListPayload(t, srv, map[string]any{"providers": []string{id}})
			if len(payload["entries"].([]any)) != 0 || len(payload["providerErrors"].([]any)) != 0 {
				t.Fatalf("absent history = %#v", payload)
			}
		})
	}
}

type importNativeHistorySession struct {
	*importHistorySession
	loads int
	fail  bool
}

func (s *importNativeHistorySession) LoadNativeHistory(context.Context) error {
	s.loads++
	if s.fail {
		return errors.New("fixture native history failed")
	}
	s.SeedTimeline([]sdk.TimelineEntry{{Seq: 1, SeqEnd: 1, Item: sdk.TimelineItem{Type: "user_message", Text: "native history"}}})
	return nil
}

func TestImportNativeHistoryFailureLeavesNoRuntimeOrDuplicate(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := []string{executable, "-test.run=^TestStubFactoryPeer$", "--", "stub-factory", " argument with spaces "}
	if err := validateControlledFactoryCommand(command); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"history-omp": map[string]any{"enabled": true, "extends": "omp", "command": command}}}); err != nil {
		t.Fatal(err)
	}
	failed := &importNativeHistorySession{importHistorySession: &importHistorySession{idleStubSession: &idleStubSession{}}, fail: true}
	successful := &importNativeHistorySession{importHistorySession: &importHistorySession{idleStubSession: &idleStubSession{}}}
	calls := 0
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		calls++
		if calls == 1 {
			return failed, nil
		}
		return successful, nil
	}
	cwd := t.TempDir()
	sessionFile := filepath.Join(cwd, "native-history.jsonl")
	writeConfiguredSessionFile(t, sessionFile, `{"type":"session","version":3,"id":"native-history","cwd":`+string(mustJSONServer(t, cwd))+"}\n")
	raw, _ := json.Marshal(map[string]any{"providerId": "history-omp", "providerHandleId": sessionFile, "cwd": cwd})
	first := &recordingSink{}
	srv.handleImportAgent(context.Background(), first, raw)
	if got := decodeSinkStatus(t, first.texts[len(first.texts)-1]); got["status"] != "agent_create_failed" {
		t.Fatalf("failure = %#v", got)
	}
	if failed.closeCount() != 1 {
		t.Fatalf("failed native runtime closed %d times", failed.closeCount())
	}
	records, _ := srv.store.ListAgents()
	if len(records) != 0 {
		t.Fatalf("failed import persisted %#v", records)
	}
	second := &recordingSink{}
	srv.handleImportAgent(context.Background(), second, raw)
	if got := decodeSinkStatus(t, second.texts[len(second.texts)-1]); got["status"] != "agent_resumed" {
		t.Fatalf("retry = %#v", got)
	}
	if successful.loads != 1 {
		t.Fatalf("native history loaded %d times, want once", successful.loads)
	}
	records, _ = srv.store.ListAgents()
	if len(records) != 1 {
		t.Fatalf("retry persisted %#v", records)
	}
}

func TestFailedArchivedImportKeepsOwnerArchived(t *testing.T) {
	srv := acpSelectorServer(t, "fixture-acp", "reject")
	cwd := t.TempDir()
	archivedAt := "2026-02-03T04:05:06Z"
	owner := store.AgentRecord{ID: "agt_archived_import", Provider: "fixture-acp", Cwd: cwd, LastStatus: "closed", ArchivedAt: &archivedAt, Persistence: &store.AgentPersistenceHandle{Provider: "fixture-acp", SessionID: "selector-session", NativeHandle: "selector-session"}}
	if err := srv.store.UpsertAgent(owner); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"providerId": "fixture-acp", "providerHandleId": "selector-session", "cwd": cwd, "overrides": map[string]any{"model": "gemini-4-carbon"}})
	observer := attachRecordingSink(srv)
	sink := &recordingSink{}
	srv.handleImportAgent(context.Background(), sink, raw)
	status := decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
	if status["status"] != "agent_create_failed" || !strings.Contains(stringField(status, "error"), "model unavailable") {
		t.Fatalf("failed override = %#v", status)
	}
	if frames := sessionTypes(observer); slices.Contains(frames, "agent_update") {
		t.Fatalf("failed override published an uncommitted agent transition: %v", frames)
	}
	records, err := srv.store.ListAgents()
	if err != nil || len(records) != 1 || records[0].ID != owner.ID || records[0].ArchivedAt == nil || *records[0].ArchivedAt != archivedAt {
		t.Fatalf("failed import changed archive owner: %#v, %v", records, err)
	}
	if _, err := srv.ensureAgentLoaded(owner.ID); err == nil {
		t.Fatal("failed import left a runnable runtime")
	}
}

func TestDerivedPiHistoryUsesWorkspaceSettingsAndFilters(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	root, cwd := t.TempDir(), t.TempDir()
	global, project := filepath.Join(root, "global-sessions"), filepath.Join(root, "project-sessions")
	writeRepoFile(t, root, "settings.json", `{"sessionDir":`+string(mustJSONServer(t, global))+`}`)
	writeRepoFile(t, filepath.Join(cwd, ".pi"), "settings.json", `{"sessionDir":`+string(mustJSONServer(t, project))+`}`)
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"work-pi": map[string]any{"extends": "pi", "env": map[string]any{"PI_CODING_AGENT_DIR": root, "PI_CODING_AGENT_SESSION_DIR": ""}}}}); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	var imported, wanted string
	for i, entry := range []struct{ directory, id, prompt string }{{project, "imported", "needle imported"}, {project, "wanted", "needle visible"}, {project, "other", "unrelated prompt"}, {global, "wrong-root", "needle wrong profile root"}} {
		file := filepath.Join(entry.directory, entry.id+".jsonl")
		writeRepoFile(t, entry.directory, entry.id+".jsonl", `{"type":"session","version":3,"id":"`+entry.id+`","cwd":`+string(mustJSONServer(t, cwd))+`}`+"\n"+`{"type":"message","id":"u1","timestamp":"2026-02-03T04:05:06Z","message":{"role":"user","content":[{"type":"text","text":"`+entry.prompt+`"}]}}`+"\n")
		if err := os.Chtimes(file, stamp.Add(-time.Duration(i)*time.Minute), stamp.Add(-time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if entry.id == "imported" {
			imported = file
		}
		if entry.id == "wanted" {
			wanted = file
		}
	}
	if err := srv.store.UpsertAgent(store.AgentRecord{ID: "agt_imported_profile", Provider: "work-pi", Cwd: cwd, Persistence: &store.AgentPersistenceHandle{Provider: "work-pi", SessionID: imported, NativeHandle: imported}}); err != nil {
		t.Fatal(err)
	}
	payload := sessionListPayload(t, srv, map[string]any{"providers": []string{"work-pi"}, "cwd": cwd, "query": "needle", "limit": 1})
	rows := payload["entries"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["providerHandleId"] != wanted || payload["filteredAlreadyImportedCount"] != float64(1) {
		t.Fatalf("filtered profile history = %#v", payload)
	}
	payload = sessionListPayload(t, srv, map[string]any{"providers": []string{"work-pi"}, "cwd": cwd, "since": "2026-02-04T00:00:00Z"})
	if len(payload["entries"].([]any)) != 0 {
		t.Fatalf("since filter = %#v", payload)
	}
}

func TestConfiguredMuseWithoutCommandTailReportsUnavailable(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	t.Setenv("MUSE_COMMAND", filepath.Join(t.TempDir(), "missing-muse"))
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"muse": map[string]any{"enabled": true}}}); err != nil {
		t.Fatal(err)
	}
	result := sessionListPayload(t, srv, map[string]any{"providers": []string{"muse"}})
	if len(result["entries"].([]any)) != 0 || len(result["providerErrors"].([]any)) != 1 {
		t.Fatalf("unavailable Muse = %#v", result)
	}
}

func TestSessionImportRejectsDisabledAndUnconfiguredProviders(t *testing.T) {
	assertNoProbes := providerfixture.InstallSentinels(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"unknown-base": map[string]any{"extends": "not-a-provider"},
	}}); err != nil {
		t.Fatal(err)
	}
	launches := 0
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		launches++
		return &idleStubSession{}, nil
	}
	for _, id := range []string{"claude", "pi", "codex", "opencode", "muse", "omp", "missing-client", "unknown-base"} {
		t.Run(id, func(t *testing.T) {
			payload := sessionListPayload(t, srv, map[string]any{"providers": []string{id}})
			if len(payload["entries"].([]any)) != 0 || len(payload["providerErrors"].([]any)) != 1 {
				t.Fatalf("ineligible provider must fail without listing: %#v", payload)
			}
			raw, _ := json.Marshal(map[string]any{"providerId": id, "providerHandleId": "native-handle", "cwd": t.TempDir()})
			sink := &recordingSink{}
			srv.handleImportAgent(context.Background(), sink, raw)
			status := decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
			if status["status"] != "agent_create_failed" || !strings.Contains(stringField(status, "error"), "provider") {
				t.Fatalf("import status = %#v", status)
			}
			if _, err := srv.startOrGetAgent(store.AgentRecord{ID: "agt_ineligible", Provider: id, Cwd: t.TempDir(), Persistence: &store.AgentPersistenceHandle{Provider: id, NativeHandle: "native-handle"}}); err == nil {
				t.Fatal("resume accepted an ineligible provider")
			}
		})
	}
	if launches != 0 {
		t.Fatalf("ineligible providers launched %d times", launches)
	}
	payload := sessionListPayload(t, srv, map[string]any{})
	if len(payload["entries"].([]any)) != 0 || len(payload["providerErrors"].([]any)) != 0 {
		t.Fatalf("default discovery = %#v", payload)
	}
	assertNoProbes()
}
