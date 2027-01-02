package main_test

import (
	"encoding/json"
	"github.com/gorilla/websocket"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func providerEntries(t *testing.T, c *websocket.Conn) map[string]record {
	t.Helper()
	return providerEntriesAt(t, c, "")
}

func providerEntriesAt(t *testing.T, c *websocket.Conn, cwd string) map[string]record {
	t.Helper()
	entries := map[string]record{}
	for _, item := range rpc(t, c, record{"type": "get_providers_snapshot_request", "cwd": cwd}, "get_providers_snapshot_response")["entries"].([]any) {
		row := item.(record)
		entries[row["provider"].(string)] = row
	}
	return entries
}

func TestProviderCatalogDefaults(t *testing.T) {
	f, addr := startPrivate(t)
	c, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	entries := providerEntries(t, c)
	for _, id := range []string{"copilot", "antigravity", "mistral-vibe", "muse"} {
		row := entries[id]
		if row["status"] != "unavailable" || (row["source"] == "builtin") != (id == "copilot") || row["error"] == nil {
			t.Fatal(id, row)
		}
	}
	for _, id := range []string{"fx", "goose", "hermes", "hoplite"} {
		if entries[id] != nil || info["features"].(record)[id+"Provider"] != true {
			t.Fatal(id, entries[id])
		}
	}
}

func TestProviderInstances(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	patch := func(config record) record {
		return rpc(t, c, record{"type": "set_daemon_config_request", "config": config}, "set_daemon_config_response")["config"].(record)["providers"].(record)
	}
	patch(record{"providers": record{"fx": record{"enabled": true}, "goose": record{"enabled": true}, "hoplite": record{"enabled": true}, "hermes": record{"enabled": true}, "copilot": record{"models": []record{{"id": "saved", "label": "Saved"}}}, "copilot-work": record{"extends": "copilot", "label": "Work"}, "local-acp": record{"extends": "acp", "label": "Local", "command": []string{"local-acp"}, "env": record{"PRIVATE": "not-public"}}}})
	entries := providerEntries(t, c)
	for _, id := range []string{"fx", "goose", "hoplite", "hermes", "copilot-work", "local-acp"} {
		if row := entries[id]; row["source"] != "custom" || row["status"] != "unavailable" {
			t.Fatal(id, row)
		}
	}
	if row := entries["copilot-work"]; row["extends"] != "copilot" || row["models"].([]any)[0].(record)["id"] != "saved" {
		t.Fatal(row)
	}
	cfg := patch(record{"providers": record{"copilot-work": record{"models": []record{{"id": "override", "label": "Override"}}, "paseoTools": record{"enabled": false}}}, "removeProviders": []string{"fx"}})
	if cfg["fx"] != nil || cfg["local-acp"].(record)["env"] != nil || cfg["copilot-work"].(record)["paseoTools"].(record)["enabled"] != false {
		t.Fatal(cfg)
	}
	addr = f.ok("restart")["listen"].(string)
	c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	entries = providerEntries(t, c)
	if entries["fx"] != nil || entries["copilot-work"]["models"].([]any)[0].(record)["id"] != "override" || entries["copilot"]["models"].([]any)[0].(record)["id"] != "saved" {
		t.Fatal(entries)
	}
}

func toolFixture(t *testing.T, names ...string) (*fixture, *websocket.Conn) {
	f := isolated(t)
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	path := filepath.Join(filepath.Dir(f.home), names[0]+suffix)
	if b, err := exec.Command("go", "build", "-o", path, "./testdata/acp").CombinedOutput(); err != nil {
		t.Fatalf("%s %v", b, err)
	}
	for _, n := range names[1:] {
		if err := os.Link(path, filepath.Join(filepath.Dir(path), n+suffix)); err != nil {
			t.Fatal(err)
		}
	}
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	addr := f.ok("start")["listen"].(string)
	t.Cleanup(func() { f.cmd("stop").Run() })
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	c.SetReadDeadline(time.Now().Add(time.Minute))
	return f, c
}
func toolConversation(t *testing.T, c *websocket.Conn, id, text string) record {
	t.Helper()
	return rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": "start-" + id, "agent": record{"config": record{"provider": id, "cwd": "", "model": "fast"}, "initialPrompt": text, "clientMessageId": "first"}}, "workspace.create.response")
}
func awaitProvider(t *testing.T, c *websocket.Conn, id, want string) record {
	t.Helper()
	var a record
	for i := 0; i < 100; i++ {
		a = rpc(t, c, record{"type": "fetch_agent_request", "agentId": id}, "fetch_agent_response")["agent"].(record)
		if a["status"] == want || a["attentionReason"] == want {
			return a
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("wanted %s: %v", want, a)
	return nil
}
func TestProviderSessions(t *testing.T) {
	f, c := toolFixture(t, "copilot", "agy", "vibe-acp", "fx", "goose", "hoplite", "hermes", "muse")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"fx": record{"enabled": true}, "goose": record{"enabled": true}, "hoplite": record{"enabled": true}, "hermes": record{"enabled": true}}}}, "set_daemon_config_response")
	ids := map[string]string{}
	for _, provider := range []string{"copilot", "antigravity", "mistral-vibe", "fx", "goose", "hoplite", "hermes", "muse"} {

		got := toolConversation(t, c, provider, "hello")
		if got["error"] != nil || got["agent"] == nil {
			t.Fatal(got)
		}
		id := got["agent"].(record)["id"].(string)
		awaitProvider(t, c, id, "idle")
		ids[provider] = id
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

func TestProviderPermissionCancelExit(t *testing.T) {
	for provider, protocol := range map[string]string{"copilot": "ACP", "muse": "MSP"} {
		t.Run(provider, func(t *testing.T) {
			f, c := toolFixture(t, provider)
			got := toolConversation(t, c, provider, "permission")
			id := got["agent"].(record)["id"].(string)
			pending := awaitProvider(t, c, id, "permission")["pendingPermissions"].([]any)[0].(record)
			if v, exists := pending["input"]; exists {
				if _, ok := v.(record); !ok {
					t.Fatalf("permission input must be absent or an object, got %T", v)
				}
			}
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
			if got := awaitProvider(t, c, id, "error"); got["lastError"] != protocol+" disconnected" {
				t.Fatal(got)
			}
		})
	}
}

func TestProviderInspect(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	for _, id := range []string{"copilot", "antigravity", "mistral-vibe", "muse"} {
		out := rpc(t, c, record{"type": "provider.installation.inspect.request", "provider": id}, "provider.installation.inspect.response")
		if out["provider"] != id || out["installation"].(record)["inspection"].(record)["status"] != "not_installed" {
			t.Fatal(out)
		}
	}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"copilot": record{"order": 0, "models": []record{{"id": "saved", "label": "Saved"}}}}}}, "set_daemon_config_response")
	snap := rpc(t, c, record{"type": "get_providers_snapshot_request"}, "get_providers_snapshot_response")
	if snap["entries"].([]any)[0].(record)["provider"] != "copilot" {
		t.Fatal(snap)
	}
	r := rpc(t, c, record{"type": "list_provider_models_request", "provider": "copilot"}, "list_provider_models_response")
	if r["provider"] != "copilot" || r["error"] == nil || r["models"].([]any)[0].(record)["id"] != "saved" {
		t.Fatal(r)
	}
}

func TestApprovedCodexLaunch(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := filepath.Dir(f.home)
	path := filepath.Join(root, "codex")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	dir := filepath.Join(root, "codex-lab")
	command := []string{"fixture-wrapper", "--fixture-prefix"}
	env := record{"CODEX_HOME": dir, "BYSPACE_TEST_PROFILE": "qa"}
	cfg := record{"label": "Approved", "extends": "codex", "command": command, "env": env, "instanceSettings": record{"codexHome": record{"mode": "managed"}}}
	patch := func() {
		r := rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"approved-codex": cfg}}}, "set_daemon_config_response")
		if r["error"] != nil {
			t.Fatal(r)
		}
	}
	patch()
	if row := providerEntries(t, c)["approved-codex"]; row["status"] != "unavailable" {
		t.Fatal(row)
	}
	grant, _ := json.Marshal(record{"path": path, "command": command, "env": env})
	f.ok("daemon", "config", "set", "agents.approvedProviderCommands.approved-codex", string(grant))
	addr = f.ok("restart")["listen"].(string)
	c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if row := providerEntries(t, c)["approved-codex"]; row["status"] != "ready" {
		t.Fatal(row)
	}
	if rows := f.ok("provider", "models", "approved-codex")["models"].([]any); len(rows) != 1 || rows[0].(record)["id"] != "lab-only" {
		t.Fatal(rows)
	}
	if _, err := os.Stat(filepath.Join(dir, "started")); err != nil {
		t.Fatal(err)
	}
	created := toolConversation(t, c, "approved-codex", "complete")
	if created["agent"] == nil {
		t.Fatal(created)
	}
	awaitProvider(t, c, created["agent"].(record)["id"].(string), "idle")
	env["BYSPACE_TEST_PROFILE"] = "changed"
	patch()
	if row := providerEntries(t, c)["approved-codex"]; row["status"] != "unavailable" {
		t.Fatal(row)
	}
}

func TestProviderApprovalLifecycle(t *testing.T) {
	f, c := toolFixture(t, "approved")
	path := filepath.Join(filepath.Dir(f.home), "approved")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	command := []string{"approved", "acp"}
	cfg := record{"extends": "acp", "label": "QA", "command": command}
	patch := func(changes record) {
		t.Helper()
		if got := rpc(t, c, record{"type": "set_daemon_config_request", "config": changes}, "set_daemon_config_response"); got["error"] != nil {
			t.Fatal(got)
		}
	}
	add := record{"providers": record{"qa-acp": cfg}}
	patch(add)
	grant, _ := json.Marshal(record{"path": path, "command": command})
	f.ok("daemon", "config", "set", "agents.approvedProviderCommands.qa-acp", string(grant))
	restart := func() {
		addr := f.ok("restart")["listen"].(string)
		c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	}
	restart()
	patch(record{"providers": record{"qa-acp": record{"label": "Renamed"}}})
	if row := providerEntries(t, c)["qa-acp"]; row["status"] != "ready" {
		t.Fatal(row)
	}
	patch(record{"removeProviders": []string{"qa-acp"}})
	patch(add)
	check := func() {
		t.Helper()
		if row := providerEntries(t, c)["qa-acp"]; row["status"] == "ready" || row["error"] == nil {
			t.Fatal("recreated provider retained previous approval", row)
		}
	}
	check()
	restart()
	check()
}

func TestLocalProviderReview(t *testing.T) {
	f, c := toolFixture(t, "approved")
	command := func(arg string) {
		cfg := record{"extends": "acp", "label": "Local", "command": []string{"approved", arg}}
		rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"qa-review": cfg}}}, "set_daemon_config_response")
	}
	command("acp")
	review := f.ok("provider", "review", "qa-review")
	if !filepath.IsAbs(review["path"].(string)) || review["command"].([]any)[1] != "acp" {
		t.Fatal(review)
	}
	rev := review["revision"].(string)
	command("modified")
	f.fails("PROVIDER_CHANGED", "provider", "approve", "qa-review", rev)
	command("acp")
	f.ok("provider", "approve", "qa-review", rev)
	ready := func(want bool) {
		addr := f.ok("restart")["listen"].(string)
		c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
		if row := providerEntries(t, c)["qa-review"]; (row["status"] == "ready") != want {
			t.Fatal(row)
		}
	}
	ready(true)
	f.ok("provider", "revoke", "qa-review")
	ready(false)
}

func TestProviderCommandApproval(t *testing.T) {
	f, c := toolFixture(t, "approved")
	cfg := record{"extends": "acp", "label": "My tool", "command": []string{"approved", "acp"}}
	patch := func() {
		rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"local-acp": cfg}}}, "set_daemon_config_response")
	}
	patch()
	if row := providerEntries(t, c)["local-acp"]; row["status"] == "ready" || row["error"] == nil {
		t.Fatal(row)
	}
	if created := toolConversation(t, c, "local-acp", "hello"); created["agent"] != nil || created["error"] == nil {
		t.Fatal(created)
	}
	path := filepath.Join(filepath.Dir(f.home), "approved")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	grant, _ := json.Marshal(record{"path": path, "command": []string{"approved", "acp"}})
	f.ok("daemon", "config", "set", "agents.approvedProviderCommands.local-acp", string(grant))
	addr := f.ok("restart")["listen"].(string)
	c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	created := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": "approved", "agent": record{"config": record{"provider": "local-acp", "cwd": ""}, "initialPrompt": "hello"}}, "workspace.create.response")
	if created["agent"] == nil {
		t.Fatal(created)
	}
	id := created["agent"].(record)["id"].(string)
	awaitProvider(t, c, id, "idle")
	if r := message(t, c, id, "volatile", "continue", "queue"); r["accepted"] != true {
		t.Fatal("nonpersistent session lost", r)
	}
	awaitProvider(t, c, id, "idle")
	cfg["command"] = []string{"approved", "unexpected"}
	patch()
	if row := providerEntries(t, c)["local-acp"]; row["status"] == "ready" {
		t.Fatal(row)
	}
	if r := message(t, c, id, "second", "again", "queue"); r["accepted"] != false {
		t.Fatal(r)
	}
}

func TestProviderRuntimeCatalog(t *testing.T) {
	f, c := toolFixture(t, "copilot", "agy")
	got := toolConversation(t, c, "copilot", "hello")
	id := got["agent"].(record)["id"].(string)
	awaitProvider(t, c, id, "idle")
	models := rpc(t, c, record{"type": "list_provider_models_request", "provider": "copilot"}, "list_provider_models_response")
	if rows, _ := models["models"].([]any); len(rows) != 1 || rows[0].(record)["id"] != "fast" {
		t.Fatal(models)
	}
	if rows, _ := f.ok("provider", "models", "copilot")["models"].([]any); len(rows) != 1 || rows[0].(record)["id"] != "fast" {
		t.Fatal(rows)
	}
	sw := rpc(t, c, record{"type": "agent.provider.switch.request", "agentId": id, "provider": "antigravity", "model": "fast"}, "agent.provider.switch.response")
	if sw["accepted"] != true || sw["agent"].(record)["provider"] != "antigravity" {
		t.Fatal(sw)
	}
	if r := message(t, c, id, "switched", "again", "queue"); r["accepted"] != true {
		t.Fatal(r)
	}
	awaitProvider(t, c, id, "idle")
}

func TestProviderAttachmentsCommands(t *testing.T) {
	f, c := toolFixture(t, "copilot")
	created := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": "picture", "agent": record{"config": record{"provider": "copilot", "cwd": ""}, "initialPrompt": "describe", "images": []record{{"data": "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aZVkAAAAASUVORK5CYII=", "mimeType": "image/png"}}}}, "workspace.create.response")
	if created["agent"] == nil {
		t.Fatal(created)
	}
	id := created["agent"].(record)["id"].(string)
	awaitProvider(t, c, id, "idle")
	rows := f.ok("agent", "logs", id)["entries"].([]any)
	if len(rows) < 3 || rows[1].(record)["item"].(record)["type"] != "tool_call" || rows[len(rows)-1].(record)["item"].(record)["text"] != "Image received" {
		t.Fatal(rows)
	}
	cmds := rpc(t, c, record{"type": "list_commands_request", "agentId": id}, "list_commands_response")
	if cmds["commands"].([]any)[0].(record)["name"] != "help" {
		t.Fatal(cmds)
	}
}

func TestProviderMaintenance(t *testing.T) {
	f, c := toolFixture(t, "copilot")
	sub := rpc(t, c, record{"type": "provider.installation.update.subscribe.request", "provider": "copilot"}, "provider.installation.update.subscribe.response")
	if sub["subscriptionId"] == nil || sub["update"] != nil {
		t.Fatal(sub)
	}
	update := rpc(t, c, record{"type": "provider.installation.update.request", "provider": "copilot"}, "provider.installation.update.response")
	if update["error"] != nil || update["update"].(record)["operation"].(record)["status"] != "running" {
		t.Fatal(update)
	}
	for {
		msg := receive(t, c)["message"].(record)
		v := msg["payload"].(record)
		if msg["type"] != "provider.installation.update.progress" || v["subscriptionId"] != sub["subscriptionId"] {
			t.Fatal(msg)
		}
		status := v["operation"].(record)["status"]
		if status == "succeeded" {
			break
		}
		if status != "running" {
			t.Fatal(msg)
		}
	}
	if b, err := f.cmd("provider", "login", "copilot").CombinedOutput(); err != nil || string(b) != "local login\n" {
		t.Fatalf("%v %s", err, b)
	}
}

func TestProviderHistoryImport(t *testing.T) {
	f, c := toolFixture(t, "copilot", "muse")
	for _, provider := range []string{"copilot", "muse"} {
		t.Run(provider, func(t *testing.T) {
			got := toolConversation(t, c, provider, "hello")
			a := got["agent"].(record)
			awaitProvider(t, c, a["id"].(string), "idle")
			if err := os.WriteFile(filepath.Join(filepath.Dir(f.home), "history-cwd"), []byte(a["cwd"].(string)), 0600); err != nil {
				t.Fatal(err)
			}
			all := rpc(t, c, record{"type": "fetch_recent_provider_sessions_request", "providers": []string{provider}}, "fetch_recent_provider_sessions_response")
			if rows := all["entries"].([]any); len(rows) != 1 || rows[0].(record)["providerHandleId"] != "past" || rows[0].(record)["cwd"] != a["cwd"] {
				t.Fatal(all)
			}
			req := record{"type": "fetch_recent_provider_sessions_request", "providers": []string{provider}, "cwd": a["cwd"]}
			listed := rpc(t, c, req, "fetch_recent_provider_sessions_response")
			if len(listed["entries"].([]any)) != 1 || listed["entries"].([]any)[0].(record)["providerHandleId"] != "past" {
				t.Fatal(listed)
			}
			imp := record{"type": "import_agent_request", "providerId": provider, "workspaceId": a["workspaceId"], "cwd": a["cwd"], "providerHandleId": "unlisted"}
			if out := rpc(t, c, imp, "status"); out["status"] != "agent_create_failed" {
				t.Fatal(out)
			}
			imp["providerHandleId"] = "past"
			out := rpc(t, c, imp, "status")
			if out["status"] != "agent_resumed" || out["timelineSize"] != float64(2) {
				t.Fatal(out)
			}
			if listed = rpc(t, c, req, "fetch_recent_provider_sessions_response"); len(listed["entries"].([]any)) != 0 {
				t.Fatal(listed)
			}
		})
	}
}

func TestConcurrentProviderModels(t *testing.T) {
	_, c := toolFixture(t, "pi", "claude")
	pending := map[string]string{"first": "pi", "second": "pi", "third": "claude"}
	for _, rid := range []string{"first", "second", "third"} {
		send(t, c, record{"type": "session", "message": record{"type": "list_provider_models_request", "requestId": rid, "provider": pending[rid]}})
	}
	for len(pending) > 0 {
		msg := receive(t, c)["message"].(record)
		payload := msg["payload"].(record)
		rid, _ := payload["requestId"].(string)
		models, _ := payload["models"].([]any)
		if msg["type"] != "list_provider_models_response" || pending[rid] == "" || payload["provider"] != pending[rid] || len(models) == 0 {
			t.Fatal("concurrent model request lost", msg)
		}
		delete(pending, rid)
	}
}

func TestProviderExplicitCatalogRefresh(t *testing.T) {
	f, c := toolFixture(t, "muse", "goose", "hoplite")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"goose": record{"enabled": true}, "hoplite": record{"enabled": true}}}}, "set_daemon_config_response")
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}}, "workspace.create.response")["workspace"].(record)
	// The app normalizes provider snapshot keys to forward slashes on Windows.
	cwd := filepath.ToSlash(w["workspaceDirectory"].(string))
	refresh := func() map[string]record {
		send(t, c, record{"type": "session", "message": record{"type": "refresh_providers_snapshot_request", "requestId": "refresh", "providers": []string{"muse", "goose", "hoplite"}, "cwd": cwd}})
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
	rows := refresh()
	for id, model := range map[string]string{"muse": "msp-local", "goose": "demo/fast", "hoplite": "fast"} {
		models, _ := rows[id]["models"].([]any)
		if len(models) != 1 || models[0].(record)["id"] != model {
			t.Fatal(rows[id])
		}
	}
	if providerEntries(t, c)["hoplite"]["models"] != nil {
		t.Fatal("Hoplite requires workspace")
	}
	path := filepath.Join(filepath.Dir(f.home), "muse")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	if e := os.Rename(path, path+".disabled"); e != nil {
		t.Fatal(e)
	}
	row := refresh()["muse"]
	if row["status"] != "unavailable" || row["models"].([]any)[0].(record)["id"] != "msp-local" {
		t.Fatal(row)
	}
}

func TestProviderConfigBoundary(t *testing.T) {
	f, addr := startPrivate(t)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	invite := rpc(t, owner, record{"type": "access.invitation.create.request", "targetKind": "new_account", "targetLabel": "Reader", "targetPermissions": []string{"daemon.read", "workspace.read"}}, "access.invitation.create.response")
	reader, _ := invited(t, addr, invite["token"])
	patch := record{"type": "set_daemon_config_request", "config": record{"providers": record{"fx": record{"enabled": true}}}}
	if got := rpc(t, reader, patch, "rpc_error"); got["code"] != "permission_denied" {
		t.Fatal(got)
	}
	patch["config"] = record{"providers": record{"fx": record{"enabled": true}, "copilot": record{"models": []record{{"id": "x", "label": "X", "thinkingOptions": "invalid"}}}}}
	rpc(t, owner, patch, "rpc_error")
	if e := providerEntries(t, owner)["fx"]; e != nil {
		t.Fatal("partial config write", e)
	}
	settings := record{"configDir": record{"mode": "custom", "path": t.TempDir()}}
	patch["config"] = record{"providers": record{"claude": record{"instanceSettings": settings}}}
	if got := rpc(t, owner, patch, "rpc_error"); got["code"] != "permission_denied" {
		t.Fatal(got)
	}
	if providerEntries(t, reader)["claude"]["instanceSettings"] != nil {
		t.Fatal("reader received owner settings")
	}
}

func TestProviderToolDetails(t *testing.T) {
	f, c := toolFixture(t, "fx", "hermes", "hoplite", "agy", "vibe-acp")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"fx": record{"enabled": true}, "hermes": record{"enabled": true}, "hoplite": record{"enabled": true}}}}, "set_daemon_config_response")
	for id, want := range map[string]record{"antigravity": {"type": "shell", "command": "example", "output": "result"}, "mistral-vibe": {"type": "shell", "output": "one two"}, "hermes": {"type": "shell", "command": "example", "output": "done"}, "fx": {"type": "edit", "filePath": "sample", "oldString": "old", "newString": "new"}, "hoplite": {"type": "plain_text", "label": "Preparing"}} {
		t.Run(id, func(t *testing.T) {
			a := toolConversation(t, c, id, "details")["agent"].(record)
			agent := a["id"].(string)
			awaitProvider(t, c, agent, "idle")
			rows := f.ok("agent", "logs", agent)["entries"].([]any)
			if len(rows) < 3 {
				t.Fatal(rows)
			}
			row := rows[len(rows)-2].(record)["item"].(record)
			for key, value := range want {
				if row["detail"].(record)[key] != value {
					t.Fatal(row)
				}
			}
		})
	}
}
