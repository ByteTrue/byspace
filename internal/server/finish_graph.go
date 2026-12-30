package server

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

// Inspect only reachable work. Cycles of idle Agents settle immediately.
// Build a short-lived view from the owners' journals. Never resume an Agent,
// run a forge query, or count a scheduled Heartbeat to answer this question.
type finishGraph struct {
	server  *Server
	agents  map[string]store.AgentRecord
	edges   map[string][]finishEdge
	watches map[string]int
	local   map[string]finishState
}

type finishEdge struct {
	target     string
	pending    bool
	claimed    bool
	incomplete bool
}

type finishState struct {
	count      int
	blocker    string
	incomplete bool
}

func (f *finishState) add(blocker string) {
	f.count++
	f.note(blocker)
}

// The current foreground turn blocks a parent but is not work the
// Agent itself awaits. Include it in the reason, not its own waitingOn.
func (f *finishState) note(blocker string) {
	if f.blocker == "" {
		f.blocker = blocker
	}
}

func (s *Server) finishGraph(rows []store.AgentSubscription) (*finishGraph, error) {
	agents, err := s.store.ListAgentsStrict()
	if err != nil {
		return nil, err
	}
	g := &finishGraph{server: s, agents: make(map[string]store.AgentRecord), edges: make(map[string][]finishEdge), watches: make(map[string]int), local: make(map[string]finishState)}
	for _, rec := range agents {
		if label := parentAgentIDFromLabels(rec.Labels); heartbeatTarget(&rec) && (label == "" || label == managedParentID(rec)) {
			g.agents[rec.ID] = rec
		}
	}
	type pair struct{ caller, target string }
	explicit := make(map[pair]bool)
	for _, row := range rows {
		caller, ok := g.agents[row.Caller]
		if !ok || caller.CreatedAt != row.CallerCreated {
			continue
		}
		if row.Remote != nil {
			edge := finishEdge{incomplete: row.Interrupted || !s.reportAllowed(row), pending: row.Remote.Busy || len(row.Pending) > 0}
			g.edges[row.Caller] = append(g.edges[row.Caller], edge)
			continue
		}
		target, ok := g.agents[row.Target]
		if !ok || target.CreatedAt != row.TargetCreated {
			if !row.MutedParent && !row.BoundParent {
				g.edges[row.Caller] = append(g.edges[row.Caller], finishEdge{incomplete: true})
			}
			continue
		}
		explicit[pair{row.Caller, row.Target}] = true
		if !s.reportAllowedFor(row, &caller, &target) {
			continue
		}
		edge := finishEdge{target: row.Target, incomplete: row.Interrupted}
		for _, p := range row.Pending {
			if p.Attempt != "" {
				status, err := s.store.MessageDelivery(row.Caller, p.Attempt)
				if err != nil {
					return nil, err
				}
				if status == "accepted" {
					continue
				}
				edge.claimed = true
			}
			edge.pending = true
		}
		g.edges[row.Caller] = append(g.edges[row.Caller], edge)
	}
	// A managed child is implicit until the first delivery, detach or mute.
	for _, child := range g.agents {
		parent := managedParentID(child)
		if parent != "" && !explicit[pair{parent, child.ID}] {
			g.edges[parent] = append(g.edges[parent], finishEdge{target: child.ID})
		}
	}
	owners := map[string][]queueSender{}
	err = s.updateWatches(func(groups changeGroups) (bool, error) {
		for _, group := range groups {
			for id, owner := range group.Owners {
				owners[id] = append(owners[id], owner.Sender)
			}
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	for id, senders := range owners {
		rec, ok := g.agents[id]
		if !ok {
			continue
		}
		for _, sender := range senders {
			if s.queueSenderAllowed(sender, &rec) {
				g.watches[id]++
			}
		}
	}
	return g, nil
}

func (g *finishGraph) work(id string) finishState {
	if state, ok := g.local[id]; ok {
		return state
	}
	var state finishState
	rec, exists := g.agents[id]
	if !exists {
		return finishState{incomplete: true}
	}
	q, err := g.server.store.ReadAgentQueue(id)
	switch {
	case err != nil:
		state.incomplete = true
	case len(q.Items) > 0:
		first := q.Items[0]
		switch {
		case first.Attempt != "" && (first.Attempt != g.server.epoch || !g.server.queues.active(id)):
			state.add("queued message with unknown delivery")
		case first.Revoked || q.Hold != 0:
			state.add("held queue")
		default:
			state.add("queued message")
		}
	}
	for range g.watches[id] {
		state.add("change watch")
	}
	if snap, ok := g.server.snapshotAgentRuntime(id); ok {
		latest, _ := snap.runtime.turns.lookup("")
		turn, _ := snap.activeTurn()
		status := snap.status()
		switch {
		case snap.agentRecord.CreatedAt != rec.CreatedAt:
			state.incomplete = true
		case len(snap.pendingPermissions()) > 0:
			state.note("child approval")
		case snap.admittedPrompts > 0 || snap.settlingTurns > 0 || turn != "" || latest.state == turnRunning || status == "running":
			state.note("child turn")
		case latest.state == turnCanceled || latest.state == turnFailed || rec.LastStatus == "error" || status == "error" || status == "closed":
			state.incomplete = true
		}
		for _, sub := range snap.subagents() {
			if sub.Status == "running" {
				state.add("provider child")
			}
		}
	} else if rec.LastStatus == "running" || rec.LastStatus == "error" || rec.LastStatus == "closed" {
		state.incomplete = true
	}
	g.local[id] = state
	return state
}

// A pending report inside a cycle cannot wait for every other report
// in that cycle. Still inspect the live work and all outgoing branches.
func (g *finishGraph) reaches(from, to string) bool {
	seen := map[string]bool{}
	todo := []string{from}
	for len(todo) > 0 {
		id := todo[0]
		todo = todo[1:]
		if id == to {
			return true
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		for _, e := range g.edges[id] {
			todo = append(todo, e.target)
		}
	}
	return false
}

// Each outgoing target counts once, even across a diamond. Do not walk back
// through the recipient of this very handoff or wait on our own turn.
func (g *finishGraph) inspect(root, recipient string) finishState {
	if _, ok := g.agents[root]; !ok {
		return finishState{}
	}
	result := g.work(root)
	for _, first := range g.edges[root] {
		seen := map[string]bool{}
		todo := []finishEdge{first}
		for len(todo) > 0 {
			edge := todo[0]
			todo = todo[1:]
			if edge.target == root || (recipient != "" && edge.target == recipient) {
				continue
			}
			result.incomplete = result.incomplete || edge.incomplete
			if edge.target == "" {
				if edge.pending {
					result.add("remote report")
					break
				}
				continue
			}
			if edge.claimed || edge.pending && (recipient == "" || !g.reaches(edge.target, recipient)) {
				result.add("child report")
				break
			}
			if seen[edge.target] {
				continue
			}
			seen[edge.target] = true
			work := g.work(edge.target)
			if work.blocker != "" {
				result.add(work.blocker)
				break
			}
			result.incomplete = result.incomplete || work.incomplete
			todo = append(todo, g.edges[edge.target]...)
		}
	}
	return result
}

func (s *Server) currentFinishGraph() (*finishGraph, error) {
	rows, err := s.store.AgentSubscriptions()
	if err != nil {
		return nil, err
	}
	return s.finishGraph(rows)
}

func (s *Server) waitForAgentWork(ctx context.Context, mp *managedAgent, id string) (int64, error) {
	for {
		s.mu.Lock()
		seq := mp.turnSeq
		s.mu.Unlock()
		// A child may publish a report between the journal read and its
		// transition to idle. Recheck a changing snapshot before releasing.
		s.subscriptionsMu.Lock()
		before := s.subscriptionTail
		s.subscriptionsMu.Unlock()
		graph, err := s.currentFinishGraph()
		if err != nil {
			return 0, errors.New("Agent work could not be verified")
		}
		state := graph.inspect(id, "")
		if snap, ok := s.snapshotAgentRuntime(id); !ok || snap.runtime != mp {
			return 0, errSessionChanged
		}
		if len(mp.session.PendingPermissions()) > 0 || resolveAgentStatus(mp.recordSnapshot().LastStatus, mp.session.Status()) == "error" {
			return seq, nil
		}
		s.subscriptionsMu.Lock()
		changed := before != s.subscriptionTail
		s.subscriptionsMu.Unlock()
		if state.blocker == "" && changed {
			// Another chain may have committed concurrently. Only real work
			// reachable on the fresh read should delay this Agent.
			graph, err = s.currentFinishGraph()
			if err != nil {
				return 0, errors.New("Agent work could not be verified")
			}
			state = graph.inspect(id, "")
		}
		if state.blocker == "" {
			if state.incomplete {
				return 0, errors.New("Agent work incomplete: check the interrupted child or unavailable peer")
			}
			return seq, nil
		}
		select {
		case <-ctx.Done():
			return 0, errors.Join(ctx.Err(), errors.New("waiting for "+state.blocker))
		case <-time.After(time.Second):
		}
	}
}

func reportTarget(row store.AgentSubscription) string {
	if row.Remote != nil {
		return "\x00" + row.Remote.ID
	}
	return row.Target
}

type reportReadiness struct {
	turn       string
	incomplete bool
}

// Inspect before acquiring the recipient and again after provider setup.
// The quiet window coalesces rechecks even for holds without a live event.
func (s *Server) readyReports(ctx context.Context, id string, rows []store.AgentSubscription) map[string]reportReadiness {
	var graph *finishGraph
	ready := map[string]reportReadiness{}
	for _, r := range rows {
		if r.Caller != id || len(r.Pending) == 0 || !s.reportAllowed(r) {
			continue
		}
		if r.Remote != nil {
			if !r.Remote.Busy && slices.ContainsFunc(r.Pending, func(p store.AgentReport) bool { return p.Attempt == "" }) {
				if state, ok := s.remoteReadiness(ctx, r); ok {
					ready[reportTarget(r)] = state
				}
			}
			continue
		}
		var failure, success bool
		for _, p := range r.Pending {
			if p.Attempt != "" {
				continue
			}
			if p.Failure {
				failure = true
			} else {
				success = true
			}
		}
		if failure {
			ready[r.Target] = reportReadiness{}
		}
		if !success {
			continue
		}
		if graph == nil {
			var err error
			graph, err = s.finishGraph(rows)
			if err != nil {
				s.wakeAgentReports(id)
				return ready
			}
		}
		state := graph.inspect(r.Target, id)
		if state.blocker != "" {
			s.wakeAgentReports(id)
			continue
		}
		ready[r.Target] = reportReadiness{turn: r.LastTurn, incomplete: state.incomplete}
	}
	return ready
}
