package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
)

type inboxEvent = store.ChiefInboxEvent

type chiefInbox struct {
	mu       sync.Mutex
	draining map[string]bool
}

// Explicit adoption takes precedence without reparenting the Worker. Resolve
// one recipient even when the main Chief is also the direct parent.
func chiefAssociationID(worker store.AgentRecord) string {
	if followed := worker.Labels[agentlabels.ChiefFollowAgentIDLabel]; followed != "" {
		return followed
	}
	return managedParentID(worker)
}

// chiefInboxOwner is the association check both at receipt and before delivery.
func (b *chiefBridge) chiefInboxOwner(worker store.AgentRecord, agents []store.AgentRecord) string {
	if worker.ArchivedAt != nil || worker.Internal {
		return ""
	}
	id := chiefAssociationID(worker)
	if id == "" || id == worker.ID {
		return ""
	}
	for _, a := range agents {
		if a.ID == id && a.ArchivedAt == nil && agentlabels.IsChiefSession(a.Labels) && !agentlabels.IsEphemeralSession(a.Labels) && b.isHomeAgent(a) {
			return id
		}
	}
	return ""
}

func (s *Server) inboxTurnID(mp *managedPi, id string) string {
	if id != "" {
		return id
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("%s:seq:%d", mp.runtimeID, mp.turnSeq)
}

func (b *chiefBridge) receiveMessage(rec store.AgentRecord, id, at string) {
	if id != "" {
		b.receiveInbox(rec, inboxEvent{Kind: "message", MessageID: id, At: at})
	}
}

func (b *chiefBridge) receivePermission(mp *managedPi, request map[string]any, at string) {
	id, _ := request["id"].(string)
	if id == "" {
		return
	}
	turn, _ := mp.turns.lookup("")
	b.receiveInbox(mp.recordSnapshot(), inboxEvent{At: at, Kind: "permission", TurnID: turn.id, RequestID: id})
}

// A detached or archived worker and an answered or expired request no longer
// require a decision. Never resume a worker to rediscover a permission.
func (b *chiefBridge) inactiveInboxEvents(items []inboxEvent) (map[string]bool, error) {
	agents, err := b.srv.store.ListAgents()
	if err != nil {
		return nil, err
	}
	type association struct{ chiefID, adoptionID string }
	owners := map[string]association{}
	stale := map[string]bool{}
	for _, item := range items {
		// Detach ends future work. An uncertain past delivery still needs an explicit receipt.
		if item.State == "review" || item.Delivery != "" {
			continue
		}
		owner, ok := owners[item.AgentID]
		if !ok {
			for _, worker := range agents {
				if worker.ID == item.AgentID {
					owner = association{b.chiefInboxOwner(worker, agents), worker.ChiefAdoptionID}
					break
				}
			}
			owners[item.AgentID] = owner
		}

		if owner.chiefID != item.ChiefID || owner.adoptionID != item.AdoptionID {
			stale[item.EventID] = true
			continue
		}
		if item.Kind != "permission" {
			continue
		}
		mp := b.loadedAgent(item.AgentID)
		if mp == nil || !slices.ContainsFunc(mp.session.PendingPermissions(), func(p map[string]any) bool { return p["id"] == item.RequestID }) {
			stale[item.EventID] = true
		}
	}
	return stale, nil
}

func (b *chiefBridge) receiveInbox(rec store.AgentRecord, item inboxEvent) {
	if b == nil || chiefAssociationID(rec) == "" {
		return
	}
	agents, err := b.srv.store.ListAgents()
	if err != nil {
		slog.Warn("chief inbox: read agents", "err", err)
		return
	}
	for _, worker := range agents {
		if worker.ID == rec.ID && worker.ChiefAdoptionID == rec.ChiefAdoptionID && chiefAssociationID(worker) == chiefAssociationID(rec) {
			item.AdoptionID = rec.ChiefAdoptionID
			item.ChiefID = b.chiefInboxOwner(worker, agents)
			break
		}
	}
	if item.ChiefID == "" {
		return
	}
	item.AgentID = rec.ID
	runtimeID := ""
	if mp := b.loadedAgent(rec.ID); mp != nil && item.TurnID != "" {
		if started, _ := mp.turns.lookup(item.TurnID); started.state != "unknown" {
			runtimeID = mp.runtimeID
		}
	}
	added, err := b.srv.store.ReceiveChiefInbox(item, runtimeID)
	if err != nil {
		slog.Warn("chief inbox: save", "err", err)
		return
	}
	if added && item.Kind != "message" {
		b.wakeInbox(item.ChiefID)
	}
}

func (b *chiefBridge) recordInboxResult(batch, text string, notify bool) (bool, error) {
	return b.srv.store.RecordChiefInboxResult(batch, text, notify, b.inactiveInboxEvents)
}

func (b *chiefBridge) finishInbox(batch string, success bool) {
	if err := b.srv.store.FinishChiefInbox(batch, success); err != nil {
		slog.Warn("chief inbox: commit receipt", "err", err)
	}
}

func (s *Server) handleChiefInboxAck(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		BatchID   string `json:"batchId"`
	}
	err := json.Unmarshal(raw, &req)
	if err == nil {
		err = s.store.AcknowledgeChiefInbox(req.BatchID, s.chief.inactiveInboxEvents)
	}
	payload := map[string]any{"requestId": req.RequestID, "batchId": req.BatchID, "error": nil}
	if err != nil {
		payload["error"] = err.Error()
	}
	_ = s.sendSessionMsg(ctx, sink, "chief.inbox.ack.response", payload)
}

func (s *Server) handleChiefInboxList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	items, err := s.store.ListChiefInbox(s.chief.inactiveInboxEvents)
	payload := map[string]any{"requestId": req.RequestID, "items": []inboxEvent{}, "error": nil}
	if err != nil {
		payload["error"] = err.Error()
	} else if len(items) > 0 {
		payload["items"] = items
	}
	_ = s.sendSessionMsg(ctx, sink, "chief.inbox.list.response", payload)
}
