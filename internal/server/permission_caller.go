package server

import (
	"context"
	"strings"

	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/ByteTrue/byspace/internal/store"
)

const answerOperation = "agent.permission.respond.request"

// The callback's final live check is the admission point. Call only after
// reserving the exact prompt, never with an unverified callerAgentId.
type permissionCaller struct {
	actor   string
	current func(store.AgentRecord) bool
	canRead func() bool
}
type permissionCallerKey struct{}

func (s *Server) wsPermissionCaller(ctx context.Context, sink frameSink) permissionCaller {
	captured := s.requestSessionContext(ctx, sink)
	actor, _ := s.verifiedChiefActor(sink, "", false)
	if captured.principal.AuthMethod() == "agent_credential" {
		id, valid := strings.CutPrefix(captured.principal.ID(), "agent:")
		if !valid || id == "" || (actor != "" && actor != id) {
			return permissionCaller{}
		}
		actor = id
	}
	return permissionCaller{actor: actor, current: func(rec store.AgentRecord) bool {
		if !captured.admitted || captured.revision == 0 {
			return false
		}
		if checker := s.newScopeChecker(captured.principal.Scope()); checker != nil && !checker.allowsAgentRecord(rec) {
			return false
		}
		s.mu.Lock()
		connected, bound := s.connections[sink], s.sinkAgentIDs[sink]
		s.mu.Unlock()
		if !connected || (bound != "" && bound != actor) {
			return false
		}
		return s.currentDecisionAccess(sink, captured, true)
	}}
}

// An account mutation is committed before its effect reaches the registry.
// Validate the same connection on either side of the committed-change check.
func (s *Server) currentDecisionAccess(sink frameSink, captured SessionContext, protected bool) bool {
	live, ok := s.connectionRegistry.snapshot(sink)
	if !ok || !live.admitted || live.revision != captured.revision {
		return false
	}
	if s.access != nil && !s.access.changesApplied() {
		return false
	}
	latest, ok := s.connectionRegistry.snapshot(sink)
	if !ok || latest.revision != live.revision {
		return false
	}
	auth := live.principal.Authorization()
	if protected {
		return auth.AllowsInbound(answerOperation)
	}
	return auth.Has("workspace.write")
}

func mcpPermissionCaller(actor string, allowed func(string) bool) permissionCaller {
	return permissionCaller{
		actor:   actor,
		current: func(store.AgentRecord) bool { return allowed(answerOperation) },
		canRead: func() bool { return allowed("agent.get.request") },
	}
}

func (s *Server) agentPermissionCaller(caller agentMCPCaller) permissionCaller {
	return mcpPermissionCaller(caller.agentID, func(operation string) bool {
		if !s.agentMCPEnabled() || !authz.New(caller.permissions).AllowsInbound(operation) {
			return false
		}
		switch caller.kind {
		case "owner":
			return caller.localOwner || caller.passwordHash != "" && caller.passwordHash == s.daemonPasswordHash()
		case "agent":
			if !s.isAgentMCPCallerActive(caller.agentID) {
				return false
			}
			tokens := s.agentMCPTokenStore()
			tokens.mu.Lock()
			defer tokens.mu.Unlock()
			entry := tokens.byHash[caller.tokenHash]
			return entry != nil && entry.AgentID == caller.agentID
		}
		return false
	})
}

func (r *mcpServerRuntime) externalPermissionCaller(credential *mcpStoredCredential) permissionCaller {
	return mcpPermissionCaller("", func(operation string) bool {
		r.mu.Lock()
		active, auth := r.active, r.auth
		r.mu.Unlock()
		if !active {
			return false
		}
		kinds := mcpAcceptedKinds(auth)
		if credential == nil {
			return len(kinds) == 0 && authz.New(auth.DefaultPermissions).AllowsInbound(operation)
		}
		stored := r.credentials.current(credential, kinds)
		return stored != nil && authz.New(stored.Permissions).AllowsInbound(operation)
	})
}
