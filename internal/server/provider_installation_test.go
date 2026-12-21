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
	case "update --self":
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
	if operation["status"] != "succeeded" || operation["output"] != "controlled update finished" {
		t.Fatalf("snapshot = %#v", snapshot)
	}
}
