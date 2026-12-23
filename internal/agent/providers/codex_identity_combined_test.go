package providers_test

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
)

func combinedCodexConfig(peer codexfixture.Peer) map[string]any {
	base := peer.Config("codex")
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
	return map[string]any{"codex": base, "work-codex": derived}
}

func combinedCodexOwnOptions() map[string]any {
	return map[string]any{
		"model_provider":  "agent-alias",
		"approval_policy": "on-request",
	}
}

func assertCombinedNativeConfig(t *testing.T, method string, params map[string]any, selected string, wantModel string) {
	t.Helper()
	if params["modelProvider"] != selected {
		t.Fatalf("%s outer provider = %#v, want %q", method, params["modelProvider"], selected)
	}
	if wantModel != "" && params["model"] != wantModel {
		t.Fatalf("%s model = %#v, want %q", method, params["model"], wantModel)
	}
	inner, _ := params["config"].(map[string]any)
	if inner["model_provider"] != selected {
		t.Fatalf("%s inner provider = %#v, want %q: %#v", method, inner["model_provider"], selected, inner)
	}
	if _, alias := inner["modelProvider"]; alias {
		t.Fatalf("%s leaked modelProvider alias: %#v", method, inner)
	}
	if _, alias := inner["providerID"]; alias {
		t.Fatalf("%s leaked providerID alias: %#v", method, inner)
	}
	features, _ := inner["features"].(map[string]any)
	if inner["sandbox_mode"] != "read-only" || inner["approval_policy"] != "on-request" || features["multi_agent_v2"] != true || features["network_proxy"] != false {
		t.Fatalf("%s effective options lost: %#v", method, inner)
	}
	definitions, _ := inner["model_providers"].(map[string]any)
	if len(definitions) != 2 || definitions["byspace:work-codex"] == nil || definitions["work-codex"] == nil {
		t.Fatalf("%s owned definitions = %#v", method, definitions)
	}
	if definitions["base-alias"] != nil || definitions["agent-alias"] != nil {
		t.Fatalf("%s leaked selectors into definitions: %#v", method, definitions)
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "base-alias") || strings.Contains(string(encoded), "agent-alias") {
		t.Fatalf("%s leaked generic selector into owned request: %s", method, encoded)
	}
}

func TestCodexDerivedIdentityCombinedOptionsAndOwnedEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name     string
		saved    string
		selected string
		handle   string
	}{
		{"start", "", "byspace:work-codex", ""},
		{"resume owned", "byspace:work-codex", "byspace:work-codex", "saved-thread"},
		{"resume legacy literal", "work-codex", "work-codex", "saved-thread"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := codexfixture.New(t, tc.saved, nil)
			t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
			raw := combinedCodexConfig(peer)
			beforeRaw, _ := json.Marshal(raw)
			entries := providers.EffectiveProviderConfigs(raw)
			config := entries["work-codex"].(map[string]any)
			own := combinedCodexOwnOptions()
			beforeOwn, _ := json.Marshal(own)
			session, err := providers.StartProviderSession(providers.LaunchConfig{
				Provider: "work-codex", ProviderConfig: config, Cwd: peer.Home,
				Model: "org/model", ModeID: "auto", SessionHandle: tc.handle,
				ProviderOptions: own, Env: []string{"CODEX_HOME=" + peer.Home},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			method := "thread/start"
			if tc.handle != "" {
				method = "thread/resume"
				if err := session.(*providers.CodexSession).LoadNativeHistory(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			for _, req := range peer.Requests(t) {
				if req["method"] != method {
					continue
				}
				assertCombinedNativeConfig(t, method, req["params"].(map[string]any), tc.selected, "org/model")
				afterRaw, _ := json.Marshal(raw)
				if string(beforeRaw) != string(afterRaw) {
					t.Fatalf("raw Settings options mutated: %s", afterRaw)
				}
				afterOwn, _ := json.Marshal(own)
				if string(beforeOwn) != string(afterOwn) {
					t.Fatalf("raw Agent options mutated: %s", afterOwn)
				}
				return
			}
			t.Fatalf("missing %s request", method)
		})
	}
}

func TestCodexDerivedIdentityCombinedModelChangeAndRewind(t *testing.T) {
	for _, saved := range []string{"byspace:work-codex", "work-codex"} {
		t.Run(saved, func(t *testing.T) {
			peer := codexfixture.New(t, saved, nil)
			t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
			raw := combinedCodexConfig(peer)
			beforeRaw, _ := json.Marshal(raw)
			entries := providers.EffectiveProviderConfigs(raw)
			config := entries["work-codex"].(map[string]any)
			own := combinedCodexOwnOptions()
			beforeOwn, _ := json.Marshal(own)
			session, err := providers.StartProviderSession(providers.LaunchConfig{
				Provider: "work-codex", ProviderConfig: config, Cwd: peer.Home,
				Model: "org/model", ModeID: "auto", SessionHandle: "saved-thread",
				ProviderOptions: own, Env: []string{"CODEX_HOME=" + peer.Home},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			native := session.(*providers.CodexSession)
			if err := native.LoadNativeHistory(context.Background()); err != nil {
				t.Fatal(err)
			}
			rows := session.Timeline()
			if len(rows) != 1 || rows[0].Item.Type != "user_message" {
				t.Fatalf("native history = %#v", rows)
			}
			if _, err := session.SetModel(context.Background(), "openai", "org/next"); err != nil {
				t.Fatal(err)
			}
			if err := native.RewindConversation(context.Background(), rows[0].Item.MessageID); err != nil {
				t.Fatal(err)
			}
			found := make(map[string]bool)
			for _, req := range peer.Requests(t) {
				method := req["method"].(string)
				if method != "thread/resume" && method != "thread/fork" {
					continue
				}
				found[method] = true
				params := req["params"].(map[string]any)
				assertCombinedNativeConfig(t, method, params, saved, "")
				if method == "thread/fork" {
					if params["model"] != "org/next" || params["beforeTurnId"] != "turn-1" || params["sandbox"] != "read-only" {
						t.Fatalf("fork lost changed model/owned selector: %#v", params)
					}
				}
			}
			if !reflect.DeepEqual(found, map[string]bool{"thread/resume": true, "thread/fork": true}) {
				t.Fatalf("missing resume/fork: %#v", found)
			}
			afterRaw, _ := json.Marshal(raw)
			if string(beforeRaw) != string(afterRaw) {
				t.Fatalf("raw Settings options mutated: %s", afterRaw)
			}
			afterOwn, _ := json.Marshal(own)
			if string(beforeOwn) != string(afterOwn) {
				t.Fatalf("raw Agent options mutated: %s", afterOwn)
			}
		})
	}
}

func TestCodexDerivedIdentityRejectsForeignCombinedSelectorsBeforeNative(t *testing.T) {
	for _, saved := range []string{"base-alias", "agent-alias", ""} {
		t.Run(saved, func(t *testing.T) {
			peer := codexfixture.New(t, saved, nil)
			t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
			raw := combinedCodexConfig(peer)
			entries := providers.EffectiveProviderConfigs(raw)
			config := entries["work-codex"].(map[string]any)
			session, err := providers.StartProviderSession(providers.LaunchConfig{
				Provider: "work-codex", ProviderConfig: config, Cwd: peer.Home,
				Model: "org/model", SessionHandle: "foreign-thread",
				ProviderOptions: combinedCodexOwnOptions(), Env: []string{"CODEX_HOME=" + peer.Home},
			})
			if err == nil {
				_ = session.Close()
				t.Fatal("accepted foreign combined selector identity")
			}
			if !strings.Contains(err.Error(), "different provider instance") {
				t.Fatalf("foreign identity error = %v", err)
			}
			for _, req := range peer.Requests(t) {
				switch req["method"] {
				case "thread/start", "thread/resume", "thread/fork":
					t.Fatalf("foreign saved selector reached native mutation: %#v", req)
				}
			}
		})
	}
}

func TestCodexDerivedIdentityRejectsUserOwnedNamespaceBeforeLaunch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config bool
		own    map[string]any
	}{
		{"base model_providers", true, nil},
		{"agent model_providers", false, map[string]any{"model_providers": map[string]any{"local": map[string]any{"wire_api": "responses"}}}},
		{"dotted model_providers", false, map[string]any{"model_providers.local": map[string]any{"wire_api": "responses"}}},
		{"dotted model_provider", false, map[string]any{"model_provider.extra": "x"}},
		{"dotted modelProvider", false, map[string]any{"modelProvider.extra": "x"}},
		{"dotted providerID", false, map[string]any{"providerID.extra": "x"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := codexfixture.New(t, "", nil)
			t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
			raw := combinedCodexConfig(peer)
			if tc.config {
				raw["codex"].(map[string]any)["options"].(map[string]any)["model_providers"] = map[string]any{"local": map[string]any{"wire_api": "responses"}}
			}
			entries := providers.EffectiveProviderConfigs(raw)
			config := entries["work-codex"].(map[string]any)
			session, err := providers.StartProviderSession(providers.LaunchConfig{
				Provider: "work-codex", ProviderConfig: config, Cwd: peer.Home,
				Model: "org/model", ProviderOptions: tc.own, Env: []string{"CODEX_HOME=" + peer.Home},
			})
			if err == nil {
				_ = session.Close()
				t.Fatal("accepted user-owned model provider namespace")
			}
			if !strings.Contains(err.Error(), "owned") && !strings.Contains(err.Error(), "host") {
				t.Fatalf("unexpected ownership rejection: %v", err)
			}
			if _, statErr := os.Stat(peer.Capture); !os.IsNotExist(statErr) {
				t.Fatalf("rejected namespace launched peer: %v", statErr)
			}
		})
	}
}

func TestCodexDerivedIdentityRejectsForkResponseMismatch(t *testing.T) {
	peer := codexfixture.New(t, "work-codex", nil)
	peer.RespondWithProvider(t, "thread/fork", "byspace:other")
	t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
	raw := combinedCodexConfig(peer)
	entries := providers.EffectiveProviderConfigs(raw)
	config := entries["work-codex"].(map[string]any)
	session, err := providers.StartProviderSession(providers.LaunchConfig{
		Provider: "work-codex", ProviderConfig: config, Cwd: peer.Home,
		Model: "org/model", SessionHandle: "saved-thread",
		ProviderOptions: combinedCodexOwnOptions(), Env: []string{"CODEX_HOME=" + peer.Home},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	native := session.(*providers.CodexSession)
	if err := native.LoadNativeHistory(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows := session.Timeline()
	if len(rows) == 0 {
		t.Fatal("missing history row")
	}
	err = native.RewindConversation(context.Background(), rows[0].Item.MessageID)
	if err == nil || !strings.Contains(err.Error(), "different provider instance") {
		t.Fatalf("fork mismatch error = %v", err)
	}
}
