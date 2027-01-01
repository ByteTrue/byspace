package main_test

import (
	"runtime"
	"testing"
	"time"
)

func TestMobileAttentionFollowsPresence(t *testing.T) {
	f, addr := codexFixture(t)
	author, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	phone, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	heartbeat := record{"type": "client_heartbeat", "deviceType": "mobile", "appVisible": true, "lastActivityAt": time.Now().UTC().Format(time.RFC3339Nano)}
	send(t, phone, record{"type": "session", "message": heartbeat})
	sub := rpc(t, phone, record{"type": "session.events.set_subscription.request", "events": []string{"agent_attention_required"}, "notifications": true}, "session.events.set_subscription.response")
	id := "21f332ae-77a7-4b22-bd19-780710628aa0"
	req := record{"type": "agent.create.request", "agentId": id, "config": record{"provider": "codex", "cwd": t.TempDir(), "model": "isolated"}, "initialPrompt": "wait for approval", "clientMessageId": "draft", "idempotencyKey": "approve"}
	got := rpc(t, author, req, "agent.create.response")
	if got["error"] != nil {
		t.Fatal(got)
	}
	read := func(reason string, notify bool) {
		t.Helper()
		msg := receive(t, phone)["message"].(record)
		p := msg["payload"].(record)
		if msg["type"] != "agent_attention_required" || p["subscriptionId"] != sub["subscriptionId"] || p["agentId"] != id || p["reason"] != reason || p["shouldNotify"] != notify {
			t.Fatal(msg)
		}
		data := p["notification"].(record)["data"].(record)
		if data["agentId"] != id || data["workspaceId"] != got["agent"].(record)["workspaceId"] || data["serverId"] == "" || data["reason"] != reason {
			t.Fatal(data)
		}
	}
	read("permission", true)
	heartbeat["focusedAgentId"] = id
	send(t, phone, record{"type": "session", "message": heartbeat})
	pending := rpc(t, phone, record{"type": "fetch_agent_request", "agentId": id}, "fetch_agent_response")["agent"].(record)["pendingPermissions"].([]any)
	send(t, author, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": pending[0].(record)["id"], "response": record{"behavior": "deny"}}})
	read("finished", false)
}

func TestMobilePushRevocationAfterRestart(t *testing.T) {
	f, addr := startPrivate(t)
	phone, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	features := info["features"].(record)
	if features["pushTokenRevocation"] != true || features["pushNotificationPreferences"] != true {
		t.Fatal("missing push capabilities")
	}
	token := "ExpoPushToken[isolated-phone]"
	send(t, phone, record{"type": "session", "message": record{"type": "register_push_token", "token": token, "preferences": record{"enabled": false}}})
	rpc(t, phone, record{"type": "ping"}, "pong")
	addr = f.ok("restart")["listen"].(string)
	user, _ := invited(t, addr, f.ok("access", "invite", "--account", "Reader")["token"])
	revoke := record{"type": "push.unregister.request", "token": token}
	if got := rpc(t, user, revoke, "rpc_error"); got["code"] != "permission_denied" {
		t.Fatal(got)
	}
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	rpc(t, owner, revoke, "push.unregister.response")
	rpc(t, user, revoke, "push.unregister.response")

	// Removing the signed-in phone must also remove its subscription.
	device, login := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	send(t, device, record{"type": "session", "message": record{"type": "register_push_token", "token": token}})
	rpc(t, device, record{"type": "ping"}, "pong")
	rpc(t, owner, record{"type": "access.credential.revoke.request", "credentialId": login["currentCredentialId"]}, "access.credential.revoke.response")
	rpc(t, user, revoke, "push.unregister.response")
}

func TestMobileTerminalNeedsInput(t *testing.T) {
	command, args := "/bin/sh", []string{"-c", `printf '\033]7501;state=blocked:kind=permission\007'; read dummy`}
	if runtime.GOOS == "windows" {
		command, args = windowsTerminalProbe(t), []string{"attention"}
	}
	f, addr := startPrivate(t)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	phone, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	w := rpc(t, owner, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": t.TempDir()}}, "workspace.create.response")["workspace"].(record)
	phone.SetReadDeadline(time.Now().Add(30 * time.Second))
	send(t, phone, record{"type": "session", "message": record{"type": "client_heartbeat", "deviceType": "mobile", "appVisible": true, "lastActivityAt": time.Now().UTC().Format(time.RFC3339Nano)}})
	sub := rpc(t, phone, record{"type": "session.events.set_subscription.request", "events": []string{"terminal_attention_required"}, "notifications": true}, "session.events.set_subscription.response")
	owner.SetReadDeadline(time.Now().Add(25 * time.Second))
	created := rpc(t, owner, record{"type": "create_terminal_request", "workspaceId": w["id"], "command": command, "args": args}, "create_terminal_response")
	if created["error"] != nil {
		t.Fatal(created)
	}
	id := created["terminal"].(record)["id"]
	defer rpc(t, owner, record{"type": "kill_terminal_request", "terminalId": id}, "kill_terminal_response")
	phone.SetReadDeadline(time.Now().Add(5 * time.Second))
	msg := receive(t, phone)["message"].(record)
	payload := msg["payload"].(record)
	if msg["type"] != "terminal_attention_required" || payload["terminalId"] != id || payload["workspaceId"] != w["id"] || payload["subscriptionId"] != sub["subscriptionId"] || payload["shouldNotify"] != true || payload["reason"] != "needs_input" {
		t.Fatal(msg)
	}

	send(t, phone, record{"type": "session", "message": record{"type": "client_heartbeat", "deviceType": "mobile", "appVisible": true, "focusedTerminalId": id, "lastActivityAt": time.Now().UTC().Format(time.RFC3339Nano)}})
	list := rpc(t, phone, record{"type": "list_terminals_request", "workspaceId": w["id"]}, "list_terminals_response")
	activity := list["terminals"].([]any)[0].(record)["activity"].(record)
	if activity["attentionReason"] != nil || activity["state"] != "idle" {
		t.Fatal(activity)
	}
}
