package providers

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func ompUsageFixtureLaunch(t *testing.T, args, want []string) LaunchConfig {
	t.Helper()
	command := []any{os.Args[0], "-test.run=^TestOMPUsageCommandFixture$", "--"}
	if command[0] == "" {
		t.Fatal("controlled executable must be nonempty before configuring a provider")
	}
	for _, arg := range args {
		command = append(command, arg)
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	return LaunchConfig{
		Provider: "omp", ProviderConfig: map[string]any{"extends": "omp", "command": command},
		Env: append(os.Environ(), "BYSPACE_OMP_USAGE_FIXTURE=1", "BYSPACE_OMP_USAGE_ARGS="+string(encoded)),
	}
}

func TestOMPUsageCommandDropsOnlyNativeRPCSuffix(t *testing.T) {
	for _, test := range []struct {
		name       string
		args, want []string
	}{
		{"preset-rpc-ui", []string{"--mode", "rpc-ui"}, []string{"usage", "--json"}},
		{"legacy-rpc", []string{"--mode", "rpc"}, []string{"usage", "--json"}},
		{"profile-rpc-ui", []string{"wrapper.mjs", "--profile", "work", "--mode", "rpc-ui"}, []string{"wrapper.mjs", "--profile", "work", "usage", "--json"}},
		{"inline-rpc", []string{"--profile", "work", "--mode=rpc"}, []string{"--profile", "work", "usage", "--json"}},
		{"inline-rpc-ui", []string{"--profile", "work", "--mode=rpc-ui"}, []string{"--profile", "work", "usage", "--json"}},
		{"unrelated-mode", []string{"wrapper.mjs", "--mode", "custom"}, []string{"wrapper.mjs", "--mode", "custom", "usage", "--json"}},
		{"wrapper-mode", []string{"--mode", "rpc-ui", "wrapper.mjs", "--profile", "work", "--mode", "rpc-ui"}, []string{"--mode", "rpc-ui", "wrapper.mjs", "--profile", "work", "usage", "--json"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			reports, err := FetchAccountUsageReports(t.Context(), ompUsageFixtureLaunch(t, test.args, test.want))
			if err != nil {
				t.Fatal(err)
			}
			if len(reports) != 1 || reports[0].Status != "available" || len(reports[0].Windows) != 1 || *reports[0].Windows[0].UsedPct != 25 {
				t.Fatalf("native usage report = %+v", reports)
			}
		})
	}
}

func TestOMPUsageCommandDoesNotExposeNativeErrors(t *testing.T) {
	cfg := ompUsageFixtureLaunch(t, nil, []string{"usage", "--json"})
	cfg.Env = append(cfg.Env, "BYSPACE_OMP_USAGE_FAIL=1")
	reports, err := FetchAccountUsageReports(t.Context(), cfg)
	if err == nil || err.Error() != "OMP usage command failed; check the configured launch and sign-in, then retry." || len(reports) != 0 {
		t.Fatalf("expected sanitized failure without a success report, got %+v, %v", reports, err)
	}
}

func TestOMPUsageRejectsMalformedNativeReports(t *testing.T) {
	for _, payload := range []string{
		`{"reports":[{}]}`,
		`{"reports":[null]}`,
		`{"reports":[{"provider":" ","limits":[]}]}`,
		`{"reports":[{"provider":"openai-codex","limits":[{}]}]}`,
		`{"reports":[{"provider":"openai-codex","limits":[null]}]}`,
		`{"reports":[{"provider":"openai-codex","limits":[{"id":"weekly","amount":{"usedFraction":1.5}}]}]}`,
		`{"reports":[{"provider":"openai-codex","limits":[{"id":"weekly","amount":{"remainingFraction":-0.1}}]}]}`,
		`{"reports":[{"provider":"openai-codex","limits":[{"id":"weekly","window":{"durationMs":-1},"amount":{"usedFraction":0.25}}]}]}`,
		`{"reports":[{"provider":"openai-codex","limits":[{"id":"weekly","amount":{"usedFraction":"private-token"}}]}]}`,
	} {
		t.Run(payload, func(t *testing.T) {
			cfg := ompUsageFixtureLaunch(t, nil, []string{"usage", "--json"})
			cfg.Env = append(cfg.Env, "BYSPACE_OMP_USAGE_RESPONSE="+payload)
			reports, err := FetchAccountUsageReports(t.Context(), cfg)
			if err == nil || len(reports) != 0 || err.Error() != "OMP returned invalid account usage" {
				t.Fatalf("malformed payload must not become a quota success: %+v, %v", reports, err)
			}
		})
	}
}

func TestOMPUsageWithoutQuotaIsUnavailable(t *testing.T) {
	cfg := ompUsageFixtureLaunch(t, nil, []string{"usage", "--json"})
	cfg.Env = append(cfg.Env, `BYSPACE_OMP_USAGE_RESPONSE={"reports":[{"provider":"openai-codex","limits":[]}]}`)
	reports, err := FetchAccountUsageReports(t.Context(), cfg)
	if err != nil || len(reports) != 1 || reports[0].Status != "unavailable" || len(reports[0].Windows) != 0 {
		t.Fatalf("empty native quota is unavailable, not successful usage: %+v, %v", reports, err)
	}
}

func TestOMPUsageCommandFixture(t *testing.T) {
	if os.Getenv("BYSPACE_OMP_USAGE_FIXTURE") != "1" {
		return
	}
	var want []string
	if err := json.Unmarshal([]byte(os.Getenv("BYSPACE_OMP_USAGE_ARGS")), &want); err != nil {
		os.Exit(8)
	}
	separator := slices.Index(os.Args, "--")
	if separator < 0 || !slices.Equal(os.Args[separator+1:], want) {
		os.Exit(9)
	}
	payload := os.Getenv("BYSPACE_OMP_USAGE_RESPONSE")
	if payload == "" {
		payload = `{"reports":[{"provider":"openai-codex","limits":[{"id":"weekly","amount":{"usedFraction":0.25}}]}]}`
	}
	_, _ = os.Stdout.WriteString(payload)
	if os.Getenv("BYSPACE_OMP_USAGE_FAIL") == "1" {
		_, _ = os.Stderr.WriteString("private login token fixture-secret C:/private/account.json")
		os.Exit(1)
	}
	os.Exit(0)
}
