package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAntigravityUsagePreservesLiteralACPProfile(t *testing.T) {
	for _, test := range []struct {
		name       string
		args, want []string
	}{
		{"wrapper", []string{"--wrapper-option", "kept", "--profile", "acp", "acp"}, []string{"--wrapper-option", "kept", "--profile", "acp", "-p", "/usage", "--output-format", "json"}},
		{"profile", []string{"--profile", "acp", "acp"}, []string{"--profile", "acp", "-p", "/usage", "--output-format", "json"}},
		{"inline-profile", []string{"--profile=acp", "acp"}, []string{"--profile=acp", "-p", "/usage", "--output-format", "json"}},
		{"boolean-flag", []string{"--verbose", "acp"}, []string{"--verbose", "-p", "/usage", "--output-format", "json"}},
		{"session-suffix", []string{"--profile", "acp", "acp", "--session-label", "acp"}, []string{"--profile", "acp", "-p", "/usage", "--output-format", "json"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			encoded, err := json.Marshal(test.want)
			if err != nil {
				t.Fatal(err)
			}
			command := []any{os.Args[0], "-test.run=^TestAntigravityUsageArgvFixture$", "--"}
			for _, arg := range test.args {
				command = append(command, arg)
			}
			cfg := LaunchConfig{
				Provider: "agy", ProviderConfig: map[string]any{"extends": "acp", "command": command},
				Env: append(os.Environ(), "BYSPACE_AGY_USAGE_ARGS="+string(encoded)),
			}
			reports, err := FetchAccountUsageReports(t.Context(), cfg)
			if err != nil || len(reports) != 1 || reports[0].Status != "available" {
				t.Fatalf("literal profile launch did not reach exact native usage command: %+v, %v", reports, err)
			}
		})
	}
}

func TestAntigravityUsageRejectsProfileValueWithoutACPSubcommand(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "launched")
	cfg := LaunchConfig{
		Provider: "agy", ProviderConfig: map[string]any{"extends": "acp", "command": []any{os.Args[0], "-test.run=^TestAntigravityUsageArgvFixture$", "--", "--profile", "acp"}},
		Env: append(os.Environ(), "BYSPACE_AGY_USAGE_ARGS=[]", "BYSPACE_AGY_USAGE_ARGV_MARKER="+marker),
	}
	_, err := FetchAccountUsageReports(t.Context(), cfg)
	if err == nil || !strings.Contains(err.Error(), "acp subcommand") {
		t.Fatalf("profile value was mistaken for an ACP subcommand: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("ambiguous profile-only launch reached the executable: %v", err)
	}
}

func TestAntigravityUsageArgvFixture(t *testing.T) {
	encoded := os.Getenv("BYSPACE_AGY_USAGE_ARGS")
	if encoded == "" {
		return
	}
	if marker := os.Getenv("BYSPACE_AGY_USAGE_ARGV_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("launched"), 0600)
	}
	var want []string
	if err := json.Unmarshal([]byte(encoded), &want); err != nil {
		os.Exit(8)
	}
	separator := slices.Index(os.Args, "--")
	if separator < 0 || !slices.Equal(os.Args[separator+1:], want) {
		os.Exit(9)
	}
	_, _ = os.Stdout.WriteString(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Claude models","buckets":[{"id":"weekly","name":"Weekly Remaining","remaining_fraction":0.6}]}]}}}`)
	os.Exit(0)
}
