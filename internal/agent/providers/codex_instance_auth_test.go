package providers_test

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
)

func TestCodexDerivedIdentityAuthReference(t *testing.T) {
	const synthetic = "fixture-only-not-a-credential"
	cases := []struct {
		name             string
		configured       any
		configure        bool
		effective        string
		includeEffective bool
		unset            bool
		wantReference    bool
	}{
		{name: "missing key"},
		{name: "blank key", configured: " \t ", configure: true},
		{name: "explicit key", configured: synthetic, configure: true, effective: synthetic, includeEffective: true, wantReference: true},
		{name: "ambient key is not explicit", effective: synthetic, includeEffective: true},
		{name: "unset ambient key", unset: true},
		{name: "explicit key wins unset", configured: synthetic, configure: true, effective: synthetic, includeEffective: true, unset: true, wantReference: true},
		{name: "effective key removed", configured: synthetic, configure: true},
		{name: "effective key blank", configured: synthetic, configure: true, includeEffective: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			peer := codexfixture.New(t, "", nil)
			config := peer.Config("work-codex")
			if tc.configure {
				config["env"].(map[string]any)["OPENAI_API_KEY"] = tc.configured
			}
			if tc.unset {
				config["unsetEnv"] = []any{"OPENAI_API_KEY"}
			}
			env := append(make([]string, 0), "CODEX_HOME="+peer.Home)
			if tc.includeEffective {
				env = append(env, "OPENAI_API_KEY="+tc.effective)
			}
			session, err := providers.StartProviderSession(providers.LaunchConfig{Provider: "work-codex", CommandOverride: peer.Command[0], ProviderConfig: config, Cwd: peer.Home, Env: env})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			for _, req := range peer.Requests(t) {
				raw, err := json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(raw), synthetic) {
					t.Fatal("copied synthetic key value into native request")
				}
				if req["method"] != "thread/start" {
					continue
				}
				inner := req["params"].(map[string]any)["config"].(map[string]any)
				definition := inner["model_providers"].(map[string]any)["byspace:work-codex"].(map[string]any)
				key, hasKey := definition["env_key"]
				auth, hasAuth := definition["requires_openai_auth"]
				if hasKey != tc.wantReference || hasAuth != tc.wantReference {
					t.Fatalf("auth reference presence = %v/%v, want %v: %#v", hasKey, hasAuth, tc.wantReference, definition)
				}
				if tc.wantReference && (key != "OPENAI_API_KEY" || auth != false) {
					t.Fatalf("wrong native key reference: %#v", definition)
				}
				return
			}
			t.Fatal("no native start")
		})
	}
}

func TestCodexDerivedIdentityWindowsConfiguredEnvironment(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows case-insensitive environment contract")
	}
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
