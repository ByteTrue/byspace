package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWebAndRelayDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BYSPACE_LISTEN", "127.0.0.1:0")
	t.Setenv("BYSPACE_RELAY_ENABLED", "")
	t.Setenv("BYSPACE_WEB_UI_ENABLED", "")
	t.Setenv("BYSPACE_CONTAINER", "true")
	check := func(deployment, web, relay bool) {
		t.Helper()
		l, err := Load(home, deployment)
		if err != nil {
			t.Fatal(err)
		}
		settings := l.Settings()
		if settings["webUiEnabled"] != web || settings["relayEnabled"] != relay {
			t.Errorf("deployment=%v got web=%v relay=%v, want web=%v relay=%v", deployment, settings["webUiEnabled"], settings["relayEnabled"], web, relay)
		}
	}
	save := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check(false, false, false)
	check(true, true, false)
	save(`{"version":1,"daemon":{}}`)
	check(false, false, false)
	check(true, true, false)
	save(`{"features":{"webUi":{"enabled":false}}}`)
	check(true, false, false)
	t.Setenv("BYSPACE_WEB_UI_ENABLED", "true")
	check(true, true, false)
	t.Setenv("BYSPACE_WEB_UI_ENABLED", "false")
	t.Setenv("BYSPACE_RELAY_ENABLED", "true")
	check(true, false, true)
	check(false, false, false)
	save(`{"daemon":{"relay":{"enabled":true}}}`)
	check(false, false, true)
	t.Setenv("BYSPACE_RELAY_ENABLED", "false")
	check(true, false, false)
}
