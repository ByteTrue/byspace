package main_test

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type record = map[string]any

func startPrivate(t *testing.T) (*fixture, string) {
	t.Helper()
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	addr := f.ok("start")["listen"].(string)
	t.Cleanup(func() { f.cmd("stop").Run() })
	return f, addr
}

func TestPrivateOwnerIssuesSingleUseInvite(t *testing.T) {
	f, _ := startPrivate(t)
	other, _ := startPrivate(t)
	got := f.ok("access", "status")
	if got["mode"] != "protected" || got["relayRequiresAuth"] != true || got["account"].(record)["id"] != "owner" {
		t.Fatal(got)
	}
	f.fails("AUTH_REQUIRED", "access", "disable")
	f.fails("INVALID_OPTIONS", "access", "invite", "--account", "Alex", "--expires", "31d")
	inv := f.ok("access", "invite", "--account", "Alex", "--expires", "2h")
	id := inv["invitationId"].(string)
	token := inv["token"].(string)
	if !strings.HasPrefix(id, "inv_") || len(token) < 32 {
		t.Fatal("invalid invitation")
	}
	f.ok("restart")
	list := f.ok("access", "ls")
	data, _ := json.Marshal(list)
	if !strings.Contains(string(data), id) || strings.Contains(string(data), token) {
		t.Fatal("missing pending invitation or token leaked")
	}
	if fmt.Sprint(other.ok("access", "ls")["invitations"]) != "[]" {
		t.Fatal("different home shared invitation")
	}
	if f.ok("access", "revoke", id)["revoked"] != true || fmt.Sprint(f.ok("access", "ls")["invitations"]) != "[]" {
		t.Fatal("invite was not cancelled")
	}
	f.fails("NOT_FOUND", "access", "revoke", id)
}

func socket(t *testing.T, addr, password string) *websocket.Conn {
	t.Helper()
	h := http.Header{"Origin": []string{"http://" + addr}}
	if password != "" {
		h.Set("Authorization", "Bearer "+password)
	}
	c, _, err := (&websocket.Dialer{HandshakeTimeout: 3 * time.Second}).Dial("ws://"+addr+"/ws", h)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(8 * time.Second))
	t.Cleanup(func() { c.Close() })
	return c
}

func receive(t *testing.T, c *websocket.Conn) record {
	t.Helper()
	var msg record
	if err := c.ReadJSON(&msg); err != nil {
		t.Fatal(err)
	}
	return msg
}

func send(t *testing.T, c *websocket.Conn, data record) {
	t.Helper()
	if err := c.WriteJSON(data); err != nil {
		t.Fatal(err)
	}
}

func hello() record {
	return record{"type": "hello", "protocolVersion": 1, "clientType": "browser", "clientId": "same-id", "capabilities": record{"evolvable_hello_rejection": true, "device_auth": true, "keeps_host_password": true}}
}

func sendProof(t *testing.T, c *websocket.Conn, h record, key ed25519.PrivateKey, wrong bool) record {
	t.Helper()
	h["device"] = record{"alg": "ed25519", "publicKeyB64": base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)), "label": "isolated"}
	send(t, c, h)
	challenge := receive(t, c)
	if challenge["type"] != "hello.challenge" {
		t.Fatalf("expected challenge, got %v", challenge["type"])
	}
	if nonce, err := base64.StdEncoding.DecodeString(challenge["nonce"].(string)); err != nil || len(nonce) != 32 {
		t.Fatal("expected a 32-byte challenge")
	}
	msg := fmt.Sprintf("paseo-device-auth/1\x00%s\x00%s\x00%s", challenge["serverId"], challenge["daemonPublicKeyB64"], challenge["nonce"])
	if wrong {
		msg += "wrong"
	}
	send(t, c, record{"type": "hello.proof", "alg": "ed25519", "signatureB64": base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(msg)))})
	return receive(t, c)
}

func info(t *testing.T, msg record) record {
	t.Helper()
	if msg["type"] != "session" || msg["message"].(record)["type"] != "status" {
		t.Fatalf("expected status, got %v %v", msg["type"], msg["reason"])
	}
	payload := msg["message"].(record)["payload"].(record)
	if payload["status"] != "server_info" {
		t.Fatalf("unexpected %v", payload["status"])
	}
	return payload
}

func TestDeviceInviteRecoveryAndRevocation(t *testing.T) {
	f, addr := startPrivate(t)
	_, key, _ := ed25519.GenerateKey(nil)
	h := hello()
	h["invite"] = f.ok("access", "invite", "--account", "Teammate")["token"]
	if msg := sendProof(t, socket(t, addr, ""), h, key, true); msg["reason"] != "invalid_credential" {
		t.Fatal(msg["reason"])
	}
	login := socket(t, addr, "")
	first := info(t, sendProof(t, login, h, key, false))
	id := first["currentCredentialId"].(string)
	if first["currentAccount"].(record)["label"] != "Teammate" || strings.Contains(fmt.Sprint(first["permissions"]), "access.manage") {
		t.Fatal("incorrect permissions")
	}
	send(t, login, record{"type": "ping"})
	if receive(t, login)["type"] != "pong" {
		t.Fatal("duplicate initial frame or missing pong")
	}
	if msg := sendProof(t, socket(t, addr, ""), h, key, false); msg["reason"] != "invite_used" {
		t.Fatal(msg["reason"])
	}
	addr = f.ok("restart")["listen"].(string)
	one, two := socket(t, addr, ""), socket(t, addr, "")
	for _, conn := range []*websocket.Conn{one, two} {
		again := info(t, sendProof(t, conn, hello(), key, false))
		if again["currentCredentialId"] != id || again["serverId"] != first["serverId"] {
			t.Fatal("lost device binding")
		}
	}
	if !strings.Contains(fmt.Sprint(f.ok("access", "ls")), id) {
		t.Fatal("saved sign-in missing")
	}
	f.ok("access", "revoke", id)
	for _, c := range []*websocket.Conn{one, two} {
		if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, 4401) {
			t.Fatal(err)
		}
	}
	if msg := sendProof(t, socket(t, addr, ""), hello(), key, false); msg["reason"] != "auth_required" {
		t.Fatal(msg["reason"])
	}
}

func rpc(t *testing.T, c *websocket.Conn, req record, kind string) record {
	t.Helper()
	req["requestId"] = "call"
	send(t, c, record{"type": "session", "message": req})
	msg := receive(t, c)["message"].(record)
	if msg["type"] != kind {
		t.Fatalf("%s expected %s got %v", req["type"], kind, msg["type"])
	}
	return msg["payload"].(record)
}

func invited(t *testing.T, addr string, token any) (*websocket.Conn, record) {
	t.Helper()
	_, key, _ := ed25519.GenerateKey(nil)
	c := socket(t, addr, "")
	h := hello()
	h["invite"] = token
	return c, info(t, sendProof(t, c, h, key, false))
}

func TestAccessObservationsAndPermissions(t *testing.T) {
	f, addr := startPrivate(t)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	create := record{"type": "access.invitation.create.request", "targetKind": "new_account", "targetLabel": "Teammate", "targetPermissions": []string{"daemon.read", "workspace.read"}}
	invite := rpc(t, owner, create, "access.invitation.create.response")
	user, info := invited(t, addr, invite["token"])
	id := info["currentAccount"].(record)["id"].(string)
	another, _ := invited(t, addr, f.ok("access", "invite", "--add-device", id)["token"])
	if rpc(t, user, create, "rpc_error")["code"] != "permission_denied" {
		t.Fatal("guest can grant")
	}
	list := rpc(t, user, record{"type": "access.accounts.list.request", "observe": true}, "access.accounts.list.response")
	sub := list["subscriptionId"].(string)
	check := func(snapshot record) {
		t.Helper()
		if snapshot["invitations"] != nil {
			t.Fatal("invitations leaked")
		}
		entries := snapshot["accounts"].([]any)
		if len(entries) != 2 || entries[0].(record)["credentials"] != nil || entries[0].(record)["permissions"] != nil || len(entries[1].(record)["credentials"].([]any)) != 2 {
			t.Fatal("incorrect device redaction")
		}
	}
	check(list)
	rpc(t, another, record{"type": "subscription.release.request", "subscriptionId": sub}, "subscription.release.response")
	patch := record{"type": "access.account.update.request", "accountId": id, "permissions": []string{"workspace.read"}}
	rpc(t, owner, patch, "access.account.update.response")
	event := receive(t, user)["message"].(record)
	if event["type"] != "access.accounts.changed" || event["payload"].(record)["subscriptionId"] != sub {
		t.Fatal("wrong subscription")
	}
	check(event["payload"].(record))
	send(t, another, record{"type": "ping"})
	if receive(t, another)["type"] != "pong" {
		t.Fatal("event leaked across physical connections")
	}
	if fmt.Sprint(rpc(t, user, record{"type": "access.status.get.request"}, "access.status.get.response")["currentAccount"].(record)["permissions"]) != "[workspace.read]" {
		t.Fatal("stale grants")
	}
	rpc(t, user, record{"type": "subscription.release.request", "subscriptionId": sub}, "subscription.release.response")
	rpc(t, user, record{"type": "access.credential.revoke.request", "credentialId": info["currentCredentialId"]}, "access.credential.revoke.response")
	if _, _, err := user.ReadMessage(); !websocket.IsCloseError(err, 4401) {
		t.Fatal(err)
	}
	f.ok("access", "revoke", id)
	if _, _, err := another.ReadMessage(); !websocket.IsCloseError(err, 4401) {
		t.Fatal(err)
	}
}

func passwordCLI(t *testing.T, f *fixture, pw string) {
	t.Helper()
	cmd := f.cmd("daemon", "set-password", "--stdin")
	cmd.Stdin = strings.NewReader(pw + "\n")
	out, err := cmd.CombinedOutput()
	if err != nil || strings.Contains(string(out), pw) {
		t.Fatal("password was rejected or leaked", err)
	}
}

func TestPasswordAdmission(t *testing.T) {
	f, addr := startPrivate(t)
	pw := rand.Text()
	passwordCLI(t, f, pw)
	for _, test := range []struct {
		name, password, upgrade, reason string
		keeps, stored                   bool
	}{
		{"missing", "", "", "password_required", false, false},
		{"incorrect", "incorrect", "", "incorrect_password", false, false},
		{"legacy enrollment", pw, pw, "", false, true},
		{"current saves password", pw, pw, "", true, false},
		{"header only", "", pw, "", false, false},
		{"header wins", "wrong", pw, "", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, key, _ := ed25519.GenerateKey(nil)
			h := hello()
			h["capabilities"].(record)["keeps_host_password"] = test.keeps
			if test.password != "" {
				h["auth"] = record{"kind": "password", "password": test.password}
			}
			msg := sendProof(t, socket(t, addr, test.upgrade), h, key, false)
			if test.reason != "" {
				if msg["reason"] != test.reason || fmt.Sprint(msg["accepts"]) != "[password]" {
					t.Fatalf("rejection mismatch: %v", msg["reason"])
				}
				return
			}
			login := info(t, msg)
			if login["passwordConfigured"] != true || (login["currentCredentialId"] != nil) != test.stored {
				t.Fatal("unexpected sign-in binding")
			}
		})
	}
	_, key, _ := ed25519.GenerateKey(nil)
	h := hello()
	h["auth"] = record{"kind": "password", "password": "wrong"}
	h["invite"] = f.ok("access", "invite", "--account", "Guest")["token"]
	payload := info(t, sendProof(t, socket(t, addr, ""), h, key, false))
	if payload["currentAccount"].(record)["label"] != "Guest" {
		t.Fatal("invite lost priority")
	}
	direct := socket(t, addr, pw)
	h = hello()
	send(t, direct, h)
	info(t, receive(t, direct))
	f.ok("daemon", "set-password", "--remove")
	if _, _, err := direct.ReadMessage(); !websocket.IsCloseError(err, 4401) {
		t.Fatal(err)
	}
	if info(t, sendProof(t, socket(t, addr, ""), hello(), key, false))["currentCredentialId"] != payload["currentCredentialId"] {
		t.Fatal("password removal removed a device login")
	}
}

func TestAccessConfigurationAndConnectedDevices(t *testing.T) {
	f, addr := startPrivate(t)
	secret := rand.Text()
	f.ok("daemon", "config", "set", "daemon.mcp.enabled", "false")
	f.ok("daemon", "config", "set", "daemon.hostnames", `["test.invalid"]`)
	f.ok("daemon", "config", "set", "daemon.environment", `{"hidden":"`+secret+`"}`)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	_, key, _ := ed25519.GenerateKey(nil)
	h := hello()
	h["invite"] = f.ok("access", "invite", "--add-device", "owner")["token"]
	h["sessionPermissions"] = []string{"workspace.read"}
	narrow := socket(t, addr, "")
	limited := info(t, sendProof(t, narrow, h, key, false))
	if fmt.Sprint(limited["permissions"]) != "[workspace.read]" {
		t.Fatal("ceiling expanded grants")
	}
	query := record{"type": "get_daemon_config_request"}
	conf := rpc(t, owner, query, "get_daemon_config_response")["config"].(record)
	if strings.Contains(fmt.Sprint(conf), secret) || conf["mcp"].(record)["enabled"] != false || fmt.Sprint(conf["hostnames"]) != "[test.invalid]" {
		t.Fatal("settings inaccurate or sensitive data leaked")
	}
	if rpc(t, narrow, query, "rpc_error")["code"] != "permission_denied" {
		t.Fatal("no config read grant")
	}
	query = record{"type": "daemon.clients.list.request", "observe": true}
	if rpc(t, narrow, query, "rpc_error")["code"] != "permission_denied" {
		t.Fatal("no access management grant")
	}
	sessions := rpc(t, owner, query, "daemon.clients.list.response")
	if sessions["sessions"].([]any)[0].(record)["authMethod"] != "device_key" {
		t.Fatal("wrong device auth method")
	}
	if len(sessions["sessions"].([]any)) != 2 {
		t.Fatal("expected two physical connections")
	}
	f.ok("access", "revoke", limited["currentCredentialId"].(string))
	update := receive(t, owner)["message"].(record)
	if update["type"] != "daemon.clients.changed" || len(update["payload"].(record)["sessions"].([]any)) != 1 {
		t.Fatal("revoked session still visible")
	}
}

func TestAccessHTTPAndOrigins(t *testing.T) {
	f, addr := startPrivate(t)
	pw := rand.Text()
	passwordCLI(t, f, pw)
	client := http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
	for _, tc := range []struct {
		method, origin, host, secret string
		code                         int
	}{
		{"GET", "", "", "", 401}, {"GET", "", "", "wrong", 401}, {"GET", "", "", pw, 200},
		{"OPTIONS", "http://" + addr, "", "", 204}, {"GET", "https://invalid.test", "", pw, 403}, {"GET", "", "invalid.test", pw, 403},
	} {
		req, _ := http.NewRequest(tc.method, "http://"+addr+"/api/status", nil)
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.host != "" {
			req.Host = tc.host
		}
		if tc.secret != "" {
			req.Header.Set("Authorization", "Bearer "+tc.secret)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != tc.code {
			t.Fatalf("%s status %d, want %d", tc.method, resp.StatusCode, tc.code)
		}
		if tc.code == 200 {
			var payload record
			if json.NewDecoder(resp.Body).Decode(&payload) != nil || payload["serverId"] != f.ok("status")["serverId"] || payload["passwordConfigured"] != true {
				t.Fatal("wrong status")
			}
		}
		resp.Body.Close()
	}
	_, response, err := (&websocket.Dialer{HandshakeTimeout: 2 * time.Second}).Dial("ws://"+addr+"/ws", http.Header{"Origin": {"https://invalid.test"}})
	if err == nil || response == nil || response.StatusCode != 403 {
		t.Fatal("invalid WebSocket origin accepted")
	}
	response.Body.Close()
}

func TestPasswordChangeRPCAndLockOut(t *testing.T) {
	f, addr := startPrivate(t)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	pw := rand.Text()
	change := record{"type": "daemon.auth.password.set.request", "password": pw}
	if rpc(t, owner, change, "daemon.auth.password.set.response")["passwordConfigured"] != true {
		t.Fatal("password not configured")
	}
	plain := socket(t, addr, pw)
	send(t, plain, hello())
	info(t, receive(t, plain))
	remove := record{"type": "daemon.auth.password.set.request", "password": nil, "currentPassword": pw}
	if rpc(t, plain, remove, "rpc_error")["code"] != "would_lock_out_caller" {
		t.Fatal("removed only login")
	}
	_, key, _ := ed25519.GenerateKey(nil)
	current := socket(t, addr, pw)
	info(t, sendProof(t, current, hello(), key, false))
	if rpc(t, current, change, "rpc_error")["code"] != "current_password_required" {
		t.Fatal("missing confirmation")
	}
	out := rpc(t, current, remove, "daemon.auth.password.set.response")
	if out["passwordConfigured"] != false || out["enrolledCredentialId"] == nil || out["disconnectedSessionCount"] != float64(1) {
		t.Fatal("password removal did not preserve caller")
	}
	if _, _, err := plain.ReadMessage(); !websocket.IsCloseError(err, 4401) {
		t.Fatal(err)
	}
	addr = f.ok("restart")["listen"].(string)
	again := info(t, sendProof(t, socket(t, addr, ""), hello(), key, false))
	if again["currentCredentialId"] != out["enrolledCredentialId"] || again["passwordConfigured"] != false {
		t.Fatal("device login lost after password removal")
	}
}

func TestAccessAppInvitePresetAndLiveEvents(t *testing.T) {
	f, addr := startPrivate(t)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	// The original app sends the full protocol preset, including an inert legacy permission.
	create := record{"type": "access.invitation.create.request", "targetKind": "new_account", "targetLabel": "Guest", "targetPermissions": []string{"daemon.read", "workspace.read", "workspace.write", "workspace.manage", "automation.manage", "hub.execute"}}
	guest, _ := invited(t, addr, rpc(t, owner, create, "access.invitation.create.response")["token"])
	set := record{"type": "session.events.set_subscription.request", "events": []string{"status.server_info", "status.daemon_config_changed"}}
	sub := rpc(t, guest, set, "session.events.set_subscription.response")["subscriptionId"]
	if sub == nil {
		t.Fatal("missing physical subscription id")
	}
	rpc(t, guest, record{"type": "access.account.update.request", "label": "My device"}, "access.account.update.response")
	if info(t, receive(t, guest))["currentAccount"].(record)["label"] != "My device" {
		t.Fatal("stale identity")
	}
	f.ok("daemon", "config", "set", "daemon.usage.enabled", "false")
	cfg := receive(t, guest)["message"].(record)["payload"].(record)
	if cfg["status"] != "daemon_config_changed" || cfg["config"].(record)["usage"].(record)["enabled"] != false {
		t.Fatal("missing reload notification")
	}
	rpc(t, guest, record{"type": "subscription.release.request", "subscriptionId": sub}, "subscription.release.response")
	f.ok("daemon", "config", "set", "daemon.usage.enabled", "true")
	send(t, guest, record{"type": "ping"})
	if receive(t, guest)["type"] != "pong" {
		t.Fatal("released event leaked")
	}
	if rpc(t, guest, record{"type": "access.invitation.create.request", "targetKind": "existing_account", "targetAccountId": "owner"}, "rpc_error")["code"] != "permission_denied" {
		t.Fatal("unearned grant")
	}
}

func TestAccessBeforeFirstStart(t *testing.T) {
	f := isolated(t)
	pending := f.ok("access", "invite", "--add-device", "owner")
	if pending["offline"] != true || f.ok("access", "status")["offline"] != true {
		t.Fatal("not offline")
	}
	f.fails("TARGET_AMBIGUOUS", "access", "ls", "--host", "127.0.0.1:1")
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	addr := f.ok("start")["listen"].(string)
	t.Cleanup(func() { f.cmd("stop").Run() })
	_, login := invited(t, addr, pending["token"])
	id := login["currentCredentialId"].(string)
	f.ok("stop")
	if !strings.Contains(fmt.Sprint(f.ok("access", "ls")), id) {
		t.Fatal("missing device offline")
	}
	f.ok("access", "revoke", id)
	if strings.Contains(fmt.Sprint(f.ok("access", "ls")), id) {
		t.Fatal("revocation missed offline")
	}
}

func TestLegacyHelloAndInvalidInvitations(t *testing.T) {
	f, addr := startPrivate(t)
	c := socket(t, addr, "")
	h := hello()
	h["capabilities"] = record{"hello_rejection": true}
	send(t, c, h)
	if got := receive(t, c); got["reason"] != "incompatible_protocol" || fmt.Sprint(got["accepts"]) != "[]" {
		t.Fatal("legacy incompatible protocol")
	}
	if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, 4003) {
		t.Fatal(err)
	}
	c = socket(t, addr, "")
	delete(h, "capabilities")
	send(t, c, h)
	if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, 4003) {
		t.Fatal("older clients expect only the close code")
	}
	_, key, _ := ed25519.GenerateKey(nil)
	cancelled := f.ok("access", "invite", "--add-device", "owner")
	f.ok("access", "revoke", cancelled["invitationId"].(string))
	expired := f.ok("access", "invite", "--add-device", "owner", "--expires", "1ms")
	time.Sleep(5 * time.Millisecond)
	for reason, token := range map[string]any{"invalid_invite": "unknown", "invite_expired": expired["token"], "invite_used": cancelled["token"]} {
		h = hello()
		h["invite"] = token
		msg := sendProof(t, socket(t, addr, ""), h, key, false)
		if msg["reason"] != reason || fmt.Sprint(msg["accepts"]) != "[invite]" {
			t.Fatalf("expected %s, got %v", reason, msg["reason"])
		}
	}
	h = hello()
	h["invite"] = f.ok("access", "invite", "--add-device", "owner")["token"]
	h["sessionPermissions"] = []string{"unrecognized"}
	c = socket(t, addr, "")
	send(t, c, h)
	if receive(t, c)["reason"] != "incompatible_protocol" {
		t.Fatal("unknown permission accepted")
	}
	delete(h, "sessionPermissions")
	h["auth"] = record{"kind": "plugin", "pluginId": "excluded"}
	c = socket(t, addr, "")
	send(t, c, h)
	if receive(t, c)["reason"] != "invalid_credential" {
		t.Fatal("plugin credential accepted")
	}
	delete(h, "auth")
	info(t, sendProof(t, socket(t, addr, ""), h, key, false))
}

func TestAccessDeviceAvatar(t *testing.T) {
	f, addr := startPrivate(t)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	guest, login := invited(t, addr, f.ok("access", "invite", "--account", "Guest")["token"])
	id := login["currentAccount"].(record)["id"].(string)
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="
	set := record{"type": "access.account.avatar.set.request", "source": record{"type": "upload", "data": png}}
	revision := rpc(t, guest, set, "access.account.avatar.set.response")["avatarRevision"].(string)
	if !strings.HasPrefix(revision, "custom:") {
		t.Fatal("bad revision")
	}
	set["accountId"] = "owner"
	if rpc(t, guest, set, "rpc_error")["code"] != "permission_denied" {
		t.Fatal("guest could edit owner")
	}
	set["source"] = record{"type": "upload", "data": "bm90IGFuIGltYWdl"}
	if rpc(t, owner, set, "rpc_error")["code"] != "invalid_avatar" {
		t.Fatal("bad avatar accepted")
	}
	out := rpc(t, owner, record{"type": "access.account.avatar.get.request", "accountId": id}, "access.account.avatar.get.response")
	if out["avatarRevision"] != revision || out["avatar"].(record)["data"] != png {
		t.Fatal("wrong avatar")
	}
}

func TestAccessLocalInviteAndSessionEviction(t *testing.T) {
	f, addr := startPrivate(t)
	offer := f.ok("access", "invite", "--add-device", "owner")
	local := offer["links"].(record)["local"]
	if local != "tcp://"+strings.Replace(addr, "127.0.0.1", "localhost", 1)+"?invite="+offer["token"].(string) {
		t.Fatal("missing explicit local only connection URI")
	}
	if offer["links"].(record)["localIPv4"] != "tcp://"+addr+"?invite="+offer["token"].(string) {
		t.Fatal("missing same-origin invite for a browser opened on 127.0.0.1")
	}
	owner, _ := invited(t, addr, offer["token"])
	guest, login := invited(t, addr, f.ok("access", "invite", "--account", "Guest")["token"])
	id := login["currentAccount"].(record)["id"]
	out := rpc(t, owner, record{"type": "access.session.evict.request", "accountId": id}, "access.session.evict.response")
	if out["evicted"] != float64(1) {
		t.Fatal("incorrect disconnected count")
	}
	if _, _, err := guest.ReadMessage(); !websocket.IsCloseError(err, 4401) {
		t.Fatal("evicted connection still active")
	}
	if !strings.Contains(fmt.Sprint(f.ok("access", "ls")), login["currentCredentialId"].(string)) {
		t.Fatal("eviction must not revoke a saved sign-in")
	}
	pong := rpc(t, owner, record{"type": "ping", "clientSentAt": 7}, "pong")
	if pong["clientSentAt"] != float64(7) || pong["serverReceivedAt"] == nil || pong["serverSentAt"] == nil {
		t.Fatal("missing session heartbeat")
	}
}

func TestPrivateOwnerEndpoint(t *testing.T) {
	f, _ := startPrivate(t)
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(filepath.Join(f.home, "owner.sock"))
		if os.IsNotExist(err) {
			t.Skip("long test path uses a per-user fallback socket")
		}
		if err != nil || fi.Mode().Perm() != 0600 {
			t.Fatal("owner endpoint must be accessible only to its user")
		}
	}
	if f.ok("access", "status")["offline"] != false {
		t.Fatal("local control channel unavailable")
	}
}

func TestPasswordEnvironmentTakesPrecedence(t *testing.T) {
	f := isolated(t)
	old, current := rand.Text(), rand.Text()
	passwordCLI(t, f, old)
	f.env = append(f.env, "BYSPACE_LISTEN=127.0.0.1:0", "BYSPACE_RELAY_ENABLED=false", "BYSPACE_PASSWORD="+current)
	cmd := f.cmd("daemon", "run")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.cmd("stop").Run(); cmd.Process.Kill(); cmd.Wait() })
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || !strings.HasPrefix(line, "Listening on 127.0.0.1:") {
		t.Fatal("foreground startup failed")
	}
	addr := f.ok("status")["listen"].(string)
	previous := socket(t, addr, old)
	send(t, previous, hello())
	if receive(t, previous)["reason"] != "incorrect_password" {
		t.Fatal("old configured password accepted")
	}
	c := socket(t, addr, current)
	send(t, c, hello())
	if info(t, receive(t, c))["passwordManagedByEnv"] != true {
		t.Fatal("environment precedence missing")
	}
	f.fails("MANAGED_BY_ENV", "daemon", "set-password", "--remove")
	if f.ok("daemon", "config", "get", "daemon.auth.password")["value"] != "[redacted]" {
		t.Fatal("password hash disclosed")
	}
}

func TestAccessSlowHandshakeIsolation(t *testing.T) {
	f, addr := startPrivate(t)
	waiting := socket(t, addr, "")
	_, key, _ := ed25519.GenerateKey(nil)
	h := hello()
	h["device"] = record{"alg": "ed25519", "publicKeyB64": base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))}
	h["invite"] = f.ok("access", "invite", "--account", "Pending")["token"]
	send(t, waiting, h)
	if receive(t, waiting)["type"] != "hello.challenge" {
		t.Fatal("unexpected challenge")
	}
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	send(t, owner, record{"type": "ping"})
	if receive(t, owner)["type"] != "pong" {
		t.Fatal("waiting proof blocked other login")
	}
	waiting.SetReadDeadline(time.Now().Add(19 * time.Second))
	if _, _, err := waiting.ReadMessage(); !websocket.IsCloseError(err, 4001) {
		t.Fatal("missing handshake timeout", err)
	}
	_, login := invited(t, addr, h["invite"])
	if login["currentAccount"].(record)["label"] != "Pending" {
		t.Fatal("expired handshake spent invitation")
	}
}

func TestDeviceLastUseSurvivesRestart(t *testing.T) {
	f, addr := startPrivate(t)
	_, key, _ := ed25519.GenerateKey(nil)
	h := hello()
	h["invite"] = f.ok("access", "invite", "--add-device", "owner")["token"]
	info(t, sendProof(t, socket(t, addr, ""), h, key, false))
	last := func() any {
		return f.ok("access", "ls")["accounts"].([]any)[0].(record)["devices"].([]any)[0].(record)["lastUsedAt"]
	}
	first := last()
	info(t, sendProof(t, socket(t, addr, ""), hello(), key, false))
	second := last()
	if first == second {
		t.Fatal("last use not recorded")
	}
	f.ok("restart")
	if last() != second {
		t.Fatal("last use lost on restart")
	}
}
