package server

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/ByteTrue/byspace/internal/authz"
)

const agentMCPForbiddenCallerMismatch = "callerAgentId does not match token"

type agentMCPCaller struct {
	tokenHash, passwordHash string
	localOwner              bool
	kind                    string // agent | owner | forbidden | throttled | unauthorized
	agentID                 string
	callerAgentID           string
	reason                  string
	permissions             []string
}

func isAgentMCPRoute(path string) bool {
	return strings.TrimSuffix(path, "/") == agentMCPEndpointPath
}

func agentMCPQueryCallerAgentID(query url.Values) (string, bool) {
	values, present := query["callerAgentId"]
	if !present {
		return "", false
	}
	if len(values) == 1 {
		return values[0], true
	}
	seen := map[string]bool{}
	unique := make([]string, 0, len(values))
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			unique = append(unique, value)
		}
	}
	if len(unique) == 1 {
		return unique[0], true
	}
	return strings.Join(values, ","), true
}

func (s *Server) resolveAgentMCPCaller(r *http.Request) agentMCPCaller {
	queryCallerID, queryPresent := agentMCPQueryCallerAgentID(r.URL.Query())
	ownerCallerID := ""
	if queryCallerID != "" {
		ownerCallerID = queryCallerID
	}
	authorization := r.Header.Get("Authorization")
	if authorization == "" {
		if IsOwnerRequest(r) {
			return agentMCPCaller{
				kind: "owner", callerAgentID: ownerCallerID, localOwner: true,
				permissions: authz.OwnerPermissions(),
			}
		}
		return agentMCPCaller{kind: "unauthorized"}
	}
	token, ok := ExtractHTTPBearerToken(authorization)
	if !ok {
		return agentMCPCaller{kind: "unauthorized"}
	}
	if agentID, matched := s.resolveAgentMCPToken(token); matched {
		if queryPresent && queryCallerID != agentID {
			return agentMCPCaller{kind: "forbidden", reason: agentMCPForbiddenCallerMismatch}
		}
		return agentMCPCaller{
			kind: "agent", tokenHash: agentMCPTokenHash(token), agentID: agentID, callerAgentID: agentID,
			permissions: append([]string(nil), agentCredentialPermissions...),
		}
	}
	if hash := s.daemonPasswordHash(); hash != "" {
		verification := s.verifyDaemonPassword(s.requestPasswordSource(r), token)
		if verification.Throttled {
			return agentMCPCaller{kind: "throttled"}
		}
		if verification.OK {
			if hash != s.daemonPasswordHash() {
				return agentMCPCaller{kind: "unauthorized"}
			}
			return agentMCPCaller{
				kind: "owner", callerAgentID: ownerCallerID, passwordHash: hash,
				permissions: authz.OwnerPermissions(),
			}
		}
	}
	return agentMCPCaller{kind: "unauthorized"}
}

func (s *Server) serveAgentMCP(w http.ResponseWriter, r *http.Request) {
	if s.mcpServer == nil {
		writeMCPJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}
	caller := s.resolveAgentMCPCaller(r)
	switch caller.kind {
	case "unauthorized":
		writeMCPJSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return
	case "forbidden":
		writeMCPJSON(w, http.StatusForbidden, map[string]any{"error": caller.reason})
		return
	case "throttled":
		writeMCPJSON(w, http.StatusTooManyRequests, map[string]any{"error": "Too many authentication attempts"})
		return
	case "agent":
		if !s.isAgentMCPCallerActive(caller.agentID) {
			s.revokeAgentMCPTokenQuietly(caller.agentID)
			writeMCPJSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
			return
		}
	}
	if !s.agentMCPEnabled() {
		writeMCPJSON(w, http.StatusNotFound, map[string]any{"error": "Agent MCP endpoint disabled"})
		return
	}
	if r.Method != http.MethodPost {
		writeMCPJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"jsonrpc": "2.0",
			"error":   map[string]any{"code": -32000, "message": "Method not allowed"},
			"id":      nil,
		})
		return
	}
	ctx := withMCPPermissions(r.Context(), caller.permissions)
	ctx = context.WithValue(ctx, permissionCallerKey{}, s.agentPermissionCaller(caller))
	if caller.callerAgentID != "" {
		ctx = withMCPCallerAgentID(ctx, caller.callerAgentID)
	}
	s.mcpServer.serveStreamableMCP(w, r.WithContext(ctx))
}
