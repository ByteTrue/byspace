// Package testutil provides shared test-fixture helpers.
package testutil

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var folders = map[string]string{
	"HOME": "", "USERPROFILE": "", "APPDATA": "Roaming", "LOCALAPPDATA": "Local",
	"XDG_CONFIG_HOME": ".config", "XDG_CACHE_HOME": ".cache", "XDG_DATA_HOME": ".local/share",
	"XDG_STATE_HOME": ".local/state", "XDG_RUNTIME_DIR": "run",
}

func canonical(key string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(key)
	}
	return key
}

func isIsolatedEnvKey(key string) bool {
	key = canonical(key)
	if _, ok := folders[key]; ok {
		return true
	}
	switch key {
	case "HOMEDRIVE", "HOMEPATH", "BYSPACE_AGENT_CREDENTIAL", "BYSPACE_AGENT_ID", "BYSPACE_HOME", "BYSPACE_HOST", "BYSPACE_PASSWORD",
		"BYSPACE_TERMINAL_ACTIVITY_URL", "BYSPACE_ACTIVITY_TOKEN", "BYSPACE_SUBAGENT_REPORT_TOKEN", "BYSPACE_CHECKPOINT_REQUEST_TOKEN",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy",
		"GH_CONFIG_DIR", "AZURE_CONFIG_DIR", "CLOUDSDK_CONFIG", "XDG_CONFIG_DIRS", "XDG_DATA_DIRS",
		"GH_TOKEN", "GITHUB_TOKEN", "GOOGLE_APPLICATION_CREDENTIALS",
		"AWS_SHARED_CREDENTIALS_FILE", "AWS_CONFIG_FILE", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "SSH_AUTH_SOCK", "NETRC":
		return true
	}
	for _, prefix := range []string{
		"CODEX_", "CLAUDE_", "CLAUDECODE", "AGY_", "MUSE_", "ANTHROPIC_", "OPENAI_",
		"OPENCODE_", "OMP_", "GEMINI_", "ANTIGRAVITY_", "NANOBOT_", "GOOSE_", "AZURE_OPENAI_",
	} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return strings.HasPrefix(strings.ToUpper(key), "PI_") || strings.HasSuffix(key, "_API_KEY") || strings.HasSuffix(key, "_AUTH_TOKEN")
}

func snapshot() map[string]string {
	values := make(map[string]string)
	for _, pair := range os.Environ() {
		key, value, ok := strings.Cut(pair, "=")
		if ok && isIsolatedEnvKey(key) {
			values[canonical(key)] = value
		}
	}
	return values
}

var ambient = snapshot()

func mustIsolate(err error) {
	if err != nil {
		panic(err)
	}
}

// Provider and BySpace overrides stay unset so their defaults follow the
// disposable home. Tests that exercise explicit roots can still set them.
func isolate(root string, ambientOnly bool) func() {
	current := snapshot()
	changed := make(map[string]bool)
	set := func(key string, value *string) {
		old, exists := current[key]
		if ambientOnly {
			original, present := ambient[key]
			if exists != present || old != original {
				return
			}
		}
		changed[key] = true
		if value == nil {
			mustIsolate(os.Unsetenv(key))
		} else {
			mustIsolate(os.Setenv(key, *value))
		}
	}
	for key := range current {
		if _, folder := folders[key]; !folder {
			set(key, nil)
		}
	}
	for key, relative := range folders {
		path := filepath.Join(root, relative)
		mustIsolate(os.MkdirAll(path, 0700))
		set(key, &path)
	}
	return func() {
		for key := range changed {
			if value, ok := current[key]; ok {
				mustIsolate(os.Setenv(key, value))
			} else {
				mustIsolate(os.Unsetenv(key))
			}
		}
	}
}

// IsolateEnv is for serial tests. Parallel fixtures use their own TempDir
// and explicit child environments, never process-wide Setenv.
func IsolateEnv(t testing.TB) {
	t.Helper()
	t.Cleanup(isolate(t.TempDir(), false))
}

// IsolateAmbientEnv preserves overrides made since package initialization.
func IsolateAmbientEnv(t testing.TB) {
	t.Helper()
	t.Cleanup(isolate(t.TempDir(), true))
}

// IsolateProcessEnv runs once in TestMain. Helpers inherit the parent's
// disposable environment including any explicit fixture overrides.
func IsolateProcessEnv() func() {
	root, err := os.MkdirTemp("", "byspace-test-")
	mustIsolate(err)
	restore := isolate(root, false)
	return func() {
		restore()
		mustIsolate(os.RemoveAll(root))
	}
}

// HelperInvocation recognizes only a direct, exact re-exec of a named
// fixture. Never bypass isolation for a general -run pattern or a marker
// inherited from the developer's shell.
func HelperInvocation(names ...string) bool {
	if len(os.Args) < 2 {
		return false
	}
	for _, name := range names {
		if os.Args[1] == "-test.run=^"+name+"$" {
			return true
		}
	}
	return false
}
