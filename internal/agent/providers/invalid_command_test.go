package providers_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func TestProviderCommandArgvProcess(t *testing.T) {
	if os.Getenv("BYSPACE_COMMAND_ARGV_FIXTURE") != "1" {
		return
	}
	data, err := json.Marshal(os.Args[1:])
	if err != nil || os.WriteFile(os.Getenv("BYSPACE_COMMAND_ARGV_LOG"), data, 0o600) != nil {
		os.Exit(91)
	}
	os.Exit(0)
}

func TestProviderCommandExecutesExactWrapperArguments(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "argv.json")
	t.Setenv("BYSPACE_COMMAND_ARGV_FIXTURE", "1")
	t.Setenv("BYSPACE_COMMAND_ARGV_LOG", log)
	t.Setenv("FIXTURE_301_COMMAND", "")
	args := []string{"-test.run=^TestProviderCommandArgvProcess$", "--", " argument with spaces ", "quoted \"value\""}
	cfg := providers.LaunchConfig{Provider: "fixture-301", ProviderConfig: map[string]any{"extends": "acp", "command": append([]string{executable}, args...)}}
	if err := providers.CheckLaunchAvailability(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var actual []string
	if err := json.Unmarshal(data, &actual); err != nil {
		t.Fatal(err)
	}
	want := append(args, "--version")
	if !reflect.DeepEqual(actual, want) {
		t.Fatalf("launched args = %#v, want %#v", actual, want)
	}
}

func TestExplicitACPInvalidCommandsFailBeforeTransportSelection(t *testing.T) {
	noAmbient := providerfixture.InstallSentinels(t)
	defer noAmbient()
	for _, id := range []string{"pi", "codex", "claude", "opencode", "agy", "hoplite", "synthetic-301"} {
		t.Run(id, func(t *testing.T) {
			t.Setenv(strings.ToUpper(strings.ReplaceAll(id, "-", "_"))+"_COMMAND", os.Getenv("PI_COMMAND"))
			config := map[string]any{"extends": "acp", "command": []any{"synthetic-301", ""}}
			cfg := providers.LaunchConfig{Provider: id, ProviderConfig: config}
			if err := providers.CheckLaunchAvailability(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "command[1]") {
				t.Fatalf("availability = %v", err)
			}
			if _, err := providers.StartProviderSession(cfg); err == nil || !strings.Contains(err.Error(), "command[1]") {
				t.Fatalf("launch = %v", err)
			}
			if _, err := providers.FetchACPProviderCatalog(t.Context(), id, config, ""); err == nil || !strings.Contains(err.Error(), "command[1]") {
				t.Fatalf("catalog = %v", err)
			}
		})
	}
}

func TestInvalidProviderCommandConsumerBoundaries(t *testing.T) {
	assertNoLaunch := providerfixture.InstallSentinels(t)
	defer assertNoLaunch()
	sentinel := os.Getenv("PI_COMMAND")
	t.Setenv("FIXTURE_301_COMMAND", sentinel)
	ctx := context.Background()
	for _, command := range []any{[]any{}, []any{"synthetic-301", ""}, []string{"synthetic-301", "\t"}, []any{"synthetic-301", 7}, []any{"synthetic-301", "private\x00argument"}, " ", false} {
		cfg := providers.LaunchConfig{
			Provider: "fixture-301", ProviderConfig: map[string]any{"extends": "acp", "command": command},
			CommandOverride: sentinel, Cwd: t.TempDir(), HomeDir: t.TempDir(), SessionHandle: "synthetic-session-301",
		}
		spec, _, specErr := providers.ProviderSpecForLaunch(cfg.Provider, cfg.ProviderConfig)
		if specErr == nil {
			t.Fatal("malformed command resolved successfully")
		}
		checks := map[string]func() error{
			"resolution":      func() error { _, _, _, err := providers.ResolveProviderLaunch(cfg); return err },
			"availability":    func() error { return providers.CheckLaunchAvailability(ctx, cfg) },
			"launch":          func() error { _, err := providers.StartProviderSession(cfg); return err },
			"acp launch":      func() error { _, err := providers.StartACPSession(cfg, spec, sentinel); return err },
			"claude launch":   func() error { _, err := providers.StartClaudeSession(cfg, sentinel); return err },
			"codex launch":    func() error { _, err := providers.StartCodexSession(cfg, sentinel); return err },
			"opencode launch": func() error { _, err := providers.StartOpenCodeSession(cfg, sentinel); return err },
			"muse launch":     func() error { _, err := providers.StartMuseSession(cfg, sentinel, nil); return err },
			"omp launch":      func() error { _, err := providers.StartOMPSession(cfg, sentinel, nil); return err },
			"pi catalog":      func() error { _, err := providers.PiCatalogLaunch(cfg); return err },
			"claude catalog":  func() error { _, err := providers.ProbeClaudeModels(ctx, cfg.ProviderConfig); return err },
			"acp catalog": func() error {
				_, err := providers.FetchACPProviderCatalog(ctx, cfg.Provider, cfg.ProviderConfig, cfg.Cwd)
				return err
			},
			"acp listing":      func() error { _, err := providers.ListACPSessions(ctx, cfg, spec, sentinel, cfg.Cwd, 1); return err },
			"opencode listing": func() error { _, err := providers.ListOpenCodeSessions(ctx, cfg, sentinel, cfg.Cwd, 1); return err },
			"muse listing":     func() error { _, err := providers.ListMuseSessions(ctx, cfg, sentinel, nil, 1); return err },
			"omp listing":      func() error { _, err := providers.ListOMPProviderSessions(cfg, cfg.Cwd, 1); return err },
			"archive":          func() error { _, err := providers.ArchiveNativeSession(ctx, cfg); return err },
			"unarchive":        func() error { _, err := providers.UnarchiveNativeSession(ctx, cfg); return err },
			"usage":            func() error { _, err := providers.FetchAccountUsage(ctx, cfg); return err },
		}
		for name, check := range checks {
			if err := check(); err == nil || !strings.Contains(err.Error(), "command") || strings.Contains(err.Error(), "private") {
				t.Fatalf("%s returned %v for malformed command", name, err)
			}
		}
		if catalog := providers.ProbeMuseCatalog(ctx, cfg); !strings.Contains(catalog.Error, "command") {
			t.Fatalf("Muse catalog = %#v", catalog)
		}
		if catalog := providers.ProbeOMPCatalog(ctx, cfg); !strings.Contains(catalog.Error, "command") {
			t.Fatalf("OMP catalog = %#v", catalog)
		}
		if version := providers.ProbeClaudeCodeVersion(ctx, cfg.ProviderConfig); version != "" {
			t.Fatalf("invalid command acquired a version: %s", version)
		}
	}
}

func TestProviderCommandPreservesWrapperArgumentsAndValidAbsence(t *testing.T) {
	t.Setenv("FIXTURE_301_COMMAND", "")
	want := []string{"synthetic-301", " argument with spaces ", "--name=value", "quoted \"value\""}
	_, command, argv, err := providers.ProviderCommandForLaunch(providers.LaunchConfig{
		Provider: "fixture-301", ProviderConfig: map[string]any{"extends": "acp", "command": want},
	})
	if err != nil || command != want[0] || !reflect.DeepEqual(argv, want) {
		t.Fatalf("wrapper command = %q %#v, %v", command, argv, err)
	}
	for _, raw := range []any{nil, "synthetic-301"} {
		_, _, _, err := providers.ProviderCommandForLaunch(providers.LaunchConfig{
			Provider: "fixture-301", ProviderConfig: map[string]any{"command": raw},
		})
		if err != nil {
			t.Fatalf("valid absence/legacy command rejected: %v", err)
		}
	}
}

func TestInvalidProviderCommandHasTargetedCatalogError(t *testing.T) {
	cfg := map[string]any{
		"fixture-301": map[string]any{"extends": "acp", "command": []any{"synthetic-301", "private-argument", ""}},
		"peer-301":    map[string]any{"extends": "acp", "command": []any{"synthetic-peer-301"}},
	}
	entries := providers.BuildSnapshotMetadata("", cfg)
	var invalid, peer map[string]any
	for _, entry := range entries {
		switch entry["provider"] {
		case "fixture-301":
			invalid = entry
		case "peer-301":
			peer = entry
		}
	}
	if invalid["status"] != "error" || !strings.Contains(invalid["error"].(string), "providers.fixture-301.command[2]") {
		t.Fatalf("invalid provider catalog = %#v", invalid)
	}
	if peer == nil || peer["status"] != "unavailable" || peer["error"] != nil {
		t.Fatalf("peer catalog was affected: %#v", peer)
	}
}

func TestInvalidProviderCommandNeverProbesAmbientLauncher(t *testing.T) {
	assertNoLaunch := providerfixture.InstallSentinels(t)
	defer assertNoLaunch()
	t.Setenv("FIXTURE_301_COMMAND", os.Getenv("PI_COMMAND"))
	cfg := providers.LaunchConfig{
		Provider:        "fixture-301",
		ProviderConfig:  map[string]any{"extends": "acp", "command": []any{"synthetic-301", "private-argument", ""}},
		CommandOverride: os.Getenv("PI_COMMAND"),
	}
	err := providers.CheckLaunchAvailability(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "command[2]") {
		t.Errorf("availability = %v; want malformed argument error", err)
	}
	for _, id := range []string{cfg.Provider, "agy", "antigravity"} {
		t.Setenv(strings.ToUpper(strings.ReplaceAll(id, "-", "_"))+"_COMMAND", os.Getenv("PI_COMMAND"))
		diagnostic := providers.BuildProviderDiagnostic(context.Background(), id, "", cfg.ProviderConfig)
		if !strings.Contains(diagnostic, "command[2]") {
			t.Errorf("%s diagnostic = %q; want malformed argument error", id, diagnostic)
		}
	}
}

func TestExplicitMissingCommandCannotUsePreset(t *testing.T) {
	for _, id := range []string{"work", "pi", "codex"} {
		if _, _, err := providers.ProviderSpecForLaunch(id, map[string]any{"extends": "acp"}); err == nil {
			t.Errorf("%s selected a launcher without an explicit command", id)
		}
	}
}
