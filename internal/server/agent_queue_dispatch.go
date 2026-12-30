package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"

	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/ByteTrue/byspace/internal/store"
)

// One active drain per recipient. A wake racing the idle check must be
// observed, but no goroutine waits for a running turn or a disconnected user.
type agentQueues struct {
	mu      sync.Mutex
	running map[string]bool
}

func (q *agentQueues) active(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	_, ok := q.running[id]
	return ok
}

// StartAgentQueues runs only on the controlling daemon. Constructing a
// Server for an offline command must never launch a provider.
func (s *Server) StartAgentQueues() {
	s.startBackgroundTask(func() {
		s.recoverAgentReports()
		agents, err := s.store.ListAgents()
		if err != nil {
			slog.Warn("could not read agents for queue recovery", "error", err)
			return
		}
		for _, rec := range agents {
			if s.bgCtx.Err() != nil {
				return
			}
			if !queueTarget(&rec) {
				continue
			}
			q, err := s.store.ReadAgentQueue(rec.ID)
			if err != nil {
				slog.Warn("could not recover agent queue", "agentId", rec.ID)
				continue
			}
			if len(q.Items) > 0 && q.Hold == 0 && q.Items[0].Attempt == "" {
				s.wakeAgentQueue(rec.ID)
			}
		}
	})
}

func (s *Server) wakeAgentQueue(id string) {
	if s.bgCtx == nil || s.bgCtx.Err() != nil {
		return
	}
	queues := &s.queues
	queues.mu.Lock()
	defer queues.mu.Unlock()
	if queues.running == nil {
		queues.running = make(map[string]bool)
	}
	if _, exists := queues.running[id]; exists {
		queues.running[id] = true
		return
	}
	queues.running[id] = false
	if !s.startBackgroundTask(func() {
		for {
			again := s.dispatchQueuedPrompt(s.bgCtx, id)
			queues.mu.Lock()
			if (!again && !queues.running[id]) || s.bgCtx.Err() != nil {
				delete(queues.running, id)
				queues.mu.Unlock()
				return
			}
			queues.running[id] = false
			queues.mu.Unlock()
		}
	}) {
		delete(queues.running, id)
	}
}

func (s *Server) queueSenderAllowed(sender queueSender, rec *store.AgentRecord) bool {
	if !queueVisible(rec) || rec.WorkspaceID != sender.WorkspaceID || rec.Cwd != sender.Cwd || sender.AccountID == "" {
		return false
	}
	if checker := s.newScopeChecker(sender.Scope); checker != nil && !checker.allowsAgentRecord(*rec) {
		return false
	}
	// Only the daemon can stamp an Agent watch digest. Its durable
	// authority is limited to this same Agent incarnation and checkout.
	if sender.Method == "agent_credential" {
		return sender.SessionID == "" && sender.WatchAgentCreated != "" &&
			sender.WatchAgentCreated == rec.CreatedAt && sender.AccountID == "agent:"+rec.ID &&
			heartbeatTarget(rec) && authz.New(agentCredentialPermissions).AllowsInbound("agent.change_watch.set.request")
	}
	if sender.SessionID == "" {
		return false
	}
	s.mu.Lock()
	client := s.clientSessions[sender.SessionID]
	var scope *sessionAccessScope
	live := false
	if client != nil {
		scope = cloneSessionAccessScope(client.Scope)
		live = (!sender.LiveOnly || len(client.Sinks) > 0) && client.AccountID == sender.AccountID && client.CredentialID == sender.CredentialID && authz.New(client.Permissions).AllowsInbound("agent.queue.admit.request")
	}
	s.mu.Unlock()
	if (sender.LiveOnly || client != nil) && !live {
		return false
	}
	if checker := s.newScopeChecker(scope); checker != nil && !checker.allowsAgentRecord(*rec) {
		return false
	}
	switch sender.Method {
	case "device_key":
		credential, _, _ := s.access.admissionCredential(sender.CredentialID, "")
		if credential == nil || credential.Account.ID != sender.AccountID {
			return false
		}
	case "unprotected":
		if sender.AccountID != "owner" || s.access.isProtected() {
			return false
		}
	case "owner_ipc":
		if sender.AccountID != "owner" {
			return false
		}
	case "password":
		if !live || sender.AccountID != "owner" {
			return false
		}
	default:
		return false
	}
	permissions, ok := s.access.activeAccountPermissions(sender.AccountID)
	return ok && authz.New(permissions).AllowsInbound("agent.queue.admit.request")
}

type queueAttempt struct {
	seq       int64
	sender    queueSender
	claimed   bool
	attempted bool
}

var errQueueBusy = errors.New("agent queue awaiting turn completion")

func (s *Server) dispatchQueuedPrompt(ctx context.Context, id string) bool {
	q, err := s.store.ReadAgentQueue(id)
	if err != nil {
		slog.Warn("could not read agent queue", "agentId", id)
		return false
	}
	if len(q.Items) == 0 || q.Hold != 0 || q.Items[0].Attempt != "" || ctx.Err() != nil {
		return false
	}
	row := q.Items[0]
	attempt := &queueAttempt{seq: row.Seq}
	var req sendAgentMessageRequest
	rec, readErr := s.store.GetAgent(id)
	if rec != nil && rec.Rewind != nil {
		return false
	}
	if readErr != nil || row.Revoked || json.Unmarshal(row.Sender, &attempt.sender) != nil || json.Unmarshal(row.Content, &req) != nil || (req.ProviderSwitch != nil && row.Promotion == "steer") || req.ActiveTurnBehavior != "" || !s.queueSenderAllowed(attempt.sender, rec) {
		err = errors.New("agent queue target unavailable")
	} else {
		req.AgentID = id
		req.MessageID = row.ID
		req.ActiveTurnBehavior = row.Promotion
		req.queued = attempt
		_, err = s.commands().sendAgentMessage(ctx, req, "")
	}
	if err == nil {
		return true
	}
	if !attempt.claimed && (errors.Is(err, store.ErrRewindPending) || errors.Is(err, errQueueBusy) || errors.Is(err, store.ErrQueueChanged) || ctx.Err() != nil) {
		return false
	}
	epoch := ""
	if attempt.claimed {
		epoch = s.epoch
	}
	if failErr := s.store.FailQueuedPrompt(id, row.Seq, epoch, attempt.attempted); failErr != nil && !errors.Is(failErr, store.ErrQueueChanged) {
		slog.Warn("could not hold agent queue", "agentId", id, "error", failErr)
	}
	return false
}

// A direct prompt releases only a hold that preceded its own admission.
// Commands such as /status leave held work untouched.
func (s *Server) directQueueRevision(id, text string) int64 {
	if first := strings.Fields(text); len(first) > 0 && strings.HasPrefix(first[0], "/") && len(first[0]) > 1 && !strings.Contains(first[0][1:], "/") {
		return 0
	}
	q, err := s.store.ReadAgentQueue(id)
	if err == nil && q.Reopenable() {
		return q.Revision
	}
	return 0
}
