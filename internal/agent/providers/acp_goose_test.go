package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"
)

func gooseFixtureConfig(t *testing.T, behavior string) map[string]any {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"extends": "acp", "command": []string{executable, "-test.run=^TestGooseACPFixture$"},
		"env": map[string]any{"BYSPACE_GOOSE_FIXTURE": "1", "BYSPACE_GOOSE_BEHAVIOR": behavior},
	}
}

func TestGooseCatalogQualifiesConfiguredBackends(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	catalog, err := FetchACPProviderCatalog(ctx, "goose", gooseFixtureConfig(t, ""), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, model := range catalog.Models {
		ids = append(ids, model.ID)
		if model.Provider != "goose" || !model.IsSelectable || model.Description == "" {
			t.Fatalf("missing backend model metadata: %#v", model)
		}
		if model.IsDefault != (model.ID == "direct/shared") {
			t.Fatalf("incorrect default: %#v", model)
		}
	}
	if want := []string{"direct/shared", "gateway/shared", "gateway/vendor/nested/model"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("models = %v, want %v", ids, want)
	}
}

func startGooseFixture(t *testing.T, provider, behavior string) *ACPSession {
	t.Helper()
	config := gooseFixtureConfig(t, behavior)
	spec := ResolveProviderSpecWithConfig(provider, config)
	session, err := StartACPSession(LaunchConfig{
		Provider: provider, ProviderConfig: config, Cwd: t.TempDir(), Env: acpConformanceEnvironment(config),
	}, spec, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestGooseModelSelectionPreservesNestedID(t *testing.T) {
	session := startGooseFixture(t, "goose", "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	selected, err := session.SetModel(ctx, "goose", "gateway/vendor/nested/model")
	if err != nil {
		t.Fatal(err)
	}
	if selected.ID != "gateway/vendor/nested/model" {
		t.Fatalf("selected = %#v", selected)
	}
	state, err := session.GetState(ctx)
	if err != nil || state.Model == nil || state.Model.ID != "gateway/vendor/nested/model" {
		t.Fatalf("state = %#v, error = %v", state, err)
	}
}

func TestGooseLaunchAppliesQualifiedDraftModel(t *testing.T) {
	for _, behavior := range []string{"", "model-reject"} {
		t.Run(behavior, func(t *testing.T) {
			config := gooseFixtureConfig(t, behavior)
			spec := ResolveProviderSpecWithConfig("goose", config)
			session, err := StartACPSession(LaunchConfig{
				Provider: "goose", ProviderConfig: config, Cwd: t.TempDir(), Env: acpConformanceEnvironment(config),
				Model: "gateway/vendor/nested/model",
			}, spec, "")
			if behavior == "model-reject" {
				if err == nil || session != nil {
					t.Fatalf("draft rejection was ignored: session=%v, error=%v", session, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = session.Close() })
			state, err := session.GetState(t.Context())
			if err != nil || state.Model == nil || state.Model.ID != "gateway/vendor/nested/model" {
				t.Fatalf("draft model = %#v, error = %v", state, err)
			}
		})
	}
}

func TestGooseBackendAcknowledgementCanClearCurrentModel(t *testing.T) {
	session := startGooseFixture(t, "goose", "clear-model")
	selected, err := session.SetModel(t.Context(), "goose", "gateway/vendor/nested/model")
	if err != nil || selected == nil || selected.ID != "gateway/vendor/nested/model" {
		t.Fatalf("backend with no current model = %#v, error = %v", selected, err)
	}
}

func TestGooseNotificationAcknowledgesBackendAndModel(t *testing.T) {
	session := startGooseFixture(t, "goose", "notify")
	selected, err := session.SetModel(t.Context(), "goose", "gateway/vendor/nested/model")
	if err != nil || selected == nil || selected.ID != "gateway/vendor/nested/model" {
		t.Fatalf("notification selection = %#v, error = %v", selected, err)
	}
}

func TestGooseModelSelectionSupersedesNativeModelCatalog(t *testing.T) {
	session := startGooseFixture(t, "goose", "native-models")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	selected, err := session.SetModel(ctx, "goose", "gateway/vendor/nested/model")
	if err != nil || selected == nil || selected.ID != "gateway/vendor/nested/model" {
		t.Fatalf("backend model selection = %#v, error = %v", selected, err)
	}
}

func TestGooseModelSelectionRequiresNativeAcknowledgements(t *testing.T) {
	for _, test := range []struct {
		behavior  string
		wantModel string
	}{
		{"provider-reject", "direct/shared"},
		{"provider-noack", "direct/shared"},
		{"model-reject", "gateway/shared"},
		{"model-noack", "gateway/shared"},
	} {
		t.Run(test.behavior, func(t *testing.T) {
			session := startGooseFixture(t, "goose", test.behavior)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var advertised []string
			session.OnEvent(func(event map[string]any) {
				if event["type"] == "model_changed" {
					advertised = append(advertised, event["modelId"].(string))
				}
			})
			if selected, err := session.SetModel(ctx, "goose", "gateway/vendor/nested/model"); err == nil || selected != nil {
				t.Fatalf("unacknowledged selection succeeded: model=%#v, error=%v", selected, err)
			}
			state, err := session.GetState(ctx)
			if err != nil || state.Model == nil || state.Model.ID != test.wantModel {
				t.Fatalf("partial state = %#v, error = %v, want %s", state, err, test.wantModel)
			}
			for _, id := range advertised {
				if id != test.wantModel {
					t.Fatalf("advertised unaccepted model %q", id)
				}
			}
		})
	}
}

func TestGooseConflictingModelNamesRemainQualified(t *testing.T) {
	session := startGooseFixture(t, "goose", "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, id := range []string{"gateway/shared", "direct/shared"} {
		selected, err := session.SetModel(ctx, "goose", id)
		if err != nil || selected == nil || selected.ID != id {
			t.Fatalf("selection %q = %#v, error = %v", id, selected, err)
		}
	}
}

func TestGooseOptionalExtensionPreservesGenericCatalog(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	catalog, err := FetchACPProviderCatalog(ctx, "goose", gooseFixtureConfig(t, "unsupported"), t.TempDir())
	if err != nil || len(catalog.Models) != 1 || catalog.Models[0].ID != "shared" {
		t.Fatalf("legacy catalog = %#v, error = %v", catalog, err)
	}
	session := startGooseFixture(t, "generic", "unsupported")
	selected, err := session.SetModel(ctx, "generic", "shared")
	if err != nil || selected == nil || selected.ID != "shared" {
		t.Fatalf("generic selection = %#v, error = %v", selected, err)
	}
	if _, err := session.SetModel(ctx, "generic", "gateway/shared"); err == nil {
		t.Fatal("generic ACP unexpectedly split the Goose backend prefix")
	}
}

// The subprocess speaks the pinned Goose extensions and ordinary ACP configuration responses.
// It rejects out-of-order model writes: a client must wait for the backend acknowledgement.
func TestGooseACPFixture(t *testing.T) {
	if os.Getenv("BYSPACE_GOOSE_FIXTURE") != "1" {
		return
	}
	backend, model := "direct", "shared"
	behavior := os.Getenv("BYSPACE_GOOSE_BEHAVIOR")
	choices := func() []any {
		values := []any{map[string]any{"value": "shared", "name": "Shared"}}
		if backend == "gateway" {
			values = append(values, map[string]any{"value": "vendor/nested/model", "name": "Nested"})
		}
		return values
	}
	options := func() []any {
		return []any{
			map[string]any{"id": "provider", "type": "select", "currentValue": backend, "options": []any{
				map[string]any{"value": "direct", "name": "Direct"}, map[string]any{"value": "gateway", "name": "Gateway"},
			}},
			map[string]any{"id": "model", "category": "model", "type": "select", "currentValue": model, "options": choices()},
		}
	}
	encoder := json.NewEncoder(os.Stdout)
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			os.Exit(2)
		}
		if request.ID == nil {
			continue
		}
		var result any = map[string]any{}
		var failure any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}}
		case "session/new", "session/load":
			catalog := map[string]any{"sessionId": "goose-fixture", "configOptions": options()}
			if behavior == "native-models" {
				catalog["models"] = map[string]any{"currentModelId": model, "availableModels": []any{
					map[string]any{"modelId": "shared", "name": "Shared"},
				}}
			}
			result = catalog
		case "_goose/unstable/providers/list":
			if behavior == "unsupported" {
				failure = map[string]any{"code": -32601, "message": "Method not found"}
				break
			}
			result = map[string]any{"entries": []any{
				map[string]any{"providerId": "direct", "providerName": "Direct", "configured": true, "models": []any{map[string]any{"id": "shared", "name": "Shared"}}},
				map[string]any{"providerId": "gateway", "providerName": "Gateway", "configured": true, "models": []any{map[string]any{"id": "shared", "name": "Shared"}, map[string]any{"id": "vendor/nested/model", "name": "Nested"}}},
				map[string]any{"providerId": "offline", "providerName": "Offline", "configured": false, "models": []any{map[string]any{"id": "secret", "name": "Unavailable"}}},
			}}
		case "_goose/unstable/config/read":
			value := backend
			if request.Params["key"] == "GOOSE_MODEL" {
				value = model
			}
			result = map[string]any{"value": value}
		case "session/set_config_option":
			id, _ := request.Params["configId"].(string)
			value, _ := request.Params["value"].(string)
			if behavior == id+"-reject" || id == "model" && value != "shared" && (backend != "gateway" || value != "vendor/nested/model") {
				failure = map[string]any{"code": -32602, "message": "native " + id + " rejected"}
				break
			}
			if behavior == id+"-noack" {
				break
			}
			if id == "provider" {
				backend = value
				if behavior == "clear-model" {
					model = ""
				}
			} else if id == "model" {
				model = value
			}
			result = map[string]any{"configOptions": options()}
			if behavior == "notify" {
				if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"sessionId": "goose-fixture", "update": map[string]any{"sessionUpdate": "config_option_update", "configOptions": options()},
				}}); err != nil {
					os.Exit(2)
				}
				result = map[string]any{}
			}
		default:
			failure = map[string]any{"code": -32601, "message": "Method not found"}
		}
		response := map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}
		if failure != nil {
			delete(response, "result")
			response["error"] = failure
		}
		if err := encoder.Encode(response); err != nil {
			os.Exit(2)
		}
	}
	os.Exit(0)
}
