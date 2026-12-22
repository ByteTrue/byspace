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

const wsCloseAuthFailed = 4401

type helloAuthPayload struct {
	Kind     string `json:"kind"`
	Password string `json:"password"`
	Token    string `json:"token"`
}

type helloEnvelope struct {
	Type            string            `json:"type"`
	ClientID        string            `json:"clientId"`
	ProtocolVersion int               `json:"protocolVersion"`
	AppVersion      string            `json:"appVersion"`
	Auth            *helloAuthPayload `json:"auth"`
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
) (helloAdmission, *helloRefusal) {
	if auth == nil {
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
	token := auth.Password
	if kind == "localCredential" {
		token = auth.Token
	} else if kind != "password" {
		return helloAdmission{}, &helloRefusal{
			reason:  "invalid_credential",
			accepts: []string{"password"},
			message: "Unsupported authentication method",
		}
	}

	if token != "" && s.cliCredentialAccepted(s.homeDir, token) {
		return helloAdmission{method: "local_credential", principal: "owner", permissions: authz.OwnerPermissions()}, nil
	}
	if agentID, ok := s.agentIDForCredential(token); token != "" && ok {
		s.bindSinkAgentIdentity(sink, agentID)
		return helloAdmission{
			method:      "agent_credential",
			principal:   "agent:" + agentID,
			permissions: append([]string(nil), agentCredentialPermissions...),
		}, nil
	}
	if hash == "" {
		if kind == "localCredential" || !relay {
			return helloAdmission{method: "unprotected", principal: "owner", permissions: authz.OwnerPermissions()}, nil
		}
		return helloAdmission{}, &helloRefusal{
			reason:  "auth_required",
			message: "This host has no daemon password set.",
		}
	}
	if kind == "localCredential" {
		return helloAdmission{}, &helloRefusal{
			reason:  "incorrect_password",
			accepts: []string{"password"},
			message: "Incorrect password",
		}
	}
	if token == "" {
		return helloAdmission{}, &helloRefusal{
			reason:  "password_required",
			accepts: []string{"password"},
			message: "Daemon password required",
		}
	}
	if !VerifyDaemonPassword(hash, token) {
		return helloAdmission{}, &helloRefusal{
			reason:  "incorrect_password",
			accepts: []string{"password"},
			message: "Incorrect password",
		}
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

	relay := s.relayAuthIsPending(sink)
	admission, refusal := s.admitHelloCredential(sink, hello.Auth, s.daemonPasswordHash(), relay)
	if refusal != nil {
		s.rejectHello(ctx, sink, refusal.reason, refusal.accepts, refusal.message)
		return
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

	s.mu.Lock()
	s.connections[sink] = true
	if s.sinkAuthMethods == nil {
		s.sinkAuthMethods = make(map[frameSink]string)
	}
	s.sinkAuthMethods[sink] = admission.method
	s.mu.Unlock()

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
	return map[string]any{
		"status":              "server_info",
		"protocolVersion":     WSProtocolVersion,
		"serverId":            s.serverID,
		"hostname":            hostname,
		"version":             s.version,
		"machineKind":         detectHostMachineKind(),
		"webPushPublicKey":    s.vapidKeys.PublicKey,
		"permissions":         permissions,
		"localCredentialAuth": authMethod == "local_credential",
		// Runtime-state gates only. App and daemon ship together,
		// so every always-on capability is unconditional — no version gates.
		"features": map[string]any{
			"webPush": s.vapidKeys.PublicKey != "",
		},
	}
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
