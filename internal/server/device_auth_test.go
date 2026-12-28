package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func newTestDeviceKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return publicKey, privateKey
}

type deviceChallengeWire struct {
	Type               string `json:"type"`
	Nonce              string `json:"nonce"`
	DaemonPublicKeyB64 string `json:"daemonPublicKeyB64"`
	ServerID           string `json:"serverId"`
}

func decodeDeviceChallenge(t *testing.T, raw string) deviceChallengeWire {
	t.Helper()
	var challenge deviceChallengeWire
	if err := json.Unmarshal([]byte(raw), &challenge); err != nil {
		t.Fatalf("challenge not JSON: %s", raw)
	}
	if challenge.Type != "hello.challenge" || challenge.Nonce == "" || challenge.DaemonPublicKeyB64 == "" || challenge.ServerID == "" {
		t.Fatalf("challenge = %+v raw=%s", challenge, raw)
	}
	return challenge
}

func sendDeviceHello(t *testing.T, ctx context.Context, ws *websocket.Conn, clientID, publicKeyB64, label string, auth map[string]any) deviceChallengeWire {
	t.Helper()
	hello := map[string]any{
		"type": "hello", "clientId": clientID, "clientType": "browser", "protocolVersion": WSProtocolVersion,
		"device":       map[string]any{"alg": "ed25519", "publicKeyB64": publicKeyB64, "label": label},
		"capabilities": map[string]any{"deviceAuth": true},
	}
	if auth != nil {
		hello["auth"] = auth
	}
	raw, err := json.Marshal(hello)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read challenge: %v", err)
	}
	return decodeDeviceChallenge(t, string(data))
}

func sendDeviceProof(t *testing.T, ctx context.Context, ws *websocket.Conn, challenge deviceChallengeWire, privateKey ed25519.PrivateKey) {
	t.Helper()
	transcript := buildDeviceAuthTranscript(challenge.ServerID, challenge.DaemonPublicKeyB64, challenge.Nonce)
	signature := ed25519.Sign(privateKey, transcript)
	frame, err := json.Marshal(map[string]any{
		"type": "hello.proof", "alg": "ed25519",
		"signatureB64": base64.StdEncoding.EncodeToString(signature),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(ctx, websocket.MessageText, frame); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceAuthProofRejectsBadSignatureAndMissingChallenge(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, wsURL := directHelloGate(t, srv)
	publicKey, privateKey := newTestDeviceKey(t)
	publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey)

	// A proof before any hello is rejected without admitting the socket.
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	proof, _ := json.Marshal(map[string]any{
		"type": "hello.proof", "alg": "ed25519",
		"signatureB64": base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)),
	})
	_ = ws.Write(ctx, websocket.MessageText, proof)
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != wsCloseInvalidHello && !strings.Contains(err.Error(), "close") {
		t.Fatalf("proof before hello close = %v", err)
	}
	_ = ws.CloseNow()

	// Bad signature rejects with invalid_credential and 4401.
	ws, _, err = websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	_ = sendDeviceHello(t, ctx, ws, "bad-sig", publicKeyB64, "Laptop", nil)
	badSignature, _ := json.Marshal(map[string]any{
		"type": "hello.proof", "alg": "ed25519",
		"signatureB64": base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)),
	})
	_ = ws.Write(ctx, websocket.MessageText, badSignature)
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read rejection: %v", err)
	}
	var refusal helloRejectedWire
	if err := json.Unmarshal(data, &refusal); err != nil {
		t.Fatalf("rejection not JSON: %s", data)
	}
	if refusal.Reason != "invalid_credential" {
		t.Fatalf("bad signature refusal = %+v", refusal)
	}
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != wsCloseAuthFailed {
		t.Fatalf("bad signature close = %v", websocket.CloseStatus(err))
	}

	// Missing capability is refused before a challenge.
	ws2, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws2.CloseNow() })
	helloWithoutCapability, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "no-cap", "clientType": "browser", "protocolVersion": WSProtocolVersion,
		"device": map[string]any{"alg": "ed25519", "publicKeyB64": publicKeyB64},
	})
	_ = ws2.Write(ctx, websocket.MessageText, helloWithoutCapability)
	_, data, _ = ws2.Read(ctx)
	var noCap helloRejectedWire
	if err := json.Unmarshal(data, &noCap); err != nil || noCap.Reason != "invalid_credential" {
		t.Fatalf("missing capability refusal = %+v err=%v", noCap, err)
	}

	// Invalid key encoding is refused.
	ws3, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws3.CloseNow() })
	invalidKey, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "bad-key", "clientType": "browser", "protocolVersion": WSProtocolVersion,
		"device":       map[string]any{"alg": "ed25519", "publicKeyB64": "not-base64"},
		"capabilities": map[string]any{"deviceAuth": true},
	})
	_ = ws3.Write(ctx, websocket.MessageText, invalidKey)
	_, data, _ = ws3.Read(ctx)
	var badKey helloRejectedWire
	if err := json.Unmarshal(data, &badKey); err != nil || badKey.Reason != "invalid_credential" {
		t.Fatalf("invalid key refusal = %+v err=%v", badKey, err)
	}

	// Open daemon admits a proven unknown device as unprotected owner.
	wsOpen, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wsOpen.CloseNow() })
	openChallenge := sendDeviceHello(t, ctx, wsOpen, "open-device", publicKeyB64, "Laptop", nil)
	sendDeviceProof(t, ctx, wsOpen, openChallenge, privateKey)
	readUntilSessionType(t, ctx, wsOpen, "status", "server_info")
}

func TestDeviceAuthPasswordEnrollmentReconnectRevocation(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	srv.access.recordPasswordLogin()
	setDaemonPassword(t, srv, "hunter2")
	srv.access.recordPasswordLogin()
	ctx, wsURL := directHelloGate(t, srv)
	publicKey, privateKey := newTestDeviceKey(t)
	publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey)

	dialPasswordOnly := func(clientID string) *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.Dial(ctx, wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ws.CloseNow() })
		hello, _ := json.Marshal(map[string]any{
			"type": "hello", "clientId": clientID, "clientType": "browser", "protocolVersion": WSProtocolVersion,
			"auth": map[string]any{"kind": "password", "password": "hunter2"},
		})
		if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
			t.Fatal(err)
		}
		readUntilSessionType(t, ctx, ws, "status", "server_info")
		return ws
	}
	dialWithPassword := func(clientID string) *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.Dial(ctx, wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ws.CloseNow() })
		challenge := sendDeviceHello(t, ctx, ws, clientID, publicKeyB64, "Work Laptop", map[string]any{
			"kind": "password", "password": "hunter2",
		})
		sendDeviceProof(t, ctx, ws, challenge, privateKey)
		readUntilSessionType(t, ctx, ws, "status", "server_info")
		return ws
	}
	manageWS := dialPasswordOnly("manage-session")
	dialWithPassword("enroll-device")

	// Password enrollment creates an active owner credential visible in the account directory.
	sendSessionFrame(t, ctx, manageWS, map[string]any{
		"type": "access.accounts.list.request", "requestId": "list_1",
	})
	listPayload := readUntilSessionType(t, ctx, manageWS, "access.accounts.list.response", "")
	accounts := listPayload["accounts"].([]any)
	owner := accounts[0].(map[string]any)
	credentials := owner["credentials"].([]any)
	if len(credentials) != 1 {
		t.Fatalf("credentials after enrollment = %+v", credentials)
	}
	credential := credentials[0].(map[string]any)
	if credential["publicKeyB64"] != publicKeyB64 || credential["label"] != "Work Laptop" || credential["revokedAt"] != nil {
		t.Fatalf("enrolled credential = %+v", credential)
	}
	credentialID := credential["id"].(string)

	// The enrolled key authenticates without sending the password.
	deviceWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = deviceWS.CloseNow() })
	challenge := sendDeviceHello(t, ctx, deviceWS, "device-only", publicKeyB64, "Work Laptop", nil)
	sendDeviceProof(t, ctx, deviceWS, challenge, privateKey)
	readUntilSessionType(t, ctx, deviceWS, "status", "server_info")

	sendSessionFrame(t, ctx, deviceWS, map[string]any{
		"type": "daemon.clients.list.request", "requestId": "clients_1",
	})
	clientsPayload := readUntilSessionType(t, ctx, deviceWS, "daemon.clients.list.response", "")
	foundDeviceSession := false
	for _, raw := range clientsPayload["sessions"].([]any) {
		session := raw.(map[string]any)
		if session["clientId"] != nil {
			continue
		}
		if session["sessionId"] != nil && session["authMethod"] == "device_key" && session["credentialId"] == credentialID {
			foundDeviceSession = true
		}
	}
	if !foundDeviceSession {
		t.Fatalf("device_key session not listed: %+v", clientsPayload)
	}

	// Revoking the credential evicts its sessions and removes it from the active listing.
	sendSessionFrame(t, ctx, manageWS, map[string]any{
		"type": "access.credential.revoke.request", "requestId": "revoke_1", "credentialId": credentialID,
	})
	revokePayload := readUntilSessionType(t, ctx, manageWS, "access.credential.revoke.response", "")
	if revokePayload["revoked"] != true {
		t.Fatalf("revoke payload = %+v", revokePayload)
	}
	for {
		_, _, err := deviceWS.Read(ctx)
		if err == nil {
			continue
		}
		if websocket.CloseStatus(err) != wsCloseAuthFailed {
			t.Fatalf("revoked device close = %v", websocket.CloseStatus(err))
		}
		break
	}
	sendSessionFrame(t, ctx, manageWS, map[string]any{
		"type": "access.accounts.list.request", "requestId": "list_2",
	})
	listPayload = readUntilSessionType(t, ctx, manageWS, "access.accounts.list.response", "")
	owner = listPayload["accounts"].([]any)[0].(map[string]any)
	if credentials := owner["credentials"].([]any); len(credentials) != 0 {
		t.Fatalf("revoked credential still listed: %+v", credentials)
	}

	// A revoked device key is refused with invalid_credential.
	revokedWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = revokedWS.CloseNow() })
	challenge = sendDeviceHello(t, ctx, revokedWS, "revoked-device", publicKeyB64, "Work Laptop", nil)
	sendDeviceProof(t, ctx, revokedWS, challenge, privateKey)
	_, data, err := revokedWS.Read(ctx)
	if err != nil {
		t.Fatalf("read revoked refusal: %v", err)
	}
	var refusal helloRejectedWire
	if err := json.Unmarshal(data, &refusal); err != nil || refusal.Reason != "invalid_credential" {
		t.Fatalf("revoked credential refusal = %+v err=%v", refusal, err)
	}

	// A revoked device that also presents the password re-enrolls under a fresh credential.
	freshWS := dialWithPassword("re-enroll")
	sendSessionFrame(t, ctx, freshWS, map[string]any{
		"type": "access.accounts.list.request", "requestId": "list_3",
	})
	listPayload = readUntilSessionType(t, ctx, freshWS, "access.accounts.list.response", "")
	owner = listPayload["accounts"].([]any)[0].(map[string]any)
	if credentials := owner["credentials"].([]any); len(credentials) != 1 {
		t.Fatalf("re-enrolled credentials = %+v", credentials)
	}

	// Wrong password with an unknown device key is refused.
	otherPub, otherPriv := newTestDeviceKey(t)
	otherPubB64 := base64.StdEncoding.EncodeToString(otherPub)
	wrongWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wrongWS.CloseNow() })
	wrongChallenge := sendDeviceHello(t, ctx, wrongWS, "wrong-password", otherPubB64, "Other", map[string]any{
		"kind": "password", "password": "nope",
	})
	sendDeviceProof(t, ctx, wrongWS, wrongChallenge, otherPriv)
	_, data, err = wrongWS.Read(ctx)
	if err != nil {
		t.Fatalf("read wrong password refusal: %v", err)
	}
	var wrongRefusal helloRejectedWire
	if err := json.Unmarshal(data, &wrongRefusal); err != nil || wrongRefusal.Reason != "incorrect_password" {
		t.Fatalf("wrong password refusal = %+v err=%v", wrongRefusal, err)
	}
}

func TestDeviceAuthRefusesExpiredPasswordVersion(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	setDaemonPassword(t, srv, "hunter2")
	ctx, wsURL := directHelloGate(t, srv)
	publicKey, privateKey := newTestDeviceKey(t)
	publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey)

	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	challenge := sendDeviceHello(t, ctx, ws, "rotate-password", publicKeyB64, "Phone", map[string]any{
		"kind": "password", "password": "hunter2",
	})
	// Rotate the password while the challenge is pending; the proof must not enroll with the stale version.
	setDaemonPassword(t, srv, "hunter3")
	sendDeviceProof(t, ctx, ws, challenge, privateKey)
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read stale version refusal: %v", err)
	}
	var refusal helloRejectedWire
	if err := json.Unmarshal(data, &refusal); err != nil || refusal.Reason != "incorrect_password" {
		t.Fatalf("stale version refusal = %+v err=%v", refusal, err)
	}
}

func TestDeviceAuthServicePersistence(t *testing.T) {
	home := t.TempDir()
	svc, err := newAccessService(home, func() daemonPasswordStatus { return daemonPasswordStatus{} })
	if err != nil {
		t.Fatal(err)
	}
	owner := accessCaller{AccountID: "owner", Permissions: []string{"daemon.read"}}
	_ = owner
	pub, _ := newTestDeviceKey(t)
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	summary, accessErr := svc.enrollPasswordDevice("ed25519", pubB64, "Device A", "browser")
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	credentialID, _ := summary["id"].(string)
	reloaded, err := newAccessService(home, func() daemonPasswordStatus { return daemonPasswordStatus{} })
	if err != nil {
		t.Fatal(err)
	}
	resolved := reloaded.resolveCredentialByPublicKey(pubB64)
	if resolved == nil || resolved.Credential.ID != credentialID || resolved.Account.ID != "owner" {
		t.Fatalf("reloaded credential = %+v", resolved)
	}
	if _, err := reloaded.enrollPasswordDevice("ed25519", pubB64, "Device B", "browser"); err != nil {
		t.Fatal(err)
	}
	// Re-enrolling an existing active key updates the label instead of creating a duplicate.
	reloaded.mu.Lock()
	count := len(reloaded.state.Credentials)
	label := reloaded.state.Credentials[0].Label
	reloaded.mu.Unlock()
	if count != 1 || label != "Device B" {
		t.Fatalf("credentials after re-enroll = %d label=%q", count, label)
	}
	if ok, accessErr := reloaded.revokeCredential(accessCaller{AccountID: "owner", Permissions: []string{"access.manage"}}, credentialID); accessErr != nil || !ok {
		t.Fatalf("revoke = %v err=%v", ok, accessErr)
	}
	reloaded2, err := newAccessService(home, func() daemonPasswordStatus { return daemonPasswordStatus{} })
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded2.resolveCredentialByPublicKey(pubB64); got == nil || got.Credential.RevokedAt == nil {
		t.Fatalf("revoked state not persisted: %+v", got)
	}
	device, reason, _ := reloaded2.admissionCredential(credentialID, pubB64)
	refused := device == nil && reason == "invalid_credential"
	if !refused {
		t.Fatalf("expected revoked credential refusal after reopen, got reason %q", reason)
	}
}

func TestDeviceAuthPolicyAndPasswordChangesEnrollCallerDevice(t *testing.T) {
	for _, change := range []string{"policy", "password"} {
		t.Run(change, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			ctx, wsURL := directHelloGate(t, srv)
			publicKey, privateKey := newTestDeviceKey(t)
			publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey)
			ws, _, err := websocket.Dial(ctx, wsURL, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ws.CloseNow() })
			challenge := sendDeviceHello(t, ctx, ws, "owner-open-"+change, publicKeyB64, "Laptop", nil)
			sendDeviceProof(t, ctx, ws, challenge, privateKey)
			readUntilSessionType(t, ctx, ws, "status", "server_info")

			if change == "policy" {
				sendSessionFrame(t, ctx, ws, map[string]any{
					"type": "access.policy.set.request", "requestId": "policy_1", "mode": "protected",
				})
				policyPayload := readUntilSessionType(t, ctx, ws, "access.policy.set.response", "")
				if enrolledID, _ := policyPayload["enrolledCredentialId"].(string); enrolledID == "" {
					t.Fatalf("policy response did not enroll caller device: %+v", policyPayload)
				}
			} else {
				sendSessionFrame(t, ctx, ws, map[string]any{
					"type": "daemon.auth.password.set.request", "requestId": "pw_1", "password": "hunter22",
				})
				readUntilSessionType(t, ctx, ws, "daemon.auth.password.set.response", "")
			}

			sendSessionFrame(t, ctx, ws, map[string]any{
				"type": "access.accounts.list.request", "requestId": "list_1",
			})
			listPayload := readUntilSessionType(t, ctx, ws, "access.accounts.list.response", "")
			owner := listPayload["accounts"].([]any)[0].(map[string]any)
			credentials := owner["credentials"].([]any)
			if len(credentials) != 1 || credentials[0].(map[string]any)["publicKeyB64"] != publicKeyB64 {
				t.Fatalf("caller device was not enrolled: %+v", credentials)
			}
			credentialID := credentials[0].(map[string]any)["id"].(string)

			sendSessionFrame(t, ctx, ws, map[string]any{
				"type": "daemon.clients.list.request", "requestId": "clients_1",
			})
			clientsPayload := readUntilSessionType(t, ctx, ws, "daemon.clients.list.response", "")
			for _, raw := range clientsPayload["sessions"].([]any) {
				session := raw.(map[string]any)
				if session["credentialId"] != credentialID {
					t.Fatalf("caller session did not adopt enrolled credential: %+v", session)
				}
			}

			// The enrolled device reconnects with its device key alone, even with access control on.
			reconnect, _, err := websocket.Dial(ctx, wsURL, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = reconnect.CloseNow() })
			challenge = sendDeviceHello(t, ctx, reconnect, "reconnect-"+change, publicKeyB64, "Laptop", nil)
			sendDeviceProof(t, ctx, reconnect, challenge, privateKey)
			readUntilSessionType(t, ctx, reconnect, "status", "server_info")
		})
	}
}
