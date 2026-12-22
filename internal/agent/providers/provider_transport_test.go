package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func runProviderTransportHelper() int {
	var expected []string
	if err := json.Unmarshal([]byte(os.Getenv("BYSPACE_TRANSPORT_ARGV")), &expected); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	args := os.Args[1:]
	versionArgs := expected
	if os.Getenv("BYSPACE_TRANSPORT_KIND") == "claude" {
		versionArgs = expected[:2]
	}
	if slices.Equal(args, append(append([]string(nil), versionArgs...), "--version")) {
		fmt.Println("2.1.321")
		return 0
	}
	if !slices.Equal(args, expected) {
		fmt.Fprintf(os.Stderr, "launch argv = %q, want %q\n", args, expected)
		return 3
	}
	switch os.Getenv("BYSPACE_TRANSPORT_KIND") {
	case "acp":
		return runACPConformanceHelper()
	case "claude":
		runClaudePromptHelper()
		return 0
	default:
		return 4
	}
}

func transportACPConfig(t *testing.T) map[string]any {
	t.Helper()
	config := fakeACPConformanceConfig(t, "models,modes,continuation", "")
	args := []string{"controlled-peer", "acp", "--exact-flag"}
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	config["command"] = append([]string{mustTestExecutable(t)}, args...)
	env := config["env"].(map[string]any)
	env["BYSPACE_PROVIDER_HELPER"] = "provider-transport"
	env["BYSPACE_TRANSPORT_KIND"] = "acp"
	env["BYSPACE_TRANSPORT_ARGV"] = string(encoded)
	return config
}

func TestExplicitACPDiscoveryUsesSelectedLauncher(t *testing.T) {
	config := transportACPConfig(t)
	config["command"].([]string)[0] = filepath.Join(t.TempDir(), "missing-peer")
	t.Setenv("OPENCODE_COMMAND", mustTestExecutable(t))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := CheckLaunchAvailability(ctx, LaunchConfig{
		Provider: "opencode", ProviderConfig: config, Env: acpConformanceEnvironment(config),
	}); err != nil {
		t.Fatalf("availability: %v", err)
	}
	catalog, err := FetchACPProviderCatalog(ctx, "opencode", config, t.TempDir())
	if err != nil {
		t.Fatalf("discovery: %v", err)
	}
	if len(catalog.Models) != 2 || catalog.Models[0].ID != "model-a" || catalog.Models[1].ID != "model-b" {
		t.Fatalf("ACP models = %#v", catalog.Models)
	}
	if len(catalog.Modes) != 2 || catalog.Modes[0].ID != "mode-a" || catalog.Modes[1].ID != "mode-b" {
		t.Fatalf("ACP modes = %#v", catalog.Modes)
	}
}

func TestExplicitACPBuiltinMetadataUsesResolvedRuntime(t *testing.T) {
	for _, id := range []string{"opencode", "claude", "codex", "pi"} {
		t.Run(id, func(t *testing.T) {
			config := isolatedCatalogConfig(t, map[string]any{
				id: map[string]any{"extends": "acp", "command": []any{mustTestExecutable(t)}},
			})
			entries := BuildSnapshotMetadata("", config)
			for _, entry := range entries {
				if entry["provider"] != id {
					continue
				}
				models := entry["models"].([]sdk.CatalogModel)
				if len(models) != 1 || models[0].ID != "default" {
					t.Fatalf("ACP metadata retained native models: %#v", models)
				}
				modes := entry["modes"].([]ModeDefinition)
				if len(modes) != 1 || modes[0].ID != "agent" {
					t.Fatalf("ACP metadata retained native modes: %#v", modes)
				}
				if entry["defaultModeId"] != nil {
					t.Fatalf("ACP metadata retained native default mode: %#v", entry["defaultModeId"])
				}
				return
			}
			t.Fatalf("missing provider %s", id)
		})
	}
}

func TestExplicitACPCustomMetadataDoesNotPromiseRuntimePlaceholder(t *testing.T) {
	config := isolatedCatalogConfig(t, map[string]any{
		"fixture-acp": map[string]any{"extends": "acp", "command": []any{mustTestExecutable(t)}},
	})
	entry := providerSnapshotEntry(t, BuildSnapshotMetadata("", config), "fixture-acp")
	if _, hasModels := entry["models"]; hasModels {
		t.Fatalf("custom ACP metadata promised placeholder models: %#v", entry["models"])
	}
	if _, hasModes := entry["modes"]; hasModes {
		t.Fatalf("custom ACP metadata promised placeholder modes: %#v", entry["modes"])
	}
}

func TestExplicitACPBuiltinRuntimeModesDoNotUsePlaceholder(t *testing.T) {
	for _, id := range []string{"opencode", "claude", "codex", "pi"} {
		t.Run(id, func(t *testing.T) {
			config := isolatedCatalogConfig(t, map[string]any{
				id: map[string]any{"extends": "acp", "command": []any{mustTestExecutable(t)}},
			})
			providerConfig := config[id].(map[string]any)
			if modes := ModesForConfig(id, providerConfig, nil); modes != nil {
				t.Fatalf("unobserved ACP modes = %#v, want unknown", modes)
			}
			emptyReport := &modeReportSession{modes: []ModeDefinition{}}
			if modes := ModesForConfig(id, providerConfig, emptyReport); modes == nil || len(modes) != 0 {
				t.Fatalf("explicit empty ACP modes = %#v, want non-nil empty", modes)
			}

			unknown := BuildSnapshotEntries(func(string) ProviderCatalog { return ProviderCatalog{} }, "", config)
			unknownEntry := providerSnapshotEntry(t, unknown, id)
			if _, hasModes := unknownEntry["modes"]; hasModes {
				t.Fatalf("runtime unknown inventory reused placeholder metadata: %#v", unknownEntry["modes"])
			}

			empty := BuildSnapshotEntries(func(providerID string) ProviderCatalog {
				if providerID != id {
					return ProviderCatalog{}
				}
				return ProviderCatalog{ModelsProvided: true, Models: []sdk.CatalogModel{}, ModesProvided: true, Modes: []ModeDefinition{}}
			}, "", config)
			emptyEntry := providerSnapshotEntry(t, empty, id)
			emptyModes, ok := emptyEntry["modes"].([]ModeDefinition)
			if !ok || emptyModes == nil || len(emptyModes) != 0 {
				t.Fatalf("explicit empty runtime inventory = %#v, want non-nil empty", emptyEntry["modes"])
			}

			observedModes := []ModeDefinition{{ID: "native-review", Label: "Native Review"}}
			observed := BuildSnapshotEntries(func(providerID string) ProviderCatalog {
				if providerID != id {
					return ProviderCatalog{}
				}
				return ProviderCatalog{ModelsProvided: true, Models: []sdk.CatalogModel{}, ModesProvided: true, Modes: observedModes}
			}, "", config)
			observedEntry := providerSnapshotEntry(t, observed, id)
			if modes, ok := observedEntry["modes"].([]ModeDefinition); !ok || len(modes) != 1 || modes[0].ID != "native-review" {
				t.Fatalf("runtime modes = %#v", observedEntry["modes"])
			}
		})
	}
}

func TestExplicitACPOpenCodeUsesConfiguredPeer(t *testing.T) {
	var requests atomic.Int64
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "explicit ACP must not use HTTP", http.StatusTeapot)
	}))
	defer peer.Close()
	t.Setenv("OPENCODE_COMMAND", "")
	t.Setenv("OPENCODE_SERVER_URL", peer.URL)
	t.Setenv("OPENCODE_SERVER_PASSWORD", "")
	for _, test := range []struct {
		name   string
		handle string
		reply  string
	}{
		{name: "new", reply: "fake ACP response"},
		{name: "resume", handle: "acp-conformance-session", reply: "continued ACP response"},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := transportACPConfig(t)
			session, err := StartProviderSession(LaunchConfig{
				Provider: "opencode", ProviderConfig: config, Cwd: t.TempDir(),
				Env: acpConformanceEnvironment(config), SessionHandle: test.handle,
			})
			if err != nil {
				t.Fatalf("explicit ACP launch: %v (HTTP requests=%d)", err, requests.Load())
			}
			defer session.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := session.Prompt(ctx, "controlled ACP transport check", nil); err != nil {
				t.Fatal(err)
			}
			if err := session.WaitForFinish(ctx); err != nil {
				t.Fatal(err)
			}
			if got := session.LastAssistantText(); got != test.reply {
				t.Fatalf("assistant response = %q, want %q", got, test.reply)
			}
			if got := requests.Load(); got != 0 {
				t.Fatalf("explicit ACP sent %d HTTP requests", got)
			}
		})
	}
}

func TestNativeOpenCodeUsesHTTPPeer(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.URL.Path == "/api/session" && r.Method == http.MethodPost) ||
			(r.URL.Path == "/api/session/controlled-native-session" && r.Method == http.MethodGet) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"id":"controlled-native-session"}}`))
			return
		}
		if r.URL.Path == "/api/session/controlled-native-session" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"id":"controlled-native-session","agent":"build","model":{"providerID":"owned","id":"native-a"}}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer peer.Close()
	t.Setenv("OPENCODE_COMMAND", "")
	t.Setenv("OPENCODE_SERVER_PASSWORD", "")
	for _, source := range []string{"environment", "command"} {
		t.Run(source, func(t *testing.T) {
			config := map[string]any{"command": []any{filepath.Join(t.TempDir(), "must-not-launch")}}
			t.Setenv("OPENCODE_SERVER_URL", peer.URL)
			if source == "command" {
				t.Setenv("OPENCODE_SERVER_URL", "")
				config["command"] = []any{peer.URL}
			}
			session, err := StartProviderSession(LaunchConfig{Provider: "opencode", ProviderConfig: config, Cwd: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			state, err := session.GetState(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if state.SessionID != "controlled-native-session" {
				t.Fatalf("HTTP session ID = %q", state.SessionID)
			}
		})
	}
}

func TestClaudeLaunchPreservesConfiguredCommandTail(t *testing.T) {
	t.Setenv("CLAUDE_COMMAND", "")
	expected := []string{
		"controlled-peer", "claude", "-p", "--output-format", "stream-json", "--input-format", "stream-json",
		"--permission-prompt-tool", "stdio", "--verbose", "--include-partial-messages", "--allow-dangerously-skip-permissions",
	}
	encoded, err := json.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]any{
		"command": []any{mustTestExecutable(t), "controlled-peer", "claude"},
		"env": map[string]any{
			"BYSPACE_PROVIDER_HELPER": "provider-transport",
			"BYSPACE_TRANSPORT_KIND":  "claude",
			"BYSPACE_TRANSPORT_ARGV":  string(encoded),
			"CLAUDE_CONFIG_DIR":       t.TempDir(),
		},
	}
	session, err := StartProviderSession(LaunchConfig{
		Provider: "claude", ProviderConfig: config, Cwd: t.TempDir(), Env: acpConformanceEnvironment(config),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := session.Prompt(ctx, "controlled Claude argv check", nil); err != nil {
		t.Fatal(err)
	}
	if err := session.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}
	if got := session.LastAssistantText(); got != "done" {
		t.Fatalf("assistant response = %q", got)
	}
}
