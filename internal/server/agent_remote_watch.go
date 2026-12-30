package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/store"
)

func (s *Server) handleReadAgentSubscription(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.ReadAgentSubscriptionRequest]("agent.subscription.read.request", raw)
	if err != nil {
		return
	}
	target := s.subscriptionAgent(req.AgentId)
	if target == nil || !s.sinkIsRouted(sink) {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{"requestType": req.Type, "requestId": req.RequestId, "code": "access_denied", "error": errSubscriptionUnavailable.Error()})
		return
	}
	result := remoteResult{RequestId: req.RequestId, AgentId: target.ID, CreatedAt: target.CreatedAt, Turn: target.SettledTurn, Busy: target.LastStatus == "running"}
	// Cursor reads fetch only new results. A probe without a cursor
	// rechecks settlement without transferring the report body.
	if (req.After == nil || *req.After != result.Turn) && result.Turn != "" {
		result.Failure = target.SettledReason != finishReasonFinished
		if !result.Failure {
			graph, problem := s.currentFinishGraph()
			if problem != nil {
				return
			}
			state := graph.inspect(target.ID, "")
			result.Busy = state.blocker != ""
			result.Incomplete = state.incomplete
		} else {
			result.Incomplete = target.SettledReason == finishReasonInterrupted
		}
		if req.After != nil && !result.Busy {
			result.Body = s.formatFinishNotificationBody(*target, target.SettledReason)
			latest := s.subscriptionAgent(target.ID)
			if latest == nil || latest.CreatedAt != target.CreatedAt || latest.SettledTurn != target.SettledTurn || latest.LastStatus == "running" {
				return
			}
		}
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.subscription.read.response", result)
}

func (s *Server) remoteSenderAllowed(sender queueSender, caller *store.AgentRecord) bool {
	if sender.Method == "agent_credential" {
		return s.remoteMCPAllowed(sender, caller)
	}
	if sender.Scope != nil || sender.Method == "password" || !s.queueSenderAllowed(sender, caller) {
		return false
	}
	s.mu.Lock()
	client := s.clientSessions[sender.SessionID]
	valid := client == nil || !client.Routed && client.ViaSessionID == "" && client.Scope == nil && authz.New(client.Permissions).Has("workspace.read")
	s.mu.Unlock()
	permissions, ok := s.access.activeAccountPermissions(sender.AccountID)
	return valid && ok && authz.New(permissions).Has("workspace.read")
}

func (s *Server) updateRemoteSubscription(ctx context.Context, session SessionContext, sessionID string, req protocoldto.UpdateAgentSubscriptionRequest) (bool, error) {
	p := session.Principal()
	caller := s.subscriptionAgent(req.AgentId)
	if caller == nil || s.connectedHosts == nil || !p.Authorization().Has("workspace.read") || !p.Authorization().Has("workspace.write") || !s.accessCurrent(session) {
		return false, errSubscriptionUnavailable
	}
	sender := queueSender{AccountID: p.AccountID(), CredentialID: p.CredentialID(), Method: p.AuthMethod(), Scope: p.Scope(), SessionID: sessionID, WorkspaceID: caller.WorkspaceID, Cwd: caller.Cwd}
	change, err := s.commitRemoteSubscription(ctx, caller, sender, req, func() bool { return s.accessCurrent(session) })
	return change.row.Remote != nil, err
}

type remoteChange struct {
	row     store.AgentSubscription
	probe   remoteResult
	removed bool
}

func (s *Server) commitRemoteSubscription(ctx context.Context, caller *store.AgentRecord, sender queueSender, req protocoldto.UpdateAgentSubscriptionRequest, authorized func() bool) (remoteChange, error) {
	var change remoteChange
	if !s.remoteSenderAllowed(sender, caller) {
		return remoteChange{}, errSubscriptionUnavailable
	}
	server := *req.TargetServerId
	row := store.AgentSubscription{Caller: caller.ID, CallerCreated: caller.CreatedAt, Target: req.TargetAgentId, Remote: &store.RemoteSubscription{ID: newClientSubscriptionID(), ServerID: server}}
	if req.Action == "add" {
		// Resolve the target outside the local commit queue. A slow Host must
		// not block local settlement or another recipient.
		probe, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		route, err := s.openReportRoute(probe, row, sender)
		if err != nil {
			return remoteChange{}, errSubscriptionUnavailable
		}
		row.Remote.Registration = route.handle.registrationID
		result, err := route.read(probe, row.Target, nil)
		route.handle.closeLocal()
		if err != nil {
			return remoteChange{}, errSubscriptionUnavailable
		}
		row.TargetCreated = result.CreatedAt
		row.LastTurn = result.Turn
		row.Remote.Busy = result.Busy
		change.probe = result
	}
	defer s.beginSubscriptionCommit()()
	rows, err := s.store.AgentSubscriptions()
	current := s.subscriptionAgent(caller.ID)
	if err != nil || ctx.Err() != nil || current == nil || current.CreatedAt != caller.CreatedAt || !authorized() || !s.remoteSenderAllowed(sender, current) {
		return remoteChange{}, errSubscriptionUnavailable
	}
	i := slices.IndexFunc(rows, func(r store.AgentSubscription) bool {
		return r.Remote != nil && r.Remote.ServerID == server && r.Target == row.Target && r.Caller == row.Caller
	})
	var removed string
	if i >= 0 {
		old := rows[i]
		var owner queueSender
		if old.CallerCreated != caller.CreatedAt || json.Unmarshal(old.Authority, &owner) != nil || owner.AccountID != sender.AccountID {
			return remoteChange{}, errSubscriptionUnavailable
		}
		if sender.Method == "agent_credential" {
			if owner.Method != sender.Method || owner.CredentialID != sender.CredentialID || !s.remoteSenderAllowed(owner, caller) {
				return remoteChange{}, errSubscriptionUnavailable
			}
			if req.Action == "add" && (old.Remote.Registration != row.Remote.Registration || old.TargetCreated != row.TargetCreated) {
				return remoteChange{}, errSubscriptionUnavailable
			}
		}
		if req.Action != "remove" && s.remoteSenderAllowed(owner, caller) {
			_, problem := s.connectedHosts.reportConnection(server, old.Remote.Registration)
			if problem != errSubscriptionUnavailable {
				change.row = old
				return change, nil
			}
		}
		removed = old.Remote.ID
		rows = slices.Delete(rows, i, i+1)
	} else if req.Action != "add" {
		return remoteChange{}, nil
	}
	if req.Action == "add" {
		// Keep the per-caller Host route budget even across reconnects.
		active := 0
		for _, existing := range rows {
			var owner queueSender
			if existing.Remote != nil && json.Unmarshal(existing.Authority, &owner) == nil && owner.SessionID == sender.SessionID {
				active++
			}
		}
		if active >= 32 {
			return remoteChange{}, errSubscriptionUnavailable
		}
		if _, err := s.connectedHosts.reportConnection(server, row.Remote.Registration); err != nil {
			return remoteChange{}, errSubscriptionUnavailable
		}
		row.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		row.Authority, err = json.Marshal(sender)
		if err != nil {
			return remoteChange{}, errSubscriptionUnavailable
		}
		rows = append(rows, row)
	}
	if err := s.store.SaveAgentSubscriptions(rows); err != nil {
		return remoteChange{}, errSubscriptionUnavailable
	}
	if removed != "" {
		s.stopRemoteWatch(removed)
	}
	if req.Action == "add" {
		s.startRemoteWatch(row)
	}
	if req.Action == "add" {
		change.row = row
	}
	change.removed = removed != ""
	return change, nil
}

// The subscription and cursor live on the requester. The target never
// retains a watcher that would need a second, fallible unsubscribe RPC.
type remoteWatch struct {
	cancel context.CancelFunc
	route  atomic.Pointer[reportRoute]
}

func (s *Server) startRemoteWatch(row store.AgentSubscription) {
	id := row.Remote.ID
	ctx, cancel := context.WithCancel(s.backgroundContext())
	w := &remoteWatch{cancel: cancel}
	s.subscriptionsMu.Lock()
	if s.remoteWatches == nil {
		s.remoteWatches = make(map[string]*remoteWatch)
	}
	if s.remoteWatches[id] != nil {
		s.subscriptionsMu.Unlock()
		cancel()
		return
	}
	s.remoteWatches[id] = w
	s.subscriptionsMu.Unlock()
	cleanup := func() {
		cancel()
		s.subscriptionsMu.Lock()
		delete(s.remoteWatches, id)
		s.subscriptionsMu.Unlock()
	}
	if !s.startBackgroundTask(func() {
		defer cleanup()
		s.observeRemote(ctx, w, row)
	}) {
		cleanup()
	}
}

func (s *Server) remoteRoute(r store.AgentSubscription) *reportRoute {
	s.subscriptionsMu.Lock()
	watch := s.remoteWatches[r.Remote.ID]
	s.subscriptionsMu.Unlock()
	if watch == nil {
		return nil
	}
	route := watch.route.Load()
	if route == nil {
		return nil
	}
	select {
	case <-route.ended:
		return nil
	default:
	}
	conn, err := s.connectedHosts.reportConnection(r.Remote.ServerID, r.Remote.Registration)
	if err != nil || route.handle.conn != conn {
		return nil
	}
	return route
}

func (s *Server) remoteAuthority(r store.AgentSubscription) (queueSender, bool) {
	var sender queueSender
	caller := s.subscriptionAgent(r.Caller)
	if caller == nil || caller.CreatedAt != r.CallerCreated || json.Unmarshal(r.Authority, &sender) != nil {
		return sender, false
	}
	return sender, s.remoteSenderAllowed(sender, caller)
}

func (s *Server) observeRemote(ctx context.Context, w *remoteWatch, row store.AgentSubscription) {
	var route *reportRoute
	defer func() {
		if route != nil {
			route.handle.closeLocal()
		}
	}()
	for ctx.Err() == nil {
		sender, allowed := s.remoteAuthority(row)
		var result remoteResult
		var err error
		if !allowed {
			err = errSubscriptionUnavailable
		} else {
			if route == nil {
				probe, cancel := context.WithTimeout(ctx, 10*time.Second)
				route, err = s.openReportRoute(probe, row, sender)
				cancel()
			}
			if err == nil {
				result, err = route.read(ctx, row.Target, &row.LastTurn)
			}
		}
		if ctx.Err() != nil {
			return
		}
		if err == errSubscriptionUnavailable || (err == nil && result.CreatedAt != row.TargetCreated) {
			w.route.Store(nil)
			s.dropRemoteWatch(row.Remote.ID)
			return
		}
		if err != nil {
			w.route.Store(nil)
			if route != nil {
				route.handle.closeLocal()
				route = nil
			}
		} else {
			connected := w.route.Swap(route) == nil
			if connected || row.LastTurn != result.Turn || row.Remote.Busy != result.Busy {
				var ok bool
				row, ok = s.acceptRemoteReport(row, result, connected)
				if !ok {
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (s *Server) dropRemoteWatch(id string) {
	s.stopRemoteWatch(id)
	defer s.beginSubscriptionCommit()()
	rows, err := s.store.AgentSubscriptions()
	if err == nil {
		n := len(rows)
		rows = slices.DeleteFunc(rows, func(r store.AgentSubscription) bool { return r.Remote != nil && r.Remote.ID == id })
		if n != len(rows) {
			err = s.store.SaveAgentSubscriptions(rows)
		}
	}
	if err != nil {
		slog.Warn("Could not retire remote Agent subscription", "error", err)
	}
}

func (s *Server) acceptRemoteReport(row store.AgentSubscription, result remoteResult, connected bool) (store.AgentSubscription, bool) {
	defer s.beginSubscriptionCommit()()
	rows, err := s.store.AgentSubscriptions()
	if err != nil {
		return row, true
	}
	i := slices.IndexFunc(rows, func(r store.AgentSubscription) bool { return r.Remote != nil && r.Remote.ID == row.Remote.ID })
	if i < 0 {
		return row, false
	}
	r := &rows[i]
	if !s.reportAllowed(*r) {
		return row, true
	}
	changed := r.Remote.Busy != result.Busy
	r.Remote.Busy = result.Busy
	if result.Turn != "" && result.Turn != r.LastTurn && result.Body != "" && !result.Busy {
		r.Pending = slices.DeleteFunc(r.Pending, func(p store.AgentReport) bool { return !p.Failure && p.Attempt == "" })
		r.LastTurn = result.Turn
		r.Interrupted = result.Incomplete
		r.Pending = append(r.Pending, store.AgentReport{Turn: result.Turn, At: time.Now().UnixNano(), Body: result.Body, Failure: result.Failure})
		changed = true
	}
	if changed {
		if err := s.store.SaveAgentSubscriptions(rows); err != nil {
			slog.Warn("Could not save remote Agent report", "error", err)
			return row, true
		}
	}
	if (connected || changed) && len(r.Pending) > 0 && !r.Remote.Busy {
		s.wakeAgentReports(r.Caller)
	}
	return *r, true
}

func (s *Server) stopRemoteWatch(id string) {
	s.subscriptionsMu.Lock()
	w := s.remoteWatches[id]
	s.subscriptionsMu.Unlock()
	if w != nil {
		w.route.Store(nil)
		w.cancel()
	}
}

// Recheck at both sides of provider preparation. The remote Agent may
// have acquired a new blocker without advancing its settled turn.
func (s *Server) remoteReadiness(ctx context.Context, row store.AgentSubscription) (reportReadiness, bool) {
	route := s.remoteRoute(row)
	if route == nil {
		return reportReadiness{}, false
	}
	latest, err := route.read(ctx, row.Target, nil)
	if err == errSubscriptionUnavailable || err == nil && latest.CreatedAt != row.TargetCreated {
		s.dropRemoteWatch(row.Remote.ID)
		return reportReadiness{}, false
	}
	if err != nil || latest.Turn != row.LastTurn || latest.Busy || route != s.remoteRoute(row) {
		s.wakeAgentReports(row.Caller)
		return reportReadiness{}, false
	}
	return reportReadiness{turn: latest.Turn, incomplete: latest.Incomplete}, true
}
