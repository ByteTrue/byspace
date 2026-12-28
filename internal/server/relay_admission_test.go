package server

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/e2ee"
)

func relayDeviceHello(t *testing.T, conn *websocket.Conn, shared e2ee.SharedKey, clientID, publicKeyB64, label, invite string) deviceChallengeWire {
	t.Helper()
	hello := map[string]any{
		"type": "hello", "clientId": clientID, "clientType": "browser", "protocolVersion": WSProtocolVersion,
		"device":       map[string]any{"alg": "ed25519", "publicKeyB64": publicKeyB64, "label": label},
		"capabilities": map[string]any{"deviceAuth": true},
	}
	if invite != "" {
		hello["invite"] = invite
	}
	writeEncrypted(t, conn, shared, mustJSON(t, hello))
	return decodeDeviceChallenge(t, readEncrypted(t, conn, shared))
}

func relayDeviceProof(t *testing.T, conn *websocket.Conn, shared e2ee.SharedKey, challenge deviceChallengeWire, privateKey ed25519.PrivateKey) {
	t.Helper()
	transcript := buildDeviceAuthTranscript(challenge.ServerID, challenge.DaemonPublicKeyB64, challenge.Nonce)
	signature := ed25519.Sign(privateKey, transcript)
	writeEncrypted(t, conn, shared, mustJSON(t, map[string]any{
		"type": "hello.proof", "alg": "ed25519",
		"signatureB64": base64.StdEncoding.EncodeToString(signature),
	}))
}

func dialRelayEndpoint(t *testing.T, ctx context.Context, instance *testRelayInstance, srv *Server, cid string) (*websocket.Conn, e2ee.SharedKey, func()) {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(instance.ts.URL, "http") + "/ws"
	dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
	defer dialCancel()
	conn, _, err := websocket.Dial(dialCtx, wsURL+"?serverId="+srv.ServerID()+"&role=client&v=2&connectionId="+cid, nil)
	if err != nil {
		t.Fatal(err)
	}
	cleanup := func() { _ = conn.CloseNow() }
	clientKP, err := e2ee.GenerateKeyPair()
	if err != nil {
		cleanup()
		t.Fatal(err)
	}
	daemonPub, err := e2ee.ImportKey(srv.PublicKeyB64())
	if err != nil {
		cleanup()
		t.Fatal(err)
	}
	shared, err := e2ee.DeriveSharedKey(clientKP.SecretKey, daemonPub)
	if err != nil {
		cleanup()
		t.Fatal(err)
	}
	hello, _ := json.Marshal(e2ee.HelloMessage{Type: "e2ee_hello", Key: e2ee.ExportKey(clientKP.PublicKey)})
	if err := conn.Write(dialCtx, websocket.MessageText, hello); err != nil {
		cleanup()
		t.Fatal(err)
	}
	_, raw, err := conn.Read(dialCtx)
	if err != nil || !strings.Contains(string(raw), "e2ee_ready") {
		cleanup()
		t.Fatalf("expected e2ee_ready, got %q (err=%v)", raw, err)
	}
	var ready e2ee.ReadyMessage
	_ = json.Unmarshal(raw, &ready)
	if ready.Challenge != "" {
		body, _ := json.Marshal(map[string]any{"type": "e2ee_challenge", "challenge": ready.Challenge})
		cipher, _ := e2ee.Encrypt(shared, body)
		if err := conn.Write(dialCtx, websocket.MessageText, []byte(base64.StdEncoding.EncodeToString(cipher))); err != nil {
			cleanup()
			t.Fatal(err)
		}
	}
	return conn, shared, cleanup
}

func TestProtectedPasswordlessRelayAndDirectAdmissionAcrossEndpoints(t *testing.T) {
	clearAdmissionOverrides(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	owner := newOwnerTestServer(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ownerWS, _ := owner.dialAndReadHello(t, ctx, nil)
	relayA := startTestRelayInstance(t)
	relayB := startTestRelayInstance(t)

	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "daemon.config.set.request", "requestId": "relay_protected",
		"config": map[string]any{"relayEndpoints": []any{
			map[string]any{"id": "relay_a", "label": "A", "address": relayA.address, "useTls": false, "enabled": true},
			map[string]any{"id": "relay_b", "label": "B", "address": relayB.address, "useTls": false, "enabled": true},
		}},
	})
	if response := readUntilSessionType(t, ctx, ownerWS, "daemon.config.set.response", ""); response["error"] != nil {
		t.Fatalf("passwordless relay config rejected: %+v", response["error"])
	}
	waitForRelayCondition(t, "both protected passwordless relays to connect", 10*time.Second, func() bool {
		states := ownerRelayStatus(t, ctx, ownerWS)
		connected := 0
		for _, state := range states {
			if state["status"] == string(RelayStatusConnected) {
				connected++
			}
		}
		return connected == 2
	}, "both relay endpoints connected")

	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.policy.set.request", "requestId": "protect_passwordless", "mode": "protected",
	})
	policy := readUntilSessionType(t, ctx, ownerWS, "access.policy.set.response", "")
	if policy["error"] != nil {
		t.Fatalf("protected policy set failed: %+v", policy)
	}
	effective, _ := policy["policy"].(map[string]any)
	if effective["mode"] != "protected" || effective["relayRequiresAuth"] != true {
		t.Fatalf("protected policy = %+v", effective)
	}

	createInvite := func(requestID, label string) string {
		t.Helper()
		sendSessionFrame(t, ctx, ownerWS, map[string]any{
			"type": "access.invitation.create.request", "requestId": requestID,
			"targetKind": "new_account", "targetLabel": label,
			"targetPermissions": []string{"workspace.read"}, "expiresInMs": 600000,
		})
		created := readUntilSessionType(t, ctx, ownerWS, "access.invitation.create.response", "")
		token, _ := created["token"].(string)
		if token == "" {
			t.Fatalf("invitation create = %+v", created)
		}
		return token
	}

	inviteA := createInvite("invite_relay_a", "Relay A")
	inviteB := createInvite("invite_relay_b", "Relay B")
	for _, tc := range []struct {
		name   string
		relay  *testRelayInstance
		invite string
		label  string
	}{
		{name: "a", relay: relayA, invite: inviteA, label: "Relay A"},
		{name: "b", relay: relayB, invite: inviteB, label: "Relay B"},
	} {
		publicKey, privateKey := newTestDeviceKey(t)
		publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey)
		conn, shared, cleanup := dialRelayEndpoint(t, ctx, tc.relay, srv, "invite_"+tc.name)
		challenge := relayDeviceHello(t, conn, shared, "invite-client-"+tc.name, publicKeyB64, tc.label, tc.invite)
		relayDeviceProof(t, conn, shared, challenge, privateKey)
		reply := readEncrypted(t, conn, shared)
		if !strings.Contains(reply, `"status":"server_info"`) || !strings.Contains(reply, tc.label) {
			cleanup()
			t.Fatalf("invite admission over relay %s failed: %s", tc.name, reply)
		}
		cleanup()
	}

	// The invitation is single-use even across a different relay endpoint.
	otherPublic, otherPrivate := newTestDeviceKey(t)
	reuseConn, reuseShared, reuseCleanup := dialRelayEndpoint(t, ctx, relayB, srv, "invite_reuse")
	reuseChallenge := relayDeviceHello(t, reuseConn, reuseShared, "invite-reuse", base64.StdEncoding.EncodeToString(otherPublic), "Reuse", inviteA)
	relayDeviceProof(t, reuseConn, reuseShared, reuseChallenge, otherPrivate)
	reuseReply := readEncrypted(t, reuseConn, reuseShared)
	if !strings.Contains(reuseReply, `"type":"hello.rejected"`) || !strings.Contains(reuseReply, `"reason":"invalid_invite"`) {
		reuseCleanup()
		t.Fatalf("reused invitation over relay was not rejected: %s", reuseReply)
	}
	reuseCleanup()

	// Enroll a device through one endpoint and reconnect over the other without password or invite.
	reconnectPublic, reconnectPrivate := newTestDeviceKey(t)
	reconnectInvite := createInvite("invite_reconnect", "Reconnect Device")
	enrollConn, enrollShared, enrollCleanup := dialRelayEndpoint(t, ctx, relayA, srv, "reconnect_enroll")
	enrollChallenge := relayDeviceHello(t, enrollConn, enrollShared, "reconnect-enroll", base64.StdEncoding.EncodeToString(reconnectPublic), "Reconnect Device", reconnectInvite)
	relayDeviceProof(t, enrollConn, enrollShared, enrollChallenge, reconnectPrivate)
	if reply := readEncrypted(t, enrollConn, enrollShared); !strings.Contains(reply, `"status":"server_info"`) {
		enrollCleanup()
		t.Fatalf("device enrollment failed: %s", reply)
	}
	enrollCleanup()
	reconnectConn, reconnectShared, reconnectCleanup := dialRelayEndpoint(t, ctx, relayB, srv, "reconnect_device")
	reconnectChallenge := relayDeviceHello(t, reconnectConn, reconnectShared, "device-only-relay", base64.StdEncoding.EncodeToString(reconnectPublic), "Reconnect Device", "")
	relayDeviceProof(t, reconnectConn, reconnectShared, reconnectChallenge, reconnectPrivate)
	if reply := readEncrypted(t, reconnectConn, reconnectShared); !strings.Contains(reply, `"status":"server_info"`) || !strings.Contains(reply, "Reconnect Device") {
		reconnectCleanup()
		t.Fatalf("enrolled device reconnect over relay failed: %s", reply)
	}
	reconnectCleanup()

	// An unknown device is refused over protected relay and protected direct sessions.
	unknownPublic, unknownPrivate := newTestDeviceKey(t)
	unknownRelay, unknownShared, unknownCleanup := dialRelayEndpoint(t, ctx, relayA, srv, "unknown_device")
	unknownChallenge := relayDeviceHello(t, unknownRelay, unknownShared, "unknown-relay", base64.StdEncoding.EncodeToString(unknownPublic), "Unknown", "")
	relayDeviceProof(t, unknownRelay, unknownShared, unknownChallenge, unknownPrivate)
	if reply := readEncrypted(t, unknownRelay, unknownShared); !strings.Contains(reply, `"type":"hello.rejected"`) || !strings.Contains(reply, `"reason":"auth_required"`) {
		unknownCleanup()
		t.Fatalf("unknown device over protected relay was not rejected: %s", reply)
	}
	unknownCleanup()

	direct := httptest.NewServer(srv)
	defer direct.Close()
	directURL := "ws" + strings.TrimPrefix(direct.URL, "http") + "/ws"
	unknownDirect, _, err := websocket.Dial(ctx, directURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	challenge := sendDeviceHello(t, ctx, unknownDirect, "unknown-direct", base64.StdEncoding.EncodeToString(unknownPublic), "Unknown Direct", nil)
	sendDeviceProof(t, ctx, unknownDirect, challenge, unknownPrivate)
	_, refusalRaw, err := unknownDirect.Read(ctx)
	if err != nil {
		t.Fatalf("read direct refusal: %v", err)
	}
	var refusal helloRejectedWire
	if json.Unmarshal(refusalRaw, &refusal) != nil || refusal.Reason != "auth_required" {
		t.Fatalf("unknown device over protected direct = %s", refusalRaw)
	}
	_ = unknownDirect.CloseNow()

	knownDirect, _, err := websocket.Dial(ctx, directURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	challenge = sendDeviceHello(t, ctx, knownDirect, "known-direct", base64.StdEncoding.EncodeToString(reconnectPublic), "Reconnect Device", nil)
	sendDeviceProof(t, ctx, knownDirect, challenge, reconnectPrivate)
	readUntilSessionType(t, ctx, knownDirect, "status", "server_info")
	_ = knownDirect.CloseNow()

	// Disabling protection reopens direct admission while Relay remains invite-only.
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.policy.set.request", "requestId": "disable", "mode": "open",
	})
	readSessionPayloadForRequest(t, ctx, ownerWS, "access.policy.set.response", "disable")
	dialOpenSession(t, ctx, directURL, "reopened-direct")
	conn, shared, cleanup := dialRelayEndpoint(t, ctx, relayA, srv, "after_disable")
	defer cleanup()
	hello := helloFrameWithPassword("after-disable", "")
	writeEncrypted(t, conn, shared, hello)
	reply := readEncrypted(t, conn, shared)
	var rejected helloRejectedWire
	err = json.Unmarshal([]byte(reply), &rejected)
	requiresAuth := err == nil && rejected.Reason == "auth_required"
	if !requiresAuth {
		t.Fatalf("expected invite-only relay after disable, got reason %q, err=%v", rejected.Reason, err)
	}
}

func TestClearingPasswordWithRelayEnabledKeepsRelayAttached(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	owner := newOwnerTestServer(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ownerWS, _ := owner.dialAndReadHello(t, ctx, nil)
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "daemon.auth.password.set.request", "requestId": "relay_set_password",
		"password": "relay-password-123",
	})
	if set := readUntilSessionType(t, ctx, ownerWS, "daemon.auth.password.set.response", ""); set["error"] != nil || set["passwordConfigured"] != true {
		t.Fatalf("set password = %+v", set)
	}
	relayInstance := startTestRelayInstance(t)
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "daemon.config.set.request", "requestId": "relay_with_password",
		"config": map[string]any{"relayEndpoints": []any{
			map[string]any{"id": "relay_a", "label": "A", "address": relayInstance.address, "useTls": false, "enabled": true},
		}},
	})
	if response := readUntilSessionType(t, ctx, ownerWS, "daemon.config.set.response", ""); response["error"] != nil {
		t.Fatalf("relay config rejected: %+v", response["error"])
	}
	waitForRelayCondition(t, "relay endpoint to connect", 10*time.Second, func() bool {
		state := ownerRelayStatus(t, ctx, ownerWS)[0]
		return state["status"] == string(RelayStatusConnected)
	}, "relay endpoint connected")
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "daemon.auth.password.set.request", "requestId": "relay_clear_password", "password": nil,
	})
	if cleared := readUntilSessionType(t, ctx, ownerWS, "daemon.auth.password.set.response", ""); cleared["error"] != nil || cleared["passwordConfigured"] != false {
		t.Fatalf("clear password with relay enabled = %+v", cleared)
	}
	waitForRelayCondition(t, "relay endpoint to remain connected", 5*time.Second, func() bool {
		state := ownerRelayStatus(t, ctx, ownerWS)[0]
		return state["status"] == string(RelayStatusConnected)
	}, "relay endpoint connected after clearing password")
}

func TestPasswordlessRelayEndpointsAttachAndRefuseAnonymousHello(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	owner := newOwnerTestServer(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ownerWS, _ := owner.dialAndReadHello(t, ctx, nil)
	relayA := startTestRelayInstance(t)
	relayB := startTestRelayInstance(t)

	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "daemon.config.set.request", "requestId": "relay_passwordless",
		"config": map[string]any{"relayEndpoints": []any{
			map[string]any{"id": "relay_a", "label": "A", "address": relayA.address, "useTls": false, "enabled": true},
			map[string]any{"id": "relay_b", "label": "B", "address": relayB.address, "useTls": false, "enabled": true},
		}},
	})
	response := readUntilSessionType(t, ctx, ownerWS, "daemon.config.set.response", "")
	if errText, _ := response["error"].(string); errText != "" {
		t.Fatalf("passwordless relay config rejected: %s", errText)
	}
	waitForRelayCondition(t, "both passwordless relays to connect", 10*time.Second, func() bool {
		states := ownerRelayStatus(t, ctx, ownerWS)
		connected := 0
		for _, state := range states {
			if state["status"] == string(RelayStatusConnected) {
				connected++
			}
		}
		return connected == 2
	}, "both relay endpoints connected")

	for _, tc := range []struct {
		name  string
		relay *testRelayInstance
	}{
		{name: "a", relay: relayA},
		{name: "b", relay: relayB},
	} {
		conn, shared, cleanup := dialRelayEndpoint(t, ctx, tc.relay, srv, "anonymous_"+tc.name)
		writeEncrypted(t, conn, shared, helloFrameWithPassword("remote-"+tc.name, ""))
		reply := readEncrypted(t, conn, shared)
		if !strings.Contains(reply, `"type":"hello.rejected"`) || !strings.Contains(reply, `"reason":"auth_required"`) {
			cleanup()
			t.Fatalf("passwordless relay %s admitted anonymous hello: %s", tc.name, reply)
		}
		cleanup()
	}
}
