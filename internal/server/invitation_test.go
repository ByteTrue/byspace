package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/authz"
)

func TestInvitationServiceCreateListRevokeHashAndExpiry(t *testing.T) {
	home := t.TempDir()
	svc, err := newAccessService(home, func() daemonPasswordStatus { return daemonPasswordStatus{} })
	if err != nil {
		t.Fatal(err)
	}
	owner := accessCaller{AccountID: "owner", Permissions: authz.OwnerPermissions()}
	expires := int64(600_000)
	created, accessErr := svc.createInvitation(owner, invitationCreateInput{
		TargetKind: "new_account", TargetLabel: " Alice ",
		TargetPermissions: []string{"workspace.read"}, ExpiresInMs: &expires,
	})
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	token, _ := created["token"].(string)
	if !strings.HasPrefix(token, "byspace_inv_") {
		t.Fatalf("token = %q", token)
	}
	invitation := created["invitation"].(map[string]any)
	if invitation["targetKind"] != "new_account" || invitation["targetLabel"] != "Alice" ||
		invitation["createdByAccountId"] != "owner" {
		t.Fatalf("invitation = %+v", invitation)
	}
	if perms := invitation["targetPermissions"].([]string); len(perms) != 1 || perms[0] != "workspace.read" {
		t.Fatalf("targetPermissions = %+v", invitation["targetPermissions"])
	}

	raw, err := os.ReadFile(filepath.Join(home, "access.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), token) {
		t.Fatalf("access.json persisted the raw invitation token")
	}
	sum := sha256.Sum256([]byte(token))
	if !strings.Contains(string(raw), hex.EncodeToString(sum[:])) {
		t.Fatalf("access.json missing token hash")
	}

	list, accessErr := svc.listInvitations(owner)
	if accessErr != nil || len(list) != 1 {
		t.Fatalf("list invitations = %+v err=%v", list, accessErr)
	}
	listed := list[0]
	if listed["id"] != invitation["id"] || listed["targetLabel"] != "Alice" {
		t.Fatalf("listed invitation = %+v", listed)
	}
	snapshot, accessErr := svc.listAccounts(owner)
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	if invitations, ok := snapshot["invitations"].([]map[string]any); !ok || len(invitations) != 1 {
		t.Fatalf("accounts snapshot invitations = %+v", snapshot)
	}
	collaborator := accessCaller{AccountID: "owner", Permissions: []string{"workspace.read"}}
	if _, _, err := svc.setPolicy(owner, strPtr("open"), nil); err != nil {
		t.Fatal(err)
	}
	if _, accessErr := svc.listInvitations(collaborator); accessErr == nil || accessErr.code != "permission_denied" {
		t.Fatalf("non-manager list error = %v", accessErr)
	}
	if _, accessErr := svc.createInvitation(collaborator, invitationCreateInput{
		TargetKind: "new_account", TargetLabel: "Bob", TargetPermissions: []string{"workspace.read"},
	}); accessErr == nil || accessErr.code != "permission_denied" {
		t.Fatalf("non-manager create error = %v", accessErr)
	}

	revoked, accessErr := svc.revokeInvitation(owner, invitation["id"].(string))
	if accessErr != nil || !revoked {
		t.Fatalf("revoke = %v err=%v", revoked, accessErr)
	}
	if revoked, _ := svc.revokeInvitation(owner, invitation["id"].(string)); revoked {
		t.Fatal("second revoke must be false")
	}
	if _, reason, _ := svc.redeemInvitation(token, "pub", "Device", "browser"); reason != "invalid_invite" {
		t.Fatalf("revoked redeem reason = %q", reason)
	}

	// Expired invitations are not listed and report invite_expired on redemption.
	epoch := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := &updateTestClock{now: epoch}
	svc.now = clock.Now
	short := int64(1)
	expiring, accessErr := svc.createInvitation(owner, invitationCreateInput{
		TargetKind: "new_account", TargetLabel: "Expired",
		TargetPermissions: []string{"workspace.read"}, ExpiresInMs: &short,
	})
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	clock.Advance(time.Millisecond)
	if list, _ := svc.listInvitations(owner); len(list) != 0 {
		t.Fatalf("expired invitation listed: %+v", list)
	}
	if _, reason, _ := svc.redeemInvitation(expiring["token"].(string), "pub2", "Device", "browser"); reason != "invite_expired" {
		t.Fatalf("expired redeem reason = %q", reason)
	}

	// Validation rules.
	if _, accessErr := svc.createInvitation(owner, invitationCreateInput{
		TargetKind: "new_account", TargetLabel: "Bad", TargetPermissions: []string{"workspace.read"},
		ExpiresInMs: accessInt64Ptr(0),
	}); accessErr == nil || accessErr.code != "invalid_input" {
		t.Fatalf("zero ttl error = %v", accessErr)
	}
	if _, accessErr := svc.createInvitation(owner, invitationCreateInput{
		TargetKind: "new_account", TargetLabel: "Bad", TargetPermissions: []string{"workspace.read"},
		ExpiresInMs: accessInt64Ptr(maxInvitationTTLMs + 1),
	}); accessErr == nil || accessErr.code != "invalid_input" {
		t.Fatalf("too long ttl error = %v", accessErr)
	}
	if _, accessErr := svc.createInvitation(owner, invitationCreateInput{
		TargetKind: "existing_account", TargetAccountID: "missing",
	}); accessErr == nil || accessErr.code != "account_not_found" {
		t.Fatalf("missing target error = %v", accessErr)
	}
}

func accessInt64Ptr(value int64) *int64 { return &value }

func TestInvitationRedemptionRules(t *testing.T) {
	svc, err := newAccessService(t.TempDir(), func() daemonPasswordStatus { return daemonPasswordStatus{} })
	if err != nil {
		t.Fatal(err)
	}
	owner := accessCaller{AccountID: "owner", Permissions: authz.OwnerPermissions()}
	created, accessErr := svc.createInvitation(owner, invitationCreateInput{
		TargetKind: "new_account", TargetLabel: "Alice",
		TargetPermissions: []string{"workspace.read", "workspace.write"},
	})
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	token := created["token"].(string)
	firstPub := accessTestPublicKey(t)
	redemption, reason, message := svc.redeemInvitation(token, firstPub, "Alice laptop", "browser")
	if reason != "" || redemption == nil {
		t.Fatalf("redeem failed reason=%q message=%q", reason, message)
	}
	if redemption.Account.Label != "Alice" || redemption.Credential["accountId"] != redemption.Account.ID {
		t.Fatalf("redemption = %+v", redemption)
	}
	if accessContainsString(redemption.Account.Permissions, "access.manage") {
		t.Fatalf("new account got access.manage: %+v", redemption.Account.Permissions)
	}
	if _, reason, _ := svc.redeemInvitation(token, accessTestPublicKey(t), "Other", "browser"); reason != "invalid_invite" {
		t.Fatalf("reused invite reason = %q", reason)
	}

	// Device key conflicts with another account are invalid_credential.
	existing, accessErr := svc.createInvitation(owner, invitationCreateInput{
		TargetKind: "existing_account", TargetAccountID: "owner",
	})
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	if _, reason, _ := svc.redeemInvitation(existing["token"].(string), firstPub, "Conflict", "browser"); reason != "invalid_credential" {
		t.Fatalf("conflicting key reason = %q", reason)
	}

	// A revoked target account refuses redemption with account_revoked.
	target, _, accessErr := svc.upsertExternalAccount(owner, externalAccountInput{
		Provider: "test", Subject: "bob", Label: "Bob", Permissions: []string{"workspace.read"},
	})
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	bobID := target["account"].(map[string]any)["id"].(string)
	bobInvite, accessErr := svc.createInvitation(owner, invitationCreateInput{
		TargetKind: "existing_account", TargetAccountID: bobID,
	})
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	if _, accessErr := svc.revokeAccount(owner, bobID); accessErr != nil {
		t.Fatal(accessErr)
	}
	if _, reason, _ := svc.redeemInvitation(bobInvite["token"].(string), accessTestPublicKey(t), "Bob", "browser"); reason != "account_revoked" {
		t.Fatalf("revoked account invite reason = %q", reason)
	}

	// An issuer that lost its authority can no longer redeem its invitations.
	manager, _, accessErr := svc.upsertExternalAccount(owner, externalAccountInput{
		Provider: "test", Subject: "manager", Label: "Manager",
		Permissions: []string{"access.manage", "workspace.read"},
	})
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	managerID := manager["account"].(map[string]any)["id"].(string)
	managerCaller := accessCaller{AccountID: managerID, Permissions: []string{"access.manage", "workspace.read"}}
	managerInvite, accessErr := svc.createInvitation(managerCaller, invitationCreateInput{
		TargetKind: "new_account", TargetLabel: "Carol", TargetPermissions: []string{"workspace.read"},
	})
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	// The manager cannot grant permissions it does not hold, nor invite the owner.
	if _, accessErr := svc.createInvitation(managerCaller, invitationCreateInput{
		TargetKind: "new_account", TargetLabel: "Bad", TargetPermissions: []string{"workspace.write"},
	}); accessErr == nil || accessErr.code != "permission_denied" {
		t.Fatalf("ceiling error = %v", accessErr)
	}
	if _, accessErr := svc.createInvitation(managerCaller, invitationCreateInput{
		TargetKind: "existing_account", TargetAccountID: "owner",
	}); accessErr == nil || accessErr.code != "permission_denied" {
		t.Fatalf("owner invite error = %v", accessErr)
	}
	managerPerms := []string{"workspace.read"}
	if _, accessErr := svc.updateAccount(owner, accountUpdateInput{
		AccountID: managerID, Permissions: managerPerms, HasPerms: true,
	}); accessErr != nil {
		t.Fatal(accessErr)
	}
	if _, reason, _ := svc.redeemInvitation(managerInvite["token"].(string), accessTestPublicKey(t), "Carol", "browser"); reason != "invalid_invite" {
		t.Fatalf("downgraded issuer invite reason = %q", reason)
	}
}

func TestInvitationConcurrentRedemptionPersistsOneDevice(t *testing.T) {
	home := t.TempDir()
	open := func() *accessService {
		t.Helper()
		svc, err := newAccessService(home, nil)
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	svc := open()
	permissions := authz.OwnerPermissions()
	owner := accessCaller{AccountID: "owner", Permissions: permissions}
	invitation, err := svc.createInvitation(owner, invitationCreateInput{
		TargetKind: "new_account", TargetLabel: "Reader", TargetPermissions: []string{"workspace.read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	token := invitation["token"].(string)
	type outcome struct {
		key      string
		admitted *invitationRedemption
		reason   string
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	first, second := accessTestPublicKey(t), accessTestPublicKey(t)
	for _, key := range []string{first, second} {
		go func() {
			<-start
			admitted, reason, _ := svc.redeemInvitation(token, key, "Reader", "browser")
			results <- outcome{key, admitted, reason}
		}()
	}
	close(start)
	winner, other := <-results, <-results
	if winner.admitted == nil {
		winner, other = other, winner
	}
	successful := winner.admitted != nil && winner.reason == ""
	if !successful {
		t.Fatalf("no successful redemption: %q, %q", winner.reason, other.reason)
	}
	refused := other.admitted == nil && other.reason == "invalid_invite"
	if !refused {
		t.Fatalf("expected one refused redemption, got reason %q", other.reason)
	}
	reopened := open()
	device, reason, _ := reopened.admissionCredential("", winner.key)
	sameAccount := device != nil && device.Account.ID == winner.admitted.Account.ID
	if !sameAccount {
		t.Fatalf("winning device not admitted after reopen: %q", reason)
	}
	if reopened.resolveCredentialByPublicKey(other.key) != nil {
		t.Fatal("second device also persisted")
	}
}

func accessTestPublicKey(t *testing.T) string {
	t.Helper()
	publicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(publicKey)
}

func dialInviteHello(t *testing.T, ctx context.Context, wsURL, clientID, inviteToken string, publicKeyB64 string, privateKey ed25519.PrivateKey) *websocket.Conn {
	t.Helper()
	ws, challenge := beginInviteHello(t, ctx, wsURL, clientID, inviteToken, publicKeyB64)
	sendDeviceProof(t, ctx, ws, challenge, privateKey)
	return ws
}

func beginInviteHello(t *testing.T, ctx context.Context, wsURL, clientID, inviteToken, publicKeyB64 string) (*websocket.Conn, deviceChallengeWire) {
	t.Helper()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	hello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": clientID, "clientType": "browser", "protocolVersion": WSProtocolVersion,
		"invite":       inviteToken,
		"device":       map[string]any{"alg": "ed25519", "publicKeyB64": publicKeyB64, "label": "Invited device"},
		"capabilities": map[string]any{"deviceAuth": true},
	})
	if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read invite challenge: %v", err)
	}
	return ws, decodeDeviceChallenge(t, string(data))
}

func TestInvitationHelloRedemptionOverWebSocket(t *testing.T) {
	clearAdmissionOverrides(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	epoch := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := &updateTestClock{now: epoch}
	srv.access.mu.Lock()
	srv.access.now = clock.Now
	srv.access.mu.Unlock()
	ctx, wsURL := directHelloGate(t, srv)
	ownerWS := dialOpenSession(t, ctx, wsURL, "owner-invite")

	// Owner creates a new-account invitation over RPC.
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.invitation.create.request", "requestId": "invite_1",
		"targetKind": "new_account", "targetLabel": "Alice",
		"targetPermissions": []string{"workspace.read", "workspace.write"},
		"expiresInMs":       600_000,
	})
	created := readUntilSessionType(t, ctx, ownerWS, "access.invitation.create.response", "")
	token, _ := created["token"].(string)
	invitation := created["invitation"].(map[string]any)
	if token == "" || invitation["targetLabel"] != "Alice" {
		t.Fatalf("create response = %+v", created)
	}

	// Accounts list includes pending invitations for managers.
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.accounts.list.request", "requestId": "list_1",
	})
	listPayload := readUntilSessionType(t, ctx, ownerWS, "access.accounts.list.response", "")
	if invitations := listPayload["invitations"].([]any); len(invitations) != 1 {
		t.Fatalf("accounts list invitations = %+v", listPayload)
	}

	// Hello with an invite but no device key is refused.
	raw, noDeviceWS, _ := writeHelloAndRead(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "invite-no-device", "clientType": "browser", "protocolVersion": WSProtocolVersion,
		"invite": token,
	})
	var noDevice helloRejectedWire
	if err := json.Unmarshal([]byte(raw), &noDevice); err != nil || noDevice.Reason != "invalid_invite" {
		t.Fatalf("invite without device refusal = %+v err=%v", noDevice, err)
	}
	_ = noDeviceWS.CloseNow()

	// A stale challenge must leave the invitation available for a fresh proof.
	publicKey, privateKey := newTestDeviceKey(t)
	publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey)
	previous, stale := beginInviteHello(t, ctx, wsURL, "alice-device", token, publicKeyB64)
	_ = previous.CloseNow()
	unverified, _ := beginInviteHello(t, ctx, wsURL, "alice-device", token, publicKeyB64)
	sendDeviceProof(t, ctx, unverified, stale, privateKey)
	_, rejection, err := unverified.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var refused helloRejectedWire
	err = json.Unmarshal(rejection, &refused)
	staleRejected := err == nil && refused.Reason == "invalid_credential"
	if !staleRejected {
		t.Fatalf("unverified device refusal = %q, err = %v", refused.Reason, err)
	}

	aliceWS := dialInviteHello(t, ctx, wsURL, "alice-device", token, publicKeyB64, privateKey)
	readUntilSessionType(t, ctx, aliceWS, "status", "server_info")

	sendSessionFrame(t, ctx, aliceWS, map[string]any{"type": "access.status.get.request", "requestId": "status_alice"})
	status := readUntilSessionType(t, ctx, aliceWS, "access.status.get.response", "")
	current := status["currentAccount"].(map[string]any)
	if current["id"] == "owner" || current["label"] != "Alice" {
		t.Fatalf("alice current account = %+v", current)
	}
	if current["permissions"] == nil || !strings.Contains(strings.Join(toStrings(current["permissions"].([]any)), ","), "workspace.read") {
		t.Fatalf("alice permissions = %+v", current["permissions"])
	}
	sendSessionFrame(t, ctx, aliceWS, map[string]any{"type": "access.accounts.list.request", "requestId": "alice_list"})
	aliceList := readUntilSessionType(t, ctx, aliceWS, "access.accounts.list.response", "")
	if _, leaked := aliceList["invitations"]; leaked {
		t.Fatalf("non-manager received invitations: %+v", aliceList)
	}
	if _, leaked := aliceList["accounts"].([]any)[0].(map[string]any)["permissions"]; leaked {
		t.Fatalf("non-manager received account permissions: %+v", aliceList)
	}

	// The invite is single-use; consuming it removes it from the owner's directory.
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.accounts.list.request", "requestId": "list_2",
	})
	listPayload = readUntilSessionType(t, ctx, ownerWS, "access.accounts.list.response", "")
	if invitations := listPayload["invitations"].([]any); len(invitations) != 0 {
		t.Fatalf("consumed invitation still listed: %+v", listPayload)
	}
	accounts := listPayload["accounts"].([]any)
	foundAlice := false
	for _, raw := range accounts {
		entry := raw.(map[string]any)
		if entry["label"] == "Alice" {
			foundAlice = true
			credentials := entry["credentials"].([]any)
			if len(credentials) != 1 || credentials[0].(map[string]any)["publicKeyB64"] != publicKeyB64 {
				t.Fatalf("alice credential = %+v", credentials)
			}
		}
	}
	if !foundAlice {
		t.Fatalf("invited account missing from directory: %+v", accounts)
	}

	// Reusing the invite reports invalid_invite.
	reusedPub, reusedPriv := newTestDeviceKey(t)
	reusedWS := dialInviteHello(t, ctx, wsURL, "reuse-device", token, base64.StdEncoding.EncodeToString(reusedPub), reusedPriv)
	_, data, err := reusedWS.Read(ctx)
	if err != nil {
		t.Fatalf("read reused invite refusal: %v", err)
	}
	var reused helloRejectedWire
	if err := json.Unmarshal(data, &reused); err != nil || reused.Reason != "invalid_invite" {
		t.Fatalf("reused invite refusal = %+v err=%v", reused, err)
	}

	// Expired invite reports invite_expired.
	short := int64(1)
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.invitation.create.request", "requestId": "invite_short",
		"targetKind": "new_account", "targetLabel": "Expired",
		"targetPermissions": []string{"workspace.read"},
		"expiresInMs":       short,
	})
	expiredCreated := readUntilSessionType(t, ctx, ownerWS, "access.invitation.create.response", "")
	expiredToken := expiredCreated["token"].(string)
	clock.Advance(time.Millisecond)
	expiredPub, expiredPriv := newTestDeviceKey(t)
	expiredWS := dialInviteHello(t, ctx, wsURL, "expired-device", expiredToken, base64.StdEncoding.EncodeToString(expiredPub), expiredPriv)
	_, data, err = expiredWS.Read(ctx)
	if err != nil {
		t.Fatalf("read expired invite refusal: %v", err)
	}
	var expired helloRejectedWire
	if err := json.Unmarshal(data, &expired); err != nil || expired.Reason != "invite_expired" {
		t.Fatalf("expired invite refusal = %+v err=%v", expired, err)
	}
}

func toStrings(values []any) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if text, ok := value.(string); ok {
			out = append(out, text)
		}
	}
	return out
}
