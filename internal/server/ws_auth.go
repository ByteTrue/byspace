package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/authz"
)

// WebSocket admission follows the upstream model: the socket opens first and the
// client's hello carries the credential. A rejection is a structured frame so
// the app can show a password prompt or an identity warning instead of guessing
// from a bare close code.

const (
	wsCloseAuthFailed    = 4401
	wsCloseTryAgainLater = 1013
)

type helloAuthPayload struct {
	Kind     string `json:"kind"`
	Password string `json:"password"`
	Token    string `json:"token"`
}

type helloClientInfo struct {
	Name        string `json:"name"`
	Platform    string `json:"platform"`
	AppKind     string `json:"appKind"`
	OSName      string `json:"osName"`
	OSVersion   string `json:"osVersion"`
	DeviceModel string `json:"deviceModel"`
	BrowserName string `json:"browserName"`
}

type helloDevicePayload struct {
	Alg          string `json:"alg"`
	PublicKeyB64 string `json:"publicKeyB64"`
	Label        string `json:"label"`
}

type helloCapabilitiesPayload struct {
	DeviceAuth bool `json:"deviceAuth"`
}

type helloProducerPayload struct {
	ServerID string `json:"serverId"`
	SourceID string `json:"sourceId"`
}

type helloEnvelope struct {
	Type               string                    `json:"type"`
	ClientID           string                    `json:"clientId"`
	ClientType         string                    `json:"clientType"`
	ProtocolVersion    int                       `json:"protocolVersion"`
	AppVersion         string                    `json:"appVersion"`
	ClientInfo         *helloClientInfo          `json:"clientInfo"`
	Auth               *helloAuthPayload         `json:"auth"`
	Invite             string                    `json:"invite"`
	Device             *helloDevicePayload       `json:"device"`
	Capabilities       *helloCapabilitiesPayload `json:"capabilities"`
	HostLink           bool                      `json:"hostLink"`
	Routed             bool                      `json:"routed"`
	Producer           *helloProducerPayload     `json:"producer"`
	SessionPermissions []string                  `json:"sessionPermissions"`
}

// acceptedAuthMethods lists the credential kinds a client may retry with after a refusal.
func (s *Server) acceptedAuthMethods(reason string) []string {
	passwordConfigured := s.daemonPasswordHash() != ""
	switch reason {
	case "password_required", "incorrect_password":
		return []string{"password"}
	case "auth_required", "invalid_credential":
		if passwordConfigured {
			return []string{"password", "device_auth", "invite"}
		}
		return []string{"device_auth", "invite"}
	case "invalid_invite", "invite_expired":
		return []string{"invite"}
	case "account_revoked":
		return []string{"device_auth", "invite"}
	default:
		return []string{}
	}
}

func (s *Server) rejectHello(
	ctx context.Context,
	sink frameSink,
	reason string,
	accepts []string,
	message string,
) {
	if accepts == nil {
		accepts = []string{}
	}
	frame := map[string]any{
		"type":    "hello.rejected",
		"reason":  reason,
		"accepts": accepts,
	}
	if strings.TrimSpace(message) != "" {
		frame["message"] = message
	}
	if encoded, err := json.Marshal(frame); err == nil {
		_ = sink.SendText(ctx, string(encoded))
	}
	code := websocket.StatusCode(wsCloseAuthFailed)
	closeReason := "Incorrect password"
	switch reason {
	case "password_required":
		closeReason = "Password required"
	case "incompatible_protocol":
		code = websocket.StatusCode(wsCloseIncompatibleProto)
		closeReason = "Incompatible protocol version"
	case "auth_required":
		closeReason = "Authentication required"
	case "invalid_credential":
		closeReason = "Invalid credential"
	case "invalid_invite":
		closeReason = "Invalid invite"
	case "invite_expired":
		closeReason = "Invite expired"
	case "account_revoked":
		closeReason = "Account revoked"
	}
	_ = sink.Close(code, closeReason)
	slog.Info("ws hello rejected", "reason", reason)
}

type helloAdmission struct {
	method              string
	principal           string
	accountID           string
	accountLabel        string
	credentialID        string
	agentID             string
	agentCredentialHash string
	provenPublicKeyB64  string
	provenLabel         string
	provenClientType    string
	permissions         []string
	passwordVersion     uint64
}

type helloRefusal struct {
	reason  string
	accepts []string
	message string
}

func (s *Server) admitHelloCredential(
	sink frameSink,
	auth *helloAuthPayload,
	hash string,
	relay bool,
	policyProtected bool,
) (helloAdmission, *helloRefusal) {
	passwordVersion := passwordVersionOf(s)
	if auth == nil {
		if policyProtected && hash == "" {
			return helloAdmission{}, &helloRefusal{
				reason:  "auth_required",
				message: "Authentication required",
			}
		}
		if relay && hash == "" {
			return helloAdmission{}, &helloRefusal{
				reason:  "auth_required",
				message: "This host has no daemon password set.",
			}
		}
		if relay || hash != "" {
			return helloAdmission{}, &helloRefusal{
				reason:  "password_required",
				accepts: []string{"password"},
				message: "Daemon password required",
			}
		}
		return helloAdmission{method: "unprotected", principal: "owner", permissions: authz.OwnerPermissions(), passwordVersion: passwordVersion}, nil
	}

	kind := strings.TrimSpace(auth.Kind)
	if kind == "agentCredential" {
		token := auth.Token
		if token != "" {
			if agentID, ok := s.agentIDForCredential(token); ok {
				return helloAdmission{
					method:              "agent_credential",
					principal:           "agent:" + agentID,
					agentID:             agentID,
					agentCredentialHash: agentCredentialHash(token),
					permissions:         append([]string(nil), agentCredentialPermissions...),
					passwordVersion:     passwordVersion,
				}, nil
			}
		}
		return helloAdmission{}, &helloRefusal{reason: "invalid_credential", message: "Invalid agent credential"}
	}
	if kind != "password" {
		return helloAdmission{}, &helloRefusal{
			reason:  "invalid_credential",
			message: "Unsupported authentication method",
		}
	}
	token := auth.Password
	if hash == "" {
		if relay {
			return helloAdmission{}, &helloRefusal{
				reason:  "auth_required",
				message: "This host has no daemon password set.",
			}
		}
		if policyProtected {
			return helloAdmission{}, &helloRefusal{
				reason:  "auth_required",
				message: "Authentication required",
			}
		}
		return helloAdmission{method: "unprotected", principal: "owner", permissions: authz.OwnerPermissions(), passwordVersion: passwordVersion}, nil
	}
	if token == "" {
		return helloAdmission{}, &helloRefusal{
			reason:  "password_required",
			accepts: []string{"password"},
			message: "Daemon password required",
		}
	}
	if verification := s.verifyDaemonPassword(s.sinkPasswordSource(sink), token); verification.Throttled {
		return helloAdmission{}, &helloRefusal{reason: "throttled", message: "Too many password attempts"}
	} else if !verification.OK {
		return helloAdmission{}, &helloRefusal{reason: "incorrect_password", accepts: []string{"password"}, message: "Incorrect password"}
	}
	return helloAdmission{method: "password", principal: "owner", permissions: authz.OwnerPermissions(), passwordVersion: passwordVersion}, nil
}

// handleHello admits or refuses a socket, sending server_info on admission.
func (s *Server) handleHello(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var hello helloEnvelope
	if err := json.Unmarshal(raw, &hello); err != nil {
		_ = sink.Close(websocket.StatusCode(wsCloseInvalidHello), "Invalid hello")
		return
	}
	if hello.ProtocolVersion != WSProtocolVersion {
		s.rejectHello(ctx, sink, "incompatible_protocol", nil, "Incompatible protocol version")
		return
	}
	if strings.TrimSpace(hello.ClientID) == "" {
		_ = sink.Close(websocket.StatusCode(wsCloseInvalidHello), "Invalid hello")
		return
	}
	if s.pendingChallengeExists(sink) {
		_ = sink.Close(websocket.StatusCode(wsCloseInvalidHello), "Session message before hello")
		return
	}

	owner := s.sinkIsOwner(sink)
	relay := !owner && s.relayAuthIsPending(sink)
	if owner {
		s.finalizeHello(ctx, sink, hello, true, relay, helloAdmission{
			method: "owner_ipc", principal: "owner", accountID: "owner",
			permissions: authz.OwnerPermissions(),
		})
		return
	}
	if hello.Auth != nil && strings.TrimSpace(hello.Auth.Kind) == "agentCredential" {
		admission, refusal := s.admitHelloCredential(sink, hello.Auth, s.daemonPasswordHash(), relay, s.access != nil && s.access.isProtected())
		if refusal != nil {
			s.rejectWithHelloRefusal(ctx, sink, refusal)
			return
		}
		s.finalizeHello(ctx, sink, hello, false, relay, admission)
		return
	}
	if hello.Device != nil {
		s.issueHelloDeviceChallenge(ctx, sink, hello)
		return
	}
	if hello.Invite != "" {
		s.rejectHello(ctx, sink, "invalid_invite", s.acceptedAuthMethods("invalid_invite"), "Device authentication is required to redeem an invitation")
		return
	}
	admission, refusal := s.admitHelloCredential(sink, hello.Auth, s.daemonPasswordHash(), relay, s.access != nil && s.access.isProtected())
	if refusal != nil {
		s.rejectWithHelloRefusal(ctx, sink, refusal)
		return
	}
	s.finalizeHello(ctx, sink, hello, false, relay, admission)
}

func (s *Server) rejectWithHelloRefusal(ctx context.Context, sink frameSink, refusal *helloRefusal) {
	if refusal.reason == "throttled" {
		_ = sink.Close(websocket.StatusCode(wsCloseTryAgainLater), "Too many password attempts")
		return
	}
	accepts := refusal.accepts
	if len(accepts) == 0 {
		accepts = s.acceptedAuthMethods(refusal.reason)
	}
	s.rejectHello(ctx, sink, refusal.reason, accepts, refusal.message)
}

func (s *Server) issueHelloDeviceChallenge(ctx context.Context, sink frameSink, hello helloEnvelope) {
	if hello.Device == nil {
		s.rejectHello(ctx, sink, "invalid_credential", s.acceptedAuthMethods("invalid_credential"), "Invalid device public key")
		return
	}
	if hello.Capabilities == nil || !hello.Capabilities.DeviceAuth {
		s.rejectHello(ctx, sink, "invalid_credential", s.acceptedAuthMethods("invalid_credential"), "device_auth capability is required when sending device credentials")
		return
	}
	if hello.Device.Alg != "ed25519" || !isValidEd25519PublicKeyB64(hello.Device.PublicKeyB64) {
		s.rejectHello(ctx, sink, "invalid_credential", s.acceptedAuthMethods("invalid_credential"), "Invalid device public key")
		return
	}
	nonce, err := newDeviceChallengeNonce()
	if err != nil {
		_ = sink.Close(websocket.StatusCode(wsCloseTryAgainLater), "Internal error")
		return
	}
	label := sanitizeDeviceLabel(hello.Device.Label, normalizeClientType(hello.ClientType))
	s.storePendingChallenge(sink, &pendingHelloChallenge{
		passwordSource: s.sinkPasswordSource(sink),
		nonce:          nonce, hello: hello,
		devicePublicKeyB64: hello.Device.PublicKeyB64,
		deviceLabel:        label,
		passwordVersion:    passwordVersionOf(s),
	})
	encoded, err := json.Marshal(map[string]any{
		"type":               "hello.challenge",
		"nonce":              nonce,
		"daemonPublicKeyB64": s.pubKeyB64,
		"serverId":           s.serverID,
	})
	if err == nil {
		_ = sink.SendText(ctx, string(encoded))
	}
}

func (s *Server) handleHelloProof(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var proof struct {
		Type         string `json:"type"`
		Alg          string `json:"alg"`
		SignatureB64 string `json:"signatureB64"`
	}
	if err := json.Unmarshal(raw, &proof); err != nil {
		_ = sink.Close(websocket.StatusCode(wsCloseInvalidHello), "Invalid hello.proof")
		return
	}
	pending := s.takePendingChallenge(sink)
	if pending == nil {
		if s.sinkAdmitted(sink) {
			return
		}
		_ = sink.Close(websocket.StatusCode(wsCloseInvalidHello), "Invalid hello.proof")
		return
	}
	transcript := buildDeviceAuthTranscript(s.serverID, s.pubKeyB64, pending.nonce)
	if proof.Alg != "ed25519" ||
		!verifyEd25519DeviceSignature(pending.devicePublicKeyB64, proof.SignatureB64, transcript) {
		s.rejectHello(ctx, sink, "invalid_credential", s.acceptedAuthMethods("invalid_credential"), "Device signature verification failed")
		return
	}
	relay := !s.sinkIsOwner(sink) && s.relayAuthIsPending(sink)
	admission, refusal, throttled := s.resolveProvenDeviceAdmission(pending, relay)
	if throttled {
		_ = sink.Close(websocket.StatusCode(wsCloseTryAgainLater), "Too many password attempts")
		return
	}
	if refusal != nil {
		s.rejectWithHelloRefusal(ctx, sink, refusal)
		return
	}
	s.finalizeHello(ctx, sink, pending.hello, false, relay, admission)
}

func (s *Server) resolveProvenDeviceAdmission(pending *pendingHelloChallenge, relay bool) (helloAdmission, *helloRefusal, bool) {
	hello := pending.hello
	passwordConfigured := s.daemonPasswordHash() != ""
	passwordVersion := passwordVersionOf(s)
	withDevice := func(admission helloAdmission) helloAdmission {
		admission.provenPublicKeyB64 = pending.devicePublicKeyB64
		admission.provenLabel = pending.deviceLabel
		admission.provenClientType = normalizeClientType(hello.ClientType)
		admission.passwordVersion = passwordVersion
		return admission
	}
	verifyIncludedPassword := func() (*helloRefusal, bool) {
		if hello.Auth == nil {
			return &helloRefusal{reason: "password_required", accepts: []string{"password"}, message: "Daemon password required"}, false
		}
		if hello.Auth.Kind != "password" {
			return &helloRefusal{reason: "incorrect_password", accepts: []string{"password"}, message: "Incorrect password"}, false
		}
		verification := s.verifyDaemonPassword(pending.passwordSource, hello.Auth.Password)
		if verification.Throttled {
			return &helloRefusal{reason: "throttled", message: "Too many password attempts"}, true
		}
		if !verification.OK || (passwordVersionOf(s) != pending.passwordVersion && s.daemonPasswordHash() != "") {
			return &helloRefusal{reason: "incorrect_password", accepts: []string{"password"}, message: "Incorrect password"}, false
		}
		return nil, false
	}
	enrollOwner := func() (helloAdmission, *helloRefusal, bool) {
		if hello.Auth == nil {
			return helloAdmission{}, &helloRefusal{reason: "password_required", accepts: []string{"password"}, message: "Daemon password required"}, false
		}
		if refusal, throttled := verifyIncludedPassword(); refusal != nil || throttled {
			return helloAdmission{}, refusal, throttled
		}
		summary, change, enrollErr := s.access.enrollPasswordDeviceChange("ed25519", pending.devicePublicKeyB64, pending.deviceLabel, normalizeClientType(hello.ClientType))
		if enrollErr != nil {
			reason := "invalid_credential"
			if enrollErr.code == "account_revoked" {
				reason = "account_revoked"
			}
			return helloAdmission{}, &helloRefusal{reason: reason, message: enrollErr.message}, false
		}
		s.accessControl.apply(change)
		credentialID, _ := summary["id"].(string)
		accountLabel := "Owner"
		if current := s.access.currentAccount("owner"); current != nil {
			if label, ok := current["label"].(string); ok && label != "" {
				accountLabel = label
			}
		}
		return withDevice(helloAdmission{
			method: "password", principal: "owner", accountID: "owner",
			accountLabel: accountLabel, credentialID: credentialID,
			permissions: authz.OwnerPermissions(),
		}), nil, false
	}

	if hello.Invite != "" {
		if len(hello.Invite) > 256 {
			return helloAdmission{}, &helloRefusal{reason: "invalid_invite", message: "Invitation token is invalid"}, false
		}
		redemption, change, reason, message := s.access.redeemInvitationChange(
			hello.Invite, pending.devicePublicKeyB64, pending.deviceLabel, normalizeClientType(hello.ClientType),
		)
		if reason != "" {
			return helloAdmission{}, &helloRefusal{reason: reason, message: message}, false
		}
		s.accessControl.apply(change)
		credentialID, _ := redemption.Credential["id"].(string)
		permissions := append([]string(nil), redemption.Account.Permissions...)
		if redemption.Account.ID == "owner" {
			permissions = authz.OwnerPermissions()
		}
		return withDevice(helloAdmission{
			method: "device_key", principal: redemption.Account.ID,
			accountID: redemption.Account.ID, accountLabel: redemption.Account.Label,
			credentialID: credentialID, permissions: permissions,
		}), nil, false
	}

	if resolved := s.access.resolveCredentialByPublicKey(pending.devicePublicKeyB64); resolved != nil {
		if resolved.Account.RevokedAt == nil && resolved.Credential.RevokedAt == nil {
			if passwordConfigured && hello.Auth != nil {
				if refusal, throttled := verifyIncludedPassword(); refusal != nil || throttled {
					return helloAdmission{}, refusal, throttled
				}
			}
			permissions := append([]string(nil), resolved.Account.Permissions...)
			if resolved.Account.ID == "owner" {
				permissions = authz.OwnerPermissions()
			}
			return withDevice(helloAdmission{
				method: "device_key", principal: resolved.Account.ID,
				accountID: resolved.Account.ID, accountLabel: resolved.Account.Label,
				credentialID: resolved.Credential.ID, permissions: permissions,
			}), nil, false
		}
		if passwordConfigured && hello.Auth != nil {
			return enrollOwner()
		}
		if resolved.Account.RevokedAt != nil {
			return helloAdmission{}, &helloRefusal{reason: "account_revoked", message: "Account has been revoked"}, false
		}
		return helloAdmission{}, &helloRefusal{reason: "invalid_credential", message: "Device credential has been revoked"}, false
	}

	if passwordConfigured {
		return enrollOwner()
	}
	policy := s.access.effectivePolicy()
	authRequired := policy.Mode == "protected" || relay
	if authRequired {
		return helloAdmission{}, &helloRefusal{reason: "auth_required", message: "Daemon requires authentication"}, false
	}
	return withDevice(helloAdmission{
		method: "unprotected", principal: "owner", accountID: "owner",
		permissions: authz.OwnerPermissions(),
	}), nil, false
}

func unprotectedHelloRefusal(relay bool, hash string, policyProtected bool) *helloRefusal {
	if policyProtected && hash == "" {
		return &helloRefusal{reason: "auth_required", message: "Authentication required"}
	}
	if relay && hash == "" {
		return &helloRefusal{reason: "auth_required", message: "This host has no daemon password set."}
	}
	if relay || hash != "" {
		return &helloRefusal{reason: "password_required", accepts: []string{"password"}, message: "Daemon password required"}
	}
	return nil
}

func accessAccountPermissionsList(account accessAccount) []string {
	if account.ID == "owner" {
		return authz.OwnerPermissions()
	}
	return append([]string(nil), account.Permissions...)
}

func (s *Server) currentAccountLabel(accountID string) string {
	if s.access == nil {
		return ""
	}
	current := s.access.currentAccount(accountID)
	if current == nil {
		return ""
	}
	label, _ := current["label"].(string)
	return label
}

func (s *Server) revalidateHelloAdmission(relay bool, admission helloAdmission) (helloAdmission, admissionVersion, *helloRefusal) {
	credentialVersion := func() uint64 {
		if admission.method != "agent_credential" {
			return 0
		}
		return s.agentCredentialRevision()
	}
	for {
		before := admissionVersion{
			access:           s.access.currentRevision(),
			agentCredentials: credentialVersion(),
		}
		hash := s.daemonPasswordHash()
		if relay {
			if admission.method == "unprotected" ||
				(hash == "" && admission.method != "agent_credential" && admission.method != "device_key") {
				return helloAdmission{}, before, &helloRefusal{
					reason: "auth_required", message: "This host has no daemon password set.",
				}
			}
		}
		switch admission.method {
		case "owner_ipc":
			admission.principal = "owner"
			admission.accountID = "owner"
			admission.permissions = authz.OwnerPermissions()
			if label := s.currentAccountLabel("owner"); label != "" {
				admission.accountLabel = label
			}
		case "agent_credential":
			if admission.agentID == "" || admission.agentCredentialHash == "" {
				return helloAdmission{}, before, &helloRefusal{
					reason: "invalid_credential", message: "Invalid agent credential",
				}
			}
			agentID, ok := s.agentIDForCredentialHash(admission.agentCredentialHash)
			if !ok || agentID != admission.agentID {
				return helloAdmission{}, before, &helloRefusal{
					reason: "invalid_credential", message: "Invalid agent credential",
				}
			}
			admission.principal = "agent:" + admission.agentID
			admission.accountID = ""
			admission.permissions = append([]string(nil), agentCredentialPermissions...)
			admission.passwordVersion = passwordVersionOf(s)
		case "unprotected":
			policy := s.access.effectivePolicy()
			if refusal := unprotectedHelloRefusal(relay, hash, policy.Mode == "protected"); refusal != nil {
				return helloAdmission{}, before, refusal
			}
			admission.principal = "owner"
			admission.accountID = "owner"
			admission.permissions = authz.OwnerPermissions()
			if label := s.currentAccountLabel("owner"); label != "" {
				admission.accountLabel = label
			}
		case "password":
			if hash == "" {
				return helloAdmission{}, before, &helloRefusal{
					reason: "incorrect_password", accepts: []string{"password"}, message: "Incorrect password",
				}
			}
			if passwordVersionOf(s) != admission.passwordVersion {
				return helloAdmission{}, before, &helloRefusal{
					reason: "incorrect_password", accepts: []string{"password"}, message: "Incorrect password",
				}
			}
			admission.principal = "owner"
			admission.accountID = "owner"
			admission.permissions = authz.OwnerPermissions()
			if admission.credentialID != "" {
				resolved, reason, message := s.access.admissionCredential(admission.credentialID, admission.provenPublicKeyB64)
				if resolved == nil {
					return helloAdmission{}, before, &helloRefusal{reason: reason, message: message}
				}
				admission.accountID = resolved.Account.ID
				admission.accountLabel = resolved.Account.Label
				admission.permissions = accessAccountPermissionsList(resolved.Account)
			} else if label := s.currentAccountLabel("owner"); label != "" {
				admission.accountLabel = label
			}
		case "device_key":
			if hash != "" && passwordVersionOf(s) != admission.passwordVersion {
				return helloAdmission{}, before, &helloRefusal{
					reason: "incorrect_password", accepts: []string{"password"}, message: "Incorrect password",
				}
			}
			resolved, reason, message := s.access.admissionCredential(admission.credentialID, admission.provenPublicKeyB64)
			if resolved == nil {
				return helloAdmission{}, before, &helloRefusal{reason: reason, message: message}
			}
			admission.principal = resolved.Account.ID
			admission.accountID = resolved.Account.ID
			admission.accountLabel = resolved.Account.Label
			admission.credentialID = resolved.Credential.ID
			admission.permissions = accessAccountPermissionsList(resolved.Account)
		default:
			return helloAdmission{}, before, &helloRefusal{
				reason: "invalid_credential", message: "Unsupported authentication method",
			}
		}
		after := admissionVersion{
			access:           s.access.currentRevision(),
			agentCredentials: credentialVersion(),
		}
		if before == after {
			return admission, before, nil
		}
	}
}

func (s *Server) finalizeHello(ctx context.Context, sink frameSink, hello helloEnvelope, owner, relay bool, admission helloAdmission) {
	if s.accessControl == nil {
		s.accessControl = newAccessControl(s)
	}
	_, refusal, admitted := s.accessControl.finalizeAdmission(
		sink,
		func() (helloAdmission, admissionVersion, *helloRefusal) {
			return s.revalidateHelloAdmission(relay, admission)
		},
		func(validated helloAdmission) admissionRegistration {
			return s.registerHelloAdmission(sink, hello, relay, validated)
		},
	)
	if refusal != nil {
		s.rejectWithHelloRefusal(ctx, sink, refusal)
		return
	}
	if !admitted {
		return
	}
	s.notifyConnectedClientsChanged()
	_ = s.sendSessionMsg(ctx, sink, "status", s.buildServerInfoPayloadForSink(sink))
	_ = owner
}

func (s *Server) registerHelloAdmission(
	sink frameSink,
	hello helloEnvelope,
	relay bool,
	admission helloAdmission,
) admissionRegistration {
	if relay {
		s.relayAuthResolved(sink)
		if admission.principal == "owner" && admission.method != "agent_credential" {
			s.mu.Lock()
			if s.relayPasswordAuthed == nil {
				s.relayPasswordAuthed = make(map[frameSink]bool)
			}
			s.relayPasswordAuthed[sink] = true
			s.mu.Unlock()
		}
	}
	if hello.SessionPermissions != nil {
		admission.permissions = intersectHostPermissions(admission.permissions, hello.SessionPermissions)
	}
	s.SetSinkPermissions(sink, admission.permissions)
	clientType := normalizeClientType(hello.ClientType)
	accountID := admission.accountID
	if accountID == "" && admission.method != "agent_credential" {
		if admission.principal == "owner" {
			accountID = "owner"
		} else if admission.principal != "" {
			accountID = admission.principal
		}
	}
	accountLabel := admission.accountLabel
	if accountLabel == "" && accountID != "" && s.access != nil {
		if current := s.access.currentAccount(accountID); current != nil {
			if label, ok := current["label"].(string); ok {
				accountLabel = label
			}
		}
	}
	effectivePrincipal := accountID
	if effectivePrincipal == "" {
		effectivePrincipal = admission.principal
	}
	if effectivePrincipal == "" {
		effectivePrincipal = "owner"
	}
	var producer *producerIdentity
	if hello.Producer != nil && (hello.Routed || hello.HostLink) {
		producer = &producerIdentity{ServerID: hello.Producer.ServerID, SourceID: hello.Producer.SourceID}
	}
	sourceID := computeHostSourceID(effectivePrincipal, hello.Routed, producer)
	var scope *sessionAccessScope
	s.mu.Lock()
	sessionKey := clientSessionKeyFor(
		admission.principal, hello.ClientID, admission.method,
		admission.credentialID, admission.provenPublicKeyB64,
	)
	existingSession := s.clientSessionsByKey[sessionKey]
	s.connections[sink] = true
	if s.sinkAgentIDs == nil {
		s.sinkAgentIDs = make(map[frameSink]string)
	}
	if admission.method == "agent_credential" && admission.agentID != "" {
		s.sinkAgentIDs[sink] = admission.agentID
	} else {
		delete(s.sinkAgentIDs, sink)
	}
	if s.sinkAuthMethods == nil {
		s.sinkAuthMethods = make(map[frameSink]string)
	}
	s.sinkAuthMethods[sink] = admission.method
	if s.sinkAccountIDs == nil {
		s.sinkAccountIDs = make(map[frameSink]string)
	}
	if accountID != "" {
		s.sinkAccountIDs[sink] = accountID
	} else {
		delete(s.sinkAccountIDs, sink)
	}
	if s.sinkCredentialIDs == nil {
		s.sinkCredentialIDs = make(map[frameSink]string)
	}
	if admission.credentialID != "" {
		s.sinkCredentialIDs[sink] = admission.credentialID
	} else {
		delete(s.sinkCredentialIDs, sink)
	}
	if s.sinkProvenDevices == nil {
		s.sinkProvenDevices = make(map[frameSink]provenDeviceIdentity)
	}
	if admission.provenPublicKeyB64 != "" {
		s.sinkProvenDevices[sink] = provenDeviceIdentity{
			PublicKeyB64: admission.provenPublicKeyB64,
			Label:        admission.provenLabel,
			ClientType:   admission.provenClientType,
		}
	} else {
		delete(s.sinkProvenDevices, sink)
	}
	if hello.HostLink {
		s.sinkServesHostLink[sink] = true
	} else {
		delete(s.sinkServesHostLink, sink)
	}
	if hello.Routed {
		s.sinkRouted[sink] = true
	} else {
		delete(s.sinkRouted, sink)
	}
	if s.sinkSourceIDs == nil {
		s.sinkSourceIDs = make(map[frameSink]string)
	}
	s.sinkSourceIDs[sink] = sourceID
	if s.sinkPermissionCeilings == nil {
		s.sinkPermissionCeilings = make(map[frameSink][]string)
	}
	if hello.SessionPermissions != nil {
		ceiling := make([]string, len(hello.SessionPermissions))
		copy(ceiling, hello.SessionPermissions)
		s.sinkPermissionCeilings[sink] = ceiling
	} else {
		delete(s.sinkPermissionCeilings, sink)
	}
	if producer != nil {
		if s.sinkProducers == nil {
			s.sinkProducers = make(map[frameSink]producerIdentity)
		}
		s.sinkProducers[sink] = *producer
	} else {
		delete(s.sinkProducers, sink)
	}
	session := s.attachClientSessionLocked(sink, clientSessionAttachInput{
		ClientID:           hello.ClientID,
		ClientType:         clientType,
		AppVersion:         hello.AppVersion,
		ClientInfo:         hello.ClientInfo,
		AuthMethod:         admission.method,
		PrincipalID:        admission.principal,
		AccountID:          accountID,
		AccountLabel:       accountLabel,
		CredentialID:       admission.credentialID,
		ProvenPublicKeyB64: admission.provenPublicKeyB64,
		Permissions:        admission.permissions,
		ServesHostLink:     hello.HostLink,
		Routed:             hello.Routed,
		Transport:          s.sinkTransports[sink],
		RemoteIP:           s.sinkRemoteIPs[sink],
		LocalEndpoint:      s.sinkLocalEndpoints[sink],
		UserAgent:          s.sinkUserAgents[sink],
	})
	scope = cloneSessionAccessScope(s.sinkScopes[sink])
	s.mu.Unlock()
	principal := newPrincipal(effectivePrincipal, accountID, accountLabel, admission.credentialID, admission.method, admission.permissions, scope)
	if hello.SessionPermissions != nil {
		principal = principal.withPermissionCeiling(hello.SessionPermissions)
	}
	if admission.provenPublicKeyB64 != "" {
		principal = principal.withProvenDevice(&provenDeviceIdentity{
			PublicKeyB64: admission.provenPublicKeyB64,
			Label:        admission.provenLabel,
			ClientType:   admission.provenClientType,
		})
	}
	context := newAdmittedSessionContext(principal)
	if s.connectionRegistry == nil {
		s.connectionRegistry = newConnectionRegistry()
	}
	if !s.connectionRegistry.update(sink, context) {
		s.connectionRegistry.register(sink, context)
	}
	return admissionRegistration{
		createdSession: existingSession == nil,
		sessionID:      session.SessionID,
	}
}

// buildServerFeatures is the single source of server_info.features for HTTP status,
// WebSocket hello, and live server_info updates. Only capabilities whose availability
// depends on this daemon's runtime state belong here; always-on capabilities are
// unconditional because the app and daemon ship together.
func (s *Server) buildServerFeatures() map[string]any {
	return map[string]any{
		"piToolRestrictions":       piToolRestrictionsAvailable(),
		"webPush":                  s.vapidKeys.PublicKey != "",
		"daemonPasswordManagement": s.passwords != nil,
		"daemonAccounts":           s.access != nil,
	}
}

func (s *Server) buildServerInfoPayload() map[string]any {
	return s.buildServerInfoPayloadForSink(nil)
}

func (s *Server) buildServerInfoPayloadForSink(sink frameSink) map[string]any {
	hostname, _ := os.Hostname()
	permissions := authz.OwnerPermissions()
	authMethod := ""
	sourceID := ""
	if sink != nil {
		permissions = s.authorizationForSink(sink).List()
		authMethod = s.sinkAuthMethodOf(sink)
		sourceID = s.sinkSourceIDOf(sink)
	}
	passwordConfigured := s.daemonPasswordHash() != ""
	passwordManagedByEnv := s.passwords != nil && s.passwords.managedByEnv
	var currentAccount map[string]any
	if sink != nil && s.access != nil {
		s.mu.Lock()
		accountID := s.sinkAccountIDs[sink]
		s.mu.Unlock()
		if accountID != "" {
			currentAccount = s.access.currentAccount(accountID)
		}
	}
	payload := map[string]any{
		"status":               "server_info",
		"protocolVersion":      WSProtocolVersion,
		"serverId":             s.serverID,
		"hostname":             hostname,
		"version":              s.version,
		"machineKind":          detectHostMachineKind(),
		"webPushPublicKey":     s.vapidKeys.PublicKey,
		"permissions":          permissions,
		"passwordConfigured":   passwordConfigured,
		"passwordManagedByEnv": passwordManagedByEnv,
		"localCredentialAuth":  authMethod == "owner_ipc",
		// Runtime-state capabilities only. App and daemon ship together, so
		// always-on capabilities are unconditional and have no wire flags.
		"features": s.buildServerFeatures(),
	}
	if sourceID != "" {
		payload["sourceId"] = sourceID
	}
	if currentAccount != nil {
		payload["currentAccount"] = currentAccount
	}
	return payload
}

func (s *Server) sinkAuthMethodOf(sink frameSink) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sinkAuthMethods == nil {
		return ""
	}
	return s.sinkAuthMethods[sink]
}

func (s *Server) sinkAdmitted(sink frameSink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connections[sink]
}

func (s *Server) sinkSourceIDOf(sink frameSink) string {
	if sink == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sourceID := s.sinkSourceIDs[sink]; sourceID != "" {
		return sourceID
	}
	principal := s.sinkAccountIDs[sink]
	if principal == "" {
		if meta := s.sinkClients[sink]; meta != nil {
			principal = meta.PrincipalID
		}
	}
	if principal == "" {
		principal = "owner"
	}
	var producer *producerIdentity
	if stored, ok := s.sinkProducers[sink]; ok {
		copied := stored
		producer = &copied
	}
	return computeHostSourceID(principal, s.sinkRouted[sink], producer)
}
