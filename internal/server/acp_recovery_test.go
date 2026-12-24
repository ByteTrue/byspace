package server

import (
	"encoding/json"
	"io"
	"os"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestACPRecoveryDaemonPeer(t *testing.T) {
	if os.Getenv("BYSPACE_ACP_DAEMON_RECOVERY_PEER") != "1" {
		return
	}
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	model, thinking, mode := "native-model", "low", "native-mode"
	options := func() []any {
		return []any{
			map[string]any{"id": "model", "category": "model", "currentValue": model, "options": []any{map[string]any{"value": "native-model", "name": "Native"}, map[string]any{"value": "requested-model", "name": "Requested"}}},
			map[string]any{"id": "mode", "category": "mode", "currentValue": mode, "options": []any{map[string]any{"value": "native-mode", "name": "Native"}, map[string]any{"value": "requested-mode", "name": "Requested"}}},
			map[string]any{"id": "thinking", "category": "thought_level", "currentValue": thinking, "options": []any{map[string]any{"value": "low", "name": "Low"}, map[string]any{"value": "high", "name": "High"}}},
		}
	}
	for {
		var req map[string]any
		if err := decoder.Decode(&req); err != nil {
			if err == io.EOF {
				os.Exit(0)
			}
			os.Exit(2)
		}
		result := map[string]any{}
		switch req["method"] {
		case "initialize":
			result["agentCapabilities"] = map[string]any{"loadSession": true}
		case "session/load":
			params := req["params"].(map[string]any)
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": params["sessionId"], "update": map[string]any{"sessionUpdate": "session_info_update", "title": "Native restored title", "updatedAt": "2025-02-03T04:05:06Z"}}})
			result["configOptions"] = options()
		case "session/set_config_option":
			params := req["params"].(map[string]any)
			if params["configId"] == "model" {
				model = params["value"].(string)
			}
			if params["configId"] == "mode" {
				mode = params["value"].(string)
			}
			if params["configId"] == "thinking" {
				thinking = params["value"].(string)
			}
			result["configOptions"] = options()
		default:
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "error": map[string]any{"code": -32000, "message": "saved defaults must not be sent as resume overrides"}})
			continue
		}
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result}); err != nil {
			os.Exit(3)
		}
	}
}

func TestACPRecoveryDaemonRestoresNativeStateWithoutSavedDefaults(t *testing.T) {
	for _, policy := range []string{"native", "manual", "generated"} {
		t.Run(policy, func(t *testing.T) {
			srv := newAgentCreateTestServer(t)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"recovery": map[string]any{"extends": "acp", "command": []any{exe, "-test.run=^TestACPRecoveryDaemonPeer$"}, "env": map[string]any{"BYSPACE_ACP_DAEMON_RECOVERY_PEER": "1"}}}})
			title, model, thinking := "Product title", "stale-model", "stale-thinking"
			rec := store.AgentRecord{ID: "restored-agent", Provider: "recovery", Cwd: t.TempDir(), Title: &title, ManualTitleSet: policy == "manual", AutoTitleApplied: policy == "generated", LastActivityAt: "2025-01-01T00:00:00Z", Config: &store.AgentConfig{Model: &model, ThinkingOptionID: &thinking}, Persistence: &store.AgentPersistenceHandle{Provider: "recovery", SessionID: "restored", NativeHandle: "restored"}}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			runtime, err := srv.startOrGetPiAgent(rec)
			if err != nil {
				t.Fatal(err)
			}
			restored := runtime.recordSnapshot()
			if restored.Config.Model == nil || *restored.Config.Model != "native-model" || restored.Config.ThinkingOptionID == nil || *restored.Config.ThinkingOptionID != "low" {
				t.Fatalf("restored selections=%+v", restored.Config)
			}
			wantTitle := "Product title"
			if policy == "native" {
				wantTitle = "Native restored title"
			}
			if restored.Title == nil || *restored.Title != wantTitle || restored.LastActivityAt != "2025-02-03T04:05:06Z" {
				t.Fatalf("restored metadata=%+v", restored)
			}
			// A refresh must use the durable launch inputs, not mistake the
			// provider's negotiated observations for a conflicting user edit.
			sink := &recordingSink{}
			srv.handleAgentParityOps(t.Context(), sink, "refresh_agent_request", request(t, map[string]any{
				"agentId": rec.ID, "requestId": "refresh-native",
			}))
			if p := responsePayload(t, sink); p["status"] != "agent_refreshed" || p["requestId"] != "refresh-native" {
				t.Fatalf("refresh of negotiated session failed: %+v", p)
			}
			next, err := srv.ensureAgentLoaded(rec.ID)
			if err != nil || next == runtime {
				t.Fatalf("refresh did not replace the loaded session: %v", err)
			}
			current := next.recordSnapshot()
			if current.Config.Model == nil || *current.Config.Model != "native-model" || current.Title == nil || *current.Title != wantTitle {
				t.Fatalf("refresh lost native selection or title: %+v", current)
			}
		})
	}
}

func TestACPResumeOverrideCannotRecreateDeletedAgent(t *testing.T) {
	srv := acpSelectorServer(t, "fixture-acp", "ok")
	archived := "2026-02-03T04:05:06Z"
	owner := store.AgentRecord{ID: "deleted-agent", Provider: "fixture-acp", Cwd: t.TempDir(), LastStatus: "closed", ArchivedAt: &archived,
		Persistence: &store.AgentPersistenceHandle{Provider: "fixture-acp", SessionID: "selector-session", NativeHandle: "selector-session"}}
	if err := srv.store.UpsertAgent(owner); err != nil {
		t.Fatal(err)
	}
	start := srv.startProviderSession
	var starts int
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		starts++
		if err := srv.store.DeleteAgent(owner.ID); err != nil {
			t.Fatal(err)
		}
		return start(cfg)
	}
	sink := &recordingSink{}
	srv.handleImportAgent(t.Context(), sink, request(t, map[string]any{
		"providerId": owner.Provider, "providerHandleId": owner.Persistence.SessionID, "cwd": owner.Cwd,
		"overrides": map[string]any{"model": "gemini-4-carbon"},
	}))
	status := responsePayload(t, sink)
	if got, err := srv.store.GetAgent(owner.ID); starts != 1 || err != nil || got != nil || status["status"] != "agent_create_failed" || status["error"] != "archived agent changed during import" {
		t.Fatalf("late override after delete: starts=%d status=%v record=%+v err=%v", starts, status, got, err)
	}
}

func TestArchivedACPImportPublishesOnlyNegotiatedSelection(t *testing.T) {
	srv := acpSelectorServer(t, "fixture-acp", "ok")
	archived := "2026-02-03T04:05:06Z"
	owner := store.AgentRecord{ID: "archived-acp", Provider: "fixture-acp", Cwd: t.TempDir(), LastStatus: "closed", ArchivedAt: &archived,
		Persistence: &store.AgentPersistenceHandle{Provider: "fixture-acp", SessionID: "selector-session", NativeHandle: "selector-session"}}
	if err := srv.store.UpsertAgent(owner); err != nil {
		t.Fatal(err)
	}
	observer := attachRecordingSink(srv)
	sink := &recordingSink{}
	srv.handleImportAgent(t.Context(), sink, request(t, map[string]any{
		"providerId": owner.Provider, "providerHandleId": owner.Persistence.SessionID, "cwd": owner.Cwd,
		"overrides": map[string]any{"model": "gemini-4-carbon"},
	}))
	status := responsePayload(t, sink)
	if status["status"] != "agent_resumed" || status["agentId"] != owner.ID {
		t.Fatalf("resume response: %v", status)
	}
	saved := requireACPStoredSelection(t, srv, owner.ID, "gemini-4-carbon", "high")
	if saved.ArchivedAt != nil || saved.LastStatus != "idle" || saved.WorkspaceID == "" {
		t.Fatalf("reopened agent: %+v", saved)
	}
	updates := 0
	for _, frame := range sessionTypes(observer) {
		if frame == "agent_update" {
			updates++
		}
	}
	if updates != 1 {
		t.Fatalf("published %d agent transitions, want just the committed selection", updates)
	}
}

func TestACPRecoveryDaemonResumeUsesExplicitOverrides(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"recovery": map[string]any{"extends": "acp", "command": []any{exe, "-test.run=^TestACPRecoveryDaemonPeer$"}, "env": map[string]any{"BYSPACE_ACP_DAEMON_RECOVERY_PEER": "1"}}}})
	sink := &recordingSink{}
	srv.handleImportAgent(t.Context(), sink, request(t, map[string]any{
		"type": "resume_agent_request", "requestId": "resume",
		"handle":    map[string]any{"provider": "recovery", "sessionId": "restored", "nativeHandle": "restored"},
		"overrides": map[string]any{"cwd": t.TempDir(), "model": "requested-model", "modeId": "requested-mode", "thinkingOptionId": "high"},
	}))
	response := responsePayload(t, sink)
	if response["status"] != "agent_resumed" {
		t.Fatalf("resume response=%+v", response)
	}
	id, _ := response["agentId"].(string)
	rec, err := srv.store.GetAgent(id)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Config.ModeID == nil || *rec.Config.ModeID != "requested-mode" {
		t.Fatalf("explicit resume mode=%+v", rec.Config.ModeID)
	}
	if rec.Config.Model == nil || *rec.Config.Model != "requested-model" || rec.Config.ThinkingOptionID == nil || *rec.Config.ThinkingOptionID != "high" {
		t.Fatalf("explicit resume selection=%+v", rec.Config)
	}
}
