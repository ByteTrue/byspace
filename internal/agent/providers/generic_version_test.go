package providers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenericACPVersionFailureDoesNotRetryNativeArgv(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GENERIC_280_COMMAND", "")
	home := t.TempDir()
	record := filepath.Join(home, "argv.jsonl")
	// This strict helper would succeed for bare --version. A generic ACP
	// failure must never retry that native form after its configured argv fails.
	config := map[string]any{
		"extends": "acp",
		"command": []string{executable, "-test.run=^TestPresetVersionProcess$", "--", "acp"},
		"env": map[string]any{
			"PRESET_VERSION_FIXTURE": "1", "PRESET_VERSION_RECORD": record,
			"PRESET_VERSION_EXPECT": "[\"--version\"]",
		},
	}
	if err := CheckLaunchAvailability(t.Context(), LaunchConfig{Provider: "generic-280", ProviderConfig: config}); err == nil {
		t.Fatal("generic ACP failure retried native arguments")
	}
	diagnostic := BuildProviderDiagnostic(t.Context(), "generic-280", "", config)
	if !strings.Contains(diagnostic, "--version failed") || strings.Contains(diagnostic, "Version: 1.5.14") {
		t.Fatalf("generic ACP failure was concealed: %s", diagnostic)
	}
	data, err := os.ReadFile(record)
	if err != nil || string(data) != "[\"acp\",\"--version\"]\n[\"acp\",\"--version\"]\n" {
		t.Fatalf("generic ACP retried a local/native launcher: %s, %v", data, err)
	}
}
