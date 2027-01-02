package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestCodexUnavailable(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	found := false
	for _, item := range rpc(t, c, record{"type": "get_providers_snapshot_request"}, "get_providers_snapshot_response")["entries"].([]any) {
		row := item.(record)
		if row["provider"] == "codex" {
			found = true
			if row["status"] != "unavailable" || row["signInCommand"] != "byspace provider login codex" {
				t.Fatal(row)
			}
		}
	}
	if !found {
		t.Fatal("Codex missing from catalog")
	}
}

func TestRetryFailedAgentCreation(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	config := record{"provider": "codex", "cwd": ""}
	set := func(enabled bool) {
		out := rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"codex": record{"enabled": enabled}}}}, "set_daemon_config_response")
		if out["error"] != nil {
			t.Fatal(out)
		}
	}
	set(false)
	req := record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": "retry-provider", "agent": record{"config": config, "initialPrompt": "complete", "clientMessageId": "retry"}}
	first := rpc(t, c, req, "workspace.create.response")["creation"].(record)
	if first["failedStage"] != "agent" || first["errorCode"] != "provider_unavailable" || first["workspaceId"] == nil {
		t.Fatal(first)
	}
	set(true)
	next := rpc(t, c, req, "workspace.create.response")["creation"].(record)
	if next["phase"] != "completed" || next["error"] != nil || next["failedStage"] != nil || next["agentId"] != first["agentId"] || next["workspaceId"] != first["workspaceId"] || next["revision"].(float64) <= first["revision"].(float64) {
		t.Fatal(next)
	}
	final := rpc(t, c, req, "workspace.create.response")["creation"].(record)
	if final["revision"] != next["revision"] || len(f.ok("agent", "logs", first["agentId"].(string))["entries"].([]any)) != 1 || len(f.ok("workspace", "ls")["entries"].([]any)) != 1 {
		t.Fatal("duplicated workspace or prompt", final)
	}
}

func TestCodexStartupReceipt(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	req := record{"type": "agent.create.request", "workspaceId": w["id"], "config": record{"provider": "codex", "cwd": root}, "idempotencyKey": "missing", "initialPrompt": "Hello"}
	got := rpc(t, c, req, "agent.create.response")
	if got["error"] == nil || got["agent"] != nil || got["creation"].(record)["failedStage"] != "agent" {
		t.Fatal(got)
	}
	receipt := rpc(t, c, record{"type": "creation.subscribe.request", "kind": "agent", "idempotencyKey": "missing"}, "creation.subscribe.response")["snapshot"].(record)
	if receipt["error"] != got["error"] || receipt["phase"] != "failed" || receipt["workspaceId"] != w["id"] {
		t.Fatal(receipt)
	}
	req["initialPrompt"] = "Different"
	if conflict := rpc(t, c, req, "agent.create.response"); conflict["error"] != "agent_request_key_conflict" {
		t.Fatal(conflict)
	}
}

func codexFixture(t *testing.T) (*fixture, string) {
	f := isolated(t)
	root := filepath.Dir(f.home)
	path := filepath.Join(root, "codex")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	if b, err := exec.Command("go", "build", "-o", path, "./testdata/codex").CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	f.env = append(f.env, "CODEX_HOME="+filepath.Join(root, "codex-home"))
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	addr := f.ok("start")["listen"].(string)
	t.Cleanup(func() { f.cmd("stop").Run() })
	return f, addr
}
func TestCodexFirstPromptRejected(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	req := record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": "first", "agent": record{"config": record{"provider": "codex", "cwd": ""}, "initialPrompt": "test", "clientMessageId": "draft:1"}}
	created := rpc(t, c, req, "workspace.create.response")
	if created["error"] != nil || created["creation"].(record)["phase"] != "completed" {
		t.Fatal(created)
	}
	agent := created["agent"].(record)
	if agent["title"] != "test" {
		t.Fatal("missing provisional title", agent["title"])
	}
	if agent["status"] != "error" || agent["lastError"] != "Prompt rejected" {
		t.Fatal(agent)
	}
	if second := rpc(t, c, req, "workspace.create.response"); second["agent"].(record)["id"] != agent["id"] {
		t.Fatal(second)
	}
	f.ok("restart")
	rows := f.ok("agent", "logs", agent["id"].(string))["entries"].([]any)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	prompt := rows[0].(record)["item"].(record)
	if prompt["messageId"] != "draft:1" || prompt["author"].(record)["accountId"] != "owner" || rows[1].(record)["item"].(record)["text"] != "[System Error] Prompt rejected" {
		t.Fatal(rows)
	}
}

func TestCodexLostResponseAndSecondDevice(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	second, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	id := "21f332ae-77a7-4b22-bd19-780710628aa0"
	req := record{"type": "agent.create.request", "workspaceId": w["id"], "agentId": id, "config": record{"provider": "codex", "cwd": root, "model": "isolated", "modeId": "read-only"}, "initialPrompt": "wait for approval", "clientMessageId": "draft", "idempotencyKey": "approve", "requestId": "lost"}
	send(t, c, record{"type": "session", "message": req})
	c.Close()
	second.SetReadDeadline(time.Now().Add(30 * time.Second))
	var s record
	for i := 0; i < 150; i++ {
		got := rpc(t, second, record{"type": "creation.subscribe.request", "kind": "agent", "idempotencyKey": "approve"}, "creation.subscribe.response")
		s, _ = got["snapshot"].(record)
		if s["phase"] == "completed" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if s["agentId"] != id || s["phase"] != "completed" {
		t.Fatal(s)
	}
	sub := rpc(t, second, record{"type": "agent.timeline.set_subscription.request", "agentIds": []string{id}}, "agent.timeline.set_subscription.response")
	var pending []any
	for i := 0; i < 100; i++ {
		a := rpc(t, second, record{"type": "fetch_agent_request", "agentId": id}, "fetch_agent_response")["agent"].(record)
		pending = a["pendingPermissions"].([]any)
		if len(pending) > 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatal(pending)
	}
	send(t, second, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": pending[0].(record)["id"], "response": record{"behavior": "deny"}}})
	for {
		msg := receive(t, second)["message"].(record)
		ev := msg["payload"].(record)
		if msg["type"] == "agent_permission_resolved" {
			if ev["requestId"] != pending[0].(record)["id"] {
				t.Fatal(ev)
			}
			continue
		}
		if ev["subscriptionId"] != sub["subscriptionId"] {
			t.Fatal(ev)
		}
		if ev["event"].(record)["type"] == "turn_completed" {
			break
		}
	}
	reconnect, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if out := rpc(t, reconnect, req, "agent.create.response"); out["agent"].(record)["id"] != id {
		t.Fatal(out)
	}
	got := rpc(t, reconnect, record{"type": "fetch_agent_timeline_request", "agentId": id}, "fetch_agent_timeline_response")
	if len(got["entries"].([]any)) != 2 || got["entries"].([]any)[1].(record)["item"].(record)["text"] != "Denied" {
		t.Fatal(got)
	}
	cleared := rpc(t, reconnect, record{"type": "clear_agent_attention", "agentId": id}, "clear_agent_attention_response")
	if cleared["agents"].([]any)[0].(record)["requiresAttention"] != false || f.ok("workspace", "ls")["entries"].([]any)[0].(record)["status"] != "done" {
		t.Fatal(cleared)
	}
	if a := f.ok("agent", "inspect", id)["agent"].(record); a["status"] != "idle" || a["lastUsage"].(record)["outputTokens"] != float64(5) {
		t.Fatal(a)
	}
}

func TestCodexConfiguredModelDefaults(t *testing.T) {
	f, addr := codexFixture(t)
	dir := filepath.Join(filepath.Dir(f.home), "codex-home")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixture-defaults"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	models := map[string]record{}
	for _, entry := range rpc(t, c, record{"type": "get_providers_snapshot_request"}, "get_providers_snapshot_response")["entries"].([]any) {
		if entry.(record)["provider"] == "codex" {
			for _, raw := range entry.(record)["models"].([]any) {
				m := raw.(record)
				models[m["id"].(string)] = m
			}
		}
	}
	chosen := models["chosen"]
	if chosen["isDefault"] != true || chosen["label"] != "GPT QA" || chosen["defaultThinkingOptionId"] != "high" || models["plain"]["isDefault"] == true || models["plain"]["defaultThinkingOptionId"] != nil || models["legacy"]["defaultThinkingOptionId"] != "high" || models["limited"]["defaultThinkingOptionId"] != "low" {
		t.Fatal(models)
	}
	choices := chosen["thinkingOptions"].([]any)
	if len(choices) != 2 || choices[1].(record)["isDefault"] != true {
		t.Fatal(choices)
	}
}

func TestCodexModelChoices(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	var snap record
	for _, entry := range rpc(t, c, record{"type": "get_providers_snapshot_request"}, "get_providers_snapshot_response")["entries"].([]any) {
		if entry.(record)["provider"] == "codex" {
			snap = entry.(record)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(f.home), "codex-home", "started")); err != nil || snap["codexProfile"] != nil {
		t.Fatal("expected installed Codex profile", err, snap)
	}
	if snap["status"] != "ready" || snap["models"] == nil || snap["models"].([]any)[0].(record)["id"] != "isolated" || snap["defaultModeId"] != "auto" {
		t.Fatal(snap)
	}
}

func TestCodexExplicitLogin(t *testing.T) {
	f, addr := codexFixture(t)
	if b, err := f.cmd("provider", "login", "codex").CombinedOutput(); err != nil || string(b) != "isolated login\n" {
		t.Fatalf("login: %q %v", b, err)
	}
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	cfg := record{
		"codex-copy": record{"extends": "codex"},
		"codex-lab":  record{"extends": "codex", "instanceSettings": record{"codexHome": record{"mode": "managed"}}},
		"codex-off":  record{"extends": "codex", "enabled": false},
	}
	for id, item := range cfg {
		item.(record)["label"] = id
	}
	if reply := rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": cfg}}, "set_daemon_config_response"); reply["error"] != nil {
		t.Fatal(reply)
	}
	for id, want := range map[string]string{"codex-copy": "isolated login\n", "codex-lab": "lab login\n"} {
		if b, err := f.cmd("provider", "login", id).CombinedOutput(); err != nil || string(b) != want {
			t.Fatalf("%s: %q %v", id, b, err)
		}
		if providerEntries(t, c)[id]["signInCommand"] != "byspace provider login "+id {
			t.Fatal(id)
		}
	}
	if f.cmd("provider", "login", "codex-off").Run() == nil {
		t.Fatal("disabled instance login")
	}
}

func TestRemoveManagedProfile(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	edit := func(patch record) {
		t.Helper()
		rpc(t, c, record{"type": "set_daemon_config_request", "config": patch}, "set_daemon_config_response")
	}
	source := filepath.Join(filepath.Dir(f.home), "codex-home", "skills")
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "example"), []byte("shared"), 0600); err != nil {
		t.Fatal(err)
	}
	create := func() string {
		t.Helper()
		settings := record{"codexHome": record{"mode": "managed"}, "shareStaticConfig": true}
		edit(record{"providers": record{"codex-lab": record{"extends": "codex", "label": "Lab", "instanceSettings": settings}}})
		f.ok("provider", "models", "codex-lab")
		var dir string
		err := filepath.WalkDir(f.home, func(path string, d os.DirEntry, err error) error {
			if err == nil && d.Name() == "started" && filepath.Base(filepath.Dir(path)) == "codex-lab" {
				dir = filepath.Dir(path)
			}
			return err
		})
		if err != nil || dir == "" {
			t.Fatal("managed folder missing", err)
		}
		if data, err := os.ReadFile(filepath.Join(dir, "skills", "example")); err != nil || string(data) != "shared" {
			t.Fatal("shared skills missing or damaged", err)
		}
		return dir
	}
	first := create()
	if row := providerEntries(t, c)["codex-lab"]; row["managedProfileId"] != nil || row["instanceSettings"].(record)["managedDirPath"] != nil {
		t.Fatal("remote client received host storage details")
	}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"codex-lab": record{"managedProfileId": "11111111-1111-1111-1111-111111111111"}}}}, "rpc_error")
	legacy := filepath.Join(f.home, "providers", "codex-lab")
	if err := os.MkdirAll(legacy, 0700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(legacy, "keep")
	if err := os.WriteFile(other, []byte("untracked"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(first, "private-state"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	edit(record{"providers": record{"codex-lab": record{"instanceSettings": record{}}}})
	edit(record{"removeProviders": []string{"codex-lab"}})
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatal("managed folder survived removal", err)
	}
	if again := create(); again == first {
		t.Fatal("reused retired directory")
	}
	if data, err := os.ReadFile(other); err != nil || string(data) != "untracked" {
		t.Fatal("removed an unowned directory", err)
	}
}

func TestRemoteProfileEndpoint(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	cfg := record{"codex": record{"instanceSettings": record{"baseUrl": "https://example.invalid"}}}
	reply := rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": cfg}}, "rpc_error")
	if reply["code"] != "permission_denied" {
		t.Fatal(reply["code"])
	}
}

func TestProviderDirectoryPush(t *testing.T) {
	f, addr := codexFixture(t)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	sub := rpc(t, owner, record{"type": "session.events.set_subscription.request", "events": []string{"providers_snapshot_update"}}, "session.events.set_subscription.response")
	providerEntries(t, owner)
	cwd := filepath.ToSlash(t.TempDir())
	rpc(t, owner, record{"type": "get_providers_snapshot_request", "cwd": cwd}, "get_providers_snapshot_response")
	for _, step := range []struct {
		settings record
		model    string
	}{
		{record{"codexHome": record{"mode": "managed"}}, "managed-only"},
		{record{}, "isolated"},
	} {
		req := record{"type": "set_daemon_config_request", "requestId": "change", "config": record{"providers": record{"codex": record{"instanceSettings": step.settings}}}}
		send(t, owner, record{"type": "session", "message": req})
		want := map[string]bool{"": true, cwd: true}
		ack := false
		owner.SetReadDeadline(time.Now().Add(5 * time.Second))
		for !ack || len(want) > 0 {
			msg := receive(t, owner)["message"].(record)
			payload := msg["payload"].(record)
			if msg["type"] == "set_daemon_config_response" {
				ack = true
				continue
			}
			path, _ := payload["cwd"].(string)
			if msg["type"] != "providers_snapshot_update" || sub["subscriptionId"] != payload["subscriptionId"] || !want[path] {
				t.Fatal(msg["type"], path)
			}
			for _, r := range payload["entries"].([]any) {
				row := r.(record)
				if row["provider"] != "codex" {
					continue
				}
				models, _ := row["models"].([]any)
				if len(models) != 1 || models[0].(record)["id"] != step.model {
					t.Fatal(row)
				}
				delete(want, path)
			}
		}
	}
}

func TestCodexCatalogRefreshValidity(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if len(providerEntries(t, c)["codex"]["models"].([]any)) == 0 {
		t.Fatal("missing initial models")
	}
	for _, test := range []struct {
		file, status string
		count        int
	}{{"fixture-incomplete", "error", 1}, {"fixture-empty", "ready", 0}} {
		path := filepath.Join(filepath.Dir(f.home), "codex-home", test.file)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		send(t, c, record{"type": "session", "message": record{"type": "refresh_providers_snapshot_request", "requestId": test.file, "providers": []string{"codex"}}})
		for receive(t, c)["message"].(record)["type"] != "refresh_providers_snapshot_response" {
		}
		row := providerEntries(t, c)["codex"]
		models, _ := row["models"].([]any)
		if len(models) != test.count || row["status"] != test.status {
			t.Fatal(test.file, row["status"], len(models))
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCodexInstanceCatalogs(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	patch := func(config record) {
		t.Helper()
		out := rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": config}}, "set_daemon_config_response")
		if out["error"] != nil {
			t.Fatal(out)
		}
	}
	patch(record{
		"codex-lab":    record{"extends": "codex", "label": "Lab", "instanceSettings": record{"codexHome": record{"mode": "managed"}}},
		"codex-broken": record{"extends": "codex", "label": "Offline", "instanceSettings": record{"codexHome": record{"mode": "managed"}}},
	})
	check := func(row record, id, model string) {
		t.Helper()
		rows, _ := row["models"].([]any)
		if len(rows) != 1 || rows[0].(record)["id"] != model || rows[0].(record)["provider"] != id {
			t.Fatalf("%s expected %s, got %v", id, model, row)
		}
	}
	initial := providerEntries(t, c)
	check(initial["codex"], "codex", "isolated")
	if initial["codex-lab"]["models"] != nil {
		t.Fatal("implicit default models on separate instance", initial["codex-lab"])
	}
	check(f.ok("provider", "models", "codex-lab"), "codex-lab", "lab-only")
	check(f.ok("provider", "models", "codex"), "codex", "isolated")
	send(t, c, record{"type": "session", "message": record{"type": "refresh_providers_snapshot_request", "requestId": "list", "providers": []string{"codex-lab", "codex-broken"}}})
	for {
		msg := receive(t, c)["message"].(record)
		if msg["type"] == "refresh_providers_snapshot_response" {
			break
		}
		if msg["type"] != "providers_snapshot_update" {
			t.Fatal(msg)
		}
	}
	entries := providerEntries(t, c)
	check(entries["codex"], "codex", "isolated")
	check(entries["codex-lab"], "codex-lab", "lab-only")
	if bad := entries["codex-broken"]; bad["models"] != nil || bad["status"] != "error" {
		t.Fatal(bad)
	}
	patch(record{"codex": record{"instanceSettings": record{"codexHome": record{"mode": "managed"}}}})
	check(f.ok("provider", "models", "codex"), "codex", "managed-only")
	patch(record{"codex": record{"instanceSettings": record{}}})
	check(f.ok("provider", "models", "codex"), "codex", "isolated")
	for id, key := range map[string]string{"codex": "codexHome", "codex-lab": "codexHome", "claude": "configDir"} {
		row := providerEntries(t, c)[id]
		s, ok := row["instanceSettings"].(record)
		if !ok || s["fields"].([]any)[0].(record)["key"] != key {
			t.Fatal("missing directory field", row)
		}
		values := s["values"].(record)
		if id == "codex-lab" && values[key].(record)["mode"] != "managed" || id != "codex-lab" && values[key] != nil {
			t.Fatal(row)
		}
	}
	patch(record{"codex": record{"enabled": false}})
	check(f.ok("provider", "models", "codex-lab"), "codex-lab", "lab-only")
	if row := providerEntries(t, c)["codex"]; row["models"] != nil {
		t.Fatal(row)
	}
}

func TestCodexFailedFollowUpReceipt(t *testing.T) {
	f, addr := codexFixture(t)
	c, server := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if server["features"].(record)["canonicalSubmittedPrompts"] != true {
		t.Error("composer cannot track the submitted prompt")
	}
	root := t.TempDir()
	agent := rpc(t, c, record{"type": "agent.create.request", "config": record{"provider": "codex", "cwd": root}, "idempotencyKey": "follow"}, "agent.create.response")["agent"].(record)
	req := record{"type": "send_agent_message_request", "agentId": agent["id"], "text": "reject", "messageId": "send-key"}
	for attempt := 0; attempt < 2; attempt++ {
		result := rpc(t, c, req, "send_agent_message_response")
		if result["accepted"] != false || result["error"] != "Prompt rejected" {
			t.Fatal(attempt, result)
		}
	}
	rows := f.ok("agent", "logs", agent["id"].(string))["entries"].([]any)
	if len(rows) != 2 {
		t.Fatal("duplicate prompt")
	}
	prompt := rows[0].(record)["item"].(record)
	if prompt["clientMessageId"] != "send-key" || prompt["text"] != "reject" || rows[1].(record)["item"].(record)["text"] != "[System Error] Prompt rejected" {
		t.Fatal(rows)
	}
}

func TestCodexConcurrentCreationReplay(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	req := record{"type": "agent.create.request", "idempotencyKey": "retry", "config": record{"provider": "codex", "cwd": t.TempDir()}, "initialPrompt": "rejected"}
	for _, id := range []string{"once", "retry"} {
		req["requestId"] = id
		send(t, c, record{"type": "session", "message": req})
	}
	c.SetReadDeadline(time.Now().Add(15 * time.Second))
	ids := map[any]bool{}
	agents := map[any]bool{}
	for i := 0; i < 2; i++ {
		p := receive(t, c)["message"].(record)["payload"].(record)
		if p["agent"] == nil || p["creation"].(record)["phase"] != "completed" {
			t.Fatal(p)
		}
		ids[p["requestId"]] = true
		agents[p["agent"].(record)["id"]] = true
	}
	if !ids["once"] || !ids["retry"] || len(agents) != 1 {
		t.Fatal(ids, agents)
	}
}

func TestCodexMultiQuestion(t *testing.T) {
	f, c, _, id := conversation(t, "ask multiple")
	if out := f.ok("wait", id, "--timeout", "4s"); out["status"] != "permission" {
		t.Fatal(out)
	}
	answers := record{"Color": "Purple", "Favorites?": "Green, Blue", "Another?": "Purple"}
	send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": "permission-question1", "response": record{"behavior": "allow", "updatedInput": record{"answers": answers}}}})
	if ack := receive(t, c)["message"].(record); ack["type"] != "agent_permission_resolved" {
		t.Fatal(ack)
	}
	if out := f.ok("wait", id, "--timeout", "4s"); out["status"] != "idle" {
		t.Fatal(out)
	}
}

func TestCodexQuestionAndToolProgress(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	observer, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	id := "28e5f9b4-d964-4c6d-859d-ffc246155db8"
	rpc(t, observer, record{"type": "agent.timeline.set_subscription.request", "agentIds": []string{id}}, "agent.timeline.set_subscription.response")
	rpc(t, c, record{"type": "agent.create.request", "agentId": id, "config": record{"provider": "codex", "cwd": t.TempDir()}, "initialPrompt": "ask"}, "agent.create.response")
	observer.SetReadDeadline(time.Now().Add(10 * time.Second))
	var steps []string
	var questionSteps []string
	for {
		ev := receive(t, observer)["message"].(record)["payload"].(record)["event"].(record)
		switch ev["type"] {
		case "timeline":
			item := ev["item"].(record)
			if item["type"] == "tool_call" {
				if item["name"] == "request_user_input" {
					questionSteps = append(questionSteps, item["status"].(string))
					if item["callId"] != "question1" || item["status"] == "completed" && item["detail"].(record)["text"] != "Color: Favorite color?\n\nAnswers:\n\nq: Green" {
						t.Fatal(item)
					}
					continue
				}
				steps = append(steps, item["status"].(string))
			}
		case "permission_requested":
			request := ev["request"].(record)
			if request["kind"] != "question" || request["id"] != "permission-question1" {
				t.Fatal(request)
			}
			for _, key := range []string{"input", "metadata"} {
				question := request[key].(record)["questions"].([]any)[0].(record)
				if options, ok := question["options"].([]any); !ok || len(options) != 0 {
					t.Fatalf("question form needs an empty options array: %v", question)
				}
			}
			send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": request["id"], "response": record{"behavior": "allow", "updatedInput": record{"answers": record{"Color": "Green"}}}}})
			ack := receive(t, c)["message"].(record)
			if ack["type"] != "agent_permission_resolved" {
				t.Fatal(ack)
			}
		case "turn_completed":
			if len(questionSteps) != 2 || questionSteps[0] != "running" || questionSteps[1] != "completed" {
				t.Fatal(questionSteps)
			}
			if len(steps) != 2 || steps[0] != "running" || steps[1] != "completed" {
				t.Fatal(steps)
			}
			return
		case "turn_failed":
			t.Fatal(ev)
		}
	}
}
