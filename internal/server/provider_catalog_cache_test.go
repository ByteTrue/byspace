package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func newProviderCatalogCacheServer(home string) *Server {
	return &Server{
		homeDir: home, store: store.New(home),
		providerCatalogs:          make(map[string]*providerCatalog),
		providerCatalogRefreshing: make(map[string]chan struct{}),
	}
}

func saveProviderCatalogCacheConfig(st *store.Store, port int) {
	st.SaveDaemonConfig(map[string]any{
		"providers": []any{map[string]any{
			"id": "opencode", "name": "OpenCode", "protocol": "opencode-http",
			"host": "127.0.0.1", "port": float64(port), "cwd": "/repo", "command": "opencode",
		}},
	})
}

func TestProviderCatalogPersistsAcrossServerRestart(t *testing.T) {
	home := t.TempDir()
	st := store.New(home)
	saveProviderCatalogCacheConfig(st, 18082)
	srv := newProviderCatalogCacheServer(home)
	srv.cacheStaticProviderCatalog("/static-only")
	// Build the committed catalog directly: persistence must not depend on whether the CI host has
	// the OpenCode binary installed (BuildSnapshotEntries probes only available providers).
	catalog := &providerCatalog{entries: []map[string]any{{
		"provider": "opencode", "status": "ready",
		"models": []sdk.CatalogModel{{ID: "custom/model-after-restart", Label: "Discovered model", Provider: "opencode"}},
	}}}
	if !srv.commitProviderCatalog("", 1, catalog) {
		t.Fatal("catalog commit was rejected")
	}
	if _, err := os.Stat(filepath.Join(home, "provider-catalog.json")); err != nil {
		t.Fatalf("provider catalog cache was not persisted: %v", err)
	}

	restarted := newProviderCatalogCacheServer(home)
	cached := restarted.cachedProviderCatalog("")
	if cached == nil {
		t.Fatal("restart did not restore the discovered provider catalog")
	}
	encoded, _ := json.Marshal(cached.entries)
	if !strings.Contains(string(encoded), "custom/model-after-restart") {
		t.Fatalf("restored catalog = %s, want discovered model", encoded)
	}
	if cached := restarted.cachedProviderCatalog("/static-only"); cached != nil {
		t.Fatal("static fallback was persisted as a discovered catalog and would never refresh")
	}
}

func TestProviderCatalogCacheIsScopedByWorkspaceAndProviderConfig(t *testing.T) {
	home := t.TempDir()
	st := store.New(home)
	saveProviderCatalogCacheConfig(st, 18082)
	srv := newProviderCatalogCacheServer(home)
	catalog := srv.buildCatalog(st.LoadDaemonConfig(), func(string) providers.ProviderCatalog {
		return providers.ProviderCatalog{Models: []sdk.CatalogModel{{ID: "cached/model", Label: "Cached model", Provider: "opencode"}}}
	})
	if !srv.commitProviderCatalog("", 1, catalog) {
		t.Fatal("catalog commit was rejected")
	}

	otherWorkspace := newProviderCatalogCacheServer(home)
	if cached := otherWorkspace.cachedProviderCatalog("/different-project"); cached != nil {
		t.Fatal("catalog leaked across workspace scopes")
	}
	saveProviderCatalogCacheConfig(st, 18083)
	changedConfig := newProviderCatalogCacheServer(home)
	if cached := changedConfig.cachedProviderCatalog("/repo"); cached != nil {
		t.Fatal("stale catalog survived a provider configuration change")
	}
}

func TestProviderCatalogCacheTracksClaudeSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	settings := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"modelPicker":{"options":[{"model":"one"}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	first := providerCatalogConfigHash(nil, "")
	if err := os.WriteFile(settings, []byte(`{"env":{"OTHER_SETTING":"ignored"},"modelPicker":{"options":[{"model":"one"}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if providerCatalogConfigHash(nil, "") != first {
		t.Fatal("unrelated Claude settings changed the picker hash")
	}
	if err := os.WriteFile(settings, []byte(`{"modelPicker":{"options":[{"model":"two"}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if second := providerCatalogConfigHash(nil, ""); second == first {
		t.Fatal("Claude settings change did not invalidate the provider catalog hash")
	}
}

func TestProviderCatalogCacheDoesNotWriteAfterServerClose(t *testing.T) {
	homeDir := t.TempDir()
	srv := &Server{
		homeDir: homeDir,
		providerCatalogs: map[string]*providerCatalog{
			"": {entries: []map[string]any{{"id": "late-model"}}},
		},
		providerCatalogDiscovered: map[string]bool{"": true},
	}
	srv.closeProviderCatalogCache()
	srv.providerCatalogMu.Lock()
	srv.persistProviderCatalogCacheLocked()
	srv.providerCatalogMu.Unlock()
	if _, err := os.Stat(providerCatalogCachePath(homeDir)); !os.IsNotExist(err) {
		t.Fatalf("late catalog write created %s after Close", providerCatalogCachePath(homeDir))
	}
}

func TestProviderCatalogCacheTracksBuiltinCommandOverrides(t *testing.T) {
	t.Setenv("PI_COMMAND", "")
	t.Setenv("CODEX_COMMAND", "")
	dir := t.TempDir()
	firstCommand := filepath.Join(dir, "provider-one")
	secondCommand := filepath.Join(dir, "provider-two")
	for _, command := range []string{firstCommand, secondCommand} {
		if err := os.WriteFile(command, []byte("provider"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	first := providerCatalogConfigHash(nil, firstCommand)
	if second := providerCatalogConfigHash(nil, secondCommand); second == first {
		t.Fatal("cache identity ignored the Pi command override")
	}

	t.Setenv("CODEX_COMMAND", firstCommand)
	first = providerCatalogConfigHash(nil, "")
	t.Setenv("CODEX_COMMAND", secondCommand)
	if second := providerCatalogConfigHash(nil, ""); second == first {
		t.Fatal("cache identity ignored the Provider command environment override")
	}
}

func TestProviderCatalogCacheTracksDefaultExecutable(t *testing.T) {
	for _, id := range []string{"codex", "opencode", "pi"} {
		t.Run(id, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			t.Setenv(strings.ToUpper(id)+"_COMMAND", "")
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			name := id
			if runtime.GOOS == "windows" {
				name += ".exe"
			}
			command := filepath.Join(dir, name)
			if err := os.WriteFile(command, []byte("not an executable; hashing must never launch it"), 0o700); err != nil {
				t.Fatal(err)
			}
			first := providerCatalogConfigHash(nil, "")
			if err := os.WriteFile(command, []byte("replacement at the same path"), 0o700); err != nil {
				t.Fatal(err)
			}
			if providerCatalogConfigHash(nil, "") == first {
				t.Fatal("default executable replacement did not invalidate the catalog")
			}
		})
	}
}

func TestProviderCatalogCacheTracksLauncherCandidates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("CODEX_COMMAND", "")
	firstDir, secondDir := t.TempDir(), t.TempDir()
	t.Setenv("PATH", firstDir+string(os.PathListSeparator)+secondDir)
	name := "codex"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, dir := range []string{firstDir, secondDir} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("not a runnable binary"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	first := providerCatalogConfigHash(nil, "")
	if err := os.WriteFile(filepath.Join(secondDir, name), []byte("replacement runnable candidate"), 0o700); err != nil {
		t.Fatal(err)
	}
	if providerCatalogConfigHash(nil, "") == first {
		t.Fatal("cache ignored a later launcher candidate that launch can select")
	}
}

func TestProviderCatalogCacheTracksPiFallbackOverride(t *testing.T) {
	t.Setenv("PI_COMMAND", "")
	command := filepath.Join(t.TempDir(), "pi-fallback")
	t.Setenv("PI_ACP_PI_COMMAND", command)
	if err := os.WriteFile(command, []byte("first"), 0o700); err != nil {
		t.Fatal(err)
	}
	first := providerCatalogConfigHash(nil, "")
	if err := os.WriteFile(command, []byte("replacement"), 0o700); err != nil {
		t.Fatal(err)
	}
	if providerCatalogConfigHash(nil, "") == first {
		t.Fatal("cache ignored the Pi fallback command used at launch")
	}
}

func TestProviderCatalogCacheTracksOverrideReplacement(t *testing.T) {
	for _, kind := range []string{"config", "env", "pi"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			t.Setenv("CODEX_COMMAND", "")
			t.Setenv("PI_COMMAND", "")
			command := filepath.Join(dir, "selected-launcher")
			if err := os.WriteFile(command, []byte("before"), 0o700); err != nil {
				t.Fatal(err)
			}
			var cfg map[string]any
			piCommand := ""
			switch kind {
			case "config":
				cfg = map[string]any{"providers": map[string]any{"codex": map[string]any{"command": []any{command}}}}
			case "env":
				t.Setenv("CODEX_COMMAND", command)
			case "pi":
				piCommand = command
			}
			first := providerCatalogConfigHash(cfg, piCommand)
			if err := os.WriteFile(command, []byte("replacement"), 0o700); err != nil {
				t.Fatal(err)
			}
			if providerCatalogConfigHash(cfg, piCommand) == first {
				t.Fatal("selected override replacement did not invalidate the catalog")
			}
		})
	}
}

func TestProviderCatalogCacheTracksConfiguredBinaryIdentity(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "provider")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"providers": map[string]any{"derived": map[string]any{"extends": "acp", "command": []any{command}}}}
	first := providerCatalogConfigHash(cfg, "")
	if err := os.WriteFile(command, []byte("#!/bin/sh\n# new runtime\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if second := providerCatalogConfigHash(cfg, ""); second == first {
		t.Fatal("cache identity ignored a changed provider binary")
	}
}
