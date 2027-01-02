package main_test

import (
	"bufio"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestHostRegistration(t *testing.T) {
	a, addr := startPrivate(t)
	b, target := startPrivate(t)
	self := a.ok("host", "identity")
	remote := b.ok("host", "identity")
	a.fails("self_host", "host", "add", "direct", addr, self["serverId"].(string), self["publicKey"].(string))
	h := a.ok("host", "add", "direct", target, remote["serverId"].(string), remote["publicKey"].(string))
	id := h["registrationId"].(string)
	a.fails("duplicate_host", "host", "add", "direct", target, remote["serverId"].(string), remote["publicKey"].(string))
	a.fails("server_id_mismatch", "host", "update", id, "direct", target, remote["serverId"].(string), self["publicKey"].(string))
	a.ok("host", "disable", id)
	a.ok("restart")
	c, _ := invited(t, a.ok("status")["listen"].(string), a.ok("access", "invite", "--add-device", "owner")["token"])
	directory := rpc(t, c, record{"type": "hosts.list.request"}, "hosts.list.response")["directory"].(record)
	data, _ := json.Marshal(directory)
	if strings.Contains(string(data), "Key") || directory["hosts"].([]any)[0].(record)["status"] != "disabled" || len(b.ok("host", "ls")["hosts"].([]any)) != 0 {
		t.Fatal("invalid host directory")
	}
	a.ok("host", "rm", id)
}

func TestHostDelegate(t *testing.T) {
	a, c, approval, parent := conversation(t, "complete")
	waitAgentTool(t, c, parent, "idle")
	b, target := codexFixture(t)
	remote, _ := invited(t, target, b.ok("access", "invite", "--add-device", "owner")["token"])
	ws := rpc(t, remote, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}}, "workspace.create.response")["workspace"].(record)
	identity := b.ok("host", "identity")
	server := identity["serverId"].(string)
	h := a.ok("host", "add", "direct", target, server, identity["publicKey"].(string))
	b.ok("host", "allow", h["origin"].(string), h["linkPublicKey"].(string), ws["id"].(string), "owner")
	nested := toolPrompt("list_hosts", record{})
	create := toolPrompt("create_agent", record{"serverId": server, "workspaceId": ws["id"], "provider": "codex/isolated", "initialPrompt": nested, "subscribe": false})
	a.ok("agent", "send", parent, create, "--no-wait")
	answerTool(t, approval, parent, "allow")
	out := settledToolResult(t, c, parent)
	if out["serverId"] != server || out["workspaceId"] != ws["id"] || out["subscribed"] != false {
		t.Fatal(out)
	}
	child := out["agentId"].(string)
	done := waitAgentTool(t, remote, child, "idle")
	if !strings.Contains(done["lastMessage"].(string), "Tool not allowed") {
		t.Fatal("second hop not rejected")
	}
	if len(a.ok("agent", "ls")["entries"].([]any)) != 1 {
		t.Fatal("local fallback")
	}
	t.Log("direct: approved session on target only, nested tool declined")

	relay := exec.Command(binary, "relay", "--listen", "127.0.0.1:0")
	relay.Env = b.env
	stdout, err := relay.StdoutPipe()
	if err != nil || relay.Start() != nil {
		t.Fatal("relay failed")
	}
	defer func() { relay.Process.Kill(); relay.Wait() }()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	addr := strings.TrimPrefix(strings.TrimSpace(line), "Ready on http://")
	rpc(t, remote, record{"type": "daemon.relay.set.request", "enabled": true, "endpoint": "ws://" + addr + "/ws"}, "daemon.relay.set.response")
	for i := 0; ; i++ {
		if rpc(t, remote, record{"type": "daemon.get_status.request"}, "daemon.get_status.response")["relay"].(record)["state"] == "connected" {
			break
		}
		if i > 80 {
			t.Fatal("relay timeout")
		}
		time.Sleep(50 * time.Millisecond)
	}
	a.ok("host", "update", h["registrationId"].(string), "relay", addr, server, identity["publicKey"].(string))
	follow := toolPrompt("send_agent_prompt", record{"serverId": server, "agentId": child, "prompt": "complete"})
	a.ok("agent", "send", parent, follow, "--no-wait")
	answerTool(t, approval, parent, "allow")
	sent := settledToolResult(t, c, parent)
	if sent["serverId"] != server || sent["messageId"] == nil {
		t.Fatal("missing remote receipt")
	}
	waitAgentTool(t, remote, child, "idle")
	t.Log("relay: approved follow-up receipt bound to original host")
	b.ok("host", "revoke", h["origin"].(string))
	a.ok("agent", "send", parent, follow, "--no-wait")
	answerTool(t, approval, parent, "allow")
	if !strings.Contains(waitAgentTool(t, c, parent, "idle")["lastMessage"].(string), "permission_denied") {
		t.Fatal("revoked host accepted")
	}
	t.Log("relay: revoked grant denied on next request")
	b.ok("host", "allow", h["origin"].(string), h["linkPublicKey"].(string), ws["id"].(string), "owner")
	delayed := toolPrompt("create_agent", record{"serverId": server, "workspaceId": ws["id"], "provider": "codex/isolated", "initialPrompt": "delayed", "subscribe": false})
	a.ok("agent", "send", parent, delayed, "--no-wait")
	answerTool(t, approval, parent, "allow")
	for i := 0; len(b.ok("agent", "ls")["entries"].([]any)) != 2; i++ {
		if i > 100 {
			t.Fatal("second session not registered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	rpc(t, remote, record{"type": "daemon.relay.set.request", "enabled": false}, "daemon.relay.set.response")
	if !strings.Contains(waitAgentTool(t, c, parent, "idle")["lastMessage"].(string), "outcome_unknown") {
		t.Fatal("lost mutation not marked unknown")
	}
	receipts := a.ok("host", "receipts", h["registrationId"].(string))["receipts"].([]any)
	latest := receipts[0].(record)
	if latest["serverId"] != server || latest["outcome"] != "outcome_unknown" {
		t.Fatal("unknown receipt not persisted")
	}
	a.ok("host", "update", h["registrationId"].(string), "direct", target, server, identity["publicKey"].(string))
	check := toolPrompt("get_agent_status", record{"serverId": server, "agentId": latest["agentId"]})
	a.ok("agent", "send", parent, check, "--no-wait")
	answerTool(t, approval, parent, "allow")
	if settledToolResult(t, c, parent)["agentId"] != latest["agentId"] || len(b.ok("agent", "ls")["entries"].([]any)) != 2 {
		t.Fatal("lost request replayed or not inspectable")
	}
	t.Log("relay interrupted after commit: CLI unknown receipt reconciled by direct status with no repeated create")
}

func TestHostRecovery(t *testing.T) {
	a, c, approval, parent := conversation(t, "complete")
	waitAgentTool(t, c, parent, "idle")
	b, target := codexFixture(t)
	remote, _ := invited(t, target, b.ok("access", "invite", "--add-device", "owner")["token"])
	ws := rpc(t, remote, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}}, "workspace.create.response")["workspace"].(record)
	identity := b.ok("host", "identity")
	server := identity["serverId"].(string)
	h := a.ok("host", "add", "direct", target, server, identity["publicKey"].(string))
	b.ok("host", "allow", h["origin"].(string), h["linkPublicKey"].(string), ws["id"].(string), "owner")
	b.ok("daemon", "config", "set", "agents.providers.codex.byspaceTools.disabledTools", `["subscribe_agent"]`)
	b.ok("reload")
	call := func(name string, args record) record {
		a.ok("agent", "send", parent, toolPrompt(name, args), "--no-wait")
		answerTool(t, approval, parent, "allow")
		return settledToolResult(t, c, parent)
	}
	out := call("create_agent", record{"serverId": server, "workspaceId": ws["id"], "provider": "codex/isolated", "initialPrompt": "wait for approval", "subscribe": true})
	if out["created"] != true || out["subscribed"] != false || out["subscriptionError"] == nil {
		t.Fatal(out)
	}
	child := out["agentId"].(string)
	waitAgentTool(t, remote, child, "permission")
	t.Log("target committed, subscription separately declined")
	q := record{"serverId": server, "agentId": child}
	if call("get_agent_status", q)["status"] != "permission" {
		t.Fatal("creation not inspectable")
	}
	b.ok("daemon", "config", "set", "agents.providers.codex.byspaceTools.disabledTools", `[]`)
	b.ok("reload")
	if call("subscribe_agent", q)["subscribed"] != true {
		t.Fatal("could not subscribe")
	}
	checkParent := func(want float64) {
		t.Helper()
		s := rpc(t, c, record{"type": "fetch_agent_request", "agentId": parent}, "fetch_agent_response")["agent"].(record)
		if s["waitingOn"] != want || s["localWaitingOn"] != float64(0) || s["status"] != "idle" || want > 0 && s["attentionReason"] == "finished" {
			t.Fatalf("remote dependency: total=%v local=%v status=%v attention=%v", s["waitingOn"], s["localWaitingOn"], s["status"], s["attentionReason"])
		}
	}
	checkParent(1)
	message(t, c, parent, "background", "background", "queue")
	var work record
	for i := 0; i < 200; i++ {
		items := rpc(t, c, record{"type": "agent.background_work.list.request", "agentId": parent}, "agent.background_work.list.response")["items"].([]any)
		if len(items) > 0 {
			work = items[0].(record)
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	state := rpc(t, c, record{"type": "fetch_agent_request", "agentId": parent}, "fetch_agent_response")["agent"].(record)
	if work == nil || state["waitingOn"] != float64(2) || state["localWaitingOn"] != float64(1) {
		t.Fatal("background plus remote", state["waitingOn"], state["localWaitingOn"])
	}
	if r := rpc(t, c, record{"type": "agent.background_work.stop.request", "agentId": parent, "itemId": work["id"], "stopToken": work["stopToken"]}, "agent.background_work.stop.response"); r["error"] != nil {
		t.Fatal(r)
	}
	checkParent(1)
	a.ok("host", "disable", h["registrationId"].(string))
	a.ok("restart")
	c, _ = invited(t, a.ok("status")["listen"].(string), a.ok("access", "invite", "--add-device", "owner")["token"])
	checkParent(1)
	answerTool(t, remote, child, "deny")
	waitAgentTool(t, remote, child, "idle")
	a.ok("host", "enable", h["registrationId"].(string))
	count := func() int {
		n := 0
		for _, v := range a.ok("agent", "logs", parent)["entries"].([]any) {
			item := v.(record)["item"].(record)
			if item["type"] == "notification" && strings.Contains(item["message"].(string), server) && strings.Contains(item["message"].(string), child) && strings.Contains(item["message"].(string), "idle") {
				n++
			}
		}
		return n
	}
	for i := 0; count() == 0 && i < 70; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if count() != 1 || len(b.ok("agent", "ls")["entries"].([]any)) != 1 {
		t.Fatal("recovery failed")
	}
	checkParent(0)
	a.ok("restart")
	time.Sleep(2300 * time.Millisecond)
	if count() != 1 {
		t.Fatal("duplicate notification")
	}
	t.Log("restart and re-enable recovered one completion without repeating creation")
}

func TestHostApproval(t *testing.T) {
	a, c, approval, parent := conversation(t, "complete")
	waitAgentTool(t, c, parent, "idle")
	b, target := codexFixture(t)
	remote, _ := invited(t, target, b.ok("access", "invite", "--add-device", "owner")["token"])
	ws := rpc(t, remote, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}}, "workspace.create.response")["workspace"].(record)
	identity := b.ok("host", "identity")
	server, key := identity["serverId"].(string), identity["publicKey"].(string)
	h := a.ok("host", "add", "direct", target, server, key)
	if rpc(t, c, record{"type": "hosts.local.request", "hostArgs": []string{"rm", h["registrationId"].(string)}}, "rpc_error")["code"] != "permission_denied" {
		t.Fatal("non-private mutation")
	}
	invite := rpc(t, remote, record{"type": "access.invitation.create.request", "targetKind": "new_account", "targetLabel": "Readonly", "targetPermissions": []string{"daemon.read", "workspace.read"}}, "access.invitation.create.response")
	_, viewer := invited(t, target, invite["token"])
	b.ok("host", "allow", h["origin"].(string), h["linkPublicKey"].(string), ws["id"].(string), viewer["currentAccount"].(record)["id"].(string))
	create := toolPrompt("create_agent", record{"serverId": server, "workspaceId": ws["id"], "provider": "codex/isolated", "initialPrompt": "complete"})
	a.ok("agent", "send", parent, create, "--no-wait")
	answerTool(t, approval, parent, "allow")
	if !strings.Contains(waitAgentTool(t, c, parent, "idle")["lastMessage"].(string), "permission_denied") {
		t.Fatal("read-only link allowed create")
	}
	t.Log("owner approval cannot exceed target account ceiling")
	a.ok("agent", "send", parent, create, "--no-wait")
	waitAgentTool(t, c, parent, "permission")
	b.ok("host", "revoke", h["origin"].(string))
	next := a.ok("host", "replace", h["registrationId"].(string), "direct", target, server, key)
	b.ok("host", "allow", next["origin"].(string), next["linkPublicKey"].(string), ws["id"].(string), "owner")
	answerTool(t, approval, parent, "allow")
	if !strings.Contains(waitAgentTool(t, c, parent, "idle")["lastMessage"].(string), "Destination changed") || len(b.ok("agent", "ls")["entries"].([]any)) != 0 {
		t.Fatal("stale approval transferred to replacement link")
	}
	t.Log("re-pair while approval was pending invalidated prior approval")
}
