package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"time"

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

type helloEnvelope struct {
	Type            string            `json:"type"`
	ClientID        string            `json:"clientId"`
	ClientType      string            `json:"clientType"`
	ProtocolVersion int               `json:"protocolVersion"`
	AppVersion      string            `json:"appVersion"`
	ClientInfo      *helloClientInfo  `json:"clientInfo"`
	Auth            *helloAuthPayload `json:"auth"`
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
	method      string
	principal   string
	permissions []string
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
		return helloAdmission{method: "unprotected", principal: "owner", permissions: authz.OwnerPermissions()}, nil
	}

	kind := strings.TrimSpace(auth.Kind)
	if kind == "agentCredential" {
		token := auth.Token
		if token != "" {
			if agentID, ok := s.agentIDForCredential(token); ok {
				s.bindSinkAgentIdentity(sink, agentID)
				return helloAdmission{
					method:      "agent_credential",
					principal:   "agent:" + agentID,
					permissions: append([]string(nil), agentCredentialPermissions...),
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
		return helloAdmission{method: "unprotected", principal: "owner", permissions: authz.OwnerPermissions()}, nil
	}
	if token == "" {
		return helloAdmission{}, &helloRefusal{
			reason:  "password_required",
			accepts: []string{"password"},
			message: "Daemon password required",
		}
	}
	if verification := s.verifyDaemonPassword(token); verification.Throttled {
		return helloAdmission{}, &helloRefusal{reason: "throttled", message: "Too many password attempts"}
	} else if !verification.OK {
		return helloAdmission{}, &helloRefusal{reason: "incorrect_password", accepts: []string{"password"}, message: "Incorrect password"}
	}
	return helloAdmission{method: "password", principal: "owner", permissions: authz.OwnerPermissions()}, nil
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

	owner := s.sinkIsOwner(sink)
	relay := !owner && s.relayAuthIsPending(sink)
	admission := helloAdmission{method: "local_credential", principal: "owner", permissions: authz.OwnerPermissions()}
	if !owner {
		var refusal *helloRefusal
		policyProtected := s.access != nil && s.access.isProtected()
		admission, refusal = s.admitHelloCredential(sink, hello.Auth, s.daemonPasswordHash(), relay, policyProtected)
		if refusal != nil {
			if refusal.reason == "throttled" {
				_ = sink.Close(websocket.StatusCode(wsCloseTryAgainLater), "Too many password attempts")
				return
			}
			accepts := refusal.accepts
			if len(accepts) == 0 {
				accepts = s.acceptedAuthMethods(refusal.reason)
			}
			s.rejectHello(ctx, sink, refusal.reason, accepts, refusal.message)
			return
		}
	}
	if relay {
		if admission.method == "unprotected" || (s.daemonPasswordHash() == "" && admission.method != "agent_credential") {
			s.rejectHello(ctx, sink, "auth_required", nil, "This host has no daemon password set.")
			return
		}
		s.relayAuthResolved(sink)
		if admission.principal == "owner" {
			s.mu.Lock()
			if s.relayPasswordAuthed == nil {
				s.relayPasswordAuthed = make(map[frameSink]bool)
			}
			s.relayPasswordAuthed[sink] = true
			s.mu.Unlock()
		}
	}
	s.SetSinkPermissions(sink, admission.permissions)

	clientType := normalizeClientType(hello.ClientType)
	s.mu.Lock()
	if s.sinkClients == nil {
		s.sinkClients = make(map[frameSink]*connectedClientSession)
	}
	s.connections[sink] = true
	if s.sinkAuthMethods == nil {
		s.sinkAuthMethods = make(map[frameSink]string)
	}
	s.sinkAuthMethods[sink] = admission.method
	if s.sinkAccountIDs == nil {
		s.sinkAccountIDs = make(map[frameSink]string)
	}
	accountID := "owner"
	if admission.method == "agent_credential" {
		accountID = ""
	}
	if accountID != "" {
		s.sinkAccountIDs[sink] = accountID
	} else {
		delete(s.sinkAccountIDs, sink)
	}
	if s.sinkCredentialIDs != nil {
		delete(s.sinkCredentialIDs, sink)
	}
	session := &connectedClientSession{
		SessionID:   newClientSessionID(),
		ClientID:    hello.ClientID,
		ClientType:  clientType,
		AppVersion:  hello.AppVersion,
		AuthMethod:  admission.method,
		PrincipalID: admission.principal,
		ConnectedAt: time.Now().UTC().Format(time.RFC3339Nano),
		AccountID:   accountID,
	}
	if accountID != "" && s.access != nil {
		if current := s.access.currentAccount(accountID); current != nil {
			if label, ok := current["label"].(string); ok {
				session.AccountLabel = label
			}
		}
	}
	if hello.ClientInfo != nil {
		session.Name = hello.ClientInfo.Name
		session.Platform = hello.ClientInfo.Platform
		session.AppKind = hello.ClientInfo.AppKind
		session.OSName = hello.ClientInfo.OSName
		session.OSVersion = hello.ClientInfo.OSVersion
		session.DeviceModel = hello.ClientInfo.DeviceModel
		session.BrowserName = hello.ClientInfo.BrowserName
	}
	s.sinkClients[sink] = session
	s.mu.Unlock()
	s.notifyConnectedClientsChanged()

	_ = sendSessionMsg(ctx, sink, "status", s.buildServerInfoPayloadForSink(sink))
}

func (s *Server) buildServerInfoPayload() map[string]any {
	return s.buildServerInfoPayloadForSink(nil)
}

func (s *Server) buildServerInfoPayloadForSink(sink frameSink) map[string]any {
	hostname, _ := os.Hostname()
	permissions := authz.OwnerPermissions()
	authMethod := ""
	if sink != nil {
		permissions = s.authorizationForSink(sink).List()
		authMethod = s.sinkAuthMethodOf(sink)
	}
	passwordConfigured := s.daemonPasswordHash() != ""
	passwordManagedByEnv := s.passwords != nil && s.passwords.managedByEnv
	var currentAccount map[string]any
	if sink != nil && s.sinkAccountIDs != nil && s.access != nil {
		if accountID := s.sinkAccountIDs[sink]; accountID != "" {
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
		"localCredentialAuth":  authMethod == "local_credential",
		// Runtime-state gates only. App and daemon ship together,
		// so every always-on capability is unconditional — no version gates.
		"features": map[string]any{
			"webPush":                  s.vapidKeys.PublicKey != "",
			"connectedClients":         true,
			"daemonPasswordManagement": s.passwords != nil,
			"daemonAccounts":           s.access != nil,
		},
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
