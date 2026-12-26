package providerfixture

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func inheritedEnvVariables() []string {
	return []string{
		"BYSPACE_AGENT_CREDENTIAL",
		"BYSPACE_AGENT_ID",
		"BYSPACE_HOME",
		"BYSPACE_HOST",
		"BYSPACE_PASSWORD",
		"PI_COMMAND",
		"PI_CODING_AGENT_DIR",
		"PI_CODING_AGENT_SESSION_DIR",
		"PI_FUTURE_FIXTURE",
	}
}

func fixtureEnvValue(key string) string {
	return "fixture-" + strings.ToLower(key)
}

func inheritedVariablesPresent() map[string]string {
	present := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if key == "BYSPACE_AGENT_CREDENTIAL" || key == "BYSPACE_AGENT_ID" || key == "BYSPACE_HOME" ||
			key == "BYSPACE_HOST" || key == "BYSPACE_PASSWORD" || strings.HasPrefix(strings.ToUpper(key), "PI_") {
			present[key] = value
		}
	}
	return present
}

// TestConfigureClearsInheritedEnvironment also runs in the child process spawned
// by TestConfigureIsolatesEnvironmentInjectedAtProcessStart. In that child the
// process environment carries all six variable families before Configure runs.
func TestConfigureClearsInheritedEnvironment(t *testing.T) {
	inherited := inheritedVariablesPresent()
	home := t.TempDir()
	Configure(t, home, "")
	for key := range inherited {
		if value, present := os.LookupEnv(key); present {
			t.Fatalf("%s = %q survived Configure, want the inherited value cleared", key, value)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "config.json")); err != nil {
		t.Fatalf("Configure did not write the temporary home: %v", err)
	}
}

func injectedFixtureEnv(hostHome string) map[string]string {
	values := make(map[string]string)
	for _, key := range inheritedEnvVariables() {
		values[key] = fixtureEnvValue(key)
	}
	values["BYSPACE_HOME"] = hostHome
	values["PI_CODING_AGENT_DIR"] = filepath.Join(hostHome, "pi-agent")
	values["PI_CODING_AGENT_SESSION_DIR"] = filepath.Join(hostHome, "pi-sessions")
	return values
}

func TestConfigureIsolatesEnvironmentInjectedAtProcessStart(t *testing.T) {
	hostHome := t.TempDir()
	values := injectedFixtureEnv(hostHome)
	cmd := exec.Command(os.Args[0], "-test.run=^TestConfigureClearsInheritedEnvironment$", "-test.v")
	cmd.Env = append(withoutInheritedEnv(os.Environ()), flattenEnv(values)...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("injected environment fixture failed: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "=== RUN   TestConfigureClearsInheritedEnvironment") {
		t.Fatalf("the injected fixture test did not run:\n%s", output)
	}
	entries, err := os.ReadDir(hostHome)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("Configure touched the injected BYSPACE_HOME: %v", entries)
	}
}

func TestConfigurePreservesExplicitTestEnvironment(t *testing.T) {
	home := t.TempDir()
	values := make(map[string]string)
	for _, key := range inheritedEnvVariables() {
		values[key] = "explicit-" + strings.ToLower(key)
	}
	values["BYSPACE_HOME"] = filepath.Join(t.TempDir(), "explicit-home")
	values["PI_CODING_AGENT_DIR"] = filepath.Join(home, "explicit-pi-agent")
	values["PI_COMMAND"] = filepath.Join(home, "explicit-pi")
	for key, value := range values {
		t.Setenv(key, value)
	}
	Configure(t, home, "")
	for key, value := range values {
		if got := os.Getenv(key); got != value {
			t.Fatalf("%s = %q after Configure, want explicit test override %q", key, got, value)
		}
	}
}

// TestInstallSentinelsClearsInheritedEnvironment also runs in the child process
// spawned by TestInstallSentinelsIsolatesEnvironmentInjectedAtProcessStart.
func TestInstallSentinelsClearsInheritedEnvironment(t *testing.T) {
	inherited := inheritedVariablesPresent()
	assertNoProbes := InstallSentinels(t)
	defer assertNoProbes()
	for key := range inherited {
		if key == "PI_COMMAND" {
			continue
		}
		if value, present := os.LookupEnv(key); present {
			t.Fatalf("%s = %q survived InstallSentinels, want the inherited value cleared", key, value)
		}
	}
	command := os.Getenv("PI_COMMAND")
	if command == "" || command == inherited["PI_COMMAND"] {
		t.Fatalf("PI_COMMAND = %q, want the sentinel command", command)
	}
	if info, err := os.Stat(command); err != nil || info.IsDir() {
		t.Fatalf("sentinel PI_COMMAND %q is not a file: %v", command, err)
	}
}

func TestInstallSentinelsIsolatesEnvironmentInjectedAtProcessStart(t *testing.T) {
	hostHome := t.TempDir()
	values := injectedFixtureEnv(hostHome)
	cmd := exec.Command(os.Args[0], "-test.run=^TestInstallSentinelsClearsInheritedEnvironment$", "-test.v")
	cmd.Env = append(withoutInheritedEnv(os.Environ()), flattenEnv(values)...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("injected environment fixture failed: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "=== RUN   TestInstallSentinelsClearsInheritedEnvironment") {
		t.Fatalf("the injected fixture test did not run:\n%s", output)
	}
	entries, err := os.ReadDir(hostHome)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("InstallSentinels touched the injected BYSPACE_HOME: %v", entries)
	}
}

func withoutInheritedEnv(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, entry := range environ {
		key, _, ok := strings.Cut(entry, "=")
		if ok && (key == "BYSPACE_AGENT_CREDENTIAL" || key == "BYSPACE_AGENT_ID" || key == "BYSPACE_HOME" ||
			key == "BYSPACE_HOST" || key == "BYSPACE_PASSWORD" || strings.HasPrefix(strings.ToUpper(key), "PI_")) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func flattenEnv(values map[string]string) []string {
	out := make([]string, 0, len(values))
	for key, value := range values {
		out = append(out, key+"="+value)
	}
	return out
}
