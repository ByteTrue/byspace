package testutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func isolatedKeys() []string {
	return []string{
		"BYSPACE_AGENT_CREDENTIAL",
		"BYSPACE_AGENT_ID",
		"BYSPACE_HOME",
		"BYSPACE_HOST",
		"BYSPACE_PASSWORD",
		"OPENAI_API_KEY",
		"PI_COMMAND",
		"PI_CODING_AGENT_DIR",
		"PI_CODING_AGENT_SESSION_DIR",
		"PI_FUTURE_FIXTURE",
	}
}

func TestIsolateEnvClearsAmbientVariableFamilies(t *testing.T) {
	for _, key := range isolatedKeys() {
		value := "inherited-" + key
		if key == "BYSPACE_HOME" || key == "PI_CODING_AGENT_DIR" {
			value = filepath.Join(t.TempDir(), key)
		}
		t.Setenv(key, value)
	}

	IsolateEnv(t)

	for _, key := range isolatedKeys() {
		if _, present := os.LookupEnv(key); present {
			t.Fatalf("%s survived IsolateEnv", key)
		}
	}
}

func TestIsolateEnvAllowsExplicitOverridesAndRestoresAfterTest(t *testing.T) {
	t.Setenv("BYSPACE_HOME", filepath.Join(t.TempDir(), "inherited-home"))
	t.Run("isolated", func(t *testing.T) {
		IsolateEnv(t)
		explicit := filepath.Join(t.TempDir(), "explicit-home")
		t.Setenv("BYSPACE_HOME", explicit)
		if got := os.Getenv("BYSPACE_HOME"); got != explicit {
			t.Fatalf("explicit BYSPACE_HOME = %q, want %q", got, explicit)
		}
	})
	if got := os.Getenv("BYSPACE_HOME"); got == "" || filepath.Base(got) != "inherited-home" {
		t.Fatalf("BYSPACE_HOME after isolated test = %q, want the inherited value restored", got)
	}
}

func TestIsolateProcessEnvClearsAndRestores(t *testing.T) {
	for _, key := range isolatedKeys() {
		t.Setenv(key, "process-"+key)
	}
	restore := IsolateProcessEnv()
	for _, key := range isolatedKeys() {
		if _, present := os.LookupEnv(key); present {
			t.Fatalf("%s survived IsolateProcessEnv", key)
		}
	}
	restore()
	for _, key := range isolatedKeys() {
		if got := os.Getenv(key); got != "process-"+key {
			t.Fatalf("%s was not restored", key)
		}
	}
}

func TestIsolateAmbientEnvPreservesExplicitTestOverrides(t *testing.T) {
	explicit := filepath.Join(t.TempDir(), "explicit-home")
	t.Setenv("BYSPACE_HOME", explicit)
	IsolateAmbientEnv(t)
	if got := os.Getenv("BYSPACE_HOME"); got != explicit {
		t.Fatalf("BYSPACE_HOME = %q, want explicit test override %q preserved", got, explicit)
	}
}

func TestIsolateEnvRespectsOpenAIKeyCaseOnHost(t *testing.T) {
	const mixed = "OpenAI_Api_Key"
	t.Setenv(mixed, "synthetic-mixed-case")
	t.Run("isolated", func(t *testing.T) {
		IsolateEnv(t)
		if _, present := os.LookupEnv("OPENAI_API_KEY"); present {
			t.Fatal("canonical provider key survived isolation")
		}
		value, present := os.LookupEnv(mixed)
		if runtime.GOOS == "windows" {
			if present {
				t.Fatal("case-insensitive provider key survived isolation")
			}
			return
		}
		if value != "synthetic-mixed-case" {
			t.Fatal("isolation changed a distinct case-sensitive variable")
		}
	})
	if os.Getenv(mixed) != "synthetic-mixed-case" {
		t.Fatal("mixed-case variable was not restored")
	}
}
