package cli

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func TestOrdinaryCLIFixturesDoNotProbeOrServeHostProviders(t *testing.T) {
	assertNoProbes := providerfixture.InstallSentinels(t)
	t.Run("agent commands", func(t *testing.T) {
		client := agentCLIDaemon(t, nil)
		client.run(t, 0, "provider", "models", "mock")
	})
	t.Run("agent profiles", func(t *testing.T) {
		agentProfileDaemon(t, nil)
	})
	for name, construct := range map[string]func(*testing.T) string{
		"lifecycle":    func(t *testing.T) string { return startLifecycleDaemon(t, "test").addr },
		"registration": func(t *testing.T) string { return startRegistrationDaemon(t).addr },
		"update":       func(t *testing.T) string { return startUpdateDaemon(t, "test").addr },
		"update successor": func(t *testing.T) string {
			return startRestartingUpdateDaemon(t, "test", "next", []byte("old-binary")).addr
		},
	} {
		t.Run(name, func(t *testing.T) {
			addr := construct(t)
			profileCLI(t, "provider", "ls", "--addr", addr)
			profileCLI(t, "provider", "models", "--addr", addr, "mock")
		})
	}
	t.Run("devices", TestDevicesAddListAndRemove)
	// Explicit status tests separately install controlled CLI health executables:
	// disabling providers in daemon config cannot isolate that host-side command.
	assertNoProbes()
}

func isolatedCLIServerOptions(t *testing.T, opts server.Options) server.Options {
	t.Helper()
	opts.PiCommand = providerfixture.Configure(t, opts.HomeDir, opts.PiCommand)
	return opts
}
