package server

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func combinedServerCodexProviders(peer codexfixture.Peer) (map[string]any, map[string]any) {
	base := peer.Config("codex")
	base["enabled"] = false
	base["options"] = map[string]any{
		"modelProvider": "base-alias",
		"sandbox_mode":  "read-only",
		"features": map[string]any{
			"multi_agent_v2": true,
			"network_proxy":  true,
		},
	}
	derived := map[string]any{
		"extends": "codex",
		"label":   "Fixture work-codex",
		"env": map[string]any{
			"OPENAI_BASE_URL": "https://gateway.invalid/v1/responses/",
			"CODEX_HOME":      peer.Home,
		},
		"options": map[string]any{
			"features": map[string]any{"network_proxy": false},
		},
	}
	own := map[string]any{"model_provider": "agent-alias", "approval_policy": "on-request"}
	return map[string]any{"codex": base, "work-codex": derived}, own
}

func TestCodexIdentityCombinedSelectorsRawOptionsAndOwnedEndpoint(t *testing.T) {
	noAmbient := providerfixture.InstallSentinels(t)
	srv := newAgentCreateTestServer(t)
	defer func() { _ = srv.Close(); noAmbient() }()
	peer := codexfixture.New(t, "byspace:work-codex", nil)
	providersCfg, own := combinedServerCodexProviders(peer)
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": providersCfg}); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(srv.store.LoadDaemonConfig()["providers"])
	rec := createTestAgent(t, srv, map[string]any{
		"requestId": "codex-identity-combined",
		"config": map[string]any{
			"provider":        "work-codex",
			"cwd":             peer.Home,
			"model":           "org/model",
			"providerOptions": own,
		},
	})
	expectedOwn, _ := json.Marshal(own)
	if saved, _ := json.Marshal(rec.Config.ProviderOptions); string(saved) != string(expectedOwn) {
		t.Fatalf("raw Agent options changed: %s", saved)
	}
	snapshot := srv.buildAgentSnapshotPayload(rec)
	if view, _ := json.Marshal(snapshot["providerOptions"]); string(view) != string(expectedOwn) {
		t.Fatalf("snapshot raw options changed: %s", view)
	}
	after, _ := json.Marshal(srv.store.LoadDaemonConfig()["providers"])
	if string(before) != string(after) {
		t.Fatalf("raw Settings providers changed by launch/effective options:\nbefore=%s\nafter=%s", before, after)
	}
	found := false
	for _, req := range peer.Requests(t) {
		if req["method"] != "thread/start" {
			continue
		}
		found = true
		params := req["params"].(map[string]any)
		if params["modelProvider"] != "byspace:work-codex" {
			t.Fatalf("outer provider = %#v", params["modelProvider"])
		}
		inner, _ := params["config"].(map[string]any)
		if inner["model_provider"] != "byspace:work-codex" || inner["sandbox_mode"] != "read-only" || inner["approval_policy"] != "on-request" {
			t.Fatalf("inner identity/options = %#v", inner)
		}
		if _, leaked := inner["modelProvider"]; leaked {
			t.Fatalf("leaked modelProvider alias: %#v", inner)
		}
		if _, leaked := inner["providerID"]; leaked {
			t.Fatalf("leaked providerID alias: %#v", inner)
		}
		features, _ := inner["features"].(map[string]any)
		if features["multi_agent_v2"] != true || features["network_proxy"] != false {
			t.Fatalf("nested effective options = %#v", inner)
		}
		definitions, _ := inner["model_providers"].(map[string]any)
		if len(definitions) != 2 || definitions["byspace:work-codex"] == nil || definitions["work-codex"] == nil {
			t.Fatalf("owned definitions = %#v", definitions)
		}
		encoded, _ := json.Marshal(params)
		if strings.Contains(string(encoded), "base-alias") || strings.Contains(string(encoded), "agent-alias") {
			t.Fatalf("generic selectors leaked into owned request: %s", encoded)
		}
	}
	if !found {
		t.Fatal("native start missing")
	}
	if stored, err := srv.store.GetAgent(rec.ID); err != nil || stored == nil || !reflect.DeepEqual(stored.Config.ProviderOptions, own) {
		t.Fatalf("stored Agent options changed: %#v, %v", stored, err)
	}
}

func TestCodexIdentityRejectsUserModelProvidersBeforeLaunch(t *testing.T) {
	noAmbient := providerfixture.InstallSentinels(t)
	srv := newAgentCreateTestServer(t)
	defer func() { _ = srv.Close(); noAmbient() }()
	peer := codexfixture.New(t, "", nil)
	providersCfg, _ := combinedServerCodexProviders(peer)
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": providersCfg}); err != nil {
		t.Fatal(err)
	}
	for name, options := range map[string]map[string]any{
		"model_providers":        {"model_providers": map[string]any{"local": map[string]any{"wire_api": "responses"}}},
		"dotted model_providers": {"model_providers.local": map[string]any{"wire_api": "responses"}},
		"dotted model_provider":  {"model_provider.extra": "x"},
	} {
		t.Run(name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"config": map[string]any{
				"provider": "work-codex", "cwd": peer.Home, "model": "org/model", "providerOptions": options,
			}})
			sink := &recordingSink{}
			srv.handleCreateAgent(t.Context(), sink, raw)
			if !strings.Contains(strings.Join(sink.texts, "\n"), "owned") && !strings.Contains(strings.Join(sink.texts, "\n"), "host") {
				t.Fatalf("missing rejection: %v", sink.texts)
			}
			records, err := srv.store.ListAgents()
			if err != nil || len(records) != 0 {
				t.Fatalf("rejected user model_providers persisted: %#v, %v", records, err)
			}
			if _, statErr := os.Stat(peer.Capture); !os.IsNotExist(statErr) {
				t.Fatalf("rejected user model_providers launched peer: %v", statErr)
			}
		})
	}
}
