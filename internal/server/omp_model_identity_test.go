package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// Only the native CLI is replaced: launch arguments, RPC, controls, and disk persistence are real.
func TestOMPModelIdentityPeer(t *testing.T) {
	if os.Getenv("BYSPACE_OMP_IDENTITY_PEER") != "1" {
		return
	}
	var expectedPrefix []string
	if err := json.Unmarshal([]byte(os.Getenv("BYSPACE_OMP_IDENTITY_ARGV")), &expectedPrefix); err != nil || len(os.Args)-1 < len(expectedPrefix) || !slices.Equal(os.Args[1:1+len(expectedPrefix)], expectedPrefix) {
		fmt.Fprintln(os.Stderr, "OMP fixture lost exact command prefix")
		os.Exit(3)
	}
	model := "fixture/default"
	sessionFile := ""
	for i, arg := range os.Args {
		if arg == "--model" && i+1 < len(os.Args) {
			model = os.Args[i+1]
		}
		if arg == "--session" && i+1 < len(os.Args) {
			sessionFile = os.Args[i+1]
		}
	}
	if sessionFile == "" {
		os.Exit(2)
	}
	provider, id, _ := strings.Cut(model, "/")
	out, in := json.NewEncoder(os.Stdout), json.NewDecoder(os.Stdin)
	_ = out.Encode(map[string]any{"type": "ready", "protocolVersion": 1})
	for {
		var req map[string]any
		if in.Decode(&req) != nil {
			os.Exit(0)
		}
		data := map[string]any{}
		success, message := true, ""
		switch req["type"] {
		case "set_model":
			requestedProvider, _ := req["provider"].(string)
			requestedID, _ := req["modelId"].(string)
			if requestedProvider != "fixture" || requestedID == "" || strings.HasPrefix(requestedID, "fixture/") {
				success, message = false, "expected separate fixture provider and native model ID"
			} else {
				provider, id = requestedProvider, requestedID
				data = map[string]any{"provider": provider, "id": id, "name": id}
			}
		case "get_state":
			data = map[string]any{"sessionId": "omp-identity", "sessionFile": sessionFile, "model": map[string]any{"provider": provider, "id": id}, "thinkingLevel": "high"}
		case "get_available_models":
			data["models"] = []any{map[string]any{"provider": "fixture", "id": "nested/model", "name": "Nested model"}}
		}
		_ = out.Encode(map[string]any{"type": "response", "id": req["id"], "command": req["type"], "success": success, "error": message, "data": data})
	}
}

func ompModelIdentityServer(t *testing.T, model string) (*Server, *managedAgent) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := []string{binary, "-test.run=^TestOMPModelIdentityPeer$", "--", "omp-model-fixture", " argument with spaces "}
	prefix, err := json.Marshal(command[1:])
	if err != nil {
		t.Fatal(err)
	}
	srv := newConfiguredFactoryTestServer(t, "omp", command, map[string]any{"BYSPACE_OMP_IDENTITY_PEER": "1", "BYSPACE_OMP_IDENTITY_ARGV": string(prefix)})
	rec := coldAgent(t, srv, "agt_omp_identity", "omp")
	rec.Config = &store.AgentConfig{Model: &model}
	// A native handle avoids asynchronous initial persistence and exercises history hydration on resume.
	rec.Persistence = &store.AgentPersistenceHandle{Provider: "omp", SessionID: "omp-identity", NativeHandle: filepath.Join(srv.homeDir, "identity.jsonl")}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		requireConfiguredFactoryLaunch(t, cfg, "omp", command)
		if cfg.SessionHandle != filepath.Join(srv.homeDir, "identity.jsonl") {
			t.Fatalf("OMP resume handle = %q", cfg.SessionHandle)
		}
		cfg.MCPServers = nil
		return providers.StartProviderSession(cfg)
	}
	mp, err := srv.startOrGetAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	return srv, mp
}

func assertOMPModelIdentity(t *testing.T, mp *managedAgent, want string) {
	t.Helper()
	state, err := mp.session.GetState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Model == nil || state.Model.Provider != "fixture" || state.Model.ID != want {
		t.Fatalf("native model = %+v, want fixture/%s", state.Model, want)
	}
}

func TestOMPModelIdentityLaunchControlAndResume(t *testing.T) {
	srv, mp := ompModelIdentityServer(t, "fixture/launch/model")
	assertOMPModelIdentity(t, mp, "launch/model")
	models, err := mp.session.(*providers.OMPManagedSession).GetAvailableModels(t.Context())
	if err != nil || len(models) != 1 || models[0].ID != "fixture/nested/model" {
		t.Fatalf("catalog=%+v err=%v", models, err)
	}
	sink := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{"agentId": mp.recordSnapshot().ID, "modelId": models[0].ID}))
	if responsePayload(t, sink)["accepted"] != true {
		t.Fatal(responsePayload(t, sink))
	}
	assertOMPModelIdentity(t, mp, "nested/model")
	saved, err := store.New(srv.homeDir).GetAgent(mp.recordSnapshot().ID)
	if err != nil || saved.Config.Model == nil || *saved.Config.Model != "fixture/nested/model" {
		t.Fatalf("saved=%+v err=%v", saved, err)
	}
	resumed, err := srv.restartAgentSession(t.Context(), mp)
	if err != nil {
		t.Fatal(err)
	}
	assertOMPModelIdentity(t, resumed, "nested/model")

	profile := &recordingSink{}
	srv.handleAgentConfigApply(t.Context(), profile, request(t, map[string]any{"agentId": saved.ID, "config": map[string]any{"modelId": "fixture/profile/nested/model"}}))
	if responsePayload(t, profile)["accepted"] != true {
		t.Fatal(responsePayload(t, profile))
	}
	saved, err = store.New(srv.homeDir).GetAgent(saved.ID)
	if err != nil || saved.Config.Model == nil || *saved.Config.Model != "fixture/profile/nested/model" {
		t.Fatalf("profile model not persisted: %+v err=%v", saved.Config, err)
	}
	resumed, err = srv.restartAgentSession(t.Context(), resumed)
	if err != nil {
		t.Fatal(err)
	}
	assertOMPModelIdentity(t, resumed, "profile/nested/model")

	// An empty native model is rejected by this peer; reset must not silently clear saved intent.
	for _, bundle := range []bool{false, true} {
		reset := &recordingSink{}
		if bundle {
			srv.handleAgentConfigApply(t.Context(), reset, request(t, map[string]any{"agentId": saved.ID, "config": map[string]any{"modelId": nil}}))
		} else {
			srv.handleSetAgentModel(t.Context(), reset, request(t, map[string]any{"agentId": saved.ID, "modelId": nil}))
		}
		if responsePayload(t, reset)["accepted"] != false {
			t.Fatal(responsePayload(t, reset))
		}
		unchanged, err := store.New(srv.homeDir).GetAgent(saved.ID)
		if err != nil || unchanged.Config.Model == nil || *unchanged.Config.Model != "fixture/profile/nested/model" {
			t.Fatalf("rejected reset changed model: %+v err=%v", unchanged.Config, err)
		}
		assertOMPModelIdentity(t, resumed, "profile/nested/model")
	}
}
