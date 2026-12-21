package cli

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func TestOrdinaryCLIFixturesDoNotServeHostOpenCode(t *testing.T) {
	assertNoServe := providerfixture.InstallSentinels(t)
	t.Run("agent commands", func(t *testing.T) {
		client := agentCLIDaemon(t, nil)
		client.run(t, 0, "provider", "models", "mock")
	})
	t.Run("agent profiles", func(t *testing.T) {
		agentProfileDaemon(t, nil)
	})
	assertNoServe()
}

func isolatedCLIServerOptions(t *testing.T, opts server.Options) server.Options {
	t.Helper()
	opts.PiCommand = providerfixture.Configure(t, opts.HomeDir, opts.PiCommand)
	return opts
}
