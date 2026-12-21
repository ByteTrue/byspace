package providers

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestOMPAvailabilityAndVersionUseCLIArgumentsNotSessionMode(t *testing.T) {
	for _, tc := range []struct {
		name       string
		protocol   string
		configured []string
		want       []string
	}{
		{"saved-preset", "omp", []string{"--mode", "rpc"}, nil},
		{"rpc-ui", "omp", []string{"--mode", "rpc-ui"}, nil},
		{"equals-rpc", "omp", []string{"--mode=rpc"}, nil},
		{"equals-rpc-ui", "omp", []string{"--mode=rpc-ui"}, nil},
		{"wrapper-profile", "omp", []string{"--profile", " profile with spaces ", "--mode", "rpc-ui"}, []string{"--profile", " profile with spaces "}},
		{"non-terminal-mode-is-wrapper-input", "omp", []string{"--mode", "rpc-ui", "wrapper-script"}, []string{"--mode", "rpc-ui", "wrapper-script"}},
		{"explicit-acp-is-not-omp", "acp", []string{"--mode", "rpc-ui"}, []string{"--mode", "rpc-ui"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, log := scopedLaunchConfig(t)
			config["extends"] = tc.protocol
			original := append([]string{mustTestExecutable(t), "scoped-prefix"}, tc.configured...)
			config["command"] = original
			want := append([]string{"scoped-prefix"}, tc.want...)
			want = append(want, "--version")
			encoded, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			config["env"].(map[string]any)["BYSPACE_SCOPED_EXPECT_ARGV"] = string(encoded)
			launch := LaunchConfig{Provider: "scoped-omp", ProviderConfig: config, Env: ProviderEnvironment(os.Environ(), config)}
			if err := CheckLaunchAvailability(t.Context(), launch); err != nil {
				data, _ := os.ReadFile(log)
				t.Fatalf("availability: %v; actual argv: %s; want %s", err, data, encoded)
			}
			if diagnostic := BuildProviderDiagnostic(t.Context(), launch.Provider, "", config); !strings.Contains(diagnostic, "Version: 2.1.122") {
				t.Fatalf("version did not use CLI argv: %s", diagnostic)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if lines := strings.Split(strings.TrimSpace(string(data)), "\n"); len(lines) != 2 {
				t.Fatalf("expected one availability and one version probe, got %s", data)
			}
			if !slices.Equal(original, config["command"].([]string)) {
				t.Fatal("version probe mutated the session command")
			}
		})
	}
}
