// Package testutil provides shared test-fixture helpers.
package testutil

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

type envValue struct {
	value   string
	present bool
}

var ambientEnv = isolatedEnvSnapshot()

func isIsolatedEnvKey(key string) bool {
	switch key {
	case "BYSPACE_AGENT_CREDENTIAL", "BYSPACE_AGENT_ID", "BYSPACE_HOME", "BYSPACE_HOST", "BYSPACE_PASSWORD", "OPENAI_API_KEY":
		return true
	}
	isWindowsOpenAIKey := runtime.GOOS == "windows" && strings.EqualFold(key, "OPENAI_API_KEY")
	return isWindowsOpenAIKey || strings.HasPrefix(strings.ToUpper(key), "PI_")
}

func isolatedEnvSnapshot() map[string]envValue {
	snapshot := make(map[string]envValue)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok && isIsolatedEnvKey(key) {
			snapshot[key] = envValue{value: value, present: true}
		}
	}
	return snapshot
}

func restoreEnv(snapshot map[string]envValue) {
	for key, previous := range snapshot {
		if previous.present {
			_ = os.Setenv(key, previous.value)
		} else {
			_ = os.Unsetenv(key)
		}
	}
}

func clearIsolatedEnv(shouldClear func(key, value string) bool) map[string]envValue {
	cleared := make(map[string]envValue)
	for key, current := range isolatedEnvSnapshot() {
		if !shouldClear(key, current.value) {
			continue
		}
		cleared[key] = current
		_ = os.Unsetenv(key)
	}
	return cleared
}

// IsolateEnv clears BySpace identity and connection variables, OPENAI_API_KEY,
// and every PI_* variable for the duration of t. Explicit t.Setenv calls
// made afterwards remain test-owned overrides.
func IsolateEnv(t testing.TB) {
	t.Helper()
	cleared := clearIsolatedEnv(func(string, string) bool { return true })
	if len(cleared) > 0 {
		t.Cleanup(func() { restoreEnv(cleared) })
	}
}

// IsolateAmbientEnv clears only values still inherited from the process
// environment at package start, preserving values a test explicitly set.
// Fixtures use it so package-local overrides remain effective even in suites
// that do not isolate the whole process in TestMain.
func IsolateAmbientEnv(t testing.TB) {
	t.Helper()
	cleared := clearIsolatedEnv(func(key, value string) bool {
		inherited, ok := ambientEnv[key]
		return ok && inherited.value == value
	})
	if len(cleared) > 0 {
		t.Cleanup(func() { restoreEnv(cleared) })
	}
}

// IsolateProcessEnv clears the isolated variable families for the test process
// and returns a function that restores the process environment. TestMain
// should call it after dispatch helpers and restore it after m.Run.
func IsolateProcessEnv() func() {
	cleared := clearIsolatedEnv(func(string, string) bool { return true })
	return func() { restoreEnv(cleared) }
}
