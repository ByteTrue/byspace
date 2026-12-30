package providerfixture

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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
		"OPENAI_API_KEY",
		"ANTHROPIC_API_KEY", "CODEX_HOME", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
		"PI_COMMAND",
		"PI_CODING_AGENT_DIR",
		"PI_CODING_AGENT_SESSION_DIR",
		"PI_FUTURE_FIXTURE",
	}
}

func fixtureEnvValue(key string) string {
	return "fixture-" + strings.ToLower(key)
}

func isInheritedEnvVariable(key string) bool {
	isWindowsOpenAIKey := runtime.GOOS == "windows" && strings.EqualFold(key, "OPENAI_API_KEY")
	return isWindowsOpenAIKey || slices.Contains(inheritedEnvVariables(), key) || strings.HasPrefix(strings.ToUpper(key), "PI_")
}

func inheritedVariablesPresent() map[string]string {
	present := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if isInheritedEnvVariable(key) {
			present[key] = value
		}
	}
	return present
}

// TestConfigureClearsInheritedEnvironment also runs in the child process spawned
// by TestConfigureIsolatesEnvironmentInjectedAtProcessStart. In that child the
// process environment carries the synthetic fixtures before Configure runs.
func TestConfigureClearsInheritedEnvironment(t *testing.T) {
	inherited := inheritedVariablesPresent()
	isConfigureChild := os.Getenv("BYSPACE_TEST_CONFIGURE_CHILD") == "1"
	hasSyntheticKey := os.Getenv("OPENAI_API_KEY") == fixtureEnvValue("OPENAI_API_KEY")
	if isConfigureChild && !hasSyntheticKey {
		t.Fatal("fixture child did not receive the synthetic provider key")
	}
	home := t.TempDir()
	t.Run("configured", func(t *testing.T) {
		Configure(t, home, "")
		for key := range inherited {
			if _, present := os.LookupEnv(key); present {
				t.Errorf("%s survived Configure, want the inherited value cleared", key)
			}
		}
		if _, err := os.Stat(filepath.Join(home, "config.json")); err != nil {
			t.Fatalf("Configure did not write the temporary home: %v", err)
		}
	})
	for key, value := range inherited {
		if restored, present := os.LookupEnv(key); !present || restored != value {
			t.Errorf("%s was not restored after fixture cleanup", key)
		}
	}
}

func injectedFixtureEnv(hostHome string) map[string]string {
	values := make(map[string]string)
	for _, key := range inheritedEnvVariables() {
		values[key] = fixtureEnvValue(key)
	}
	if runtime.GOOS == "windows" {
		values["OpenAI_Api_Key"] = values["OPENAI_API_KEY"]
		delete(values, "OPENAI_API_KEY")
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
	cmd.Env = append(cmd.Env, "BYSPACE_TEST_CONFIGURE_CHILD=1")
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
			t.Fatalf("%s explicit override was not preserved after Configure", key)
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
		if _, present := os.LookupEnv(key); present {
			t.Fatalf("%s survived InstallSentinels, want the inherited value cleared", key)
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
		if ok && isInheritedEnvVariable(key) {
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
