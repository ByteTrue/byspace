package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestApprovedNativeLaunch(t *testing.T) {
	names := []string{"opencode", "pi", "omp", "claude", "copilot"}
	f, c := toolFixture(t, names...)
	root := filepath.Dir(f.home)
	if err := os.WriteFile(filepath.Join(root, "expect-host-home"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	instances := record{}
	grants := record{}
	for _, name := range names {
		path := filepath.Join(root, name)
		if runtime.GOOS == "windows" {
			path += ".exe"
		}
		command := []string{"fixture-wrapper", "--fixture-prefix"}
		if name == "copilot" {
			command = append(command, "--acp")
		}
		env := record{"BYSPACE_TEST_PROFILE": name}
		if name == "opencode" {
			env["OPENCODE_CONFIG_CONTENT"] = `{"model":"demo/fast","permission":"allow"}`
		}
		id := "approved-" + name
		instances[id] = record{"extends": name, "enabled": true, "label": id, "command": command, "env": env}
		grants[id] = record{"path": path, "command": command, "env": env}
	}
	if out := rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": instances}}, "set_daemon_config_response"); out["error"] != nil {
		t.Fatal(out)
	}
	b, _ := json.Marshal(grants)
	f.ok("daemon", "config", "set", "agents.approvedProviderCommands", string(b))
	addr := f.ok("restart")["listen"].(string)
	c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	for _, name := range names {
		t.Log(name)
		id := "approved-" + name
		models := f.ok("provider", "models", id)
		if rows, _ := models["models"].([]any); len(rows) == 0 {
			t.Fatal(models)
		}
		created := toolConversation(t, c, id, "hello")
		if created["agent"] == nil {
			t.Fatal(created)
		}
		awaitProvider(t, c, created["agent"].(record)["id"].(string), "idle")
	}
}
