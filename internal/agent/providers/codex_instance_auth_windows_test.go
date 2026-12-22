//go:build windows

package providers_test

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
)

func TestCodexDerivedIdentityWindowsConfiguredEnvironment(t *testing.T) {
	peer := codexfixture.New(t, "", nil)
	config := peer.Config("work-codex")
	config["env"] = map[string]any{"openai_base_url": "https://gateway.invalid/v1", "OpenAI_Api_Key": "fixture-only-not-a-credential"}
	session, err := providers.StartProviderSession(providers.LaunchConfig{Provider: "work-codex", CommandOverride: peer.Command[0], ProviderConfig: config, Cwd: peer.Home, Env: append(make([]string, 0), "openai_api_key="+"fixture-only-not-a-credential")})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, req := range peer.Requests(t) {
		if req["method"] != "thread/start" {
			continue
		}
		params := req["params"].(map[string]any)
		if params["modelProvider"] != "byspace:work-codex" {
			t.Fatalf("case-insensitive explicit endpoint lost: %#v", params)
		}
		definition := params["config"].(map[string]any)["model_providers"].(map[string]any)["byspace:work-codex"].(map[string]any)
		if definition["env_key"] != "OPENAI_API_KEY" || definition["requires_openai_auth"] != false {
			t.Fatalf("case-insensitive explicit key lost: %#v", definition)
		}
		return
	}
	t.Fatal("no native start")
}
