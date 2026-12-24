package server

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"

	"github.com/ByteTrue/byspace/internal/store"
)

// workspaceLabelJournalLimit bounds how far behind a client cursor may be for an incremental
// catch-up. Older cursors fall back to a snapshot instead of a delta missing removals.
const workspaceLabelJournalLimit = 256

// workspaceLabelSyncCursor is the replica cursor parsed from `workspace.label.list.request.sync`.
type workspaceLabelSyncCursor struct {
	Generation string
	AfterSeq   int
}

// workspaceLabelChange is one catalog mutation in the in-memory journal.
type workspaceLabelChange struct {
	kind         string
	label        store.LabelDefinition
	name         string
	previousName string
}

type workspaceLabelJournalEntry struct {
	generation string
	seq        int
	change     workspaceLabelChange
}

// workspaceLabelService owns the label catalog journal and the ordered per-sink delivery queue.
//
// The store persists the generation, headSeq and current definitions, and this service records
// the changes this daemon publishes so a cursor behind the head can be caught up incrementally.
// A cursor older than the retained journal, from another generation, or ahead of the head gets a
// snapshot: a delta cannot repair a replica whose removals it no longer remembers.
type workspaceLabelService struct {
	// ops serializes every label operation: catalog reads/mutations, journal recording and the
	// replies they enqueue. Holding it across those steps keeps updates, lists, responses and
	// errors in commit order on each sink's single writer.
	ops sync.Mutex
	// mu guards queue state and sink lifecycle only; it is never held across store or network I/O.
	mu          sync.Mutex
	initialized bool
	generation  string
	headSeq     int
	journal     []workspaceLabelJournalEntry
	// baseline is the catalog state immediately before the retained journal starts.
	// Replaying from it gives the exact delta for any cursor still inside the journal.
	baselineKnown bool
	baselineSeq   int
	baseline      map[string]store.LabelDefinition
	closed        bool
	wg            sync.WaitGroup
	sinks         map[frameSink]*workspaceLabelSink
}

func workspaceLabelStateMap(labels []store.LabelDefinition) map[string]store.LabelDefinition {
	state := make(map[string]store.LabelDefinition, len(labels))
	for _, label := range labels {
		state[store.LabelKey(label.Name)] = label
	}
	return state
}

func cloneWorkspaceLabelState(state map[string]store.LabelDefinition) map[string]store.LabelDefinition {
	cloned := make(map[string]store.LabelDefinition, len(state))
	for key, label := range state {
		cloned[key] = label
	}
	return cloned
}

func applyWorkspaceLabelChange(state map[string]store.LabelDefinition, change workspaceLabelChange) {
	switch change.kind {
	case "remove":
		delete(state, store.LabelKey(change.name))
	case "upsert":
		if change.previousName != "" {
			delete(state, store.LabelKey(change.previousName))
		}
		state[store.LabelKey(change.label.Name)] = change.label
	}
}

func workspaceLabelSubscribes(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed[0] != '{' {
		return false
	}
	var subscribe struct {
		SubscriptionID string `json:"subscriptionId"`
	}
	if err := json.Unmarshal(raw, &subscribe); err != nil {
		return false
	}
	return strings.TrimSpace(subscribe.SubscriptionID) != ""
}

// reconcileLocked aligns the journal with the catalog read from the store. Assumes ops is held.
func (l *workspaceLabelService) reconcileLocked(catalog store.LabelCatalog) {
	if !l.initialized || l.generation != catalog.Generation || catalog.HeadSeq < l.headSeq {
		l.initialized = true
		l.generation = catalog.Generation
		l.headSeq = catalog.HeadSeq
		l.journal = nil
		l.baseline = workspaceLabelStateMap(catalog.Labels)
		l.baselineSeq = catalog.HeadSeq
		l.baselineKnown = true
		return
	}
	if catalog.HeadSeq > l.headSeq {
		// The catalog advanced without a recorded journal entry (for example a restored file).
		// No incremental history can cover that gap, so start a fresh baseline at the head.
		l.generation = catalog.Generation
		l.headSeq = catalog.HeadSeq
		l.journal = nil
		l.baseline = workspaceLabelStateMap(catalog.Labels)
		l.baselineSeq = catalog.HeadSeq
		l.baselineKnown = true
		return
	}
	if len(l.journal) == 0 || !l.baselineKnown {
		l.generation = catalog.Generation
		l.headSeq = catalog.HeadSeq
		l.journal = nil
		l.baseline = workspaceLabelStateMap(catalog.Labels)
		l.baselineSeq = catalog.HeadSeq
		l.baselineKnown = true
	}
}

// recordLocked appends one committed catalog change. Assumes ops is held.
func (l *workspaceLabelService) recordLocked(entry workspaceLabelJournalEntry) {
	if !l.initialized || l.generation != entry.generation || entry.seq != l.headSeq+1 {
		l.initialized = true
		l.generation = entry.generation
		l.headSeq = entry.seq - 1
		l.journal = nil
		l.baseline = nil
		l.baselineSeq = entry.seq - 1
		l.baselineKnown = false
	}
	l.headSeq = entry.seq
	l.journal = append(l.journal, entry)
	if len(l.journal) > workspaceLabelJournalLimit {
		trim := len(l.journal) - workspaceLabelJournalLimit
		if l.baselineKnown {
			for _, dropped := range l.journal[:trim] {
				applyWorkspaceLabelChange(l.baseline, dropped.change)
			}
			l.baselineSeq = l.journal[trim-1].seq
		} else {
			l.baselineSeq = l.journal[trim].seq - 1
		}
		l.journal = append([]workspaceLabelJournalEntry(nil), l.journal[trim:]...)
	}
}

// synchronizeLocked answers a list read for cursor. Assumes ops is held and the journal has been
// reconciled with catalog.
func (l *workspaceLabelService) synchronizeLocked(catalog store.LabelCatalog, cursor *workspaceLabelSyncCursor) ([]store.LabelDefinition, []map[string]any, string) {
	snapshotLabels := make([]store.LabelDefinition, 0, len(catalog.Labels))
	snapshotLabels = append(snapshotLabels, catalog.Labels...)
	removals := make([]map[string]any, 0)
	canCatchUp := cursor != nil &&
		cursor.Generation != "" &&
		cursor.Generation == l.generation &&
		cursor.AfterSeq >= 0 &&
		cursor.AfterSeq <= l.headSeq &&
		l.baselineKnown &&
		cursor.AfterSeq >= l.baselineSeq
	if !canCatchUp {
		return snapshotLabels, removals, "snapshot"
	}
	afterSeq := cursor.AfterSeq
	if afterSeq == l.headSeq {
		return []store.LabelDefinition{}, removals, "changes"
	}
	if len(l.journal) == 0 ||
		l.journal[0].seq != l.baselineSeq+1 ||
		l.journal[len(l.journal)-1].seq != l.headSeq {
		return snapshotLabels, removals, "snapshot"
	}

	cursorState := cloneWorkspaceLabelState(l.baseline)
	for _, entry := range l.journal {
		if entry.seq > afterSeq {
			break
		}
		applyWorkspaceLabelChange(cursorState, entry.change)
	}
	finalState := workspaceLabelStateMap(catalog.Labels)
	touched := make(map[string]bool)
	presentAtCursor := make(map[string]bool, len(cursorState))
	for key := range cursorState {
		presentAtCursor[key] = true
	}
	lastAbsentSeq := make(map[string]int)
	state := cloneWorkspaceLabelState(cursorState)
	for _, entry := range l.journal {
		if entry.seq <= afterSeq {
			continue
		}
		switch entry.change.kind {
		case "remove":
			touched[store.LabelKey(entry.change.name)] = true
		case "upsert":
			if entry.change.previousName != "" {
				touched[store.LabelKey(entry.change.previousName)] = true
			}
			touched[store.LabelKey(entry.change.label.Name)] = true
		}
		applyWorkspaceLabelChange(state, entry.change)
		for key := range presentAtCursor {
			_, present := state[key]
			if presentAtCursor[key] && !present {
				lastAbsentSeq[key] = entry.seq
			}
			presentAtCursor[key] = present
		}
	}

	labelsOut := make([]store.LabelDefinition, 0, len(catalog.Labels))
	for _, label := range catalog.Labels {
		key := store.LabelKey(label.Name)
		previous, existed := cursorState[key]
		if !existed || touched[key] || previous != label {
			labelsOut = append(labelsOut, label)
		}
	}
	type labelRemoval struct {
		name string
		seq  int
	}
	removalList := make([]labelRemoval, 0)
	for key, label := range cursorState {
		if _, present := finalState[key]; present {
			continue
		}
		seq := lastAbsentSeq[key]
		if seq <= afterSeq {
			return snapshotLabels, make([]map[string]any, 0), "snapshot"
		}
		removalList = append(removalList, labelRemoval{name: label.Name, seq: seq})
	}
	sort.Slice(removalList, func(i, j int) bool {
		if removalList[i].seq != removalList[j].seq {
			return removalList[i].seq < removalList[j].seq
		}
		return removalList[i].name < removalList[j].name
	})
	for _, removal := range removalList {
		removals = append(removals, map[string]any{"name": removal.name, "seq": removal.seq})
	}
	return labelsOut, removals, "changes"
}

func (s *Server) handleWorkspaceLabels(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var base struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &base)

	switch msgType {
	case "workspace.label.list.request":
		// The request both reads the catalog and, when `subscribe` is present, owns the live
		// `workspace.label.update` stream for this session. `sync` carries the replica's cursor;
		// a current cursor answers with an empty changes response and a stale or incompatible one
		// falls back to a coherent snapshot.
		var req struct {
			Subscribe json.RawMessage `json:"subscribe"`
			Sync      *struct {
				Generation string `json:"generation"`
				AfterSeq   *int   `json:"afterSeq"`
			} `json:"sync"`
		}
		_ = json.Unmarshal(raw, &req)
		subscribed := workspaceLabelSubscribes(req.Subscribe)
		var cursor *workspaceLabelSyncCursor
		if req.Sync != nil && req.Sync.AfterSeq != nil {
			cursor = &workspaceLabelSyncCursor{Generation: req.Sync.Generation, AfterSeq: *req.Sync.AfterSeq}
		}

		labels := &s.workspaceLabels
		labels.ops.Lock()
		// A connection that already owns a label stream may have received updates, an older list
		// response, or both before this request is answered. Those frames can advance its replica
		// past the cursor sent with this request, so a compressed delta computed from that older
		// cursor cannot be layered on top safely. Reset it with a snapshot instead. A fresh
		// connection has received no label traffic yet and can still replay its persisted cursor
		// incrementally from the journal.
		hadStream := s.hasLabelSubscriber(sink) || labels.hasSink(sink)
		if hadStream {
			cursor = nil
		}
		catalog, err := s.store.LoadLabelCatalog()
		if err != nil {
			// A failed read leaves the existing stream and any already-queued frames untouched;
			// this request only answers with its own error, queued at its position under ops.
			reply := s.queueLabelError(sink, base.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		labels.reconcileLocked(catalog)
		changeLabels, removals, mode := labels.synchronizeLocked(catalog, cursor)
		frame := labelListFrame{
			requestID: base.RequestID, labels: changeLabels, mode: mode,
			generation: catalog.Generation, headSeq: catalog.HeadSeq, removals: removals,
		}
		var reply workspaceLabelReply
		if subscribed {
			reply = s.queueLabelSubscription(ctx, sink, frame)
		} else {
			reply = labels.queueLabelReply(sink, frame)
		}
		labels.ops.Unlock()
		s.deliverLabelReply(ctx, sink, reply)
	case "workspace.label.assignment.set.request":
		var req struct {
			RequestID   string                `json:"requestId"`
			WorkspaceID string                `json:"workspaceId"`
			Label       store.LabelDefinition `json:"label"`
			Assigned    bool                  `json:"assigned"`
		}
		_ = json.Unmarshal(raw, &req)
		labels := &s.workspaceLabels
		labels.ops.Lock()
		catalog, err := s.store.LoadLabelCatalog()
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		labels.reconcileLocked(catalog)
		result, err := s.store.SetWorkspaceLabelAssignment(req.WorkspaceID, req.Label, req.Assigned)
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		// Assigning an unknown label creates it, which is how the picker's "create" page
		// commits (one RPC, not two). The catalog must advance so other clients see the row.
		var deliveries []workspaceLabelDelivery
		if result.CatalogChanged {
			deliveries = s.pushLabelUpdate(result.Revision, "", result.Label, "upsert")
		}
		reply := labels.queueLabelReply(sink, labelAssignmentFrame{
			requestID: req.RequestID, label: result.Label, workspaceLabels: result.WorkspaceLabels,
		}, deliveries...)
		labels.ops.Unlock()
		s.flushWorkspaceLabelDeliveries(deliveries)
		// The workspace now carries a different label set. Emitting the workspace is what makes the picker's
		// checkbox and the sidebar's label chips change: the response only answers this caller, and the picker
		// re-derives its checked state from the workspace record.
		if result.Workspace != nil {
			s.broadcastWorkspaceRecords([]store.WorkspaceRecord{*result.Workspace})
		}
		s.deliverLabelReply(ctx, sink, reply)
	case "workspace.label.update.request":
		// Both fields are optional and an omitted one is left alone, so they are pointers: an empty
		// string is a name the daemon must refuse, not "unchanged".
		var req struct {
			RequestID string  `json:"requestId"`
			Name      string  `json:"name"`
			NewName   *string `json:"newName"`
			Color     *string `json:"color"`
		}
		_ = json.Unmarshal(raw, &req)
		labels := &s.workspaceLabels
		labels.ops.Lock()
		catalog, err := s.store.LoadLabelCatalog()
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		labels.reconcileLocked(catalog)
		result, err := s.store.UpdateLabel(req.Name, req.NewName, req.Color)
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		var deliveries []workspaceLabelDelivery
		if result.Changed {
			deliveries = s.pushLabelUpdate(result.Revision, result.PreviousName, result.Label, "upsert")
		}
		reply := labels.queueLabelReply(sink, labelUpdateFrame{
			requestID: req.RequestID, label: result.Label, affected: len(result.Workspaces),
		}, deliveries...)
		labels.ops.Unlock()
		s.flushWorkspaceLabelDeliveries(deliveries)
		// A rename rewrote the assignments; without the workspace frames every client kept showing
		// the old chip (and then none, once the catalog frame removed the old name) until a reload.
		s.broadcastWorkspaceRecords(result.Workspaces)
		s.deliverLabelReply(ctx, sink, reply)
	case "workspace.label.delete.request":
		var req struct {
			RequestID string `json:"requestId"`
			Name      string `json:"name"`
		}
		_ = json.Unmarshal(raw, &req)
		labels := &s.workspaceLabels
		labels.ops.Lock()
		catalog, err := s.store.LoadLabelCatalog()
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		labels.reconcileLocked(catalog)
		result, err := s.store.DeleteLabel(req.Name)
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		var deliveries []workspaceLabelDelivery
		if result.DeletedName != "" {
			deliveries = s.pushLabelUpdate(result.Revision, result.DeletedName, store.LabelDefinition{}, "remove")
		}
		reply := labels.queueLabelReply(sink, labelDeleteFrame{
			requestID: req.RequestID, affected: len(result.Workspaces),
		}, deliveries...)
		labels.ops.Unlock()
		s.flushWorkspaceLabelDeliveries(deliveries)
		s.broadcastWorkspaceRecords(result.Workspaces)
		s.deliverLabelReply(ctx, sink, reply)
	case "workspace.label.delete.inspect.request":
		var req struct {
			RequestID string `json:"requestId"`
			Name      string `json:"name"`
		}
		_ = json.Unmarshal(raw, &req)
		labels := &s.workspaceLabels
		labels.ops.Lock()
		affected, err := s.store.InspectLabelUsage(req.Name)
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		reply := labels.queueLabelReply(sink, labelInspectFrame{
			requestID: req.RequestID, affected: affected,
		})
		labels.ops.Unlock()
		s.deliverLabelReply(ctx, sink, reply)
	}
}
