package providers

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func catalogAvailabilityFixture(t *testing.T) (string, string, map[string]any) {
	t.Helper()
	dir := t.TempDir()
	marker := filepath.Join(dir, "probes")
	config := make(map[string]any)
	for _, id := range []string{"claude", "codex", "opencode", "pi"} {
		name := id
		body := fmt.Sprintf("#!/bin/sh\nprintf probe >> %q\n", marker)
		if runtime.GOOS == "windows" {
			name += ".cmd"
			body = fmt.Sprintf("@echo probe>>\"%s\"\r\n@exit /b 0\r\n", marker)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(strings.ToUpper(id)+"_COMMAND", "")
		config[id] = map[string]any{"enabled": false}
	}
	t.Setenv("PI_ACP_PI_COMMAND", "")
	t.Setenv("PATH", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	return dir, marker, config
}

func TestCatalogDisabledProvidersNeverProbeExecutables(t *testing.T) {
	dir, marker, config := catalogAvailabilityFixture(t)
	config["disabled-pi"] = map[string]any{"extends": "pi", "enabled": false, "command": []any{filepath.Join(dir, "pi")}}
	config["disabled-codex"] = map[string]any{"extends": "codex", "enabled": false, "command": []any{filepath.Join(dir, "codex")}}
	BuildSnapshotEntries(func(id string) ProviderCatalog {
		t.Fatalf("disabled provider %q requested discovery", id)
		return ProviderCatalog{}
	}, "", config)
	if data, err := os.ReadFile(marker); !os.IsNotExist(err) {
		t.Fatalf("disabled catalog executed a provider: %q, %v", data, err)
	}
}

func TestCatalogDerivedProviderInheritsNativeExecutable(t *testing.T) {
	for _, id := range []string{"codex", "opencode", "claude", "pi"} {
		t.Run(id, func(t *testing.T) {
			t.Setenv("CATALOG_ALIAS_COMMAND", "")
			t.Setenv("PI_COMMAND", "")
			t.Setenv("PI_ACP_PI_COMMAND", "")
			_, command, _, commandErr := ProviderCommandForLaunch(LaunchConfig{Provider: "catalog-alias", ProviderConfig: map[string]any{"extends": id}})
			if commandErr != nil {
				t.Fatal(commandErr)
			}
			if command != id {
				t.Fatalf("inherited command = %q, want %q", command, id)
			}
		})
	}
}

func TestCatalogAvailabilityUsesEnvironmentLauncher(t *testing.T) {
	dir, _, config := catalogAvailabilityFixture(t)
	command := filepath.Join(dir, "codex")
	if runtime.GOOS == "windows" {
		command += ".cmd"
	}
	t.Setenv("CATALOG_ALIAS_COMMAND", command)
	config["catalog-alias"] = map[string]any{"extends": "codex", "command": []any{filepath.Join(dir, "missing")}}
	for _, entry := range BuildSnapshotEntries(nil, "", config) {
		if entry["provider"] == "catalog-alias" {
			if entry["status"] != "ready" {
				t.Fatalf("available environment override reported %v", entry["status"])
			}
			return
		}
	}
	t.Fatal("missing alias entry")
}

func TestCatalogAvailabilityUsesConfiguredLauncher(t *testing.T) {
	dir, _, config := catalogAvailabilityFixture(t)
	config["codex"] = map[string]any{"command": []any{filepath.Join(dir, "missing")}}
	entries := BuildSnapshotEntries(nil, "", config)
	for _, entry := range entries {
		if entry["provider"] == "codex" {
			if entry["status"] != "unavailable" {
				t.Fatalf("missing configured Codex launcher reported %v", entry["status"])
			}
			return
		}
	}
	t.Fatal("missing Codex entry")
}

func TestOptionalProviderExecutablesDoNotEnableDiscovery(t *testing.T) {
	dir, marker, config := catalogAvailabilityFixture(t)
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".cmd"
	}
	fixture, err := os.ReadFile(filepath.Join(dir, "pi"+suffix))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agy", "copilot", "vibe-acp", "muse"} {
		if err := os.WriteFile(filepath.Join(dir, name+suffix), fixture, 0700); err != nil {
			t.Fatal(err)
		}
	}
	var ids []string
	for _, entry := range BuildSnapshotEntries(func(string) ProviderCatalog { t.Fatal("unexpected discovery"); return ProviderCatalog{} }, "", config) {
		id := entry["provider"].(string)
		if id != MockProviderID && id != MockSlowProviderID {
			ids = append(ids, id)
		}
	}
	if !slices.Equal(ids, []string{"claude", "codex", "opencode", "pi"}) {
		t.Fatalf("provider IDs = %v", ids)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("unexpected provider launch")
	}
}
