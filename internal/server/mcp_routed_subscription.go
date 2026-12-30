package server

import (
	"context"
	"strings"

	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/store"
)

// Bind the watch to one issued grant. This identifier stays in the local
// journal and cannot be presented at the Agent endpoint as a bearer token.
func (s *Server) remoteMCPGrant(id string) string {
	tokens := s.agentMCPTokenStore()
	tokens.mu.Lock()
	defer tokens.mu.Unlock()
	entry := tokens.byAgent[id]
	if entry == nil || entry.Hash == "" {
		return ""
	}
	return sha256HexString("report:" + entry.Hash)
}

func (s *Server) remoteMCPAllowed(sender queueSender, caller *store.AgentRecord) bool {
	if caller == nil || sender.Scope != nil || sender.AccountID != "agent:"+caller.ID || sender.SessionID != "mcp:"+caller.ID || sender.WorkspaceID != caller.WorkspaceID || sender.Cwd != caller.Cwd || sender.CredentialID == "" {
		return false
	}
	perms := authz.New(agentCredentialPermissions)
	return perms.AllowsInbound("agent.subscription.update.request") && perms.AllowsInbound("agent.subscription.read.request") && s.agentMCPEnabled() && s.remoteMCPGrant(caller.ID) == sender.CredentialID
}

func remoteMCPItem(row store.AgentSubscription) map[string]any {
	return map[string]any{"serverId": row.Remote.ServerID, "agentId": row.Target, "createdAt": row.CreatedAt, "boundToParent": false}
}

func (s *Server) mcpRemoteSubscription(ctx context.Context, name, server, id string) (map[string]any, error) {
	if s.connectedHosts == nil || server == "" || server == s.serverID || strings.TrimSpace(server) != server || id == "" || strings.TrimSpace(id) != id {
		return nil, errSubscriptionUnavailable
	}
	caller, sender, current, err := s.subscriptionCaller(ctx, "agent.subscription.update.request")
	if err != nil {
		return nil, err
	}
	grant, _ := ctx.Value(permissionCallerKey{}).(permissionCaller)
	allowed := func() bool {
		return grant.actor == caller.ID && current() && grant.mcpAllows("agent.subscription.read.request")
	}
	if !allowed() {
		return nil, errSubscriptionUnavailable
	}
	sender.CredentialID = s.remoteMCPGrant(caller.ID)
	sender.SessionID = "mcp:" + caller.ID
	action := "add"
	switch name {
	case "unsubscribe_agent":
		action = "remove"
	case "subscribe_agent":
	default:
		return nil, errSubscriptionUnavailable
	}
	req := protocoldto.UpdateAgentSubscriptionRequest{AgentId: caller.ID, TargetAgentId: id, TargetServerId: &server, Action: action}
	result, err := s.commitRemoteSubscription(ctx, caller, sender, req, allowed)
	if err != nil {
		return nil, err
	}
	if action == "remove" {
		return map[string]any{"serverId": server, "agentId": id, "unsubscribed": result.removed}, nil
	}
	status := "idle"
	waiting := 0
	// The routed read exposes a single busy bit for this target.
	if result.probe.Busy {
		status = "running"
		waiting = 1
	} else if result.probe.Failure || result.probe.Incomplete {
		status = "error"
	}
	return map[string]any{"subscription": remoteMCPItem(result.row), "targetStatus": status, "targetWaitingOn": waiting, "guidance": subscriptionGuidance}, nil
}

func (s *Server) appendRemoteSubscriptions(ctx context.Context, caller *store.AgentRecord, rows []store.AgentSubscription, list []map[string]any) []map[string]any {
	grant, _ := ctx.Value(permissionCallerKey{}).(permissionCaller)
	if s.connectedHosts == nil || grant.actor != caller.ID || !grant.mcpAllows("agent.subscription.read.request") {
		return list
	}
	for _, row := range rows {
		if row.Remote == nil || row.Caller != caller.ID {
			continue
		}
		sender, ok := s.remoteAuthority(row)
		if !ok || sender.Method != "agent_credential" {
			continue
		}
		if _, err := s.connectedHosts.reportConnection(row.Remote.ServerID, row.Remote.Registration); err != errSubscriptionUnavailable {
			list = append(list, remoteMCPItem(row))
		}
	}
	return list
}
