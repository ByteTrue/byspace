package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

// This helper is the only runnable provider in these tests. It rejects a lost
// command tail, environment or workspace before answering the native protocol.
func TestCatalogSelectedLauncherHelper(t *testing.T) {
	kind := os.Getenv("BYSPACE_CATALOG_LAUNCH_HELPER")
	if kind == "" {
		return
	}
	if !slices.Contains(os.Args, "catalog-profile") {
		os.Exit(3)
	}
	if kind == "opencode" {
		runCatalogOpenCodeHelper()
		os.Exit(0)
	}
	if slices.Contains(os.Args, "--version") {
		fmt.Println("1.5.25")
		os.Exit(0)
	}
	if kind == "claude" {
		fmt.Println(`{"type":"system","subtype":"init","models":[{"value":"sonnet","displayName":"Fixture Sonnet"}]}`)
		os.Exit(0)
	}
	cwd, _ := os.Getwd()
	if cwd != os.Getenv("BYSPACE_CATALOG_LAUNCH_CWD") {
		os.Exit(4)
	}
	if kind != "acp" && !slices.Contains(os.Args, "app-server") {
		os.Exit(6)
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			os.Exit(7)
		}
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{"userAgent": "codex-fixture"}
			if kind == "acp" {
				result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}}
			}
		case "session/new":
			result = map[string]any{
				"sessionId": "selected-acp",
				"models": map[string]any{
					"currentModelId":  "selected-acp-model",
					"availableModels": []any{map[string]any{"modelId": "selected-acp-model", "name": "Selected ACP"}},
				},
			}
		case "model/list":
			result = map[string]any{"data": []any{map[string]any{"id": "selected-codex", "displayName": "Fixture"}}}
		default:
			continue
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}
	os.Exit(0)
}

func catalogSelectedLauncherConfig(t *testing.T, kind string) (string, map[string]any) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	return cwd, map[string]any{
		"extends": kind,
		"command": []any{exe, "-test.run=^TestCatalogSelectedLauncherHelper$", "--", "catalog-profile"},
		"env": map[string]any{
			"BYSPACE_CATALOG_LAUNCH_HELPER": kind,
			"BYSPACE_CATALOG_LAUNCH_CWD":    cwd,
			"CLAUDE_CONFIG_DIR":             cwd,
			"ANTHROPIC_BASE_URL":            "",
		},
	}
}

func TestExplicitACPPiAvailabilityUsesConfiguredLauncher(t *testing.T) {
	cwd, config := catalogSelectedLauncherConfig(t, "acp")
	t.Setenv("PI_COMMAND", "")
	t.Setenv("PI_ACP_PI_COMMAND", "")
	srv := newProviderCatalogCacheServer(t.TempDir())
	srv.piCommand = filepath.Join(cwd, "must-not-launch-native-pi")
	t.Cleanup(srv.closeProviderAvailability)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := srv.getProviderAvailability(ctx, "pi", map[string]any{"pi": config}, 0, 0)
	if !result.Available || result.Error != nil {
		t.Fatalf("explicit ACP availability = %#v", result)
	}
}

func TestCatalogDiscoversSavedAntigravityPreset(t *testing.T) {
	cwd, config := catalogSelectedLauncherConfig(t, "acp")
	config["label"] = "Antigravity"
	config["description"] = "Google Antigravity CLI (agy acp)"
	t.Setenv("AGY_COMMAND", "")
	srv := newProviderCatalogCacheServer(t.TempDir())
	cfg := map[string]any{"providers": map[string]any{"agy": config}}
	srv.store.SaveDaemonConfig(cfg)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	catalog := srv.buildProviderCatalogFor(ctx, cfg, cwd, []string{"agy"})
	if len(catalog.entries) != 1 {
		t.Fatalf("catalog entries = %#v", catalog.entries)
	}
	entry := catalog.entries[0]
	models, _ := entry["models"].([]sdk.CatalogModel)
	modes, _ := entry["modes"].([]providers.ModeDefinition)
	if entry["status"] != "ready" || len(models) != 1 || models[0].ID != "selected-acp-model" || models[0].Provider != "agy" || len(modes) != 2 || modes[0].ID != "default" || modes[1].ID != "full-access" {
		t.Fatalf("saved Antigravity catalog = %#v", entry)
	}
}

func TestCatalogDiscoversExplicitACPBuiltin(t *testing.T) {
	for _, id := range []string{"opencode", "claude", "codex", "pi"} {
		t.Run(id, func(t *testing.T) {
			cwd, config := catalogSelectedLauncherConfig(t, "acp")
			t.Setenv(strings.ToUpper(id)+"_COMMAND", "")
			srv := newProviderCatalogCacheServer(t.TempDir())
			cfg := map[string]any{"providers": map[string]any{id: config}}
			srv.store.SaveDaemonConfig(cfg)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			catalog := srv.buildProviderCatalogFor(ctx, cfg, cwd, []string{id})
			if len(catalog.entries) != 1 {
				t.Fatalf("catalog entries = %#v", catalog.entries)
			}
			entry := catalog.entries[0]
			models, _ := entry["models"].([]sdk.CatalogModel)
			if entry["status"] != "ready" || len(models) != 1 || models[0].ID != "selected-acp-model" || models[0].Provider != id {
				t.Fatalf("explicit ACP catalog = %#v", entry)
			}
		})
	}
}

func TestExplicitACPBuiltinPlaceholderMetadataIsNotRuntimeModes(t *testing.T) {
	for _, id := range []string{"opencode", "claude", "codex", "pi"} {
		t.Run(id, func(t *testing.T) {
			cwd, config := catalogSelectedLauncherConfig(t, "acp")
			t.Setenv(strings.ToUpper(id)+"_COMMAND", "")
			providersCfg := map[string]any{}
			for _, builtin := range []string{"opencode", "claude", "codex", "pi"} {
				providersCfg[builtin] = map[string]any{"enabled": builtin == id}
			}
			providersCfg[id] = config
			cfg := map[string]any{"providers": providersCfg}
			srv := newProviderCatalogCacheServer(t.TempDir())
			srv.store.SaveDaemonConfig(cfg)

			static := srv.buildCatalog(cfg, nil)
			entry := providerSnapshotEntryForTest(t, static.entries, id)
			metadataModes, ok := entry["modes"].([]providers.ModeDefinition)
			if !ok || len(metadataModes) != 1 || metadataModes[0].ID != "agent" {
				t.Fatalf("ACP placeholder metadata = %#v", entry["modes"])
			}
			srv.storeProviderCatalog(cwd, static)
			if modes, err := srv.providerModes(id, cwd, nil); err == nil || len(modes) != 0 {
				t.Fatalf("static placeholder metadata became runtime modes=%#v err=%v", modes, err)
			}

			// The dedicated ACP runtime reports no modes: the inventory stays unknown.
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			discovered := srv.buildProviderCatalogFor(ctx, cfg, cwd, []string{id})
			discoveredEntry := providerSnapshotEntryForTest(t, discovered.entries, id)
			if _, hasModes := discoveredEntry["modes"]; hasModes {
				t.Fatalf("unknown runtime inventory retained placeholder: %#v", discoveredEntry["modes"])
			}
			srv.storeProviderCatalog(cwd, discovered)
			if modes, err := srv.providerModes(id, cwd, nil); err == nil || len(modes) != 0 {
				t.Fatalf("unknown runtime modes = %#v err=%v", modes, err)
			}

			// A successful empty runtime inventory is explicit and distinct from unknown.
			empty := srv.buildCatalog(cfg, func(providerID string) providers.ProviderCatalog {
				if providerID != id {
					return providers.ProviderCatalog{}
				}
				return providers.ProviderCatalog{ModelsProvided: true, Models: []sdk.CatalogModel{}, ModesProvided: true, Modes: []providers.ModeDefinition{}}
			})
			srv.storeProviderCatalog(cwd, empty)
			if modes, err := srv.providerModes(id, cwd, nil); err != nil || modes == nil || len(modes) != 0 {
				t.Fatalf("explicit empty runtime modes = %#v err=%v", modes, err)
			}

			observed := srv.buildCatalog(cfg, func(providerID string) providers.ProviderCatalog {
				if providerID != id {
					return providers.ProviderCatalog{}
				}
				return providers.ProviderCatalog{ModelsProvided: true, Models: []sdk.CatalogModel{}, ModesProvided: true, Modes: []providers.ModeDefinition{{ID: "native-review", Label: "Native Review"}}}
			})
			srv.storeProviderCatalog(cwd, observed)
			if modes, err := srv.providerModes(id, cwd, nil); err != nil || len(modes) != 1 || modes[0].ID != "native-review" {
				t.Fatalf("observed runtime modes = %#v err=%v", modes, err)
			}
		})
	}
}

func providerSnapshotEntryForTest(t *testing.T, entries []map[string]any, providerID string) map[string]any {
	t.Helper()
	for _, entry := range entries {
		if entry["provider"] == providerID {
			return entry
		}
	}
	t.Fatalf("missing provider %q", providerID)
	return nil
}

func TestCatalogDiscoversDerivedCodexSelectedLauncher(t *testing.T) {
	cwd, config := catalogSelectedLauncherConfig(t, "codex")
	srv := newProviderCatalogCacheServer(t.TempDir())
	srv.skipProviderCatalogWarmup = true
	providerConfig := map[string]any{"fixture-codex": config}
	for _, id := range []string{"claude", "codex", "opencode", "pi"} {
		providerConfig[id] = map[string]any{"enabled": false}
	}
	cfg := map[string]any{"providers": providerConfig}
	srv.store.SaveDaemonConfig(cfg)
	t.Setenv("FIXTURE_CODEX_COMMAND", "")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	catalog := srv.buildCatalog(cfg, func(id string) providers.ProviderCatalog {
		return srv.discoveredProviderCatalog(ctx, id, cwd)
	})
	for _, entry := range catalog.entries {
		if entry["provider"] == "fixture-codex" {
			models, _ := entry["models"].([]sdk.CatalogModel)
			if len(models) != 1 || models[0].ID != "selected-codex" || models[0].Provider != "fixture-codex" {
				t.Fatalf("derived Codex entry = %#v; want selected helper model", entry)
			}
			return
		}
	}
	t.Fatal("missing derived Codex entry")
}

func TestCatalogDiscoversCodexEnvironmentLauncher(t *testing.T) {
	cwd, config := catalogSelectedLauncherConfig(t, "codex")
	exe := config["command"].([]any)[0].(string)
	config["command"].([]any)[0] = filepath.Join(t.TempDir(), "must-not-launch")
	t.Setenv("CODEX_COMMAND", exe)
	srv := newProviderCatalogCacheServer(t.TempDir())
	srv.skipProviderCatalogWarmup = true
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"codex": config}})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	catalog := srv.discoveredProviderCatalog(ctx, "codex", cwd)
	if len(catalog.Models) != 1 || catalog.Models[0].ID != "selected-codex" {
		t.Fatalf("Codex catalog = %#v; want selected helper model", catalog)
	}
}

func TestCatalogDiscoversClaudeEnvironmentLauncher(t *testing.T) {
	_, config := catalogSelectedLauncherConfig(t, "claude")
	exe := config["command"].([]any)[0].(string)
	config["command"].([]any)[0] = filepath.Join(t.TempDir(), "must-not-launch")
	t.Setenv("FIXTURE_CLAUDE_COMMAND", exe)
	srv := newProviderCatalogCacheServer(t.TempDir())
	srv.skipProviderCatalogWarmup = true
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"fixture-claude": config}})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	catalog := srv.discoveredProviderCatalog(ctx, "fixture-claude", "")
	if catalog.Error != "" || len(catalog.Models) == 0 {
		t.Fatalf("Claude catalog = %#v; want successful selected helper discovery", catalog)
	}
}

func TestCatalogExternalOpenCodeFailureDoesNotProbeHostCLI(t *testing.T) {
	assertNoProbes := providerfixture.InstallSentinels(t)
	defer assertNoProbes()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "controlled external failure", http.StatusServiceUnavailable)
	}))
	defer peer.Close()
	srv := newProviderCatalogCacheServer(t.TempDir())
	srv.skipProviderCatalogWarmup = true
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"opencode": map[string]any{
		"env": map[string]any{"OPENCODE_SERVER_URL": peer.URL, "OPENCODE_SERVER_PASSWORD": ""},
	}}})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	catalog := srv.discoveredProviderCatalog(ctx, "opencode", t.TempDir())
	if !strings.Contains(catalog.Error, "controlled external failure") || strings.Contains(catalog.Error, "CLI-only") || len(catalog.Models) != 0 || len(catalog.Modes) != 0 {
		t.Fatalf("external server failure = %+v", catalog)
	}
}

func TestCatalogExternalOpenCodeFailureDoesNotLaunchCLI(t *testing.T) {
	cwd, config := catalogSelectedLauncherConfig(t, "opencode")
	log := filepath.Join(t.TempDir(), "invocations.jsonl")
	config["env"].(map[string]any)["BYSPACE_CATALOG_OPENCODE_LOG"] = log
	config["env"].(map[string]any)["BYSPACE_CATALOG_OPENCODE_PROFILE"] = "selected-profile"
	config["env"].(map[string]any)["OPENCODE_SERVER_PASSWORD"] = ""
	var requests atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/api/model" || r.URL.Query().Get("location[directory]") != cwd {
			t.Errorf("unexpected external request: %s %s", r.Method, r.URL)
		}
		http.Error(w, "controlled external failure", http.StatusServiceUnavailable)
	}))
	defer peer.Close()
	config["env"].(map[string]any)["OPENCODE_SERVER_URL"] = peer.URL
	t.Setenv("FIXTURE_OPENCODE_COMMAND", "")
	srv := newProviderCatalogCacheServer(t.TempDir())
	srv.skipProviderCatalogWarmup = true
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"fixture-opencode": config}})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	catalog := srv.discoveredProviderCatalog(ctx, "fixture-opencode", cwd)
	if catalog.Error == "" || strings.Contains(catalog.Error, "CLI-only") || len(catalog.Models) != 0 || len(catalog.Modes) != 0 {
		t.Errorf("external failure must not substitute a local catalog: %+v", catalog)
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("external catalog requests = %d, want 1", got)
	}
	if data, err := os.ReadFile(log); !os.IsNotExist(err) {
		t.Errorf("external catalog launched CLI: %s (read error: %v)", data, err)
	}
}
