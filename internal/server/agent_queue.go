package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/store"
)

// Only the connection can supply sender identity. No passwords, tokens or
// permissions are persisted. Scope is a ceiling, never a grant.
type queueSender struct {
	WatchAgentCreated string `json:",omitempty"`
	AccountID         string
	Label             string
	Method            string
	CredentialID      string
	SessionID         string
	LiveOnly          bool
	Scope             *sessionAccessScope
	WorkspaceID       string
	Cwd               string
}

type queueContent struct {
	ProviderSwitch *protocoldto.ProviderSwitch    `json:"providerSwitch,omitempty"`
	Text           string                         `json:"text"`
	Images         *[]protocoldto.ImageAttachment `json:"images,omitempty"`
	Attachments    *[]protocoldto.AgentAttachment `json:"attachments,omitempty"`
}

// Background dispatch requires a usable session. A fenced queue remains
// visible to its owners, including delivery checks and idempotent retries.
func queueTarget(rec *store.AgentRecord) bool {
	return queueVisible(rec) && rec.Rewind == nil
}

func queueVisible(rec *store.AgentRecord) bool {
	return rec != nil && !rec.Internal && !isClientHiddenAgent(*rec) && rec.ArchivedAt == nil
}

// Queue RPCs validate the generated wire contract before resolving the exact
// Agent. A revoked connection cannot publish a snapshot back to its old scope.
func (s *Server) queueRequestTarget(ctx context.Context, sink frameSink, kind string, raw json.RawMessage, id string, decodeErr error) *store.AgentRecord {
	var base struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &base)
	if decodeErr != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{"requestType": kind, "requestId": base.RequestID, "code": "invalid_input", "error": "Invalid agent queue request"})
		return nil
	}
	rec, err := s.store.GetAgent(id)
	if err != nil || !queueVisible(rec) || !s.accessCurrent(s.requestSessionContext(ctx, sink)) || ctx.Err() != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{"requestType": kind, "requestId": base.RequestID, "code": "access_denied", "error": "Agent unavailable"})
		return nil
	}
	return rec
}

func (s *Server) handleAdmitAgentQueue(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.AdmitAgentQueueRequest]("agent.queue.admit.request", raw)
	rec := s.queueRequestTarget(ctx, sink, "agent.queue.admit.request", raw, req.AgentId, err)
	if rec == nil {
		return
	}
	content := queueContent{ProviderSwitch: req.ProviderSwitch, Text: req.Text, Images: req.Images, Attachments: req.Attachments}
	seq, err := s.admitQueue(ctx, s.requestSessionContext(ctx, sink), s.clientSessionID(sink), *rec, req.MessageId, content)
	var sequence any
	if err == nil {
		sequence = seq
		s.wakeAgentQueue(rec.ID)
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.queue.admit.response", map[string]any{
		"requestId": req.RequestId, "agentId": req.AgentId, "messageId": req.MessageId, "seq": sequence, "error": errorText(err),
	})
}

func (s *Server) handleReopenAgentQueue(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.ReopenAgentQueueRequest]("agent.queue.reopen.request", raw)
	if s.queueRequestTarget(ctx, sink, "agent.queue.reopen.request", raw, req.AgentId, err) == nil {
		return
	}
	err = s.store.ReopenAgentQueue(req.AgentId, int64(req.Revision))
	if err == nil {
		s.wakeAgentQueue(req.AgentId)
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.queue.reopen.response", map[string]any{
		"requestId": req.RequestId, "agentId": req.AgentId, "error": errorText(err),
	})
}

func (s *Server) handleListAgentQueue(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.ListAgentQueueRequest]("agent.queue.list.request", raw)
	if s.queueRequestTarget(ctx, sink, "agent.queue.list.request", raw, req.AgentId, err) == nil {
		return
	}
	q, err := s.store.ReadAgentQueue(req.AgentId)
	held := q.Hold != 0
	rows := make([]any, 0, len(q.Items))
	for i, row := range q.Items {
		var sender queueSender
		var content queueContent
		if json.Unmarshal(row.Sender, &sender) != nil || json.Unmarshal(row.Content, &content) != nil {
			err = store.ErrQueueStorage
			rows = rows[:0]
			break
		}
		state := "queued"
		if row.Promotion != "" && q.Hold == 0 {
			state = "dispatching"
		}
		if i == 0 && row.Revoked {
			held = true
		}
		if row.Attempt != "" {
			state = "unknown"
			if row.Attempt == s.epoch && s.queues.active(req.AgentId) {
				state = "dispatching"
			} else {
				held = true
			}
		}
		count := 0
		editable := true
		if content.Images != nil {
			count += len(*content.Images)
		}
		if content.Attachments != nil {
			count += len(*content.Attachments)
			for _, a := range *content.Attachments {
				if a.Type != "uploaded_file" {
					editable = false
				}
			}
		}
		item := map[string]any{"editable": editable, "attachmentCount": count, "messageId": row.ID, "seq": row.Seq, "text": content.Text, "accountId": sender.AccountID, "author": sender.Label, "state": state}
		if content.ProviderSwitch != nil {
			item["providerSwitch"] = content.ProviderSwitch
		}
		rows = append(rows, item)
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.queue.list.response", map[string]any{
		"requestId": req.RequestId, "agentId": req.AgentId, "revision": q.Revision, "held": held, "items": rows, "error": errorText(err),
	})
}

func (s *Server) admitQueue(ctx context.Context, session SessionContext, sessionID string, rec store.AgentRecord, messageID string, input queueContent) (int64, error) {
	if input.ProviderSwitch != nil && input.ProviderSwitch.ProviderOptions != nil {
		return 0, errors.New("provider launch options cannot be shared in a queue")
	}
	var prompt sendAgentMessageRequest
	content, err := json.Marshal(input)
	if err != nil || json.Unmarshal(content, &prompt) != nil || strings.TrimSpace(prompt.Text) == "" && len(prompt.Images) == 0 && len(prompt.Attachments) == 0 {
		return 0, errors.New("empty or invalid prompt")
	}
	sender, err := s.queueSender(session, sessionID, rec)
	if err != nil {
		return 0, err
	}
	identity, err := json.Marshal(sender)
	if err != nil {
		return 0, err
	}
	seq, err := s.store.AdmitQueuedPrompt(ctx, rec.ID, messageID, sender.AccountID, content, identity)
	// A concurrent restriction may have scanned the queue before this append.
	if err == nil && !s.accessCurrent(session) && !s.queueSenderAllowed(sender, &rec) {
		if err := s.store.RevokeQueuedSender(rec.ID, sessionID); err != nil {
			return 0, err
		}
	}
	return seq, err
}

func (s *Server) restrictQueuedSenders(sessionIDs []string, scope *sessionAccessScope) error {
	checker := s.newScopeChecker(scope)
	if checker == nil {
		return nil
	}
	type pending struct{ session, id string }
	var targets []pending
	s.mu.Lock()
	for _, sessionID := range sessionIDs {
		if client := s.clientSessions[sessionID]; client != nil {
			for id := range client.queuedAgents {
				targets = append(targets, pending{sessionID, id})
			}
		}
	}
	s.mu.Unlock()
	problem := errors.Join(s.restrictChangeWatches(sessionIDs, checker), s.restrictAgentSubscriptions(sessionIDs, checker))
	for _, target := range targets {
		if !checker.allowsAgent(target.id) {
			problem = errors.Join(problem, s.store.RevokeQueuedSender(target.id, target.session))
		}
	}
	return problem
}

func (s *Server) queueSender(session SessionContext, sessionID string, rec store.AgentRecord) (queueSender, error) {
	p := session.Principal()
	sender := queueSender{AccountID: p.AccountID(), Label: p.AccountLabel(), CredentialID: p.CredentialID(), Method: p.AuthMethod(), Scope: p.Scope(), SessionID: sessionID, WorkspaceID: rec.WorkspaceID, Cwd: rec.Cwd}
	s.mu.Lock()
	client := s.clientSessions[sessionID]
	if client != nil {
		sender.LiveOnly = client.Routed || client.ViaSessionID != "" || sender.Method == "password"
		if client.queuedAgents == nil {
			client.queuedAgents = map[string]bool{}
		}
		client.queuedAgents[rec.ID] = true
	}
	s.mu.Unlock()
	if client == nil || !s.queueSenderAllowed(sender, &rec) || !s.accessCurrent(session) {
		return queueSender{}, errors.New("queue sender unavailable")
	}
	return sender, nil
}

func (s *Server) handleWithdrawAgentQueue(ctx context.Context, sink frameSink, raw json.RawMessage) {
	const kind = "agent.queue.withdraw.request"
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.WithdrawAgentQueueRequest](kind, raw)
	if s.queueRequestTarget(ctx, sink, kind, raw, req.AgentId, err) == nil {
		return
	}
	row, err := s.store.WithdrawQueuedPrompt(req.AgentId, req.MessageId)
	var content queueContent
	if err == nil {
		err = json.Unmarshal(row.Content, &content)
		s.wakeAgentQueue(req.AgentId)
	}
	reply := map[string]any{"requestId": req.RequestId, "agentId": req.AgentId, "messageId": req.MessageId, "text": content.Text, "error": errorText(err)}
	if content.ProviderSwitch != nil {
		reply["providerSwitch"] = content.ProviderSwitch
	}
	if content.Images != nil {
		reply["images"] = content.Images
	}
	if content.Attachments != nil {
		reply["attachments"] = content.Attachments
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.queue.withdraw.response", reply)
}

func (s *Server) handlePromoteAgentQueue(ctx context.Context, sink frameSink, raw json.RawMessage) {
	const kind = "agent.queue.promote.request"
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.PromoteAgentQueueRequest](kind, raw)
	if s.queueRequestTarget(ctx, sink, kind, raw, req.AgentId, err) == nil {
		return
	}
	err = s.store.PromoteQueuedPrompt(req.AgentId, req.MessageId, string(req.ActiveTurnBehavior))
	if err == nil {
		s.wakeAgentQueue(req.AgentId)
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.queue.promote.response", map[string]any{"requestId": req.RequestId, "agentId": req.AgentId, "messageId": req.MessageId, "error": errorText(err)})
}
