package daemon

import (
	"strings"
	"time"
)

func (a *access) lastAssistantMessage(id, turn string) string {
	query := `SELECT json_extract(entry,'$.item.text') FROM visible_rows WHERE agent=?
 AND json_extract(entry,'$.item.type')='assistant_message'`
	args := []any{id}
	if turn != "" {
		query += " AND json_extract(entry,'$.turnId')=?"
		args = append(args, turn)
	}
	var last string
	a.db.QueryRow(query+" ORDER BY anchor DESC LIMIT 1", args...).Scan(&last)
	return last
}

func (a *access) agentChanged(id string) {
	if ch := a.sessions.waiting[id]; ch != nil {
		close(ch)
		delete(a.sessions.waiting, id)
	}
}

// Sleeping requests share a notification per agent. Re-read after acquiring
// the lock so that a follow-up claimed at turn completion keeps us waiting.
func (a *access) waitForAgent(p *peer, r agentRead) {
	timeout := time.Duration(r.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		expired := false
		a.mu.Lock()
		defer a.mu.Unlock()
		// Resolve once so subsequent notifications track the same full ID.
		if a.peers[p] && a.caller(p).can("workspace.read") && r.AgentID != "" && !agentUUID.MatchString(r.AgentID) {
			var first, second string
			err := a.db.QueryRow("SELECT min(id),max(id) FROM (SELECT id FROM agents WHERE id>=? ORDER BY id LIMIT 2)", r.AgentID).Scan(&first, &second)
			if first == second {
				second = ""
			}
			if err == nil && strings.HasPrefix(first, r.AgentID) && (first == r.AgentID || !strings.HasPrefix(second, r.AgentID)) {
				r.AgentID = first
			}
		}
		for a.peers[p] && a.caller(p).can("workspace.read") {
			s, e := a.loadAgent(r.AgentID)
			status, reason := "", ""
			switch {
			case e != nil:
				status, reason = "error", "Agent not found"
			case len(array(s["pendingPermissions"])) > 0:
				status = "permission"
			case s["status"] == "error":
				status, reason = "error", str(s["lastError"])
			case waitingCount(s["waitingOn"]) == 0 && s["status"] != "running" && a.sessions.running[r.AgentID] == nil:
				status = "idle"
			case expired:
				status = "timeout"
			}
			if status != "" {
				var last string
				if status != "timeout" && e == nil {
					last = a.lastAssistantMessage(r.AgentID, "")
				}
				p.emit("wait_for_finish_response", result{"requestId": r.RequestID, "status": status, "final": s, "error": nullable(reason), "lastMessage": nullable(last)})
				return
			}
			ch := a.sessions.waiting[r.AgentID]
			if ch == nil {
				ch = make(chan struct{})
				a.sessions.waiting[r.AgentID] = ch
			}
			a.mu.Unlock()
			select {
			case <-ch:
			case <-timer.C:
				expired = true
			case <-a.sessions.ctx.Done():
				a.mu.Lock()
				return
			}
			a.mu.Lock()
		}
	}()
}
