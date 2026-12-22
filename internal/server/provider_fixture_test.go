package server

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/providercommand"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

// isolatedServerOptions excludes ambient providers before New can start discovery.
// Explicit provider config and caller-owned Pi commands remain effective.
func isolatedServerOptions(t *testing.T, opts Options) Options {
	t.Helper()
	opts.PiCommand = providerfixture.Configure(t, opts.HomeDir, opts.PiCommand)
	return opts
}

// Configured factories still cross production provider eligibility before the
// injected runtime seam. Persist their owned launchers before constructing New.
func newConfiguredFactoryTestServer(t *testing.T, provider string, command []string, environment map[string]any) *Server {
	t.Helper()
	home := t.TempDir()
	configureFactoryTestProvider(t, home, provider, "", command, environment)
	return newFactoryTestServer(t, home)
}

func newFactoryTestServer(t *testing.T, home string) *Server {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test", SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func validateControlledFactoryCommand(command []string) error {
	argv, err := providercommand.Parse(command)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(argv[0]) {
		return fmt.Errorf("executable %q must be absolute", argv[0])
	}
	info, err := os.Stat(argv[0])
	if err != nil {
		return fmt.Errorf("executable %q: %w", argv[0], err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("executable %q must be a regular file", argv[0])
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("executable %q is not executable", argv[0])
	}
	return nil
}

func configureFactoryTestProvider(t *testing.T, home, provider, base string, command []string, environment map[string]any) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateControlledFactoryCommand(command); err != nil {
		t.Fatalf("invalid factory command %q: %v", command, err)
	}
	if command[0] != executable {
		t.Fatalf("factory command must use this test executable: %q", command)
	}
	t.Setenv(strings.ToUpper(strings.ReplaceAll(provider, "-", "_"))+"_COMMAND", "")
	if provider == "pi" {
		t.Setenv("PI_ACP_PI_COMMAND", "")
	}
	userHome := filepath.Join(home, "factory-user-home")
	env := map[string]any{
		"HOME": userHome, "USERPROFILE": userHome,
		"CLAUDE_CONFIG_DIR":           filepath.Join(userHome, ".claude"),
		"PI_CODING_AGENT_DIR":         filepath.Join(userHome, ".pi", "agent"),
		"PI_CODING_AGENT_SESSION_DIR": filepath.Join(userHome, ".pi", "agent", "sessions"),
		"OMP_HOME":                    filepath.Join(userHome, ".omp"),
	}
	for key, value := range environment {
		env[key] = value
	}
	config := map[string]any{"enabled": true, "command": command, "env": env}
	if base != "" {
		config["extends"] = base
	}
	if _, argv, err := providers.ProviderSpecForLaunch(provider, config); err != nil || !slices.Equal(argv, command) {
		t.Fatalf("factory command validation changed argv %q: %v", argv, err)
	}
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{provider: config}}); err != nil {
		t.Fatal(err)
	}
}

// A stub factory owns an enabled provider, but discovery can only run this
// noninteractive test executable. The runtime is supplied by the test's factory.
func configureStubFactoryProvider(t *testing.T, home, provider, base string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := []string{executable, "-test.run=^TestStubFactoryPeer$", "--", "stub-factory", " argument with spaces "}
	configureFactoryTestProvider(t, home, provider, base, command, map[string]any{"BYSPACE_STUB_FACTORY_PEER": "1"})
}

func newStubFactoryTestServer(t *testing.T, provider, base string) *Server {
	t.Helper()
	home := t.TempDir()
	configureStubFactoryProvider(t, home, provider, base)
	return newFactoryTestServer(t, home)
}

func newStubFactoryTestServers(t *testing.T, providerIDs ...string) *Server {
	t.Helper()
	home := t.TempDir()
	for _, provider := range providerIDs {
		configureStubFactoryProvider(t, home, provider, "")
	}
	return newFactoryTestServer(t, home)
}

func TestControlledFactoryCommandValidation(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateControlledFactoryCommand([]string{executable, "--version", " argument with spaces "}); err != nil {
		t.Fatalf("valid test executable rejected: %v", err)
	}
	directory := t.TempDir()
	missing := filepath.Join(directory, "missing")
	for name, command := range map[string][]string{
		"empty":            nil,
		"blank executable": {" "},
		"relative":         {"relative-executable"},
		"missing":          {missing},
		"directory":        {directory},
		"blank arg":        {executable, " "},
		"NUL arg":          {executable, "private\x00argument"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateControlledFactoryCommand(command); err == nil {
				t.Fatalf("invalid factory command accepted: %q", command)
			}
		})
	}
	if runtime.GOOS != "windows" {
		for _, tc := range []struct {
			name string
			mode os.FileMode
			ok   bool
		}{
			{"script without execute permission", 0o600, false},
			{"executable script", 0o700, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				script := filepath.Join(t.TempDir(), "fixture-script")
				if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), tc.mode); err != nil {
					t.Fatal(err)
				}
				if err := validateControlledFactoryCommand([]string{script}); (err == nil) != tc.ok {
					t.Fatalf("mode %o validation error = %v", tc.mode, err)
				}
			})
		}
	}
}

func TestStubFactoryPeer(t *testing.T) {
	if os.Getenv("BYSPACE_STUB_FACTORY_PEER") != "1" {
		return
	}
	prefix := []string{"-test.run=^TestStubFactoryPeer$", "--", "stub-factory", " argument with spaces "}
	if len(os.Args)-1 < len(prefix) || !slices.Equal(os.Args[1:1+len(prefix)], prefix) {
		os.Exit(3)
	}
	if slices.Contains(os.Args[1+len(prefix):], "--version") {
		fmt.Println("2.1.321")
	}
	os.Exit(0)
}

func requireConfiguredFactoryLaunch(t *testing.T, cfg providers.LaunchConfig, provider string, command []string) {
	t.Helper()
	_, actualCommand, actualArgv, err := providers.ProviderCommandForLaunch(cfg)
	if err != nil || cfg.Provider != provider || cfg.ProviderConfig["enabled"] != true || actualCommand != command[0] || !slices.Equal(actualArgv, command) {
		t.Fatalf("factory received wrong configured launch: provider=%q command=%q argv=%q config=%+v err=%v", cfg.Provider, actualCommand, actualArgv, cfg.ProviderConfig, err)
	}
	userHome := filepath.Join(cfg.HomeDir, "factory-user-home")
	if envValue(cfg.Env, "HOME") != userHome || envValue(cfg.Env, "USERPROFILE") != userHome {
		t.Fatal("factory did not receive its configured isolated home")
	}
}

func TestOrdinaryFixturesDoNotProbeOrServeHostProviders(t *testing.T) {
	assertNoProbes := providerfixture.InstallSentinels(t)
	// Unfiltered history must obey these fixture-owned homes as well as the
	// configured launchers; an enabled scripted Pi is not permission to read a user home.
	historyHome := t.TempDir()
	t.Setenv("HOME", historyHome)
	t.Setenv("USERPROFILE", historyHome)
	t.Setenv("CLAUDE_CONFIG_DIR", historyHome)
	t.Setenv("PI_CODING_AGENT_DIR", historyHome)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	for name, construct := range map[string]func(*testing.T, string) *Server{
		"default":  newTestServer,
		"isolated": newIsolatedTestServer,
		"disk replacement": func(t *testing.T, home string) *Server {
			srv := newIsolatedTestServer(t, home)
			writeEditedLifecycleTestConfig(t, home)
			return srv
		},
		"lazy default": func(t *testing.T, home string) *Server {
			srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, SkipProviderCatalogWarmup: true}))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = srv.Close() })
			return srv
		},
		"agent create": func(t *testing.T, _ string) *Server {
			return newAgentCreateTestServer(t)
		},
		"tunnel disabled": func(t *testing.T, _ string) *Server {
			return newTunnelTestServerWithPi(t, false, "")
		},
		"tunnel enabled": func(t *testing.T, _ string) *Server {
			return newTunnelTestServerWithPi(t, true, "")
		},
		"tunnel scripted Pi": func(t *testing.T, _ string) *Server {
			return newTunnelTestServer(t, true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := construct(t, t.TempDir())
			// Exercise both host and previously unseen project reads, not just startup.
			srv.providerCatalogOrBuild("")
			srv.providerCatalogOrBuild(t.TempDir())
			srv.providerCatalogBuildWg.Wait()
			payload := sessionListPayload(t, srv, map[string]any{})
			if rows := payload["entries"].([]any); len(rows) != 0 {
				t.Fatalf("ordinary fixture read unowned history: %#v", rows)
			}
			if err := srv.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("lifecycle disk replacement", TestReloadAppliesTheLifecycleSettingsFromDisk)
	t.Run("configured Pi remains effective", TestPiCatalogFollowsConfiguredLaunchCommand)
	t.Run("explicit provider remains discoverable", func(t *testing.T) {
		cwd, config := catalogSelectedLauncherConfig(t, "opencode")
		home := t.TempDir()
		env := config["env"].(map[string]any)
		env["BYSPACE_CATALOG_OPENCODE_LOG"] = filepath.Join(t.TempDir(), "observations.jsonl")
		env["BYSPACE_CATALOG_OPENCODE_HOME"] = filepath.Join(home, "opencode-home")
		env["BYSPACE_CATALOG_OPENCODE_PROFILE"] = "selected-profile"
		env["OPENCODE_SERVER_URL"] = ""
		env["OPENCODE_SERVER_PASSWORD"] = ""
		if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{
			"providers": map[string]any{"fixture-opencode": config},
		}); err != nil {
			t.Fatal(err)
		}
		srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, SkipProviderCatalogWarmup: true}))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = srv.Close() })
		srv.providerCatalogOrBuild(cwd)
		srv.providerCatalogBuildWg.Wait()
		catalog := srv.cachedProviderCatalog(cwd)
		for _, entry := range catalog.entries {
			if entry["provider"] != "fixture-opencode" {
				continue
			}
			models, _ := entry["models"].([]sdk.CatalogModel)
			if len(models) == 1 && models[0].ID == "fixture/selected-opencode" {
				return
			}
			t.Fatalf("explicit fixture did not discover its model: %#v", entry)
		}
		t.Fatal("explicit fixture disappeared from the catalog")
	})
	assertNoProbes()
}
