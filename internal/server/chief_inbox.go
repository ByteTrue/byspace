package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/store"
)

// Keep source references outside the editable workspace. The source timeline remains
// authoritative for message contents and the outcome of any tool use.
type inboxEvent struct {
	Earlier      int    `json:"earlier,omitempty"`
	ChiefID      string `json:"chiefId"`
	AgentID      string `json:"agentId"`
	TurnID       string `json:"turnId,omitempty"`
	RequestID    string `json:"requestId,omitempty"`
	MessageID    string `json:"messageId,omitempty"`
	Delivery     string `json:"delivery,omitempty"`
	ResultDigest string `json:"resultDigest,omitempty"`
	BatchID      string `json:"batchId,omitempty"`
	EventID      string `json:"eventId"`
	Kind         string `json:"kind"`
	State        string `json:"state"`
	At           string `json:"at"`
}

type chiefInbox struct {
	mu       sync.Mutex
	draining map[string]bool
}
type inboxFile struct {
	Running []inboxEvent `json:"running,omitempty"`
	Items   []inboxEvent `json:"items"`
	Seen    []string     `json:"seen"`
}

// Explicit adoption takes precedence without reparenting the Worker. Resolve
// one recipient even when the main Chief is also the direct parent.
func chiefAssociationID(worker store.AgentRecord) string {
	if followed := worker.Labels[agentlabels.ChiefFollowAgentIDLabel]; followed != "" {
		return followed
	}
	return idleRuntimeParentID(worker)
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

func (b *chiefBridge) inboxPath() string { return filepath.Join(b.srv.homeDir, "chief-inbox.json") }
func (b *chiefBridge) readInbox() (inboxFile, error) {
	var f inboxFile
	data, err := os.ReadFile(b.inboxPath())
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	err = json.Unmarshal(data, &f)
	return f, err
}
func (b *chiefBridge) writeInbox(f inboxFile) error {
	f.boundBacklog()
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return home.WriteAtomic(b.inboxPath(), data, 0600)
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
func (b *chiefBridge) activeInbox() (inboxFile, error) {
	f, err := b.readInbox()
	if err != nil || len(f.Items) == 0 {
		return f, err
	}
	agents, err := b.srv.store.ListAgents()
	if err != nil {
		return f, err
	}
	owners := map[string]string{}
	n := len(f.Items)
	f.Items = slices.DeleteFunc(f.Items, func(item inboxEvent) bool {
		owner, ok := owners[item.AgentID]
		if !ok {
			for _, worker := range agents {
				if worker.ID == item.AgentID {
					owner = b.chiefInboxOwner(worker, agents)
					break
				}
			}
			owners[item.AgentID] = owner
		}
		if owner != item.ChiefID {
			return true
		}
		if item.Kind != "permission" {
			return false
		}
		mp := b.loadedAgent(item.AgentID)
		if mp == nil {
			return true
		}
		return !slices.ContainsFunc(mp.session.PendingPermissions(), func(p map[string]any) bool { return p["id"] == item.RequestID })
	})
	if len(f.Items) != n {
		err = b.writeInbox(f)
	}
	return f, err
}

// Retain the latest 64 references per source and state, carrying forward an
// explicit count of earlier changes. A pending burst cannot evict a batch
// that is already being processed or waiting for manual reconciliation.
func (f *inboxFile) boundBacklog() {
	type key struct{ source, state string }
	counts := map[key]int{}
	first := map[key]int{}
	for i := len(f.Items) - 1; i >= 0; i-- {
		item := &f.Items[i]
		k := key{item.AgentID, item.State}
		counts[k]++
		if counts[k] <= 64 {
			first[k] = i
			continue
		}
		f.Items[first[k]].Earlier += item.Earlier + 1
		item.EventID = ""
	}
	f.Items = slices.DeleteFunc(f.Items, func(item inboxEvent) bool { return item.EventID == "" })
}

func (b *chiefBridge) receiveInbox(rec store.AgentRecord, item inboxEvent) {
	if b == nil || chiefAssociationID(rec) == "" {
		return
	}
	b.inbox.mu.Lock()
	defer b.inbox.mu.Unlock()
	agents, err := b.srv.store.ListAgents()
	if err != nil {
		slog.Warn("chief inbox: read agents", "err", err)
		return
	}
	for _, worker := range agents {
		if worker.ID == rec.ID {
			item.ChiefID = b.chiefInboxOwner(worker, agents)
			break
		}
	}
	if item.ChiefID == "" {
		return
	}
	item.AgentID = rec.ID
	item.State = "pending"
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(item.ChiefID+"\x00"+item.AgentID+"\x00"+item.TurnID+"\x00"+item.Kind+"\x00"+item.RequestID+"\x00"+item.MessageID)))
	// Pi's turn_1 is local to a runtime. Also remember the unqualified key
	// so a replay without a fresh start cannot impersonate a new turn.
	item.EventID = key
	if mp := b.loadedAgent(rec.ID); mp != nil && item.TurnID != "" {
		if started, _ := mp.turns.lookup(item.TurnID); started.state != "unknown" {
			item.EventID = fmt.Sprintf("%x", sha256.Sum256([]byte(mp.runtimeID+key)))
		}
	}
	f, err := b.readInbox()
	if err != nil {
		slog.Warn("chief inbox: read", "err", err)
		return
	}
	if slices.Contains(f.Seen, item.EventID) || slices.ContainsFunc(f.Items, func(e inboxEvent) bool { return e.EventID == item.EventID }) {
		return
	}
	// The start marker and terminal event change in the same atomic write.
	if item.Kind != "message" && item.Kind != "permission" {
		f.Running = slices.DeleteFunc(f.Running, func(start inboxEvent) bool {
			return start.AgentID == item.AgentID && (item.Kind == "started" || item.Kind == "interrupted" || start.TurnID == item.TurnID)
		})
	}
	if item.Kind == "started" {
		f.Running = append(f.Running, item)
		if err := b.writeInbox(f); err != nil {
			slog.Warn("chief inbox: record start", "err", err)
		}
		return
	}
	f.Items = append(f.Items, item)
	if key != item.EventID {
		f.Seen = append(f.Seen, key)
	}
	f.Seen = append(f.Seen, item.EventID)
	if len(f.Seen) > 1024 {
		f.Seen = f.Seen[len(f.Seen)-1024:]
	}
	if err := b.writeInbox(f); err != nil {
		slog.Warn("chief inbox: save", "err", err)
		return
	}
	if item.Kind != "message" {
		b.wakeInboxLocked(item.ChiefID)
	}
}

// Record the result before any external delivery. A crash after this point
// either has a local receipt or leaves a visible, uncertain delivery. The
// batch ID is also the optimistic message ID in the Chief timeline.
func (b *chiefBridge) recordInboxResult(batch, text string, notify bool) (bool, error) {
	b.inbox.mu.Lock()
	defer b.inbox.mu.Unlock()
	f, err := b.activeInbox()
	if err != nil {
		return false, err
	}
	source := ""
	for _, item := range f.Items {
		if item.BatchID == batch && item.State == "processing" && item.Kind != "message" {
			source = item.AgentID
			break
		}
	}
	notify = notify && source != "" && !slices.ContainsFunc(f.Items, func(item inboxEvent) bool { return item.AgentID == source && item.State == "pending" })
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	for i, item := range f.Items {
		if item.BatchID != batch || item.State != "processing" {
			continue
		}
		f.Items[i].ResultDigest = digest
		if notify {
			f.Items[i].Delivery = "unknown"
		}
	}
	return notify, b.writeInbox(f)
}

func (b *chiefBridge) finishInbox(batch string, success bool) {
	b.inbox.mu.Lock()
	defer b.inbox.mu.Unlock()
	f, err := b.activeInbox()
	if err != nil {
		slog.Warn("chief inbox: read receipt", "err", err)
		return
	}
	source := ""
	for i := range f.Items {
		if f.Items[i].BatchID == batch && f.Items[i].State == "processing" {
			source = f.Items[i].AgentID
			f.Items[i].State = "review"
		}
	}
	if source == "" {
		return
	}
	if success {
		f.Items = slices.DeleteFunc(f.Items, func(item inboxEvent) bool { return item.BatchID == batch })
	}
	if err := b.writeInbox(f); err != nil {
		slog.Warn("chief inbox: commit receipt", "err", err)
	}
}

func (s *Server) handleChiefInboxList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	b := s.chief
	b.inbox.mu.Lock()
	f, err := b.activeInbox()
	b.inbox.mu.Unlock()
	payload := map[string]any{"requestId": req.RequestID, "items": []inboxEvent{}, "error": nil}
	if err != nil {
		payload["error"] = err.Error()
	} else if len(f.Items) > 0 {
		payload["items"] = f.Items
	}
	_ = sendSessionMsg(ctx, sink, "chief.inbox.list.response", payload)
}
