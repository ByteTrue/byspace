package providers_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
)

func TestCodexDerivedIdentityStart(t *testing.T) {
	peer := codexfixture.New(t, "", nil)
	t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
	options := map[string]any{"sandbox_mode": "read-only", "approval_policy": "on-request", "features": map[string]any{"multi_agent_v2": true}}
	rawOptions, _ := json.Marshal(options)
	config := peer.Config("work-codex")
	config["env"].(map[string]any)["OPENAI_API_KEY"] = "fixture-only-not-a-credential"
	cfg := providers.LaunchConfig{Provider: "work-codex", ProviderConfig: config, Cwd: peer.Home, Model: "org/model", ModelProvider: "openai", ProviderOptions: options, MCPServers: map[string]sdk.MCPServerConfig{"fixture": {Type: "stdio", Command: peer.Command[0], Args: peer.Command[1:]}}, Env: append(make([]string, 0), "CODEX_HOME="+peer.Home, "OPENAI_API_KEY="+"fixture-only-not-a-credential")}
	session, err := providers.StartProviderSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, req := range peer.Requests(t) {
		encoded, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), "fixture-only-not-a-credential") {
			t.Fatal("copied environment key material into a native request")
		}
		if req["method"] != "thread/start" {
			continue
		}
		params := req["params"].(map[string]any)
		if params["modelProvider"] != "byspace:work-codex" {
			t.Fatalf("wrong endpoint selection: %#v", params)
		}
		inner := params["config"].(map[string]any)
		expected := map[string]any{"name": "Fixture work-codex", "base_url": "https://gateway.invalid/v1", "wire_api": "responses", "env_key": "OPENAI_API_KEY", "requires_openai_auth": false}
		entries := inner["model_providers"].(map[string]any)
		if len(entries) != 2 || !reflect.DeepEqual(entries["byspace:work-codex"], expected) || !reflect.DeepEqual(entries["work-codex"], expected) || inner["model_provider"] != "byspace:work-codex" {
			t.Fatalf("wrong native config: %#v", inner)
		}
		if inner["sandbox_mode"] != "read-only" || inner["approval_policy"] != "on-request" || inner["mcp_servers"] == nil || inner["features"] == nil {
			t.Fatalf("dropped native options: %#v", inner)
		}
		if _, leaked := inner["modelProvider"]; leaked {
			t.Fatal("alias selector leaked into native config")
		}
		if _, leaked := inner["providerID"]; leaked {
			t.Fatal("providerID selector leaked into native config")
		}
		afterOptions, _ := json.Marshal(options)
		if string(rawOptions) != string(afterOptions) {
			t.Fatalf("mutated raw options: %s", afterOptions)
		}
		if _, err := session.SetModel(context.Background(), "openai", "org/next"); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("no native start")
}
