package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestScopedUsageProcess(t *testing.T) {
	if os.Getenv("BYSPACE_SCOPED_USAGE") != "1" {
		return
	}
	file, err := os.OpenFile(os.Getenv("BYSPACE_SCOPED_USAGE_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(21)
	}
	_, _ = fmt.Fprintln(file, "usage")
	_ = file.Close()
	if os.Getenv("SCOPED_USAGE_ACCOUNT") == "other" {
		os.Exit(22)
	}
	fmt.Println(`{"reports":[{"provider":"fixture","limits":[]}]}`)
	os.Exit(0)
}

func scopedUsageServer(t *testing.T) (*Server, map[string]any, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "launches")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]any{
		"command": []any{exe, "-test.run=^TestScopedUsageProcess$", "--"},
		"env":     map[string]any{"BYSPACE_SCOPED_USAGE": "1", "BYSPACE_SCOPED_USAGE_LOG": log},
	}
	s := &Server{homeDir: dir, store: store.New(dir), accountUsageLastSuccessful: make(map[string]providerUsageObservation)}
	return s, config, log
}

func scopedOMPUsage(t *testing.T, s *Server) providers.AccountUsage {
	t.Helper()
	for _, report := range s.listProviderAccountUsage(t.Context()) {
		if report.Provider == "omp" {
			return report
		}
	}
	t.Fatal("OMP usage row missing")
	return providers.AccountUsage{}
}

func TestScopedDisabledUsageDoesNotLaunch(t *testing.T) {
	s, config, log := scopedUsageServer(t)
	config["enabled"] = false
	s.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"omp": config}})
	if got := scopedOMPUsage(t, s); got.Status != "unavailable" || got.LastSuccessful != nil {
		t.Fatalf("disabled usage = %+v", got)
	}
	if data, err := os.ReadFile(log); !os.IsNotExist(err) {
		t.Fatalf("disabled provider launched: %s (%v)", data, err)
	}
}

func TestScopedUsageDoesNotReuseAnotherEnvironment(t *testing.T) {
	s, config, _ := scopedUsageServer(t)
	s.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"omp": config}})
	if got := scopedOMPUsage(t, s); got.Status != "available" {
		t.Fatalf("initial usage = %+v", got)
	}
	config["env"].(map[string]any)["SCOPED_USAGE_ACCOUNT"] = "other"
	s.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"omp": config}})
	if got := scopedOMPUsage(t, s); got.Status != "error" || got.LastSuccessful != nil {
		t.Fatalf("another environment retained old quota: %+v", got)
	}
}

func TestScopedPiProcess(t *testing.T) {
	if os.Getenv("BYSPACE_SCOPED_PI") != "1" {
		return
	}
	file, err := os.OpenFile(os.Getenv("BYSPACE_SCOPED_PI_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(30)
	}
	_, _ = fmt.Fprintln(file, "pi")
	_ = file.Close()
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(31)
		}
		data := map[string]any{}
		switch req.Type {
		case "get_available_models":
			data["models"] = []any{map[string]any{"id": os.Getenv("SCOPED_PI_MODEL"), "provider": "fixture", "name": "Fixture"}}
		case "get_commands":
			data["commands"] = []any{}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "response", "id": req.ID, "command": req.Type, "success": true, "data": data})
	}
	os.Exit(0)
}

func scopedPiConfig(t *testing.T) (map[string]any, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "pi-launches")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"command": []any{exe, "-test.run=^TestScopedPiProcess$", "--"},
		"env":     map[string]any{"BYSPACE_SCOPED_PI": "1", "BYSPACE_SCOPED_PI_LOG": log, "SCOPED_PI_MODEL": "one"},
	}, log
}

func TestScopedDisabledPiCatalogDoesNotLaunch(t *testing.T) {
	config, log := scopedPiConfig(t)
	config["enabled"] = false
	s := newProviderCatalogCacheServer(t.TempDir())
	cfg := map[string]any{"providers": map[string]any{"pi": config}}
	s.store.SaveDaemonConfig(cfg)
	s.buildProviderCatalogFor(t.Context(), cfg, t.TempDir(), []string{"pi"})
	if data, err := os.ReadFile(log); !os.IsNotExist(err) {
		t.Fatalf("disabled Pi catalog launched: %s (%v)", data, err)
	}
}

func TestScopedPiCatalogCacheTracksEnvironment(t *testing.T) {
	config, _ := scopedPiConfig(t)
	s := newProviderCatalogCacheServer(t.TempDir())
	cwd := t.TempDir()
	for _, model := range []string{"one", "two"} {
		config["env"].(map[string]any)["SCOPED_PI_MODEL"] = model
		s.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"pi": config}})
		got := s.probePiModelsInCwd(t.Context(), cwd)
		if len(got) != 1 || got[0].ID != "fixture/"+model {
			t.Fatalf("catalog for %s = %+v", model, got)
		}
	}
}

func TestScopedLaunchIdentityUsesCanonicalEnvironmentAndProvider(t *testing.T) {
	launch := providers.LaunchConfig{
		Provider: "usage-one", ProviderConfig: map[string]any{"extends": "omp", "command": []any{filepath.Join(t.TempDir(), "not-launched"), "wrapper"}},
		Env: []string{"FIRST=one", "SECOND=two"},
	}
	first := providerLaunchIdentity(launch)
	launch.Env = []string{"SECOND=two", "FIRST=one"}
	if got := providerLaunchIdentity(launch); got != first {
		t.Fatal("environment ordering changed launch identity")
	}
	launch.Provider = "usage-two"
	if got := providerLaunchIdentity(launch); got == first {
		t.Fatal("different derived provider reused launch identity")
	}
	launch.Provider = "usage-one"
	launch.Env = []string{"FIRST=other", "SECOND=two"}
	if got := providerLaunchIdentity(launch); got == first {
		t.Fatal("environment value change reused launch identity")
	}
	launch.Env = []string{"FIRST=one", "SECOND=two"}
	launch.ProviderConfig["extends"] = "acp"
	if got := providerLaunchIdentity(launch); got == first {
		t.Fatal("protocol change reused launch identity")
	}
}

func TestScopedGlobalCatalogTracksRuntimeAndEnvironment(t *testing.T) {
	for _, change := range []string{"environment", "runtime", "launcher"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			t.Setenv("CODEX_COMMAND", "")
			t.Setenv("SCOPED_GLOBAL_ACCOUNT", "one")
			command := filepath.Join(dir, "fixture-runtime")
			if err := os.WriteFile(command, []byte("presence only"), 0700); err != nil {
				t.Fatal(err)
			}
			config := map[string]any{"providers": map[string]any{"codex": map[string]any{"command": []any{command}}}}
			s := newProviderCatalogCacheServer(t.TempDir())
			s.store.SaveDaemonConfig(config)
			calls := 0
			s.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
				calls++
				return fixtureProviderCatalog("codex", fmt.Sprint(calls))
			}
			s.rebuildProviderCatalog(t.Context(), config, "", []string{"codex"}, catalogRefreshWarmup)
			switch change {
			case "environment":
				t.Setenv("SCOPED_GLOBAL_ACCOUNT", "two")
			case "runtime":
				if err := os.WriteFile(command, []byte("replacement presence only"), 0700); err != nil {
					t.Fatal(err)
				}
			case "launcher":
				t.Setenv("CODEX_COMMAND", filepath.Join(dir, "replacement-runtime"))
			}
			workspace := t.TempDir()
			s.rebuildProviderCatalog(t.Context(), config, workspace, []string{"codex"}, catalogRefreshReuse)
			if calls != 2 || catalogValues(s.cachedProviderCatalog(workspace))["codex"] != "2" {
				t.Fatalf("%s change reused stale global result: calls=%d", change, calls)
			}
			s.rebuildProviderCatalog(t.Context(), config, t.TempDir(), []string{"codex"}, catalogRefreshReuse)
			if calls != 2 {
				t.Fatalf("unchanged identity was not shared: calls=%d", calls)
			}
		})
	}
}

func TestScopedCatalogCacheTracksResolvedEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("SCOPED_CATALOG_ACCOUNT", "first")
	entries := map[string]any{
		"fixture": map[string]any{"extends": "acp", "command": []any{filepath.Join(dir, "not-launched")}},
	}
	for _, id := range []string{"claude", "codex", "pi", "opencode"} {
		entries[id] = map[string]any{"enabled": false}
	}
	config := map[string]any{"providers": entries}
	first := providerCatalogConfigHash(config, "")
	t.Setenv("SCOPED_CATALOG_ACCOUNT", "second")
	if first == providerCatalogConfigHash(config, "") {
		t.Fatal("cache retained catalog after resolved environment changed")
	}
	entries["fixture"].(map[string]any)["unsetEnv"] = []any{"SCOPED_CATALOG_ACCOUNT"}
	first = providerCatalogConfigHash(config, "")
	t.Setenv("SCOPED_CATALOG_ACCOUNT", "third")
	if first != providerCatalogConfigHash(config, "") {
		t.Fatal("removed ambient key still changed catalog identity")
	}
}
