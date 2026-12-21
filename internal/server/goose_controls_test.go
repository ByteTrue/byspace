package server

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestGooseRejectedModelDoesNotPersistRequestedConfiguration(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	for _, operation := range []string{"model", "profile"} {
		t.Run(operation, func(t *testing.T) {
			srv, err := New(Options{HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = srv.Close() })
			rec := coldAgent(t, srv, "agent_goose_controls", "goose")
			oldModel := "direct/shared"
			rec.Config = &store.AgentConfig{Model: &oldModel}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			config := map[string]any{"extends": "acp", "command": []string{executable, "-test.run=^TestGooseConfigFixture$"}}
			spec, _ := providers.ProviderSpecForLaunch("goose", config)
			session, err := providers.StartACPSession(providers.LaunchConfig{
				Provider: "goose", Cwd: t.TempDir(), Env: append(os.Environ(), "BYSPACE_GOOSE_CONFIG_FIXTURE=1"),
			}, spec, "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = session.Close() })
			srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return session, nil }
			if _, err := srv.startOrGetPiAgent(rec); err != nil {
				t.Fatal(err)
			}
			sink := &recordingSink{}
			if operation == "model" {
				srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{
					"agentId": rec.ID, "requestId": "goose-model", "modelId": "gateway/vendor/nested/model",
				}))
			} else {
				srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{
					"agentId": rec.ID, "requestId": "goose-profile", "config": map[string]any{"modelId": "gateway/vendor/nested/model"},
				}))
			}
			if payload := responsePayload(t, sink); payload["accepted"] != false {
				t.Fatalf("response=%+v", payload)
			}
			updated, err := srv.store.GetAgent(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if updated.Config == nil || updated.Config.Model == nil || *updated.Config.Model != oldModel {
				t.Fatalf("rejected model persisted: %+v", updated.Config)
			}
			state, err := session.GetState(t.Context())
			if err != nil || state.Model == nil || state.Model.ID != "gateway/shared" {
				t.Fatalf("partially accepted native state = %#v, error = %v", state, err)
			}
		})
	}
}

// A real ACP subprocess accepts the backend and then rejects the model. No provider CLI is used.
func TestGooseConfigFixture(t *testing.T) {
	if os.Getenv("BYSPACE_GOOSE_CONFIG_FIXTURE") != "1" {
		return
	}
	backend := "direct"
	options := func() []any {
		return []any{
			map[string]any{"id": "provider", "type": "select", "currentValue": backend, "options": []any{
				map[string]any{"value": "direct"}, map[string]any{"value": "gateway"},
			}},
			map[string]any{"id": "model", "type": "select", "category": "model", "currentValue": "shared", "options": []any{
				map[string]any{"value": "shared"}, map[string]any{"value": "vendor/nested/model"},
			}},
		}
	}
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(2)
		}
		if req.ID == nil {
			continue
		}
		var result any = map[string]any{}
		var failure any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}}
		case "session/new":
			result = map[string]any{"sessionId": "goose-config", "configOptions": options()}
		case "_goose/unstable/providers/list":
			result = map[string]any{"entries": []any{map[string]any{
				"providerId": "gateway", "providerName": "Gateway", "configured": true,
				"models": []any{map[string]any{"id": "vendor/nested/model", "name": "Nested"}},
			}}}
		case "session/set_config_option":
			if req.Params["configId"] == "provider" {
				backend, _ = req.Params["value"].(string)
				result = map[string]any{"configOptions": options()}
			} else {
				failure = map[string]any{"code": -32602, "message": "native model rejected"}
			}
		default:
			failure = map[string]any{"code": -32601, "message": "Method not found"}
		}
		response := map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}
		if failure != nil {
			delete(response, "result")
			response["error"] = failure
		}
		if encoder.Encode(response) != nil {
			os.Exit(2)
		}
	}
	os.Exit(0)
}
