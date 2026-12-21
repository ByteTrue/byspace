package server

import (
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestProviderModelsFromCatalogPrefersWorkspaceThenFallsBackToHost(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "repo")
	workspaceCatalog := &providerCatalog{
		generatedAt: "2025-01-01T00:00:01Z",
		entries:     []map[string]any{{"provider": "codex", "models": []sdk.CatalogModel{{ID: "workspace-model", Provider: "codex"}}}},
	}
	hostCatalog := &providerCatalog{
		generatedAt: "2025-01-01T00:00:02Z",
		entries:     []map[string]any{{"provider": "codex", "models": []sdk.CatalogModel{{ID: "host-model", Provider: "codex"}}}},
	}
	srv := &Server{providerCatalogs: map[string]*providerCatalog{
		providerCatalogKey(workspace): workspaceCatalog,
		"":                            hostCatalog,
	}}
	if got := srv.providerModelsFromCatalog("codex", workspace); len(got) != 1 || got[0].ID != "workspace-model" {
		t.Fatalf("workspace models = %+v", got)
	}
	if got := srv.providerModelsFromCatalog("codex", filepath.Join(workspace, "missing")); len(got) != 1 || got[0].ID != "host-model" {
		t.Fatalf("fallback models = %+v", got)
	}
}

func TestProviderModesFromCatalogPrefersWorkspaceThenFallsBackToHost(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "repo")
	workspaceCatalog := &providerCatalog{
		generatedAt: "2025-01-01T00:00:01Z",
		entries:     []map[string]any{{"provider": "opencode", "modes": []providers.ModeDefinition{{ID: "workspace-agent", Label: "Workspace"}}}},
	}
	hostCatalog := &providerCatalog{
		generatedAt: "2025-01-01T00:00:02Z",
		entries:     []map[string]any{{"provider": "opencode", "modes": []providers.ModeDefinition{{ID: "host-agent", Label: "Host"}}}},
	}
	srv := &Server{providerCatalogs: map[string]*providerCatalog{
		providerCatalogKey(workspace): workspaceCatalog,
		"":                            hostCatalog,
	}}
	if got := srv.providerModesFromCatalog("opencode", workspace); len(got) != 1 || got[0].ID != "workspace-agent" {
		t.Fatalf("workspace modes = %+v", got)
	}
	if got := srv.providerModesFromCatalog("opencode", filepath.Join(workspace, "missing")); len(got) != 1 || got[0].ID != "host-agent" {
		t.Fatalf("fallback modes = %+v", got)
	}
}
