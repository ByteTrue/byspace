package store

import "testing"

func TestRestartRecoveryConfig(t *testing.T) {
	home := t.TempDir()
	db := New(home)
	defaults := db.LoadDaemonConfig()
	if defaults["resumeOnStartup"] != false || defaults["resumePrompt"] != "Resume working." {
		t.Fatal("expected recovery to be opt-in with a default prompt")
	}
	if err := db.SaveDaemonConfig(map[string]any{"resumeOnStartup": true, "resumePrompt": "Continue safely."}); err != nil {
		t.Fatal(err)
	}
	agents := readIdleConfigFile(t, home)["agents"].(map[string]any)
	if agents["resumeOnStartup"] != true || agents["resumePrompt"] != "Continue safely." {
		t.Fatal(agents)
	}
	for _, patch := range []map[string]any{{"resumeOnStartup": "true"}, {"resumePrompt": "  "}, {"resumePrompt": true}} {
		if err := ValidateDaemonConfig(patch); err == nil {
			t.Fatal(patch)
		}
	}
}
