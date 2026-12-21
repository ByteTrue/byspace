package providers

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestAntigravityUsageHelper(t *testing.T) {
	if os.Getenv("BYSPACE_AGY_USAGE_FIXTURE") != "1" {
		return
	}
	if !strings.HasSuffix(strings.Join(os.Args, " "), "--fixture-profile synthetic -p /usage --output-format json") {
		os.Exit(9)
	}
	_, _ = os.Stdout.WriteString(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Claude models","buckets":[{"id":"weekly","name":"Weekly Remaining","window":"weekly","remaining_fraction":0.6,"reset_time":"2030-01-01T00:00:00Z"},{"id":"disabled","name":"Disabled model","disabled":true}]}]}}}`)
	os.Exit(0)
}

func TestAntigravityUsageUsesOnlyExplicitNativeUsageCommand(t *testing.T) {
	for _, provider := range []string{"antigravity", "agy", "work-agy"} {
		t.Run(provider, func(t *testing.T) {
			cfg := map[string]any{"command": []any{os.Args[0], "-test.run=^TestAntigravityUsageHelper$", "--", "--fixture-profile", "synthetic", "acp"}}
			if provider == "work-agy" {
				cfg["extends"] = "agy"
			}
			reports, err := FetchAccountUsageReports(context.Background(), LaunchConfig{Provider: provider, ProviderConfig: cfg, Env: append(os.Environ(), "BYSPACE_AGY_USAGE_FIXTURE=1")})
			if err != nil {
				t.Fatal(err)
			}
			if len(reports) != 1 || reports[0].Status != "available" || len(reports[0].Windows) != 2 || *reports[0].Windows[0].UsedPct != 40 || reports[0].Windows[1].UsedPct != nil {
				t.Fatalf("usage = %+v", reports)
			}
		})
	}
}
