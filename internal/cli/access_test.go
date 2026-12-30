package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
)

func accessResult(t *testing.T, addr string, want int, args ...string) map[string]any {
	t.Helper()
	var out, stderr bytes.Buffer
	argv := append([]string{"access"}, args...)
	code := Main("test", append(argv, "--addr", addr, "--json"), &out, &stderr)
	var result map[string]any
	if code != want || stderr.Len() != 0 || json.Unmarshal(out.Bytes(), &result) != nil {
		t.Fatalf("%s: exit %d stderr %s stdout %s", args[0], code, &stderr, &out)
	}
	return result
}

func TestAccessStatus(t *testing.T) {
	a := agentCLIDaemon(t, nil)
	b := agentCLIDaemon(t, nil)
	t.Setenv("BYSPACE_HOST", b.addr)
	first := accessResult(t, a.addr, 0, "status")
	second := accessResult(t, b.addr, 0, "status")
	if first["serverId"] == second["serverId"] || first["currentAccount"].(map[string]any)["id"] != "owner" || first["policy"].(map[string]any)["mode"] != "protected" {
		t.Fatal(first, second)
	}
}

func TestAccessPolicy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BYSPACE_HOME", home)
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: home, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ln, err := server.StartOwnerListener(home)
	if err != nil {
		t.Fatal(err)
	}
	h := &http.Server{Handler: srv, ConnContext: server.OwnerConnContext}
	go h.Serve(ln)
	defer h.Close()
	addr := ln.Endpoint()
	for _, verb := range []string{"enable", "disable", "require-relay-invites"} {
		if got := accessResult(t, addr, 1, verb); got["code"] != "confirmation_required" {
			t.Fatal(got)
		}
		if got := accessResult(t, addr, 1, verb, "--yes", "--server-id", "other"); got["code"] != "host_mismatch" {
			t.Fatal(got)
		}
	}
	check := func(mode string, relay bool, args ...string) {
		t.Helper()
		got := accessResult(t, addr, 0, args...)
		policy := got["policy"].(map[string]any)
		if got["serverId"] != srv.ServerID() || policy["mode"] != mode || policy["relayRequiresAuth"] != relay {
			t.Fatal(got)
		}
	}
	check("open", false, "status")
	check("open", true, "require-relay-invites", "--yes")
	check("protected", true, "enable", "--yes", "--server-id", srv.ServerID())
	check("open", true, "disable", "--yes")
	check("open", true, "status")
	c := agentCLIDaemon(t, nil)
	if got := accessResult(t, c.addr, 1, "disable", "--yes"); got["code"] != "invalid_input" {
		t.Fatal(got)
	}
}

func TestAccessInvite(t *testing.T) {
	c := agentCLIDaemon(t, nil)
	for _, args := range [][]string{{"--account", "Alex", "--add-device", "owner"}, {"--add-device", "owner", "--role", "owner"}, {"--account", "Alex", "--expires", "0s"}, {"--account", "Alex", "--role", "root"}} {
		if got := accessResult(t, c.addr, 1, append([]string{"invite", "--yes"}, args...)...); got["code"] != "invalid_input" {
			t.Fatal(got)
		}
	}
	if got := accessResult(t, c.addr, 1, "invite", "--account", "Alex"); got["code"] != "confirmation_required" {
		t.Fatal(got)
	}
	got := accessResult(t, c.addr, 0, "invite", "--account", "Alex", "--expires", "10m", "--yes")
	inv := got["invitation"].(map[string]any)
	if got["token"] != nil || inv["targetLabel"] != "Alex" || len(inv["id"].(string)) == 0 || len(inv["targetPermissions"].([]any)) != 5 {
		t.Fatal("unexpected invite receipt")
	}
	if got := accessResult(t, c.addr, 1, "invite", "--add-device", "acc_missing", "--yes"); got["code"] != "account_not_found" {
		t.Fatal(got)
	}
}

func TestAccessListRevoke(t *testing.T) {
	c := agentCLIDaemon(t, nil)
	inv := accessResult(t, c.addr, 0, "invite", "--add-device", "owner", "--yes")["invitation"].(map[string]any)
	id := inv["id"].(string)
	check := func(count int) {
		t.Helper()
		got := accessResult(t, c.addr, 0, "ls")
		entries := got["invitations"].([]any)
		if len(entries) != count || (count > 0 && entries[0].(map[string]any)["id"] != id) || got["accounts"].([]any)[0].(map[string]any)["id"] != "owner" {
			t.Fatal(got)
		}
	}
	if got := accessResult(t, c.addr, 1, "revoke", id); got["code"] != "confirmation_required" {
		t.Fatal(got)
	}
	if got := accessResult(t, c.addr, 1, "revoke", "owner", "--yes"); got["code"] != "cannot_revoke_owner" {
		t.Fatal(got)
	}
	check(1)
	if got := accessResult(t, c.addr, 0, "revoke", id, "--yes"); got["revoked"] != true || got["invitationId"] != id {
		t.Fatal(got)
	}
	if got := accessResult(t, c.addr, 1, "revoke", id, "--yes"); got["code"] != "not_found" {
		t.Fatal(got)
	}
	check(0)
}

func TestAccessDeviceRevocation(t *testing.T) {
	c := agentCLIDaemon(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	issue := func(flag, value string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if Main("test", []string{"access", "invite", "--addr", c.addr, flag, value, "--yes"}, &out, &stderr) != 0 {
			t.Fatal(stderr.String())
		}
		return strings.TrimSpace(out.String())
	}
	connect := func(name, token string, key ed25519.PrivateKey, want string) *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.Dial(ctx, "ws://"+c.addr+"/ws", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.CloseNow() })
		hello := map[string]any{"type": "hello", "clientId": name, "clientType": "browser", "protocolVersion": 1,
			"capabilities": map[string]bool{"deviceAuth": true},
			"device":       map[string]any{"alg": "ed25519", "label": name, "publicKeyB64": base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))}}
		if token != "" {
			hello["invite"] = token
		}
		if err := wsjson.Write(ctx, ws, hello); err != nil {
			t.Fatal(err)
		}
		var challenge struct{ Type, ServerID, DaemonPublicKeyB64, Nonce string }
		if err := wsjson.Read(ctx, ws, &challenge); err != nil || challenge.Type != "hello.challenge" {
			t.Fatal("missing device challenge", err)
		}
		transcript := strings.Join([]string{"byspace-device-auth/1", challenge.ServerID, challenge.DaemonPublicKeyB64, challenge.Nonce}, "\x00")
		if err := wsjson.Write(ctx, ws, map[string]any{"type": "hello.proof", "alg": "ed25519", "signatureB64": base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(transcript)))}); err != nil {
			t.Fatal(err)
		}
		_, err = waitSessionResp(ctx, ws, "status", "server_info")
		if want != "" {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected %s, got %v", want, err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		return ws
	}
	key := func() ed25519.PrivateKey {
		_, k, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	token := issue("--account", "Alex")
	first := key()
	ws := connect("phone", token, first, "")
	connect("replay", token, key(), "invalid_invite")
	listing := accessResult(t, c.addr, 0, "ls")
	account := listing["accounts"].([]any)[1].(map[string]any)
	device := account["credentials"].([]any)[0].(map[string]any)
	if device["publicKeyB64"] != nil || account["metadata"] != nil || len(listing["invitations"].([]any)) != 0 {
		t.Fatal("directory exposed keys, metadata or spent invitation")
	}
	id := account["id"].(string)
	sibling := connect("tablet", issue("--add-device", id), key(), "")
	other := connect("laptop", issue("--account", "Sam"), key(), "")
	active := func(conn *websocket.Conn, label string) {
		t.Helper()
		if err := sendSessionReq(ctx, conn, map[string]any{"type": "access.status.get.request", "requestId": "check"}); err != nil {
			t.Fatal(err)
		}
		status, err := waitSessionResp(ctx, conn, "access.status.get.response", "")
		if err != nil || status["currentAccount"].(map[string]any)["label"] != label {
			t.Fatal(status, err)
		}
	}
	closed := func(conn *websocket.Conn) {
		t.Helper()
		for {
			_, _, err := conn.Read(ctx)
			if err != nil {
				if websocket.CloseStatus(err) != 4401 {
					t.Fatal(err)
				}
				return
			}
		}
	}
	active(ws, "Alex")
	if err := sendSessionReq(ctx, ws, map[string]any{"type": "access.accounts.list.request", "requestId": "directory"}); err != nil {
		t.Fatal(err)
	}
	directory, err := waitSessionResp(ctx, ws, "access.accounts.list.response", "")
	if err != nil || directory["invitations"] != nil || directory["accounts"].([]any)[0].(map[string]any)["credentials"] != nil {
		t.Fatal("restricted directory exposed private data", err)
	}
	if err := sendSessionReq(ctx, ws, map[string]any{"type": "access.account.revoke.request", "requestId": "refused", "accountId": id}); err != nil {
		t.Fatal(err)
	}
	if _, err := waitSessionResp(ctx, ws, "access.account.revoke.response", ""); err == nil || !strings.Contains(err.Error(), "Permission denied") {
		t.Fatal("restricted account could revoke", err)
	}
	accessResult(t, c.addr, 0, "revoke", device["id"].(string), "--yes")
	closed(ws)
	connect("phone", "", first, "invalid_credential")
	active(sibling, "Alex")
	active(other, "Sam")
	accessResult(t, c.addr, 0, "revoke", id, "--yes")
	closed(sibling)
	active(other, "Sam")
	if got := accessResult(t, c.addr, 0, "ls"); len(got["accounts"].([]any)) != 2 {
		t.Fatal("expected owner and Sam")
	}
}

func TestAccessRestrictedCLI(t *testing.T) {
	c := agentCLIDaemon(t, nil)
	pending := accessResult(t, c.addr, 0, "invite", "--account", "Private", "--yes")["invitation"].(map[string]any)["id"].(string)
	const agentID = "agt_access"
	const credential = "fixture-access-agent"
	home := os.Getenv("BYSPACE_HOME")
	if err := store.New(home).UpsertAgent(store.AgentRecord{ID: agentID, Cwd: t.TempDir(), Provider: "mock"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "agent-credentials")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(agentID))))
	raw, _ := json.Marshal(map[string]string{"agentId": agentID, "tokenHash": fmt.Sprintf("%x", sha256.Sum256([]byte(credential)))})
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_AGENT_ID", agentID)
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", credential)
	for _, args := range [][]string{{"invite", "--account", "Other"}, {"revoke", pending}, {"disable"}} {
		got := accessResult(t, c.addr, 1, append(args, "--yes")...)
		if got["code"] != "permission_denied" {
			t.Fatal(got)
		}
	}
	// An agent has no directory account. Preserve the authority's refusal.
	if got := accessResult(t, c.addr, 1, "ls"); got["code"] != "account_revoked" || got["accounts"] != nil {
		t.Fatal(got)
	}
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "expired-fixture")
	if got := accessResult(t, c.addr, 1, "revoke", pending, "--yes"); got["code"] != "invalid_credential" {
		t.Fatal(got)
	}
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	if got := accessResult(t, c.addr, 0, "ls"); len(got["invitations"].([]any)) != 1 {
		t.Fatal("restricted operations changed invites")
	}
	accessResult(t, c.addr, 0, "revoke", pending, "--yes")
}

func TestAccessTargetAndOutput(t *testing.T) {
	c := agentCLIDaemon(t, nil)
	t.Setenv("BYSPACE_HOST", c.addr)
	for _, bad := range [][]string{{"--addr", " "}, {"--server-id", ""}, {"--addr", c.addr, "--addr", c.addr}, {"--host", c.addr, "--addr", c.addr}} {
		var out, stderr bytes.Buffer
		code := Main("test", append([]string{"access", "invite", "--account", "Alex", "--yes", "--json"}, bad...), &out, &stderr)
		var got map[string]any
		if code != 1 || json.Unmarshal(out.Bytes(), &got) != nil || got["code"] != "invalid_input" {
			t.Fatal("accepted ambiguous target", bad)
		}
	}
	if got := accessResult(t, c.addr, 0, "ls"); len(got["invitations"].([]any)) != 0 {
		t.Fatal("unexpected invite")
	}
	inv := accessResult(t, c.addr, 0, "invite", "--account", "Alex", "--role", "owner", "--yes")["invitation"].(map[string]any)
	var out, stderr bytes.Buffer
	if Main("test", []string{"--host", c.addr, "access", "ls"}, &out, &stderr) != 0 || !strings.Contains(out.String(), inv["id"].(string)) || !strings.Contains(out.String(), "Alex") || !strings.Contains(out.String(), "owner") {
		t.Fatal(&out, &stderr)
	}
}

func TestAccessRejectsConflictingInviteTargets(t *testing.T) {
	c := agentCLIDaemon(t, nil)
	got := accessResult(t, c.addr, 1, "invite", "--yes", "--account", "Alex", "--account", "Sam")
	if got["code"] != "invalid_input" {
		t.Fatal("ambiguous account selector")
	}
	if got := accessResult(t, c.addr, 0, "ls"); len(got["invitations"].([]any)) != 0 {
		t.Fatal("unexpected invite")
	}
}
