package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Catalog warmup publishes independently of a control request. Permit only those snapshots;
// rejected controls must still produce no agent, workspace, or other side-effect broadcasts.
func assertNoNativeControlBroadcasts(t *testing.T, observer *recordingSink) {
	t.Helper()
	for _, envelope := range decodeRecordedMessages(t, observer) {
		message, _ := envelope["message"].(map[string]any)
		if message["type"] != "providers_snapshot_update" {
			t.Fatalf("unacknowledged control broadcast: %v", envelope)
		}
	}
}

func TestNativeProfileRetainsAcknowledgedModelWhenThinkingFails(t *testing.T) {
	srv, mp, _ := claudeModeServer(t, buildClaudeModeCLI(t), "claude")
	sink := &recordingSink{}
	srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{
		"agentId": mp.recordSnapshot().ID,
		"config":  map[string]any{"modelId": "opus", "thinkingOptionId": "low", "modeId": "plan"},
	}))
	response := responsePayload(t, sink)
	if response["accepted"] != false || !strings.Contains(response["error"].(string), "flag settings refused by policy") {
		t.Fatalf("response=%v", response)
	}
	saved, err := store.New(srv.homeDir).GetAgent(mp.recordSnapshot().ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Config.Model == nil || *saved.Config.Model != "opus" || saved.Config.ThinkingOptionID != nil || *saved.Config.ModeID != "default" {
		t.Fatalf("profile did not preserve exactly the acknowledged prefix: %+v", saved.Config)
	}
}

func TestNativeControlRejectionKeepsAcknowledgedSettings(t *testing.T) {
	binary := buildClaudeModeCLI(t)
	for _, provider := range []string{"claude", "custom-claude"} {
		t.Run(provider, func(t *testing.T) {
			srv, mp, _ := claudeModeServer(t, binary, provider)
			id := mp.recordSnapshot().ID
			for _, tc := range []struct{ name, field, value, errorText string }{
				{"model", "modelId", "reject-model", "model refused by policy"},
				{"thinking", "thinkingOptionId", "low", "flag settings refused by policy"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					before := mp.recordSnapshot().Config
					observer := attachTestBroadcastClient(t, srv)
					sink := &recordingSink{}
					req := request(t, map[string]any{"agentId": id, tc.field: tc.value})
					if tc.name == "model" {
						srv.handleSetAgentModel(t.Context(), sink, req)
					} else {
						srv.handleSetAgentThinking(t.Context(), sink, req)
					}
					response := responsePayload(t, sink)
					if response["accepted"] != false || !strings.Contains(response["error"].(string), tc.errorText) {
						t.Fatalf("response=%v", response)
					}
					saved, err := store.New(srv.homeDir).GetAgent(id)
					if err != nil {
						t.Fatal(err)
					}
					if tc.name == "model" && !sameControl(saved.Config.Model, before.Model) {
						t.Fatalf("rejected model persisted: %+v", saved.Config)
					}
					if tc.name == "thinking" && !sameControl(saved.Config.ThinkingOptionID, before.ThinkingOptionID) {
						t.Fatalf("rejected thinking persisted: %+v", saved.Config)
					}
					assertNoNativeControlBroadcasts(t, observer)
				})
			}
		})
	}
}

func TestNativeFeatureRejectionDoesNotReplaceSession(t *testing.T) {
	srv, mp, session := claudeModeServer(t, buildClaudeModeCLI(t), "custom-claude")
	before, _ := session.GetState(t.Context())
	sink := &recordingSink{}
	srv.handleAgentParityOps(t.Context(), sink, "set_agent_feature_request", request(t, map[string]any{
		"agentId": mp.recordSnapshot().ID, "featureId": "fast_mode", "value": true,
	}))
	response := responsePayload(t, sink)
	if response["accepted"] != false {
		t.Fatalf("unsupported Fast accepted: %v", response)
	}
	after, _ := session.GetState(t.Context())
	if before.SessionID != after.SessionID {
		t.Fatal("session replaced")
	}
	saved, err := store.New(srv.homeDir).GetAgent(mp.recordSnapshot().ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Config.FeatureValues["fast_mode"] == true {
		t.Fatal("rejected feature persisted")
	}
}

func TestNativeModelResetReachesPeer(t *testing.T) {
	srv, mp, _ := claudeModeServer(t, buildClaudeModeCLI(t), "claude")
	// The fixture captures native requests; a reset must not only clear the saved preference.
	sink := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), sink, json.RawMessage(`{"agentId":"`+mp.recordSnapshot().ID+`","modelId":null}`))
	if responsePayload(t, sink)["accepted"] != true {
		t.Fatal(responsePayload(t, sink))
	}
	controls := capturedClaudeControls(t, srv)
	last := controls[len(controls)-1]
	if last["subtype"] != "set_model" || last["model"] != nil {
		t.Fatalf("reset did not reach native peer: %v", controls)
	}
}

func TestClaudeLiveFeaturesRequireNativeAcknowledgement(t *testing.T) {
	binary := buildClaudeModeCLI(t)
	for _, feature := range []string{"fast_mode", "ultracode"} {
		t.Run(feature, func(t *testing.T) {
			srv, mp, _ := claudeModeServer(t, binary, "custom-claude")
			modelSink := &recordingSink{}
			srv.handleSetAgentModel(t.Context(), modelSink, request(t, map[string]any{"agentId": mp.recordSnapshot().ID, "modelId": "claude-opus-4-8"}))
			if responsePayload(t, modelSink)["accepted"] != true {
				t.Fatal(responsePayload(t, modelSink))
			}
			sink := &recordingSink{}
			srv.handleAgentParityOps(t.Context(), sink, "set_agent_feature_request", request(t, map[string]any{"agentId": mp.recordSnapshot().ID, "featureId": feature, "value": true}))
			if responsePayload(t, sink)["accepted"] != true {
				t.Fatal(responsePayload(t, sink))
			}
			controls := capturedClaudeControls(t, srv)
			last := controls[len(controls)-1]
			setting := feature
			if feature == "fast_mode" {
				setting = "fastMode"
			}
			settings, ok := last["settings"].(map[string]any)
			if last["subtype"] != "apply_flag_settings" || !ok || settings[setting] != true {
				t.Fatalf("native feature not applied: %v", controls)
			}
			saved, err := store.New(srv.homeDir).GetAgent(mp.recordSnapshot().ID)
			if err != nil || saved.Config.FeatureValues[feature] != true {
				t.Fatalf("saved=%+v err=%v", saved, err)
			}
		})
	}
}

func TestClaudeFeatureNativeRejectionRollsBack(t *testing.T) {
	srv, mp, _ := claudeModeServer(t, buildClaudeModeCLI(t), "claude", "BYSPACE_CLAUDE_REJECT_FLAGS=1")
	modelSink := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), modelSink, request(t, map[string]any{"agentId": mp.recordSnapshot().ID, "modelId": "claude-opus-4-6"}))
	sink := &recordingSink{}
	srv.handleAgentParityOps(t.Context(), sink, "set_agent_feature_request", request(t, map[string]any{"agentId": mp.recordSnapshot().ID, "featureId": "fast_mode", "value": true}))
	response := responsePayload(t, sink)
	if response["accepted"] != false || !strings.Contains(response["error"].(string), "flag settings refused by policy") {
		t.Fatalf("response=%v", response)
	}
	saved, err := store.New(srv.homeDir).GetAgent(mp.recordSnapshot().ID)
	if err != nil || saved.Config.FeatureValues["fast_mode"] == true {
		t.Fatalf("saved=%+v err=%v", saved, err)
	}
}

func TestClaudeModelDisablesUnsupportedLiveFlags(t *testing.T) {
	srv, mp, _ := claudeModeServer(t, buildClaudeModeCLI(t), "claude")
	id := mp.recordSnapshot().ID
	for _, req := range []map[string]any{
		{"agentId": id, "config": map[string]any{"modelId": "claude-opus-4-8", "featureValues": map[string]any{"fast_mode": true, "ultracode": true}}},
		{"agentId": id, "config": map[string]any{"modelId": "claude-sonnet-4-6"}},
	} {
		sink := &recordingSink{}
		srv.handleAgentConfigApply(t.Context(), sink, request(t, req))
		if responsePayload(t, sink)["accepted"] != true {
			t.Fatal(responsePayload(t, sink))
		}
	}
	controls := capturedClaudeControls(t, srv)
	var fastOff, ultraOff bool
	for _, control := range controls {
		if control["subtype"] != "apply_flag_settings" {
			continue
		}
		settings := control["settings"].(map[string]any)
		if settings["fastMode"] == false {
			fastOff = true
		}
		if settings["ultracode"] == false {
			ultraOff = true
		}
	}
	if !fastOff || !ultraOff {
		t.Fatalf("unsupported model retained live flags: %v", controls)
	}
	saved, err := store.New(srv.homeDir).GetAgent(id)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Config.FeatureValues["fast_mode"] != false || saved.Config.FeatureValues["ultracode"] != true {
		t.Fatalf("feature preferences=%v", saved.Config.FeatureValues)
	}
}

func TestClaudeModelKeepsAcknowledgedChangeWhenDependentFlagFails(t *testing.T) {
	srv, mp, _ := claudeModeServer(t, buildClaudeModeCLI(t), "claude", "BYSPACE_CLAUDE_REJECT_FLAG_DISABLE=1")
	id := mp.recordSnapshot().ID
	setup := &recordingSink{}
	srv.handleAgentConfigApply(t.Context(), setup, request(t, map[string]any{"agentId": id, "config": map[string]any{"modelId": "claude-opus-4-8", "featureValues": map[string]any{"fast_mode": true}}}))
	if responsePayload(t, setup)["accepted"] != true {
		t.Fatal(responsePayload(t, setup))
	}
	sink := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{"agentId": id, "modelId": "claude-sonnet-4-6"}))
	response := responsePayload(t, sink)
	if response["accepted"] != false || !strings.Contains(response["error"].(string), "flag disable refused by policy") {
		t.Fatal(response)
	}
	saved, err := store.New(srv.homeDir).GetAgent(id)
	if err != nil || *saved.Config.Model != "claude-sonnet-4-6" || saved.Config.FeatureValues["fast_mode"] != true {
		t.Fatalf("acknowledged prefix lost: %+v %v", saved, err)
	}
	reset := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), reset, request(t, map[string]any{"agentId": id, "modelId": nil}))
	if responsePayload(t, reset)["accepted"] != false {
		t.Fatal(responsePayload(t, reset))
	}
	saved, err = store.New(srv.homeDir).GetAgent(id)
	if err != nil || saved.Config.Model != nil {
		t.Fatalf("acknowledged reset lost after flag rejection: %+v %v", saved, err)
	}
}

func TestNativeOMPControlPeer(t *testing.T) {
	if os.Getenv("BYSPACE_OMP_CONTROL_PEER") != "1" {
		return
	}
	out := json.NewEncoder(os.Stdout)
	in := json.NewDecoder(os.Stdin)
	_ = out.Encode(map[string]any{"type": "ready", "protocolVersion": 1})
	for {
		var req map[string]any
		if in.Decode(&req) != nil {
			os.Exit(0)
		}
		success := true
		data := map[string]any{}
		switch req["type"] {
		case "set_model", "set_thinking_level", "set_fast_mode":
			success = false
		case "get_state":
			data["sessionId"] = "omp-controls"
			data["sessionFile"] = "omp-controls.jsonl"
		}
		_ = out.Encode(map[string]any{"type": "response", "id": req["id"], "command": req["type"], "success": success, "error": "native OMP control refused", "data": data})
	}
}

func TestOMPRejectedNativeControlsRemainVisible(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"omp": map[string]any{"enabled": true}}}); err != nil {
		t.Fatal(err)
	}
	rec := coldAgent(t, srv, "agt_omp_controls", "omp")
	oldModel, oldThinking := "old", "high"
	rec.Config = &store.AgentConfig{Model: &oldModel, ThinkingOptionID: &oldThinking, FeatureValues: map[string]any{"fast_mode": false}}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		cfg.Env = append(os.Environ(), "BYSPACE_OMP_CONTROL_PEER=1")
		cfg.MCPServers = nil
		return providers.StartOMPSession(cfg, binary, []string{"-test.run=^TestNativeOMPControlPeer$", "--"})
	}
	mp, err := srv.startOrGetPiAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	for _, control := range []string{"model", "thinking", "feature"} {
		t.Run(control, func(t *testing.T) {
			sink := &recordingSink{}
			req := request(t, map[string]any{"agentId": rec.ID, "modelId": "new", "thinkingOptionId": "low", "featureId": "fast_mode", "value": true})
			switch control {
			case "model":
				srv.handleSetAgentModel(t.Context(), sink, req)
			case "thinking":
				srv.handleSetAgentThinking(t.Context(), sink, req)
			case "feature":
				srv.handleAgentParityOps(t.Context(), sink, "set_agent_feature_request", req)
			}
			response := responsePayload(t, sink)
			if response["accepted"] != false || !strings.Contains(response["error"].(string), "native OMP control refused") {
				t.Fatalf("response=%v", response)
			}
			saved, err := store.New(srv.homeDir).GetAgent(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if saved.Config == nil || saved.Config.Model == nil || saved.Config.ThinkingOptionID == nil || *saved.Config.Model != "old" || *saved.Config.ThinkingOptionID != "high" || saved.Config.FeatureValues["fast_mode"] != false {
				t.Fatalf("rejected controls persisted: %+v", saved.Config)
			}
			if mp.session.Status() == "closed" {
				t.Fatal("native rejection replaced session")
			}
		})
	}
}

func TestNativeControlsSerializeThroughLifecycleLane(t *testing.T) {
	srv, mp, session := claudeModeServer(t, buildClaudeModeCLI(t), "claude", "BYSPACE_CLAUDE_HOLD_MODE=plan")
	pending := make(chan struct{}, 1)
	unsubscribe := session.OnEvent(func(event map[string]any) {
		if event["subtype"] == "fixture_mode_pending" {
			pending <- struct{}{}
		}
	})
	defer unsubscribe()
	first, second := &recordingSink{}, &recordingSink{}
	doneFirst, doneSecond := make(chan struct{}), make(chan struct{})
	modeReq := request(t, map[string]any{"agentId": mp.recordSnapshot().ID, "modeId": "plan"})
	modelReq := request(t, map[string]any{"agentId": mp.recordSnapshot().ID, "modelId": "claude-opus-4-8"})
	go func() { srv.handleSetAgentMode(t.Context(), first, modeReq); close(doneFirst) }()
	select {
	case <-pending:
	case <-time.After(5 * time.Second):
		t.Fatal("native mode was not held")
	}
	go func() { srv.handleSetAgentModel(t.Context(), second, modelReq); close(doneSecond) }()
	select {
	case <-doneSecond:
		t.Fatal("second control completed while native mode was pending")
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := session.SetModel(t.Context(), "claude", "release-mode"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-doneFirst:
	case <-time.After(5 * time.Second):
		t.Fatal("mode did not finish")
	}
	select {
	case <-doneSecond:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not finish")
	}
	if responsePayload(t, first)["accepted"] != true || responsePayload(t, second)["accepted"] != true {
		t.Fatal("serialized controls failed")
	}
	controls := capturedClaudeControls(t, srv)
	want := []any{"sonnet", "plan", "release-mode", "claude-opus-4-8"}
	if len(controls) != len(want) {
		t.Fatalf("wire=%v", controls)
	}
	for index, control := range controls {
		value := control["model"]
		if control["subtype"] == "set_permission_mode" {
			value = control["mode"]
		}
		if value != want[index] {
			t.Fatalf("wire ordering=%v", controls)
		}
	}
}

func TestNativeStaleControlCannotRecreateDeletedRecord(t *testing.T) {
	srv, mp, session := claudeModeServer(t, buildClaudeModeCLI(t), "claude", "BYSPACE_CLAUDE_HOLD_MODE=plan")
	srv.agentPersistence.Wait()
	pending := make(chan struct{}, 1)
	unsubscribe := session.OnEvent(func(event map[string]any) {
		if event["subtype"] == "fixture_mode_pending" {
			pending <- struct{}{}
		}
	})
	defer unsubscribe()
	sink := &recordingSink{}
	done := make(chan struct{})
	req := request(t, map[string]any{"agentId": mp.recordSnapshot().ID, "modeId": "plan"})
	go func() { srv.handleSetAgentMode(t.Context(), sink, req); close(done) }()
	select {
	case <-pending:
	case <-time.After(5 * time.Second):
		t.Fatal("native mode was not held")
	}
	if err := srv.store.DeleteAgent(mp.recordSnapshot().ID); err != nil {
		t.Fatal(err)
	}
	observer := attachTestBroadcastClient(t, srv)
	if _, err := session.SetModel(t.Context(), "claude", "release-mode"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("mode did not finish")
	}
	if responsePayload(t, sink)["accepted"] != false {
		t.Fatal("stale control accepted")
	}
	saved, err := store.New(srv.homeDir).GetAgent(mp.recordSnapshot().ID)
	if err != nil || saved != nil {
		t.Fatalf("deleted record recreated: %+v %v", saved, err)
	}
	assertNoNativeControlBroadcasts(t, observer)
}

func TestNativeStaleFeatureObservationCannotRecreateRecord(t *testing.T) {
	srv, mp, session := claudeModeServer(t, buildClaudeModeCLI(t), "claude", "BYSPACE_CLAUDE_HOLD_FLAG_DISABLE=1")
	id := mp.recordSnapshot().ID
	setup := &recordingSink{}
	srv.handleAgentConfigApply(t.Context(), setup, request(t, map[string]any{"agentId": id, "config": map[string]any{"modelId": "claude-opus-4-8", "featureValues": map[string]any{"fast_mode": true}}}))
	if responsePayload(t, setup)["accepted"] != true {
		t.Fatal(responsePayload(t, setup))
	}
	srv.agentPersistence.Wait()
	pending := make(chan struct{}, 1)
	unsubscribe := session.OnEvent(func(event map[string]any) {
		if event["subtype"] == "fixture_flags_pending" {
			pending <- struct{}{}
		}
	})
	defer unsubscribe()
	sink := &recordingSink{}
	done := make(chan struct{})
	req := request(t, map[string]any{"agentId": id, "modelId": "claude-sonnet-4-6"})
	go func() { srv.handleSetAgentModel(t.Context(), sink, req); close(done) }()
	select {
	case <-pending:
	case <-time.After(5 * time.Second):
		t.Fatal("native flags were not held")
	}
	if err := srv.store.DeleteAgent(id); err != nil {
		t.Fatal(err)
	}
	observer := attachTestBroadcastClient(t, srv)
	if err := session.SetMode(t.Context(), "default"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not finish")
	}
	saved, err := store.New(srv.homeDir).GetAgent(id)
	if err != nil || saved != nil || responsePayload(t, sink)["accepted"] != false {
		t.Fatalf("stale feature observation restored record: saved=%+v error=%v frames=%v response=%v", saved, err, decodeRecordedMessages(t, observer), responsePayload(t, sink))
	}
	assertNoNativeControlBroadcasts(t, observer)
}

func TestNativeProfileModelResetAndRestartOnlyThinking(t *testing.T) {
	srv, mp, _ := claudeModeServer(t, buildClaudeModeCLI(t), "claude")
	sink := &recordingSink{}
	srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{"agentId": mp.recordSnapshot().ID, "config": map[string]any{"modelId": nil, "thinkingOptionId": nil}}))
	response := responsePayload(t, sink)
	if response["accepted"] != false || !strings.Contains(response["error"].(string), "next session") {
		t.Fatalf("response=%v", response)
	}
	controls := capturedClaudeControls(t, srv)
	last := controls[len(controls)-1]
	if last["subtype"] != "set_model" || last["model"] != nil {
		t.Fatalf("profile reset did not reach peer: %v", controls)
	}
	saved, err := store.New(srv.homeDir).GetAgent(mp.recordSnapshot().ID)
	if err != nil || saved.Config.Model != nil || saved.Config.ThinkingOptionID != nil {
		t.Fatalf("saved=%+v err=%v", saved, err)
	}
}

func capturedClaudeControls(t *testing.T, srv *Server) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(srv.homeDir, "wire.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var controls []map[string]any
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		var frame map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			t.Fatal(err)
		}
		if req, ok := frame["request"].(map[string]any); ok {
			controls = append(controls, req)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return controls
}

func sameControl(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
