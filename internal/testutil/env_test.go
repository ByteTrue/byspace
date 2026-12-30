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
		"CODEX_HOME", "CLAUDE_CONFIG_DIR", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN",
		"OPENCODE_CONFIG_DIR", "OPENCODE_SERVER_PASSWORD", "OMP_HOME", "GEMINI_API_KEY",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "HOMEDRIVE", "HOMEPATH",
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

func TestDisposableRootsAndRestoration(t *testing.T) {
	host := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR", "APPDATA", "LOCALAPPDATA", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "BYSPACE_HOME", "PI_CODING_AGENT_DIR"} {
		t.Setenv(key, host)
	}
	sentinel := filepath.Join(host, "sentinel")
	if err := os.WriteFile(sentinel, []byte("owned"), 0600); err != nil {
		t.Fatal(err)
	}
	seesFile := func() bool {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal("missing home")
		}
		_, err = os.Stat(filepath.Join(home, "sentinel"))
		return err == nil
	}
	if !seesFile() {
		t.Fatal("insensitive file control")
	}
	t.Run("isolated", func(t *testing.T) {
		IsolateEnv(t)
		if seesFile() {
			t.Fatal("saw inherited file")
		}
		for key := range folders {
			dir := os.Getenv(key)
			if dir == host || dir == "" {
				t.Fatalf("%s not isolated", key)
			}
			if err := os.WriteFile(filepath.Join(dir, "sentinel"), []byte("fixture"), 0600); err != nil {
				t.Fatal("unwritable fixture")
			}
		}
	})
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "owned" || !seesFile() {
		t.Fatal("inherited file changed or home not restored")
	}
}
