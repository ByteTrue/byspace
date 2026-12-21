package server

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

func agySemanticsServer(t *testing.T, provider, scenario string) *Server {
	t.Helper()
	// Keep any built-in availability checks on the interpreter, never a real provider.
	for _, key := range []string{"CLAUDE_COMMAND", "CODEX_COMMAND", "OPENCODE_COMMAND", "PI_COMMAND"} {
		t.Setenv(key, "node")
	}
	srv := newAgentCreateTestServer(t)
	script, err := filepath.Abs("../agent/providers/testdata/agy-semantics.cjs")
	if err != nil {
		t.Fatal(err)
	}
	configured := map[string]any{}
	for _, id := range []string{"claude", "codex", "opencode", "pi", "mock"} {
		configured[id] = map[string]any{"enabled": false}
	}
	configured[provider] = map[string]any{"extends": "acp", "command": []any{"node", script, scenario, "acp"}}
	srv.store.SaveDaemonConfig(map[string]any{"providers": configured})
	return srv
}

func TestAgyDaemonCatalogAndModeControls(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity"} {
		t.Run(provider, func(t *testing.T) {
			srv := agySemanticsServer(t, provider, "ok")
			cwd := t.TempDir()
			catalog := srv.buildProviderCatalogFor(t.Context(), srv.store.LoadDaemonConfig(), cwd, []string{provider})
			var modes []providers.ModeDefinition
			for _, entry := range catalog.entries {
				if entry["provider"] == provider {
					modes, _ = entry["modes"].([]providers.ModeDefinition)
				}
			}
			if len(modes) != 6 || modes[0].PermissionTier != "safe" || modes[3].PermissionTier != "dangerous" || modes[3].IsUnattended || !modes[5].IsUnattended {
				t.Fatalf("catalog modes = %+v", modes)
			}
			rec := createTestAgent(t, srv, map[string]any{"requestId": "create", "config": map[string]any{"provider": provider, "cwd": cwd, "modeId": "default"}})
			for _, mode := range []string{"full-access", "default", "future"} {
				sink := &recordingSink{}
				srv.handleSetAgentMode(t.Context(), sink, request(t, map[string]any{"requestId": "mode", "agentId": rec.ID, "modeId": mode}))
				response := responsePayload(t, sink)
				stored, err := srv.store.GetAgent(rec.ID)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "future" {
					if response["accepted"] != false || !strings.Contains(response["error"].(string), "native mode rejected") || *stored.Config.ModeID != "default" {
						t.Fatalf("rejected mode changed state: response=%+v stored=%+v", response, stored.Config)
					}
				} else if response["accepted"] != true || stored.Config.ModeID == nil || *stored.Config.ModeID != mode {
					t.Fatalf("mode response=%+v stored=%+v", response, stored.Config)
				}
			}
		})
	}
}

func TestAgyDaemonCatalogRejectsIncompatibleInstallation(t *testing.T) {
	srv := agySemanticsServer(t, "antigravity", "old")
	catalog := srv.buildProviderCatalogFor(t.Context(), srv.store.LoadDaemonConfig(), t.TempDir(), []string{"antigravity"})
	for _, entry := range catalog.entries {
		if entry["provider"] == "antigravity" {
			if entry["status"] != "error" || !strings.Contains(entry["error"].(string), "1.5.0 is older than 1.5.1") {
				t.Fatalf("catalog = %+v", entry)
			}
			return
		}
	}
	t.Fatal("configured provider missing")
}
