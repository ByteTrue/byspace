package providers_test

import (
	"os"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func TestInvalidAccountUsageCommandsNeverLaunch(t *testing.T) {
	assertNoLaunch := providerfixture.InstallSentinels(t)
	defer assertNoLaunch()
	sentinel := os.Getenv("PI_COMMAND")
	for _, id := range []string{"omp", "muse", "agy", "antigravity"} {
		t.Setenv(strings.ToUpper(id)+"_COMMAND", sentinel)
		for _, command := range []any{[]any{}, []any{sentinel, "private-argument", ""}, []any{sentinel, 3}, " ", false} {
			cfg := providers.LaunchConfig{
				Provider: id, CommandOverride: sentinel,
				ProviderConfig: map[string]any{"command": command},
			}
			if id == "agy" || id == "antigravity" {
				cfg.ProviderConfig["extends"] = "acp"
			}
			_, reportErr := providers.FetchAccountUsage(t.Context(), cfg)
			_, reportsErr := providers.FetchAccountUsageReports(t.Context(), cfg)
			for _, err := range []error{reportErr, reportsErr} {
				if err == nil || !strings.Contains(err.Error(), "providers."+id+".command") || strings.Contains(err.Error(), "private-argument") {
					t.Fatalf("%s malformed usage command returned %v", id, err)
				}
			}
		}
	}
}
