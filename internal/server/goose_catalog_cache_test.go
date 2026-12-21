package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestGooseCatalogCacheInvalidatesConfigurationMetadata(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	customDir := filepath.Join(configDir, "custom_providers")
	if err := os.MkdirAll(customDir, 0o700); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	srv := newProviderCatalogCacheServer(home)
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"goose": map[string]any{
		"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root},
	}}})
	commit := func() *Server {
		t.Helper()
		writer := newProviderCatalogCacheServer(home)
		if !writer.commitProviderCatalog("", 1, &providerCatalog{entries: []map[string]any{{
			"provider": "goose", "models": []sdk.CatalogModel{{ID: "backend/shared", Provider: "goose"}},
		}}}) {
			t.Fatal("cache commit rejected")
		}
		if cached := newProviderCatalogCacheServer(home).cachedProviderCatalog(""); cached == nil {
			t.Fatal("unchanged Goose configuration did not restore its catalog")
		}
		return writer
	}
	for _, path := range []string{filepath.Join(configDir, "config.yaml"), filepath.Join(configDir, "secrets.yaml"), filepath.Join(customDir, "local.json")} {
		live := commit()
		if err := os.WriteFile(path, []byte("private-fixture-value"), 0o600); err != nil {
			t.Fatal(err)
		}
		if cached := newProviderCatalogCacheServer(home).cachedProviderCatalog(""); cached != nil {
			t.Fatalf("stale catalog survived config metadata change: %s", path)
		}
		if models := live.providerModelsFromCatalog("goose", ""); len(models) != 0 {
			t.Fatalf("model control read stale Goose catalog after metadata change: %s", path)
		}
		if cached := live.cachedProviderCatalog(""); cached != nil {
			t.Fatalf("live catalog survived config metadata change: %s", path)
		}
	}
	path := filepath.Join(configDir, "config.yaml")
	for _, change := range []struct {
		name  string
		apply func()
	}{
		{"edit", func() {
			if err := os.WriteFile(path, []byte("changed-private-fixture-value"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"same-size edit with restored mtime", func() {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("changed-PRIvate-fixture-value"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
		}},
		{"atomic replacement", func() {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			replacement := path + ".new"
			if err := os.WriteFile(replacement, []byte("changed-private-fixture-value"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(replacement, path); err != nil {
				t.Fatal(err)
			}
		}},
		{"remove", func() {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		live := commit()
		change.apply()
		if live.cachedProviderCatalog("") != nil || newProviderCatalogCacheServer(home).cachedProviderCatalog("") != nil {
			t.Fatalf("%s did not invalidate Goose catalog", change.name)
		}
	}
	commit()
	if err := os.WriteFile(filepath.Join(customDir, "notes.txt"), []byte("ignored"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cached := newProviderCatalogCacheServer(home).cachedProviderCatalog(""); cached == nil {
		t.Fatal("unrelated file invalidated the Goose catalog")
	}
	cache, err := os.ReadFile(providerCatalogCachePath(home))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cache), "private-fixture-value") || strings.Contains(string(cache), root) {
		t.Fatal("Goose configuration or paths leaked into persisted catalog")
	}
}
