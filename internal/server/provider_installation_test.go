package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestProviderInstallationProcess(t *testing.T) {
	if os.Getenv("BYSPACE_INSTALLATION_FIXTURE") != "1" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	args = args[1:]
	switch strings.Join(args, " ") {
	case "--version":
		fmt.Print("1.3.0")
	case "update --self", "upgrade":
		fmt.Print("controlled update finished")
	default:
		os.Exit(4)
	}
	os.Exit(0)
}
func installationRPC(t *testing.T, srv *Server, request map[string]any, permissions []string) map[string]any {
	t.Helper()
	sink := &recordingSink{}
	if permissions != nil {
		srv.SetSinkPermissions(sink, permissions)
	}
	request["requestId"] = "installation-test"
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	srv.handleSessionMessage(context.Background(), sink, raw)
	messages := decodeRecordedMessages(t, sink)
	if len(messages) != 1 {
		t.Fatalf("messages = %#v", messages)
	}
	message, _ := messages[0]["message"].(map[string]any)
	payload, _ := message["payload"].(map[string]any)
	return payload
}
func TestProviderInstallationOfflineConfiguration(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providerUpdateChecks": false, "providers": map[string]any{"codex": map[string]any{"enabled": true, "command": []any{"missing-offline-provider"}}}}); err != nil {
		t.Fatal(err)
	}
	launch, err := srv.installationLaunch("codex")
	if err != nil || !launch.ChecksDisabled {
		t.Fatalf("offline launch = %+v, %v", launch, err)
	}
	result := installationRPC(t, srv, map[string]any{"type": "provider.installation.check.request", "provider": "codex", "refresh": true}, nil)
	check, _ := result["check"].(map[string]any)
	if result["error"] != nil || check["message"] != "Provider update checks are disabled by the host" {
		t.Fatalf("offline RPC = %#v", result)
	}
}

func TestInstallationLaunchPreservesProviderSpecificArgv(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	entries := map[string]any{
		"copilot":   map[string]any{"enabled": true, "extends": "acp", "command": []any{"controlled-node", "copilot.mjs", "--acp"}},
		"opencode":  map[string]any{"enabled": true, "command": []any{"controlled-opencode acp"}},
		"team-pi":   map[string]any{"extends": "custom-pi"},
		"custom-pi": map[string]any{"extends": "pi", "command": []any{"controlled-node", "pi.mjs", "--config", "local.json"}},
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": entries}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ id, kind, command, args string }{
		{"copilot", "copilot", "controlled-node", "copilot.mjs"},
		{"opencode", "opencode", "controlled-opencode", ""},
		{"team-pi", "pi", "controlled-node", "pi.mjs|--config|local.json"},
		{"custom-pi", "pi", "controlled-node", "pi.mjs|--config|local.json"},
	} {
		launch, err := srv.installationLaunch(tt.id)
		if err != nil || launch.Kind != tt.kind || launch.Command != tt.command || strings.Join(launch.Args, "|") != tt.args {
			t.Errorf("%s launch kind/command/args = %s %s %q, %v", tt.id, launch.Kind, launch.Command, launch.Args, err)
		}
	}
}

func TestProviderInstallationRestartScopeFollowsResolvedLaunch(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]any{"work": map[string]any{"extends": "opencode", "command": []any{executable, "-test.run=^TestProviderInstallationProcess$", "--"}, "env": map[string]any{"BYSPACE_INSTALLATION_FIXTURE": "1"}}}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": entries}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"update", "get_update"} {
		response := installationRPC(t, srv, map[string]any{"type": "provider.installation." + kind + ".request", "provider": "work"}, nil)
		op, _ := response["operation"].(map[string]any)
		if op["restartScope"] != "opencode_server" {
			t.Fatalf("%s = %#v", kind, response)
		}
	}
}

func TestProviderInstallationRPCUsesOnlyConfiguredAuthorizedLaunch(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	config := srv.store.LoadDaemonConfig()
	entries := config["providers"].(map[string]any)
	entries["fixture-installation"] = map[string]any{"extends": "pi", "command": []any{executable, "-test.run=^TestProviderInstallationProcess$", "--"}, "env": map[string]any{"BYSPACE_INSTALLATION_FIXTURE": "1"}}
	if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	request := func(kind, provider string) map[string]any {
		return map[string]any{"type": "provider.installation." + kind + ".request", "provider": provider, "refresh": false}
	}
	inspected := installationRPC(t, srv, request("inspect", "fixture-installation"), nil)
	inspection, _ := inspected["installation"].(map[string]any)
	if inspection["version"] != "1.3.0" || inspection["status"] != "installed" {
		t.Fatalf("inspection = %#v", inspected)
	}
	for _, id := range []string{"pi", "unconfigured"} {
		result := installationRPC(t, srv, request("inspect", id), nil)
		if result["error"] == nil {
			t.Fatalf("launched %s: %#v", id, result)
		}
	}
	update := request("update", "fixture-installation")
	delete(update, "refresh")
	denied := installationRPC(t, srv, update, []string{"daemon.read"})
	if denied["status"] != "error" || denied["error"] != "Permission denied for provider.installation.update.request" {
		t.Fatalf("denied = %#v", denied)
	}
	injection := request("update", "fixture-installation")
	injection["command"] = executable
	result := installationRPC(t, srv, injection, nil)
	if result["error"] == nil {
		t.Fatalf("accepted client command: %#v", result)
	}
	started := installationRPC(t, srv, update, nil)
	if started["error"] != nil {
		t.Fatalf("start = %#v", started)
	}
	waitForCondition(t, 5*time.Second, func() bool {
		snapshot := srv.installations.Snapshot("fixture-installation")
		return snapshot != nil && snapshot.Status == "succeeded"
	}, "controlled updater")
	reconnect := request("get_update", "fixture-installation")
	delete(reconnect, "refresh")
	snapshot := installationRPC(t, srv, reconnect, []string{"daemon.read"})
	operation, _ := snapshot["operation"].(map[string]any)
	if operation["restartScope"] != "new_agents" || operation["status"] != "succeeded" || operation["output"] != "controlled update finished" {
		t.Fatalf("snapshot = %#v", snapshot)
	}
}
