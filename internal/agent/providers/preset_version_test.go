package providers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/providercommand"
)

func TestPresetVersionProcess(t *testing.T) {
	if os.Getenv("PRESET_VERSION_FIXTURE") != "1" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		os.Exit(90)
	}
	args = args[1:]
	file, err := os.OpenFile(os.Getenv("PRESET_VERSION_RECORD"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(91)
	}
	_ = json.NewEncoder(file).Encode(args)
	_ = file.Close()
	var expected []string
	if json.Unmarshal([]byte(os.Getenv("PRESET_VERSION_EXPECT")), &expected) != nil || !reflect.DeepEqual(args, expected) {
		os.Exit(92)
	}
	fmt.Print("1.5.14")
	os.Exit(0)
}

func TestPresetAvailabilityAndDiagnosticsUseOfficialVersionArgv(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(executable)
	if err != nil || !filepath.IsAbs(executable) || !info.Mode().IsRegular() {
		t.Fatalf("invalid fixture executable %q: %v", executable, err)
	}
	for _, test := range []struct {
		name, id, base string
		tail, want     []string
	}{
		{"omp-preset", "omp", "omp", []string{"--mode", "rpc-ui"}, []string{"--version"}},
		{"omp-legacy", "omp", "omp", []string{"--mode", "rpc"}, []string{"--version"}},
		{"omp-derived-profile", "derived-omp", "omp", []string{"--profile", "acp", "--mode=rpc-ui"}, []string{"--profile", "acp", "--version"}},
		{"copilot-preset", "copilot", "acp", []string{"--acp"}, []string{"--version"}},
		{"copilot-derived", "derived-copilot", "copilot", []string{"--acp"}, []string{"--version"}},
		{"hoplite-derived", "derived-hoplite", "hoplite", []string{"acp"}, []string{"--version"}},
		{"agy-preset", "agy", "acp", []string{"acp"}, []string{"--version"}},
		{"agy-profile-value", "agy", "acp", []string{"--profile", "acp", "acp"}, []string{"--profile", "acp", "--version"}},
		{"hoplite-preset", "hoplite", "acp", []string{"acp"}, []string{"--version"}},
		{"hoplite-profile-value", "hoplite", "acp", []string{"--profile", "acp", "acp", "--session-label", "acp"}, []string{"--profile", "acp", "--version"}},
		{"generic-acp-is-not-native", "generic-fixture", "acp", []string{"acp"}, []string{"acp", "--version"}},
		{"explicit-acp-is-not-omp", "omp", "acp", []string{"--mode", "rpc-ui"}, []string{"--mode", "rpc-ui", "--version"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(strings.ToUpper(strings.ReplaceAll(test.id, "-", "_"))+"_COMMAND", "")
			cwd := t.TempDir()
			record := filepath.Join(cwd, "argv.jsonl")
			expected, err := json.Marshal(test.want)
			if err != nil {
				t.Fatal(err)
			}
			argv := append([]string{executable, "-test.run=^TestPresetVersionProcess$", "--"}, test.tail...)
			if _, err := providercommand.Parse(argv); err != nil {
				t.Fatal(err)
			}
			config := map[string]any{"extends": test.base, "command": argv, "env": map[string]any{
				"PRESET_VERSION_FIXTURE": "1", "PRESET_VERSION_RECORD": record, "PRESET_VERSION_EXPECT": string(expected),
			}}
			if test.id != test.base && test.base != "acp" {
				delete(config, "extends")
				entries := EffectiveProviderConfigs(map[string]any{test.base: config, test.id: map[string]any{"extends": test.base}})
				config = entries[test.id].(map[string]any)
			}
			launch := LaunchConfig{Provider: test.id, ProviderConfig: config, Cwd: cwd, Env: acpConformanceEnvironment(config)}
			if err := CheckLaunchAvailability(t.Context(), launch); err != nil {
				t.Errorf("availability did not use official argv: %v", err)
			}
			diagnostic := BuildProviderDiagnostic(t.Context(), test.id, "", config)
			if !strings.Contains(diagnostic, "Version: 1.5.14") {
				t.Errorf("diagnostic did not report the fixture version")
			}
			data, err := os.ReadFile(record)
			want := string(expected) + "\n" + string(expected) + "\n"
			if err != nil || string(data) != want {
				t.Fatalf("actual version invocations = %s, %v; want %s", data, err, want)
			}
		})
	}
}

func TestPresetVersionProbesNeverUseAnAmbientFallback(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	ambient := t.TempDir()
	name := "controlled-version-280"
	file := name
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	if err := os.WriteFile(filepath.Join(ambient, file), data, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", ambient)
	for _, id := range []string{"generic-fixture", "agy", "hoplite", "copilot", "omp"} {
		t.Run(id, func(t *testing.T) {
			t.Setenv(strings.ToUpper(strings.ReplaceAll(id, "-", "_"))+"_COMMAND", "")
			home := t.TempDir()
			record := filepath.Join(home, "argv.jsonl")
			config := map[string]any{"extends": "acp", "command": []string{name, "-test.run=^TestPresetVersionProcess$", "--"}, "env": map[string]any{
				"PATH": home, "HOME": home, "USERPROFILE": home,
				"PRESET_VERSION_FIXTURE": "1", "PRESET_VERSION_RECORD": record, "PRESET_VERSION_EXPECT": "[\"--version\"]",
			}}
			if err := CheckLaunchAvailability(t.Context(), LaunchConfig{Provider: id, ProviderConfig: config}); err == nil {
				t.Error("missing configured launcher fell back to the daemon PATH")
			}
			diagnostic := BuildProviderDiagnostic(t.Context(), id, "", config)
			if !strings.Contains(diagnostic, "not found") && !strings.Contains(diagnostic, "did not report its version") {
				t.Error("diagnostic did not report the missing configured launcher")
			}
			if actual, err := os.ReadFile(record); !os.IsNotExist(err) {
				t.Errorf("ambient launcher ran: %s, %v", actual, err)
			}
			config["enabled"] = false
			config["env"].(map[string]any)["PATH"] = ambient
			if err := CheckLaunchAvailability(t.Context(), LaunchConfig{Provider: id, ProviderConfig: config}); err == nil {
				t.Error("disabled launcher was available")
			}
			if diagnostic := BuildProviderDiagnostic(t.Context(), id, "", config); !strings.Contains(diagnostic, "not run") {
				t.Error("disabled diagnostic was probed")
			}
			if actual, err := os.ReadFile(record); !os.IsNotExist(err) {
				t.Errorf("disabled launcher ran: %s, %v", actual, err)
			}
		})
	}
}
