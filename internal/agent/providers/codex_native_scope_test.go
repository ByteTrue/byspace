package providers_test

import (
	"context"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
)

// Pinned a657c855 uses the native app-server's selected provider when no
// explicit endpoint integration exists. That scope is not ownership proof:
// a binary-only alias sharing native configuration can list the same threads.
func TestCodexEndpointFreeProfilesShareNativeListingScope(t *testing.T) {
	peer := codexfixture.New(t, "work-codex", []map[string]any{
		{"id": "legacy", "modelProvider": "work-codex"},
		{"id": "builtin", "modelProvider": "openai"},
		{"id": "owned", "modelProvider": "byspace:work-codex"},
	})
	peer.NativeScope(t, "work-codex")
	for _, provider := range append(make([]string, 0), "codex", "binary-only-codex") {
		t.Run(provider, func(t *testing.T) {
			config := peer.Config(provider)
			delete(config["env"].(map[string]any), "OPENAI_BASE_URL")
			rows, err := providers.ListCodexSessions(context.Background(), providers.LaunchConfig{Provider: provider, CommandOverride: peer.Command[0], ProviderConfig: config, Cwd: peer.Home, Env: append(make([]string, 0), "CODEX_HOME="+peer.Home)}, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || rows[0].ProviderHandleID != "legacy" {
				t.Fatalf("native selected-provider scope = %#v", rows)
			}
		})
	}
	for _, request := range peer.Requests(t) {
		if request["method"] != "thread/list" {
			continue
		}
		if _, filtered := request["params"].(map[string]any)["modelProviders"]; filtered {
			t.Fatal("endpoint-free profile imposed an invented model provider")
		}
	}
}

// BySpace intentionally refuses its namespaced threads without an explicit
// endpoint integration, even when native config selects that namespace. The
// pinned reference instead trusts native scope here. Legacy unprefixed names
// remain indistinguishable from a user's native custom providers.
func TestCodexEndpointFreeProfilesRejectOwnedNativeScope(t *testing.T) {
	peer := codexfixture.New(t, "byspace:work-codex", []map[string]any{{"id": "owned", "modelProvider": "byspace:work-codex"}})
	peer.NativeScope(t, "byspace:work-codex")
	for _, provider := range append(make([]string, 0), "codex", "binary-only-codex") {
		t.Run(provider, func(t *testing.T) {
			config := peer.Config(provider)
			delete(config["env"].(map[string]any), "OPENAI_BASE_URL")
			cfg := providers.LaunchConfig{Provider: provider, CommandOverride: peer.Command[0], ProviderConfig: config, Cwd: peer.Home, Env: append(make([]string, 0), "CODEX_HOME="+peer.Home)}
			rows, err := providers.ListCodexSessions(context.Background(), cfg, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 0 {
				t.Fatalf("claimed an explicit endpoint namespace without configuration: %#v", rows)
			}
			cfg.SessionHandle = "owned"
			session, err := providers.StartProviderSession(cfg)
			if err == nil {
				_ = session.Close()
				t.Fatal("resumed an owned namespace without its endpoint integration")
			}
		})
	}
}
