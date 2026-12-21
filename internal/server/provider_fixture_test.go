package server

import (
	"path/filepath"
	"testing"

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
