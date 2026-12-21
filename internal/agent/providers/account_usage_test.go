package providers

import (
	"context"
	"os"
	"testing"
)

func TestParseOMPAccountUsageMapsNativeWindows(t *testing.T) {
	raw := `{"generatedAt":1700000000000,"reports":[{"provider":"openai-codex","limits":[{"id":"five-hour","label":"5 hour","window":{"durationMs":18000000,"resetsAt":1700018000000},"amount":{"usedFraction":0.25,"remainingFraction":0.75},"scope":{"accountId":"alice","tier":"Plus"}}]}]}`
	got, err := parseOMPAccountUsage([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got.Provider != "omp" || len(got.Windows) != 1 || got.Windows[0].UsedPct == nil || *got.Windows[0].UsedPct != 25 || got.Windows[0].ResetsAt == nil {
		t.Fatalf("usage = %#v", got)
	}
	if got.PlanLabel == nil || *got.PlanLabel != "Plus" {
		t.Fatalf("plan = %#v", got.PlanLabel)
	}
}

func TestUsageHelper(t *testing.T) {
	if os.Getenv("BYSPACE_USAGE_HELPER") != "1" {
		return
	}
	if len(os.Args) < 2 || os.Args[len(os.Args)-2] != "usage" || os.Args[len(os.Args)-1] != "--json" {
		os.Exit(9)
	}
	_, _ = os.Stdout.Write([]byte(`{"reports":[{"provider":"openai-codex","limits":[]}]}`))
	os.Exit(0)
}

func TestFetchOMPAccountUsageUsesNativeUsageCommand(t *testing.T) {
	got, err := FetchAccountUsage(context.Background(), LaunchConfig{Provider: "omp", CommandOverride: os.Args[0], ProviderConfig: map[string]any{"command": []any{os.Args[0], "-test.run=^TestUsageHelper$", "--"}}, Env: append(os.Environ(), "BYSPACE_USAGE_HELPER=1")})
	if err != nil {
		t.Fatal(err)
	}
	if got.Provider != "omp" {
		t.Fatalf("provider = %q", got.Provider)
	}
}
