package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"testing"
)

func TestNativeUsageSupportsConfiguredAliases(t *testing.T) {
	for _, base := range []string{"omp", "muse"} {
		t.Run(base, func(t *testing.T) {
			cfg := LaunchConfig{Provider: "work-" + base, ProviderConfig: map[string]any{
				"extends": base,
				"command": []any{os.Args[0], "-test.run=^TestNativeUsageAliasFixture$", "--"},
			}, Env: append(os.Environ(), "BYSPACE_USAGE_ALIAS_FIXTURE="+base)}
			reports, err := FetchAccountUsageReports(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			if len(reports) != 1 || reports[0].Status != "available" || *reports[0].Windows[0].UsedPct != 25 {
				t.Fatalf("alias usage = %+v", reports)
			}
		})
	}
}

func TestNativeUsageAliasFixture(t *testing.T) {
	switch os.Getenv("BYSPACE_USAGE_ALIAS_FIXTURE") {
	case "omp":
		_, _ = os.Stdout.WriteString(`{"reports":[{"provider":"openai-codex","limits":[{"id":"weekly","amount":{"usedFraction":0.25}}]}]}`)
		os.Exit(0)
	case "muse":
		scanner := bufio.NewScanner(os.Stdin)
		encoder := json.NewEncoder(os.Stdout)
		for scanner.Scan() {
			var request struct {
				ID     any    `json:"id"`
				Method string `json:"method"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
				os.Exit(9)
			}
			result := map[string]any{}
			if request.Method == "usage/read" {
				result["usage"] = map[string]any{"tier": "Fixture Pro", "window": map[string]any{"usedPercent": 25, "resetsAtMs": 1700018000000, "windowDurationMins": 300}, "weekly": map[string]any{"usedPercent": 40, "resetsAtMs": 1700604800000}}
			}
			if request.ID != nil {
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
			}
		}
		os.Exit(0)
	}
}
