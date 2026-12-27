package server

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

const (
	acpControlAgentID       = "acp-control-persistence"
	acpControlProviderID    = "fixture-acp"
	acpControlSessionID     = "control-session"
	acpControlNativeTitle   = "Native controlled title"
	acpControlNativeUpdated = "2025-02-03T04:05:06Z"
)

// Controlled ACP peer: standard JSON-RPC over stdio, no credentials, network or provider CLI.
func TestACPControlPersistencePeer(t *testing.T) {
	if os.Getenv("BYSPACE_ACP_CONTROL_PEER") != "1" {
		return
	}
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	model, thinking, mode := "alpha", "high", "default"
	sessionID := os.Getenv("BYSPACE_ACP_CONTROL_SESSION")
	title := os.Getenv("BYSPACE_ACP_CONTROL_TITLE")
	updatedAt := os.Getenv("BYSPACE_ACP_CONTROL_UPDATED_AT")
	holdValue := os.Getenv("BYSPACE_ACP_CONTROL_HOLD_VALUE")
	holdMarker := os.Getenv("BYSPACE_ACP_CONTROL_HOLD_MARKER")
	holdRelease := os.Getenv("BYSPACE_ACP_CONTROL_RELEASE")
	options := func() []any {
		return []any{
			map[string]any{"id": "model", "category": "model", "currentValue": model, "options": []any{
				map[string]any{"value": "alpha", "name": "Alpha"},
				map[string]any{"value": "beta", "name": "Beta"},
				map[string]any{"value": "gamma", "name": "Gamma"},
			}},
			map[string]any{"id": "thinking", "category": "thought_level", "currentValue": thinking, "options": []any{
				map[string]any{"value": "low", "name": "Low"},
				map[string]any{"value": "high", "name": "High"},
			}},
			map[string]any{"id": "mode", "category": "mode", "currentValue": mode, "options": []any{
				map[string]any{"value": "default", "name": "Default"},
				map[string]any{"value": "plan", "name": "Plan"},
			}},
		}
	}
	send := func(message map[string]any) error { return encoder.Encode(message) }
	sendSessionInfo := func() error {
		if title == "" && updatedAt == "" {
			return nil
		}
		update := map[string]any{"sessionUpdate": "session_info_update"}
		if title != "" {
			update["title"] = title
		}
		if updatedAt != "" {
			update["updatedAt"] = updatedAt
		}
		return send(map[string]any{
			"jsonrpc": "2.0", "method": "session/update",
			"params": map[string]any{"sessionId": sessionID, "update": update},
		})
	}
	hold := func(value string) {
		if holdValue == "" || holdMarker == "" || holdRelease == "" || value != holdValue {
			return
		}
		_ = os.WriteFile(holdMarker, []byte("pending"), 0o600)
		for {
			if _, err := os.Stat(holdRelease); err == nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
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
		id := req["id"]
		method, _ := req["method"].(string)
		switch method {
		case "initialize":
			if send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true}}}) != nil {
				os.Exit(3)
			}
		case "session/new", "session/load":
			if sendSessionInfo() != nil {
				os.Exit(3)
			}
			if send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": sessionID, "configOptions": options()}}) != nil {
				os.Exit(3)
			}
		case "session/set_config_option":
			params, _ := req["params"].(map[string]any)
			value, _ := params["value"].(string)
			hold(value)
			if titleUpdate := os.Getenv("BYSPACE_ACP_CONTROL_RENAME_ON_SETTING"); titleUpdate != "" {
				title = titleUpdate
				if sendSessionInfo() != nil {
					os.Exit(3)
				}
			}
			if value == "reject" {
				if send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32602, "message": "native selection rejected"}}) != nil {
					os.Exit(3)
				}
				continue
			}
			switch params["configId"] {
			case "model":
				model = value
			case "thinking":
				thinking = value
			case "mode":
				mode = value
			default:
				if send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32602, "message": "unknown config option"}}) != nil {
					os.Exit(3)
				}
				continue
			}
			if send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"configOptions": options()}}) != nil {
				os.Exit(3)
			}
		default:
			if id != nil {
				if send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}}) != nil {
					os.Exit(3)
				}
			}
		}
	}
}

func newACPControlPersistenceServer(t *testing.T, extraEnv map[string]string) *Server {
	t.Helper()
	srv := newAgentCreateTestServer(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	environment := map[string]any{
		"BYSPACE_ACP_CONTROL_PEER":       "1",
		"BYSPACE_ACP_CONTROL_SESSION":    acpControlSessionID,
		"BYSPACE_ACP_CONTROL_TITLE":      acpControlNativeTitle,
		"BYSPACE_ACP_CONTROL_UPDATED_AT": acpControlNativeUpdated,
		"HOME":                           srv.homeDir,
		"USERPROFILE":                    srv.homeDir,
	}
	for key, value := range extraEnv {
		environment[key] = value
	}
	configured := map[string]any{}
	for _, id := range []string{"claude", "codex", "opencode", "pi", "mock"} {
		configured[id] = map[string]any{"enabled": false}
	}
	configured[acpControlProviderID] = map[string]any{
		"extends": "acp",
		"command": []any{executable, "-test.run=^TestACPControlPersistencePeer$"},
		"env":     environment,
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": configured}); err != nil {
		t.Fatal(err)
	}
	return srv
}

func registeredACPControlAgent(t *testing.T, srv *Server, mutate func(*store.AgentRecord)) (*managedAgent, store.AgentRecord) {
	t.Helper()
	title := "Stale product title"
	model, thinking, mode := "alpha", "high", "default"
	rec := store.AgentRecord{
		ID:             acpControlAgentID,
		Provider:       acpControlProviderID,
		Cwd:            t.TempDir(),
		WorkspaceID:    "ws_acp_controls",
		CreatedAt:      "2025-01-01T00:00:00Z",
		UpdatedAt:      "2025-01-01T00:00:00Z",
		LastActivityAt: "2025-01-01T00:00:00Z",
		Title:          &title,
		LastStatus:     "idle",
		Config: &store.AgentConfig{
			Model:            &model,
			ThinkingOptionID: &thinking,
			ModeID:           &mode,
			FeatureValues:    map[string]any{"keep": "original"},
			ProviderOptions:  map[string]any{"permission": "deny"},
		},
		RuntimeInfo: &store.AgentRuntimeInfo{
			Provider:  acpControlProviderID,
			SessionID: stringPtr(acpControlSessionID),
			Extra:     map[string]any{"kept": "yes"},
		},
		Persistence: &store.AgentPersistenceHandle{
			Provider:     acpControlProviderID,
			SessionID:    acpControlSessionID,
			NativeHandle: acpControlSessionID,
		},
	}
	if mutate != nil {
		mutate(&rec)
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	session, err := providers.StartProviderSession(providers.LaunchConfig{
		Provider:       rec.Provider,
		ProviderConfig: srv.providerConfigFor(rec.Provider),
		Cwd:            rec.Cwd,
		SessionHandle:  acpControlSessionID,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	mp, err := srv.registerAgentSession(rec, session)
	if err != nil {
		t.Fatal(err)
	}
	return mp, rec
}

func requireACPControlSelection(t *testing.T, label string, rec store.AgentRecord, model, thinking, mode string) {
	t.Helper()
	if rec.Config == nil || rec.Config.Model == nil || *rec.Config.Model != model {
		t.Fatalf("%s model = %+v, want %q", label, rec.Config, model)
	}
	if rec.Config.ThinkingOptionID == nil || *rec.Config.ThinkingOptionID != thinking {
		t.Fatalf("%s thinking = %+v, want %q", label, rec.Config, thinking)
	}
	if rec.Config.ModeID == nil || *rec.Config.ModeID != mode {
		t.Fatalf("%s mode = %+v, want %q", label, rec.Config, mode)
	}
	if rec.RuntimeInfo == nil || rec.RuntimeInfo.SessionID == nil || *rec.RuntimeInfo.SessionID != acpControlSessionID {
		t.Fatalf("%s runtime info = %+v, want session %q", label, rec.RuntimeInfo, acpControlSessionID)
	}
	if rec.RuntimeInfo.Model == nil || *rec.RuntimeInfo.Model != model || rec.RuntimeInfo.ThinkingOptionID == nil || *rec.RuntimeInfo.ThinkingOptionID != thinking || rec.RuntimeInfo.ModeID == nil || *rec.RuntimeInfo.ModeID != mode {
		t.Fatalf("%s runtime selection = %+v, want %s/%s/%s", label, rec.RuntimeInfo, model, thinking, mode)
	}
}

func agentUpdateFrames(t *testing.T, observer *recordingSink) []map[string]any {
	t.Helper()
	var updates []map[string]any
	for _, envelope := range decodeRecordedMessages(t, observer) {
		message, _ := envelope["message"].(map[string]any)
		if message["type"] == "agent_update" {
			updates = append(updates, message["payload"].(map[string]any))
		}
	}
	return updates
}

func TestACPSessionInfoRejectsReplacedHandoff(t *testing.T) {
	const observedTitle = "Late title from previous segment"
	srv := newACPControlPersistenceServer(t, map[string]string{"BYSPACE_ACP_CONTROL_RENAME_ON_SETTING": observedTitle})
	mp, rec := registeredACPControlAgent(t, srv, func(rec *store.AgentRecord) {
		rec.ProviderHistory = &store.ProviderHistory{ContextPending: true, Context: "source", ContextAttemptID: "first"}
	})
	replaceHandoffAttempt(t, srv, rec.ID)
	observer := attachRecordingSink(srv)
	// Drive the native adapter directly. The peer emits session/update before
	// acknowledging this setting, without a Server control RPC to reject it.
	if _, err := mp.session.SetModel(t.Context(), rec.Provider, "beta"); err != nil {
		t.Fatal(err)
	}
	state, err := mp.session.GetState(t.Context())
	if err != nil || state == nil || state.SessionName != observedTitle {
		t.Fatalf("peer did not deliver the session update: %+v %v", state, err)
	}
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.Title == nil || *saved.Title != *rec.Title || saved.LastActivityAt != rec.LastActivityAt {
		t.Errorf("late ACP session info replaced the current title or activity: %+v %v", saved, err)
	}
	if updates := agentUpdateFrames(t, observer); len(updates) != 0 {
		t.Errorf("late ACP session info published %d agent updates", len(updates))
	}
}

func TestACPControlPersistenceProjectsModelSessionInfo(t *testing.T) {
	srv := newACPControlPersistenceServer(t, nil)
	mp, _ := registeredACPControlAgent(t, srv, nil)
	observer := attachTestBroadcastClient(t, srv)
	sink := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{
		"agentId": acpControlAgentID, "requestId": "model", "modelId": "beta",
	}))
	if payload := responsePayload(t, sink); payload["accepted"] != true {
		t.Fatalf("model response = %+v", payload)
	}
	stored, err := srv.store.GetAgent(acpControlAgentID)
	if err != nil || stored == nil {
		t.Fatalf("stored agent = %+v, err = %v", stored, err)
	}
	live := mp.recordSnapshot()
	for _, checked := range []struct {
		label string
		rec   store.AgentRecord
	}{{"stored", *stored}, {"live", live}} {
		requireACPControlSelection(t, checked.label, checked.rec, "beta", "high", "default")
		if checked.rec.Title == nil || *checked.rec.Title != acpControlNativeTitle {
			t.Fatalf("%s title = %v, want native title", checked.label, checked.rec.Title)
		}
		if checked.rec.LastActivityAt != acpControlNativeUpdated {
			t.Fatalf("%s lastActivityAt = %q, want %q", checked.label, checked.rec.LastActivityAt, acpControlNativeUpdated)
		}
		if checked.rec.Config.ProviderOptions["permission"] != "deny" || checked.rec.Config.FeatureValues["keep"] != "original" || checked.rec.RuntimeInfo.Extra["kept"] != "yes" {
			t.Fatalf("%s unrelated fields changed: %+v %+v", checked.label, checked.rec.Config, checked.rec.RuntimeInfo)
		}
	}
	updates := agentUpdateFrames(t, observer)
	if len(updates) != 1 {
		t.Fatalf("broadcast %d agent_update frames, want 1: %+v", len(updates), updates)
	}
	agent, _ := updates[0]["agent"].(map[string]any)
	if agent["title"] != acpControlNativeTitle || agent["lastActivityAt"] != acpControlNativeUpdated || agent["model"] != "beta" || agent["currentModeId"] != "default" {
		t.Fatalf("broadcast snapshot = %+v", agent)
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	waitForCondition(t, 5*time.Second, func() bool {
		_, err := os.Stat(path)
		return err == nil
	}, "fixture marker "+filepath.Base(path))
}

func rejectACPControlValue(t *testing.T, srv *Server) {
	t.Helper()
	observer := attachTestBroadcastClient(t, srv)
	sink := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{
		"agentId": acpControlAgentID, "requestId": "reject", "modelId": "unknown",
	}))
	if payload := responsePayload(t, sink); payload["accepted"] != false || !strings.Contains(payload["error"].(string), "not available") {
		t.Fatalf("rejected model response = %+v", payload)
	}
	if updates := agentUpdateFrames(t, observer); len(updates) != 0 {
		t.Fatalf("rejected control broadcast %d agent updates: %+v", len(updates), updates)
	}
}

func TestACPControlPersistenceProjectsThinkingModeBundleSessionInfo(t *testing.T) {
	cases := []struct {
		name                  string
		apply                 func(*Server, *recordingSink)
		model, thinking, mode string
	}{
		{
			name: "thinking",
			apply: func(srv *Server, sink *recordingSink) {
				srv.handleSetAgentThinking(t.Context(), sink, request(t, map[string]any{
					"agentId": acpControlAgentID, "requestId": "thinking", "thinkingOptionId": "low",
				}))
			},
			model: "alpha", thinking: "low", mode: "default",
		},
		{
			name: "mode",
			apply: func(srv *Server, sink *recordingSink) {
				srv.handleSetAgentMode(t.Context(), sink, request(t, map[string]any{
					"agentId": acpControlAgentID, "requestId": "mode", "modeId": "plan",
				}))
			},
			model: "alpha", thinking: "high", mode: "plan",
		},
		{
			name: "bundle",
			apply: func(srv *Server, sink *recordingSink) {
				srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{
					"agentId": acpControlAgentID, "requestId": "bundle",
					"config": map[string]any{"modelId": "gamma", "thinkingOptionId": "low", "modeId": "plan"},
				}))
			},
			model: "gamma", thinking: "low", mode: "plan",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newACPControlPersistenceServer(t, nil)
			mp, _ := registeredACPControlAgent(t, srv, nil)
			observer := attachTestBroadcastClient(t, srv)
			sink := &recordingSink{}
			tc.apply(srv, sink)
			if payload := responsePayload(t, sink); payload["accepted"] != true {
				t.Fatalf("%s response = %+v", tc.name, payload)
			}
			stored, err := srv.store.GetAgent(acpControlAgentID)
			if err != nil || stored == nil {
				t.Fatalf("stored agent = %+v, err = %v", stored, err)
			}
			live := mp.recordSnapshot()
			for _, checked := range []struct {
				label string
				rec   store.AgentRecord
			}{{"stored", *stored}, {"live", live}} {
				requireACPControlSelection(t, checked.label, checked.rec, tc.model, tc.thinking, tc.mode)
				if checked.rec.Title == nil || *checked.rec.Title != acpControlNativeTitle {
					t.Fatalf("%s title = %v, want native title", checked.label, checked.rec.Title)
				}
				if checked.rec.LastActivityAt != acpControlNativeUpdated {
					t.Fatalf("%s lastActivityAt = %q, want %q", checked.label, checked.rec.LastActivityAt, acpControlNativeUpdated)
				}
				if checked.rec.Config.ProviderOptions["permission"] != "deny" || checked.rec.Config.FeatureValues["keep"] != "original" || checked.rec.RuntimeInfo.Extra["kept"] != "yes" {
					t.Fatalf("%s unrelated fields changed: %+v %+v", checked.label, checked.rec.Config, checked.rec.RuntimeInfo)
				}
			}
			if tc.name == "mode" && (stored.LastModeID == nil || *stored.LastModeID != "plan" || live.LastModeID == nil || *live.LastModeID != "plan") {
				t.Fatalf("lastModeId stored=%v live=%v, want plan", stored.LastModeID, live.LastModeID)
			}
			updates := agentUpdateFrames(t, observer)
			if len(updates) != 1 {
				t.Fatalf("broadcast %d agent_update frames, want 1: %+v", len(updates), updates)
			}
			agent, _ := updates[0]["agent"].(map[string]any)
			if agent["title"] != acpControlNativeTitle || agent["lastActivityAt"] != acpControlNativeUpdated || agent["model"] != tc.model || agent["currentModeId"] != tc.mode {
				t.Fatalf("broadcast snapshot = %+v", agent)
			}
		})
	}
}

func TestACPControlPersistencePreservesTitlePolicyAndLaterActivity(t *testing.T) {
	for _, policy := range []string{"manual", "auto"} {
		t.Run(policy, func(t *testing.T) {
			const laterActivity = "2025-06-01T00:00:00Z"
			srv := newACPControlPersistenceServer(t, nil)
			productTitle := "Product title"
			mp, _ := registeredACPControlAgent(t, srv, func(rec *store.AgentRecord) {
				rec.Title = &productTitle
				rec.ManualTitleSet = policy == "manual"
				rec.AutoTitleApplied = policy == "auto"
				rec.LastActivityAt = laterActivity
			})
			controls := []struct {
				name                  string
				apply                 func(*Server, *recordingSink)
				model, thinking, mode string
			}{
				{"model", func(srv *Server, sink *recordingSink) {
					srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{"agentId": acpControlAgentID, "modelId": "beta"}))
				}, "beta", "high", "default"},
				{"thinking", func(srv *Server, sink *recordingSink) {
					srv.handleSetAgentThinking(t.Context(), sink, request(t, map[string]any{"agentId": acpControlAgentID, "thinkingOptionId": "low"}))
				}, "beta", "low", "default"},
				{"mode", func(srv *Server, sink *recordingSink) {
					srv.handleSetAgentMode(t.Context(), sink, request(t, map[string]any{"agentId": acpControlAgentID, "modeId": "plan"}))
				}, "beta", "low", "plan"},
				{"bundle", func(srv *Server, sink *recordingSink) {
					srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{
						"agentId": acpControlAgentID,
						"config":  map[string]any{"modelId": "gamma", "thinkingOptionId": "high", "modeId": "default"},
					}))
				}, "gamma", "high", "default"},
			}
			for _, control := range controls {
				sink := &recordingSink{}
				control.apply(srv, sink)
				if payload := responsePayload(t, sink); payload["accepted"] != true {
					t.Fatalf("%s response = %+v", control.name, payload)
				}
				stored, err := srv.store.GetAgent(acpControlAgentID)
				if err != nil || stored == nil {
					t.Fatalf("stored agent = %+v, err = %v", stored, err)
				}
				live := mp.recordSnapshot()
				for _, checked := range []struct {
					label string
					rec   store.AgentRecord
				}{{"stored", *stored}, {"live", live}} {
					requireACPControlSelection(t, control.name+" "+checked.label, checked.rec, control.model, control.thinking, control.mode)
					if checked.rec.Title == nil || *checked.rec.Title != productTitle {
						t.Fatalf("%s %s title = %v, want %q", control.name, checked.label, checked.rec.Title, productTitle)
					}
					if checked.rec.LastActivityAt != laterActivity {
						t.Fatalf("%s %s lastActivityAt = %q, want %q", control.name, checked.label, checked.rec.LastActivityAt, laterActivity)
					}
				}
			}
		})
	}
}

func TestACPControlPersistencePreservesConcurrentOptions(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "hold")
	release := filepath.Join(dir, "release")
	srv := newACPControlPersistenceServer(t, map[string]string{
		"BYSPACE_ACP_CONTROL_HOLD_VALUE":  "beta",
		"BYSPACE_ACP_CONTROL_HOLD_MARKER": marker,
		"BYSPACE_ACP_CONTROL_RELEASE":     release,
	})
	mp, _ := registeredACPControlAgent(t, srv, nil)
	observer := attachTestBroadcastClient(t, srv)
	sink := &recordingSink{}
	done := make(chan struct{})
	go func() {
		srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{
			"agentId": acpControlAgentID, "requestId": "concurrent", "modelId": "beta",
		}))
		close(done)
	}()
	waitForFile(t, marker)
	systemPrompt := "Concurrent system prompt"
	_, updated, err := srv.store.UpdateAgent(acpControlAgentID, func(rec *store.AgentRecord) bool {
		rec.Config.FeatureValues["concurrent"] = "confirmed"
		rec.Config.ProviderOptions["concurrent"] = "confirmed"
		rec.Config.SystemPrompt = &systemPrompt
		return true
	})
	if err != nil || !updated {
		t.Fatalf("concurrent store update updated=%v err=%v", updated, err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("held model control did not finish")
	}
	if payload := responsePayload(t, sink); payload["accepted"] != true {
		t.Fatalf("model response = %+v", payload)
	}
	stored, err := srv.store.GetAgent(acpControlAgentID)
	if err != nil || stored == nil {
		t.Fatalf("stored agent = %+v err=%v", stored, err)
	}
	requireACPControlSelection(t, "stored", *stored, "beta", "high", "default")
	if stored.Config.FeatureValues["concurrent"] != "confirmed" || stored.Config.FeatureValues["keep"] != "original" ||
		stored.Config.ProviderOptions["concurrent"] != "confirmed" || stored.Config.ProviderOptions["permission"] != "deny" ||
		stored.Config.SystemPrompt == nil || *stored.Config.SystemPrompt != systemPrompt || stored.RuntimeInfo.Extra["kept"] != "yes" {
		t.Fatalf("concurrent confirmed options were overwritten: %+v %+v", stored.Config, stored.RuntimeInfo)
	}
	if stored.Title == nil || *stored.Title != acpControlNativeTitle || stored.LastActivityAt != acpControlNativeUpdated {
		t.Fatalf("stored session info = title %v activity %q", stored.Title, stored.LastActivityAt)
	}
	live := mp.recordSnapshot()
	requireACPControlSelection(t, "live", live, "beta", "high", "default")
	if live.Title == nil || *live.Title != acpControlNativeTitle || live.LastActivityAt != acpControlNativeUpdated {
		t.Fatalf("live session info = title %v activity %q", live.Title, live.LastActivityAt)
	}
	if updates := agentUpdateFrames(t, observer); len(updates) != 1 {
		t.Fatalf("broadcast %d agent_update frames, want 1: %+v", len(updates), updates)
	}
}

func TestACPControlPersistenceRejectsReplacedHandoffBeforeApplyingNativeSettings(t *testing.T) {
	srv := newACPControlPersistenceServer(t, nil)
	mp, rec := registeredACPControlAgent(t, srv, func(rec *store.AgentRecord) {
		rec.ProviderHistory = &store.ProviderHistory{Context: "source", ContextPending: true}
	})
	replacement := rec.Clone()
	replacement.ProviderHistory.ContextAttemptID = "replacement-attempt"
	if err := srv.store.UpsertAgent(replacement); err != nil {
		t.Fatal(err)
	}
	observer := attachTestBroadcastClient(t, srv)
	sink := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{
		"agentId": rec.ID, "requestId": "segment", "modelId": "beta",
	}))
	if payload := responsePayload(t, sink); payload["accepted"] != false {
		t.Errorf("accepted stale control: %+v", payload)
	}
	state, err := mp.session.GetState(t.Context())
	if err != nil || state == nil || state.Model == nil || state.Model.ID != "alpha" {
		t.Errorf("stale control reached the provider: %+v, %v", state, err)
	}
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil || saved == nil || !saved.ProviderHistory.SameSegment(replacement.ProviderHistory) || saved.Config.Model == nil || *saved.Config.Model != "alpha" {
		t.Fatalf("stale control changed replacement: %+v, %v", saved, err)
	}
	if updates := agentUpdateFrames(t, observer); len(updates) != 0 {
		t.Fatalf("stale control published %d updates", len(updates))
	}
}

func TestACPControlPersistenceDoesNotOverwriteNewNativeOwner(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "hold")
	release := filepath.Join(dir, "release")
	srv := newACPControlPersistenceServer(t, map[string]string{
		"BYSPACE_ACP_CONTROL_HOLD_VALUE":  "beta",
		"BYSPACE_ACP_CONTROL_HOLD_MARKER": marker,
		"BYSPACE_ACP_CONTROL_RELEASE":     release,
	})
	mp, _ := registeredACPControlAgent(t, srv, nil)
	observer := attachTestBroadcastClient(t, srv)
	sink := &recordingSink{}
	done := make(chan struct{})
	go func() {
		srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{
			"agentId": acpControlAgentID, "requestId": "new-owner", "modelId": "beta",
		}))
		close(done)
	}()
	waitForFile(t, marker)
	newOwnerModel := "new-owner-model"
	newOwnerTitle := "New owner title"
	newOwnerSession := "new-owner-session"
	_, updated, err := srv.store.UpdateAgent(acpControlAgentID, func(rec *store.AgentRecord) bool {
		rec.Persistence = &store.AgentPersistenceHandle{Provider: acpControlProviderID, SessionID: newOwnerSession, NativeHandle: newOwnerSession}
		rec.RuntimeInfo.SessionID = &newOwnerSession
		rec.Config.Model = &newOwnerModel
		rec.Title = &newOwnerTitle
		return true
	})
	if err != nil || !updated {
		t.Fatalf("new owner store update updated=%v err=%v", updated, err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("held model control did not finish")
	}
	if payload := responsePayload(t, sink); payload["accepted"] != false {
		t.Fatalf("stale control accepted against new native owner: %+v", payload)
	}
	stored, err := srv.store.GetAgent(acpControlAgentID)
	if err != nil || stored == nil {
		t.Fatalf("stored agent = %+v err=%v", stored, err)
	}
	if stored.Persistence == nil || stored.Persistence.SessionID != newOwnerSession ||
		stored.Config.Model == nil || *stored.Config.Model != newOwnerModel ||
		stored.Title == nil || *stored.Title != newOwnerTitle {
		t.Fatalf("new native owner was overwritten: %+v", stored)
	}
	if live := mp.recordSnapshot(); live.Config.Model == nil || *live.Config.Model != "alpha" {
		t.Fatalf("stale control advanced old runtime: %+v", live.Config)
	}
	if updates := agentUpdateFrames(t, observer); len(updates) != 0 {
		t.Fatalf("rejected stale owner broadcast %d agent updates: %+v", len(updates), updates)
	}
}

func TestACPControlPersistenceDoesNotRecreateDeletedRecord(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "hold")
	release := filepath.Join(dir, "release")
	srv := newACPControlPersistenceServer(t, map[string]string{
		"BYSPACE_ACP_CONTROL_HOLD_VALUE":  "beta",
		"BYSPACE_ACP_CONTROL_HOLD_MARKER": marker,
		"BYSPACE_ACP_CONTROL_RELEASE":     release,
	})
	mp, _ := registeredACPControlAgent(t, srv, nil)
	observer := attachTestBroadcastClient(t, srv)
	sink := &recordingSink{}
	done := make(chan struct{})
	go func() {
		srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{
			"agentId": acpControlAgentID, "requestId": "deleted", "modelId": "beta",
		}))
		close(done)
	}()
	waitForFile(t, marker)
	if err := srv.store.DeleteAgent(acpControlAgentID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("held model control did not finish")
	}
	if payload := responsePayload(t, sink); payload["accepted"] != false {
		t.Fatalf("deleted owner accepted control: %+v", payload)
	}
	if stored, err := srv.store.GetAgent(acpControlAgentID); err != nil || stored != nil {
		t.Fatalf("deleted record resurrected: %+v err=%v", stored, err)
	}
	if live := mp.recordSnapshot(); live.Config.Model == nil || *live.Config.Model != "alpha" {
		t.Fatalf("deleted owner advanced old runtime: %+v", live.Config)
	}
	if updates := agentUpdateFrames(t, observer); len(updates) != 0 {
		t.Fatalf("rejected deleted owner broadcast %d agent updates: %+v", len(updates), updates)
	}
}

func TestACPControlPersistenceDoesNotBroadcastUnchangedRejectedControl(t *testing.T) {
	srv := newACPControlPersistenceServer(t, nil)
	registeredACPControlAgent(t, srv, func(rec *store.AgentRecord) {
		title := acpControlNativeTitle
		model, thinking, mode := "alpha", "high", "default"
		rec.Title = &title
		rec.LastActivityAt = acpControlNativeUpdated
		rec.RuntimeInfo.Model = &model
		rec.RuntimeInfo.ThinkingOptionID = &thinking
		rec.RuntimeInfo.ModeID = &mode
	})
	rejectACPControlValue(t, srv)
}

func TestACPControlPersistenceKeepsDurableWriteFailureOutOfLiveRecord(t *testing.T) {
	srv := newACPControlPersistenceServer(t, nil)
	mp, rec := registeredACPControlAgent(t, srv, nil)
	observer := attachTestBroadcastClient(t, srv)
	relocateAgentRecordForFailedWrite(t, srv.homeDir, acpControlAgentID, rec.Cwd)
	sink := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{
		"agentId": acpControlAgentID, "requestId": "write-failure", "modelId": "beta",
	}))
	payload := responsePayload(t, sink)
	if payload["accepted"] != false || payload["error"] == nil {
		t.Fatalf("write failure response = %+v", payload)
	}
	live := mp.recordSnapshot()
	if live.Config == nil || live.Config.Model == nil || *live.Config.Model != "alpha" ||
		live.Config.ThinkingOptionID == nil || *live.Config.ThinkingOptionID != "high" ||
		live.Config.ModeID == nil || *live.Config.ModeID != "default" ||
		live.Title == nil || *live.Title != "Stale product title" || live.LastActivityAt != "2025-01-01T00:00:00Z" {
		t.Fatalf("failed write advanced live record: %+v", live)
	}
	if updates := agentUpdateFrames(t, observer); len(updates) != 0 {
		t.Fatalf("failed write broadcast %d agent updates: %+v", len(updates), updates)
	}
	stored, err := srv.store.GetAgent(acpControlAgentID)
	if err != nil || stored == nil {
		t.Fatalf("stored record = %+v err=%v", stored, err)
	}
	if stored.Config == nil || stored.Config.Model == nil || *stored.Config.Model != "alpha" ||
		stored.Config.ThinkingOptionID == nil || *stored.Config.ThinkingOptionID != "high" ||
		stored.Config.ModeID == nil || *stored.Config.ModeID != "default" ||
		stored.Title == nil || *stored.Title != "Stale product title" || stored.LastActivityAt != "2025-01-01T00:00:00Z" {
		t.Fatalf("failed write changed stored record: %+v", stored)
	}
}
