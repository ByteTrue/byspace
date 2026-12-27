package server

import (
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

func (b *chiefBridge) receiveMessage(rec store.AgentRecord, id, at string) {
	if id != "" {
		b.receiveInbox(rec, inboxEvent{Kind: "message", MessageID: id, At: at})
	}
}

func (b *chiefBridge) receivePermission(mp *managedAgent, request map[string]any, at string) {
	id, _ := request["id"].(string)
	if id == "" {
		return
	}
	turn := b.host.permissionTurnID(mp)
	b.receiveInbox(mp.recordSnapshot(), inboxEvent{At: at, Kind: "permission", TurnID: turn, RequestID: id})
}

// A detached or archived worker and an answered or expired request no longer
// require a decision. Never resume a worker to rediscover a permission.
func (b *chiefBridge) inactiveInboxEvents(items []inboxEvent) (map[string]bool, error) {
	agents, err := b.host.listAgents()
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
	agents, err := b.host.listAgents()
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
	if mp := b.loadedAgent(rec.ID); mp != nil {
		runtimeID = b.host.inboxRuntimeID(mp, item.TurnID)
	}
	added, err := b.host.receiveChiefInbox(item, runtimeID)
	if err != nil {
		slog.Warn("chief inbox: save", "err", err)
		return
	}
	if added && item.Kind != "message" {
		b.wakeInbox(item.ChiefID)
	}
}

func (b *chiefBridge) recordInboxResult(batch, text string, notify bool) (bool, error) {
	return b.host.recordChiefInboxResult(batch, text, notify, b.inactiveInboxEvents)
}

func (b *chiefBridge) finishInbox(batch string, success bool) {
	if err := b.host.finishChiefInbox(batch, success); err != nil {
		slog.Warn("chief inbox: commit receipt", "err", err)
	}
}

func (b *chiefBridge) ackInbox(batch string) error {
	return b.host.ackChiefInbox(batch, b.inactiveInboxEvents)
}

func (b *chiefBridge) listInbox() ([]inboxEvent, error) {
	return b.host.listChiefInbox(b.inactiveInboxEvents)
}
