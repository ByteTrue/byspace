package main_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/local"
)

func TestProviderRefreshWithoutFilter(t *testing.T) {
	for name, msg := range map[string]record{"omitted": {}, "empty": {"providers": []string{}}} {
		t.Run(name, func(t *testing.T) {
			_, c := toolFixture(t, "pi", "opencode", "omp", "claude", "copilot")
			msg["type"], msg["requestId"] = "refresh_providers_snapshot_request", "picker"
			send(t, c, record{"type": "session", "message": msg})
			for receive(t, c)["message"].(record)["type"] != "refresh_providers_snapshot_response" {
			}
			rows := providerEntries(t, c)
			for _, id := range []string{"pi", "opencode", "claude", "copilot"} {
				if models, _ := rows[id]["models"].([]any); len(models) == 0 {
					t.Errorf("unfiltered refresh skipped %s", id)
				}
			}
			if rows["omp"]["models"] != nil {
				t.Fatal("disabled provider was probed")
			}
		})
	}
}

func TestProviderPickerPublishesFastCatalog(t *testing.T) {
	f, c := toolFixture(t, "pi", "opencode")
	hold := filepath.Join(f.home, "pi", "fixture-hold-models")
	if err := local.Prepare(filepath.Dir(hold)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hold, nil, 0600); err != nil {
		t.Fatal(err)
	}
	sub := rpc(t, c, record{"type": "session.events.set_subscription.request", "events": []string{"providers_snapshot_update"}}, "session.events.set_subscription.response")
	send(t, c, record{"type": "session", "message": record{"type": "refresh_providers_snapshot_request", "requestId": "picker", "providers": []string{"pi", "opencode"}}})
	first := receive(t, c)["message"].(record)["payload"].(record)
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	if first["subscriptionId"] != sub["subscriptionId"] {
		t.Fatal("missing subscription")
	}
	ready := map[string]bool{}
	for _, item := range first["entries"].([]any) {
		row := item.(record)
		ready[row["provider"].(string)] = row["models"] != nil
	}
	if ready["pi"] || !ready["opencode"] {
		t.Fatal("fast catalog blocked by Pi", ready)
	}
	for receive(t, c)["message"].(record)["type"] != "refresh_providers_snapshot_response" {
	}
	if providerEntries(t, c)["pi"]["models"] == nil {
		t.Fatal("missing final Pi catalog")
	}
}

func TestProviderPickerBeforeFirstWorkspace(t *testing.T) {
	f, c := toolFixture(t, "pi", "opencode", "omp")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	root := t.TempDir()
	rpc(t, c, record{"type": "project.add.request", "cwd": root}, "project.add.response")
	send(t, c, record{"type": "session", "message": record{"type": "refresh_providers_snapshot_request", "requestId": "picker", "cwd": filepath.ToSlash(root), "providers": []string{"opencode", "pi", "omp"}}})
	for receive(t, c)["message"].(record)["type"] != "refresh_providers_snapshot_response" {
	}
	rows := providerEntriesAt(t, c, root)
	other := t.TempDir()
	rpc(t, c, record{"type": "project.add.request", "cwd": other}, "project.add.response")
	for _, id := range []string{"pi", "opencode", "omp"} {
		if models, _ := rows[id]["models"].([]any); len(models) == 0 {
			t.Errorf("no models before workspace creation: %v", rows[id])
		}
	}
	for _, cwd := range []string{other, ""} {
		snapshot := providerEntriesAt(t, c, cwd)
		for _, id := range []string{"pi", "opencode", "omp"} {
			if (snapshot[id]["refreshOnAgentOpen"] == true) != (cwd != "") {
				t.Errorf("wrong refresh scope for %s %q", id, cwd)
			}
			if snapshot[id]["models"] != nil {
				t.Errorf("%s project models leaked to %q", id, cwd)
			}
		}
	}
	f.ok("stop")
	f.ok("start")
	for _, v := range f.ok("provider", "ls")["entries"].([]any) {
		if row := v.(record); row["models"] != nil {
			t.Errorf("%s project models persisted as global", row["provider"])
		}
	}
}

func TestCopiedCatalogRestart(t *testing.T) {
	f, c := toolFixture(t, "pi")
	edit := record{"providers": record{"pi-work": record{"extends": "pi", "label": "Work"}}}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": edit}, "set_daemon_config_response")
	f.ok("provider", "models", "pi-work")
	check := func(want int) {
		t.Helper()
		f.ok("stop")
		f.ok("start")
		seen := false
		for _, v := range f.ok("provider", "ls")["entries"].([]any) {
			row := v.(record)
			models, _ := row["models"].([]any)
			switch row["provider"] {
			case "pi-work":
				seen = true
				if len(models) != want || want > 0 && models[0].(record)["provider"] != "pi-work" {
					t.Fatal("copy catalog", row)
				}
			case "pi":
				if len(models) != 0 {
					t.Fatal("copy leaked into default", row)
				}
			}
		}
		if !seen {
			t.Fatal("copy missing")
		}
	}
	check(1)
	f.env = append(f.env, "PI_CODING_AGENT_DIR="+t.TempDir())
	check(0)
}

func TestDisconnectedCatalogRestart(t *testing.T) {
	for _, id := range []string{"opencode", "pi"} {
		t.Run(id, func(t *testing.T) { checkDisconnectedCatalog(t, id) })
	}
}

func checkDisconnectedCatalog(t *testing.T, id string) {
	t.Helper()
	f, c := toolFixture(t, id)
	models := func() int {
		t.Helper()
		for _, item := range f.ok("provider", "ls")["entries"].([]any) {
			if row := item.(record); row["provider"] == id {
				rows, _ := row["models"].([]any)
				return len(rows)
			}
		}
		t.Fatal("missing provider", id)
		return 0
	}
	f.ok("provider", "models", id)
	if models() == 0 {
		t.Fatal("missing initial models")
	}
	if err := os.WriteFile(filepath.Join(f.home, id, "fixture-unconfigured"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	send(t, c, record{"type": "session", "message": record{"type": "refresh_providers_snapshot_request", "requestId": "refresh", "providers": []string{id}}})
	for receive(t, c)["message"].(record)["type"] != "refresh_providers_snapshot_response" {
	}
	if models() != 0 {
		t.Fatal("disconnected models still visible")
	}
	f.ok("stop")
	f.ok("start")
	if models() != 0 {
		t.Fatal("daemon restored disconnected models")
	}
}

func TestNativeCatalogRestart(t *testing.T) {
	f, _ := toolFixture(t, "pi")
	f.ok("provider", "models", "pi")
	snapshot := func() []any {
		f.ok("stop")
		f.ok("start")
		for _, v := range f.ok("provider", "ls")["entries"].([]any) {
			entry := v.(record)
			if entry["provider"] == "pi" {
				models, _ := entry["models"].([]any)
				return models
			}
		}
		t.Fatal("missing Pi")
		return nil
	}
	if rows := snapshot(); len(rows) != 1 || rows[0].(record)["label"] != "Fast" {
		t.Fatal("lost model label after restart", rows)
	}
	override := filepath.Join(filepath.Dir(f.home), "another-profile")
	f.env = append(f.env, "PI_CODING_AGENT_DIR="+override)
	if rows := snapshot(); len(rows) != 0 {
		t.Fatal("previous profile catalog visible", rows)
	}
	f.ok("provider", "models", "pi")
	if err := os.MkdirAll(override, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(override, "models.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if rows := snapshot(); len(rows) != 0 {
		t.Fatal("changed model settings retained old catalog", rows)
	}
}

func TestNativeModelsColdStart(t *testing.T) {
	f, _ := toolFixture(t, "opencode", "pi")
	for _, id := range []string{"opencode", "pi"} {
		rows, _ := f.ok("provider", "models", id)["models"].([]any)
		if len(rows) == 0 || rows[0].(record)["id"] != "demo/fast" {
			t.Fatal(id, rows)
		}
	}
}

func TestNativeProviderSelection(t *testing.T) {
	_, c := toolFixture(t, "claude", "pi", "omp", "opencode")
	rows := providerEntries(t, c)
	for _, id := range []string{"claude", "pi", "opencode"} {
		if rows[id]["source"] != "builtin" || rows[id]["status"] != "ready" {
			t.Fatal(id, rows[id])
		}
	}
	if rows["omp"] != nil && rows["omp"]["enabled"] != false {
		t.Fatal(rows["omp"])
	}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	if row := providerEntries(t, c)["omp"]; row["enabled"] != true || row["defaultModeId"] != "ask" {
		t.Fatal(row)
	}
}

func TestPiStopDuringCompact(t *testing.T) {
	_, c := toolFixture(t, "pi")
	id := toolConversation(t, c, "pi", "hold")["agent"].(record)["id"].(string)
	send(t, c, record{"type": "session", "message": record{"type": "send_agent_message_request", "agentId": id, "text": "/compact slow", "messageId": "slow", "requestId": "cmd", "activeTurnBehavior": "steer"}})
	send(t, c, record{"type": "session", "message": record{"type": "cancel_agent_request", "agentId": id, "requestId": "stop"}})
	got := map[string]record{}
	for range 2 {
		payload := receive(t, c)["message"].(record)["payload"].(record)
		got[payload["requestId"].(string)] = payload
	}
	if got["cmd"]["disposition"] != "out_of_band" || got["stop"]["error"] != nil || got["stop"]["agent"].(record)["status"] != "idle" {
		t.Fatal(got)
	}
}

func TestPiLiveCommands(t *testing.T) {
	_, c := toolFixture(t, "pi", "omp")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	for _, provider := range []string{"pi", "omp"} {
		id := toolConversation(t, c, provider, "hold")["agent"].(record)["id"].(string)
		commands := []string{"/autocompact off", "/autocompact toggle", "/compact retain notes"}
		if provider == "omp" {
			commands = append(commands, "/steer now", "/follow-up later", "/handoff implement")
		}
		for _, text := range commands {
			if r := message(t, c, id, text, text, "steer"); r["disposition"] != "out_of_band" {
				t.Fatal(provider, text, r)
			}
			awaitProvider(t, c, id, "running")
		}
		if r := message(t, c, id, "final", "adjust", "steer"); r["disposition"] != "steered" {
			t.Fatal(r)
		}
		awaitProvider(t, c, id, "idle")
	}
}

func TestPiCompactionCommands(t *testing.T) {
	f, c := toolFixture(t, "pi", "omp")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	for _, provider := range []string{"pi", "omp"} {
		id := toolConversation(t, c, provider, "hello")["agent"].(record)["id"].(string)
		awaitProvider(t, c, id, "idle")
		for _, tc := range []struct{ text, want string }{
			{"/autocompact off", "Auto-compaction disabled."},
			{"/autocompact toggle", "Auto-compaction enabled."},
			{"/autocompact invalid", "[Error] Usage: /autocompact [on|off|toggle]"},
			{"/compact", "[Error] Failed to compact context: Nothing to compact (session too small)"},
			{"/compact retain notes", ""},
		} {
			if r := message(t, c, id, tc.text, tc.text, "queue"); r["accepted"] != true {
				t.Fatal(r)
			}
			awaitProvider(t, c, id, "idle")
			logs := f.ok("agent", "logs", id)["entries"].([]any)
			item := logs[len(logs)-1].(record)["item"].(record)
			if tc.want == "" {
				if item["type"] != "compaction" || item["status"] != "completed" {
					t.Fatal(provider, item)
				}
			} else if item["text"] != tc.want {
				t.Fatal(provider, item)
			}
		}
	}
}

func TestPiSteerPreservesNewRequest(t *testing.T) {
	_, c := toolFixture(t, "pi")
	id := toolConversation(t, c, "pi", "hold")["agent"].(record)["id"].(string)
	if r := message(t, c, id, "late", "late request", "steer"); r["disposition"] != "steered" {
		t.Fatal(r)
	}
	pending := awaitProvider(t, c, id, "permission")["pendingPermissions"].([]any)[0].(record)
	send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": pending["id"], "response": record{"behavior": "deny"}}})
	if msg := receive(t, c)["message"].(record); msg["type"] != "agent_permission_resolved" {
		t.Fatal(msg)
	}
	awaitProvider(t, c, id, "idle")
}

func TestNativeSteerAndDeny(t *testing.T) {
	f, c := toolFixture(t, "pi", "omp", "claude")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	for _, name := range []string{"claude", "pi", "omp"} {
		id := toolConversation(t, c, name, "hold")["agent"].(record)["id"].(string)
		if r := message(t, c, id, "steer", "adjust", "steer"); r["disposition"] != "steered" {
			t.Fatal(name, r)
		}
		awaitProvider(t, c, id, "idle")
		if r := message(t, c, id, "steer", "adjust", "steer"); r["disposition"] != "steered" {
			t.Fatal(name, r)
		}
		logs := f.ok("agent", "logs", id)["entries"].([]any)
		if len(logs) != 3 || logs[2].(record)["item"].(record)["text"] != "Adjusted" {
			t.Fatal(name, logs)
		}
		message(t, c, id, "ask", "permission", "queue")
		awaitProvider(t, c, id, "permission")
		if r := message(t, c, id, "deny", "deny pending", "steer"); r["disposition"] != "steered" {
			t.Fatal(name, r)
		}
		awaitProvider(t, c, id, "idle")
		logs = f.ok("agent", "logs", id)["entries"].([]any)
		if logs[len(logs)-1].(record)["item"].(record)["text"] != "Denied" {
			t.Fatal(name, logs)
		}
	}
}

func TestNativeReplyBoundaries(t *testing.T) {
	f, c := toolFixture(t, "pi", "omp", "claude")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	for _, name := range []string{"pi", "omp", "claude"} {
		id := toolConversation(t, c, name, "split")["agent"].(record)["id"].(string)
		awaitProvider(t, c, id, "idle")
		rows := f.ok("agent", "logs", id)["entries"].([]any)
		if len(rows) != 3 || rows[1].(record)["item"].(record)["text"] != "Reply first" || rows[2].(record)["item"].(record)["text"] != "Reply second" {
			t.Errorf("%s merged or duplicated messages: %d", name, len(rows))
		}
	}
}

func TestNativeCommandDiscovery(t *testing.T) {
	_, c := toolFixture(t, "pi", "omp", "claude", "opencode")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	for _, name := range []string{"pi", "omp", "claude", "opencode"} {
		got := toolConversation(t, c, name, "hello")["agent"].(record)
		id := got["id"].(string)
		awaitProvider(t, c, id, "idle")
		for _, req := range []record{{"agentId": id}, {"agentId": "draft", "draftConfig": record{"provider": name, "cwd": got["cwd"]}}} {
			req["type"] = "list_commands_request"
			out := rpc(t, c, req, "list_commands_response")
			found := false
			for _, row := range out["commands"].([]any) {
				if row.(record)["name"] == "example" {
					if (name == "pi" || name == "omp") && row.(record)["kind"] != "skill" {
						t.Errorf("wrong kind %v", row)
					}
					found = true
				}
			}
			if !found {
				t.Errorf("%s %v: %v", name, req["agentId"], out)
			}
		}
	}
}

func TestNativeSessions(t *testing.T) {
	f, c := toolFixture(t, "pi", "omp", "claude", "opencode")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	ids := map[string]string{}
	for _, name := range []string{"pi", "omp", "claude", "opencode"} {

		got := toolConversation(t, c, name, "hello")
		if got["agent"] == nil {
			t.Fatal(got)
		}
		id := got["agent"].(record)["id"].(string)
		awaitProvider(t, c, id, "idle")
		ids[name] = id
	}
	// Explicitly exercise cold resume, even when the runtime is kept between turns.
	addr := f.ok("restart")["listen"].(string)
	c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	for provider, id := range ids {
		t.Run(provider, func(t *testing.T) {
			if m := message(t, c, id, "second", "again", "queue"); m["accepted"] != true {
				t.Fatal(m)
			}
			awaitProvider(t, c, id, "idle")
			rows := f.ok("agent", "logs", id)["entries"].([]any)
			if len(rows) != 4 || rows[1].(record)["item"].(record)["text"] != "Hello" || rows[3].(record)["item"].(record)["text"] != "Resumed" {
				t.Fatal(rows)
			}
		})
	}
}

func TestNativeControls(t *testing.T) {
	for provider, protocol := range map[string]string{"claude": "claude", "omp": "omp", "pi": "pi", "opencode": "opencode"} {
		t.Run(provider, func(t *testing.T) {
			f, c := toolFixture(t, provider)
			rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
			got := toolConversation(t, c, provider, "permission")
			id := got["agent"].(record)["id"].(string)
			pending := awaitProvider(t, c, id, "permission")["pendingPermissions"].([]any)[0].(record)
			send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": pending["id"], "response": record{"behavior": "deny"}}})
			if msg := receive(t, c)["message"].(record); msg["type"] != "agent_permission_resolved" {
				t.Fatal(msg)
			}
			awaitProvider(t, c, id, "idle")
			rows := f.ok("agent", "logs", id)["entries"].([]any)
			if len(rows) != 2 || rows[1].(record)["item"].(record)["text"] != "Denied" {
				t.Fatal(rows)
			}
			message(t, c, id, "hang", "hold", "queue")
			if out := rpc(t, c, record{"type": "cancel_agent_request", "agentId": id}, "cancel_agent_response"); out["error"] != nil || out["agent"].(record)["status"] != "idle" {
				t.Fatal(out)
			}
			message(t, c, id, "exit", "exit", "queue")
			if got := awaitProvider(t, c, id, "error"); got["lastError"] != protocol+" disconnected" && !(provider == "opencode" && got["lastError"] == "OpenCode server unavailable") {
				t.Fatal(got)
			}
		})
	}
}

func TestNativeModels(t *testing.T) {
	_, c := toolFixture(t, "pi", "omp", "claude", "opencode")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	refresh := func() map[string]record {
		send(t, c, record{"type": "session", "message": record{"type": "refresh_providers_snapshot_request", "requestId": "refresh", "providers": []string{"pi", "omp", "claude", "opencode"}}})
		entries := map[string]record{}
		ack := false
		for !ack || len(entries) == 0 {
			msg := receive(t, c)["message"].(record)
			switch msg["type"] {
			case "refresh_providers_snapshot_response":
				ack = true
			case "providers_snapshot_update":
				for _, v := range msg["payload"].(record)["entries"].([]any) {
					row := v.(record)
					entries[row["provider"].(string)] = row
				}
			default:
				t.Fatal(msg)
			}
		}
		return entries
	}
	entries := refresh()
	claude := entries["claude"]["models"].([]any)[0].(record)
	opts, _ := claude["thinkingOptions"].([]any)
	if len(opts) != 3 || opts[0].(record)["id"] != "off" || opts[2].(record)["isDefault"] != true {
		t.Error(claude)
	}
	for provider, want := range map[string]string{"pi": "high", "omp": "persistent"} {
		model := entries[provider]["models"].([]any)[0].(record)
		if model["label"] != "Fast" || model["defaultThinkingOptionId"] != want || model["description"] != "demo/fast" {
			t.Errorf("%s: %v", provider, model)
		}
	}
	if rows, _ := entries["opencode"]["models"].([]any); len(rows) != 2 || rows[1].(record)["id"] != "opencode/fixture-free" {
		t.Fatal("unexpected OpenCode catalog", rows)
	}
	for name, expected := range map[string]string{"claude": "fast", "pi": "demo/fast", "omp": "demo/fast", "opencode": "demo/fast"} {
		row := entries[name]
		if row["models"] == nil || row["models"].([]any)[0].(record)["id"] != expected {
			t.Errorf("%s %v", name, row)
		}
	}
}

func TestClaudeThinkingSettings(t *testing.T) {
	f, c := toolFixture(t, "claude")
	created := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": "settings", "agent": record{"config": record{"provider": "claude", "cwd": "", "model": "fast", "thinkingOptionId": "off"}, "initialPrompt": "check settings", "clientMessageId": "first"}}, "workspace.create.response")
	id := created["agent"].(record)["id"].(string)
	awaitProvider(t, c, id, "idle")
	rows := f.ok("agent", "logs", id)["entries"].([]any)
	if rows[len(rows)-1].(record)["item"].(record)["text"] != "project settings, thinking off" {
		t.Fatal(rows)
	}
}

func TestNativeToolTimeline(t *testing.T) {
	f, c := toolFixture(t, "pi", "omp", "claude", "opencode")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	for _, provider := range []string{"pi", "omp", "claude", "opencode"} {
		t.Run(provider, func(t *testing.T) {
			a := toolConversation(t, c, provider, "details")["agent"].(record)
			id := a["id"].(string)
			awaitProvider(t, c, id, "idle")
			rows := f.ok("agent", "logs", id)["entries"].([]any)
			if len(rows) < 3 {
				t.Fatal(rows)
			}
			row := rows[len(rows)-2].(record)["item"].(record)
			detail := row["detail"].(record)
			if detail["type"] != "read" || detail["filePath"] != "sample" || detail["content"] != "example" {
				t.Error(detail)
			}
			if row["type"] != "tool_call" || row["status"] != "completed" || row["callId"] != "call_example" || row["name"] != "read" {
				t.Fatal(row)
			}
		})
	}
}

func TestNativeMaintenance(t *testing.T) {
	f, c := toolFixture(t, "pi", "omp", "claude", "opencode")
	request := func(name string) record {
		return rpc(t, c, record{"type": "provider.installation.update.request", "provider": name}, "provider.installation.update.response")
	}
	if request("omp")["error"] == nil {
		t.Fatal("disabled OMP must not update")
	}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	for _, id := range []string{"pi", "omp", "claude", "opencode"} {
		sub := rpc(t, c, record{"type": "provider.installation.update.subscribe.request", "provider": id}, "provider.installation.update.subscribe.response")
		if sub["update"] != nil {
			t.Fatal(sub)
		}
		update := request(id)
		if update["error"] != nil {
			t.Errorf("%s: %v", id, update)
			continue
		}
		for {
			v := receive(t, c)["message"].(record)["payload"].(record)
			if v["subscriptionId"] != sub["subscriptionId"] {
				t.Fatal(v)
			}
			status := v["operation"].(record)["status"]
			if status == "succeeded" {
				break
			}
			if status != "running" {
				t.Fatal(v)
			}
		}
	}
	for _, id := range []string{"claude", "opencode"} {
		if b, e := f.cmd("provider", "login", id).CombinedOutput(); e != nil || string(b) != "local login\n" {
			t.Errorf("%s: %s %v", id, b, e)
		}
	}
}
