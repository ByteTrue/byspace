package server

import (
	"context"
	"time"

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
	return permissionCaller{actor: actor, current: func(rec store.AgentRecord) bool {
		if !captured.admitted || captured.revision == 0 {
			return false
		}
		if checker := s.newScopeChecker(captured.principal.Scope()); checker != nil && !checker.allowsAgentRecord(rec) {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.connections[sink] || s.sinkAgentIDs[sink] != actor {
			return false
		}
		live, ok := s.connectionRegistry.snapshot(sink)
		return ok && live.admitted && live.revision == captured.revision && live.principal.Authorization().AllowsInbound(answerOperation)
	}}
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
		if _, ok := kinds[credential.AuthKind]; !ok {
			return false
		}
		credentials := r.credentials
		credentials.mu.Lock()
		defer credentials.mu.Unlock()
		for _, entry := range credentials.raw {
			stored := parseStoredMCPCredential(entry)
			if stored == nil || stored.ID != credential.ID || stored.SecretHash != credential.SecretHash || stored.AuthKind != credential.AuthKind {
				continue
			}
			if stored.ExpiresAt != nil {
				expiry, err := time.Parse(time.RFC3339Nano, *stored.ExpiresAt)
				if err != nil || !expiry.After(credentials.now()) {
					return false
				}
			}
			return authz.New(stored.Permissions).AllowsInbound(operation)
		}
		return false
	})
}
