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

const wsCloseAuthFailed = 4401

type clientSessionInfo struct {
	SessionID   string
	ClientType  string
	Name        string
	Platform    string
	AppKind     string
	OSName      string
	OSVersion   string
	DeviceModel string
	BrowserName string
	AppVersion  string
	Transport   string
	AuthMethod  string
	ConnectedAt time.Time
}

type helloAuthPayload struct {
	Kind     string `json:"kind"`
	Password string `json:"password"`
	Token    string `json:"token"`
}

type helloClientInfoPayload struct {
	Name        string `json:"name"`
	Platform    string `json:"platform"`
	AppKind     string `json:"appKind"`
	OSName      string `json:"osName"`
	OSVersion   string `json:"osVersion"`
	DeviceModel string `json:"deviceModel"`
	BrowserName string `json:"browserName"`
}

type helloEnvelope struct {
	Type            string                  `json:"type"`
	ClientID        string                  `json:"clientId"`
	ClientType      string                  `json:"clientType"`
	ProtocolVersion int                     `json:"protocolVersion"`
	AppVersion      string                  `json:"appVersion"`
	Auth            *helloAuthPayload       `json:"auth"`
	ClientInfo      *helloClientInfoPayload `json:"clientInfo"`
	Capabilities    map[string]any          `json:"capabilities"`
}

func compactHelloString(value string, max int) string {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) > max {
		trimmed = trimmed[:max]
	}
	return trimmed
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
	}
	_ = sink.Close(code, closeReason)
	slog.Info("ws hello rejected", "reason", reason)
}

// handleHello admits or refuses a socket. It returns true when the socket is now
// an admitted connection and server_info has been sent.
func (s *Server) handleHello(ctx context.Context, sink frameSink, raw json.RawMessage) bool {
	var hello helloEnvelope
	if err := json.Unmarshal(raw, &hello); err != nil {
		_ = sink.Close(websocket.StatusCode(wsCloseInvalidHello), "Invalid hello")
		return false
	}
	if hello.ProtocolVersion != WSProtocolVersion {
		s.rejectHello(ctx, sink, "incompatible_protocol", nil, "Incompatible protocol version")
		return false
	}
	if strings.TrimSpace(hello.ClientID) == "" {
		_ = sink.Close(websocket.StatusCode(wsCloseInvalidHello), "Invalid hello")
		return false
	}

	relay := s.relayAuthIsPending(sink)
	hash := s.daemonPasswordHash()
	authMethod := ""
	principal := "owner"
	permissions := authz.OwnerPermissions()

	if hello.Auth == nil {
		if relay || hash != "" {
			s.rejectHello(ctx, sink, "password_required", []string{"password"}, "Daemon password required")
			return false
		}
		authMethod = "unprotected"
	} else {
		switch strings.TrimSpace(hello.Auth.Kind) {
		case "localCredential":
			token := hello.Auth.Token
			if token != "" && s.cliCredentialAccepted(s.homeDir, token) {
				authMethod = "local_credential"
			} else if agentID, ok := s.agentIDForCredential(token); token != "" && ok {
				authMethod = "agent_credential"
				principal = "agent:" + agentID
				permissions = append([]string(nil), agentCredentialPermissions...)
				s.bindSinkAgentIdentity(sink, agentID)
			} else if hash == "" && !relay {
				authMethod = "unprotected"
			} else {
				s.rejectHello(ctx, sink, "incorrect_password", []string{"password"}, "Incorrect password")
				return false
			}
		case "password":
			token := hello.Auth.Password
			if token != "" && s.cliCredentialAccepted(s.homeDir, token) {
				authMethod = "local_credential"
			} else if agentID, ok := s.agentIDForCredential(token); token != "" && ok {
				authMethod = "agent_credential"
				principal = "agent:" + agentID
				permissions = append([]string(nil), agentCredentialPermissions...)
				s.bindSinkAgentIdentity(sink, agentID)
			} else if hash == "" {
				if relay {
					s.rejectHello(ctx, sink, "auth_required", nil, "This host has no daemon password set.")
					return false
				}
				authMethod = "unprotected"
			} else if token == "" {
				s.rejectHello(ctx, sink, "password_required", []string{"password"}, "Daemon password required")
				return false
			} else if !VerifyDaemonPassword(hash, token) {
				s.rejectHello(ctx, sink, "incorrect_password", []string{"password"}, "Incorrect password")
				return false
			} else {
				authMethod = "password"
			}
		default:
			s.rejectHello(ctx, sink, "incorrect_password", []string{"password"}, "Incorrect password")
			return false
		}
	}

	if relay {
		if authMethod == "unprotected" || (hash == "" && authMethod != "agent_credential") {
			s.rejectHello(ctx, sink, "auth_required", nil, "This host has no daemon password set.")
			return false
		}
		s.relayAuthResolved(sink)
		if principal == "owner" {
			s.mu.Lock()
			if s.relayPasswordAuthed == nil {
				s.relayPasswordAuthed = make(map[frameSink]bool)
			}
			s.relayPasswordAuthed[sink] = true
			s.mu.Unlock()
			s.SetSinkPermissions(sink, permissions)
		}
	} else if principal != "owner" {
		s.SetSinkPermissions(sink, permissions)
	} else {
		s.SetSinkPermissions(sink, permissions)
	}

	clientType := strings.TrimSpace(hello.ClientType)
	if clientType == "" {
		clientType = "browser"
	}
	info := &clientSessionInfo{
		SessionID:   strings.TrimSpace(hello.ClientID),
		ClientType:  clientType,
		AppVersion:  strings.TrimSpace(hello.AppVersion),
		Transport:   "direct",
		AuthMethod:  authMethod,
		ConnectedAt: time.Now().UTC(),
	}
	if relay {
		info.Transport = "relay"
	}
	if hello.ClientInfo != nil {
		info.Name = compactHelloString(hello.ClientInfo.Name, 128)
		info.Platform = compactHelloString(hello.ClientInfo.Platform, 48)
		info.AppKind = compactHelloString(hello.ClientInfo.AppKind, 32)
		info.OSName = compactHelloString(hello.ClientInfo.OSName, 48)
		info.OSVersion = compactHelloString(hello.ClientInfo.OSVersion, 48)
		info.DeviceModel = compactHelloString(hello.ClientInfo.DeviceModel, 96)
		info.BrowserName = compactHelloString(hello.ClientInfo.BrowserName, 48)
	}
	if info.Name == "" {
		info.Name = info.SessionID
	}

	s.mu.Lock()
	s.connections[sink] = true
	if s.sinkAuthMethods == nil {
		s.sinkAuthMethods = make(map[frameSink]string)
	}
	s.sinkAuthMethods[sink] = authMethod
	if s.sinkClients == nil {
		s.sinkClients = make(map[frameSink]*clientSessionInfo)
	}
	s.sinkClients[sink] = info
	s.mu.Unlock()

	_ = sendSessionMsg(ctx, sink, "status", s.buildServerInfoPayloadForSink(sink))
	return true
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
