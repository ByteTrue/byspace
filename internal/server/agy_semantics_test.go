package server

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func agySemanticsServer(t *testing.T, provider, scenario string) *Server {
	t.Helper()
	script, err := filepath.Abs("../agent/providers/testdata/agy-semantics.cjs")
	if err != nil {
		t.Fatal(err)
	}
	configured := map[string]any{}
	for _, id := range []string{"claude", "codex", "opencode", "pi", "mock"} {
		configured[id] = map[string]any{"enabled": false}
	}
	configured[provider] = map[string]any{"extends": "acp", "command": []any{"node", script, scenario, "acp"}}
	home := t.TempDir()
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{"providers": configured}); err != nil {
		t.Fatal(err)
	}
	return newAgentCreateTestServerAt(t, home)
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

func TestAgyBrowserFixtureUsesNativeDefaultMode(t *testing.T) {
	script, err := filepath.Abs("../../web/e2e/fixtures/antigravity-controls.mjs")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"agy": map[string]any{"extends": "acp", "command": []any{"node", script, "ok", "acp"}},
	}}); err != nil {
		t.Fatal(err)
	}
	srv := newAgentCreateTestServerAt(t, home)
	cwd := t.TempDir()
	catalog := srv.buildProviderCatalogFor(t.Context(), srv.store.LoadDaemonConfig(), cwd, []string{"agy"})
	var entry map[string]any
	for _, candidate := range catalog.entries {
		if candidate["provider"] == "agy" {
			entry = candidate
			break
		}
	}
	if entry == nil || entry["status"] != "ready" {
		t.Fatalf("browser fixture catalog = %+v", entry)
	}
	models := entry["models"].([]sdk.CatalogModel)
	if len(models) != 6 || models[0].ID != "gemini-4-neon" {
		t.Fatalf("browser fixture models = %+v", models)
	}
	rec := createTestAgent(t, srv, map[string]any{"requestId": "create", "config": map[string]any{
		"provider": "agy", "cwd": cwd, "modeId": "default", "model": "gemini-4-neon",
	}})
	if rec.Config.ModeID == nil || *rec.Config.ModeID != "default" {
		t.Fatalf("browser fixture mode = %+v", rec.Config)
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
