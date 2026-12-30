package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/store"
)

var errSubscriptionUnavailable = errors.New("Agent subscription unavailable")

func (s *Server) handleAgentSubscription(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.UpdateAgentSubscriptionRequest]("agent.subscription.update.request", raw)
	if err != nil {
		var base struct {
			RequestID string `json:"requestId"`
		}
		_ = json.Unmarshal(raw, &base)
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{"requestType": "agent.subscription.update.request", "requestId": base.RequestID, "code": "invalid_input", "error": "Invalid Agent subscription request"})
		return
	}
	subscribed, err := s.updateAgentSubscription(ctx, s.requestSessionContext(ctx, sink), s.clientSessionID(sink), req)
	out := map[string]any{
		"requestId": req.RequestId, "agentId": req.AgentId, "targetAgentId": req.TargetAgentId, "subscribed": subscribed, "error": errorText(err),
	}
	if req.TargetServerId != nil {
		out["targetServerId"] = *req.TargetServerId
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.subscription.update.response", out)
}

func (s *Server) subscriptionAgent(id string) *store.AgentRecord {
	r, err := s.store.SubscriptionAgent(id)
	// A rewind pauses dispatch, but owners must still be able to inspect
	// or remove the edge, and completed reports must remain durable.
	if err != nil || !queueVisible(r) || agentlabels.IsChiefSession(r.Labels) {
		return nil
	}
	if label := parentAgentIDFromLabels(r.Labels); label != "" && label != managedParentID(*r) {
		return nil
	}
	return r
}

func (s *Server) updateAgentSubscription(ctx context.Context, session SessionContext, sessionID string, req protocoldto.UpdateAgentSubscriptionRequest) (bool, error) {
	if req.TargetServerId != nil {
		return s.updateRemoteSubscription(ctx, session, sessionID, req)
	}
	defer s.beginSubscriptionCommit()()
	caller, target := s.subscriptionAgent(req.AgentId), s.subscriptionAgent(req.TargetAgentId)
	if caller == nil || target == nil || caller.ID == target.ID {
		return false, errSubscriptionUnavailable
	}
	p := session.Principal()
	sender := queueSender{AccountID: p.AccountID(), Label: p.AccountLabel(), CredentialID: p.CredentialID(), Method: p.AuthMethod(), Scope: p.Scope(), SessionID: sessionID, WorkspaceID: caller.WorkspaceID, Cwd: caller.Cwd}
	s.mu.Lock()
	client := s.clientSessions[sessionID]
	local := client != nil && !client.Routed && client.ViaSessionID == ""
	s.mu.Unlock()
	if p.AuthMethod() == "agent_credential" {
		// A credential authenticates this mutation. The edge belongs to the
		// Agent incarnation and survives routine credential rotation on reload.
		sender.AccountID = p.ID()
	}
	if !local {
		return false, errSubscriptionUnavailable
	}
	return s.commitSubscription(ctx, caller, target, sender, req.Action, func() bool { return s.accessCurrent(session) })
}

// Caller holds the subscription serializer. Both transports revalidate their
// own live grant before committing to the same durable edge.
func (s *Server) commitSubscription(ctx context.Context, caller, target *store.AgentRecord, sender queueSender, action string, current func() bool) (bool, error) {
	if !s.subscriptionAllowed(sender, caller, target) {
		return false, errSubscriptionUnavailable
	}
	rows, err := s.store.AgentSubscriptions()
	if err != nil || ctx.Err() != nil || !current() {
		return false, errSubscriptionUnavailable
	}
	i := slices.IndexFunc(rows, func(r store.AgentSubscription) bool {
		return r.Remote == nil && r.Caller == caller.ID && r.Target == target.ID
	})
	parent := managedParentID(*target) == caller.ID
	if i >= 0 {
		r := rows[i]
		if r.CallerCreated != caller.CreatedAt || r.TargetCreated != target.CreatedAt {
			return false, errSubscriptionUnavailable
		}
		active := s.reportAllowed(r)
		if action == "get" || action == "add" && active {
			return active, nil
		}
		rows = slices.Delete(rows, i, i+1)
	} else if action == "get" || action == "add" && parent {
		return parent, nil
	}
	add := action == "add"
	// Store only departures from the parent default. Repeated adds on an
	// attached child must not convert it into an independent peer.
	if add != parent {
		authority, err := json.Marshal(sender)
		if err != nil {
			return false, errSubscriptionUnavailable
		}
		rows = append(rows, store.AgentSubscription{Caller: caller.ID, Target: target.ID, CallerCreated: caller.CreatedAt, TargetCreated: target.CreatedAt, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), Authority: authority, MutedParent: !add})
	}
	if err := s.store.SaveAgentSubscriptions(rows); err != nil {
		return false, errSubscriptionUnavailable
	}
	return add, nil
}

func (s *Server) subscriptionAllowed(sender queueSender, caller, rec *store.AgentRecord) bool {
	if sender.Method == "agent_credential" {
		if sender.AccountID != "agent:"+caller.ID || sender.Cwd != caller.Cwd || sender.WorkspaceID != caller.WorkspaceID {
			return false
		}
		checker := s.newScopeChecker(sender.Scope)
		return checker == nil || checker.allowsAgentRecord(*caller) && checker.allowsAgentRecord(*rec)
	}
	if sender.Method == "password" || !s.queueSenderAllowed(sender, caller) {
		return false
	}
	sender.WorkspaceID, sender.Cwd = rec.WorkspaceID, rec.Cwd
	return s.queueSenderAllowed(sender, rec)
}

// Persist revocation before the scoped session can disappear on restart.
func (s *Server) restrictAgentSubscriptions(sessions []string, checker *scopeChecker) error {
	defer s.beginSubscriptionCommit()()
	rows, err := s.store.AgentSubscriptions()
	if err != nil {
		return err
	}
	n := len(rows)
	rows = slices.DeleteFunc(rows, func(r store.AgentSubscription) bool {
		var sender queueSender
		if r.BoundParent || r.MutedParent || json.Unmarshal(r.Authority, &sender) != nil || !slices.Contains(sessions, sender.SessionID) {
			return false
		}
		// A session scope cannot authorize Host routing. An equal local
		// target ID says nothing about access to the remote Agent.
		if r.Remote != nil {
			s.stopRemoteWatch(r.Remote.ID)
			return true
		}
		return !checker.allowsAgent(r.Caller) || !checker.allowsAgent(r.Target)
	})
	if len(rows) == n {
		return nil
	}
	return s.store.SaveAgentSubscriptions(rows)
}

// Each mutation follows its predecessor in arrival order. Hold the state
// lock only to join the line, never across authority checks or disk I/O.
// Provider dispatch runs after the commit has released its place.
func (s *Server) beginSubscriptionCommit() func() {
	done := make(chan struct{})
	s.subscriptionsMu.Lock()
	previous := s.subscriptionTail
	s.subscriptionTail = done
	s.subscriptionsMu.Unlock()
	if previous != nil {
		<-previous
	}
	return func() { close(done) }
}
