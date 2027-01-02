package daemon

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"unicode/utf16"
)

func notificationExcerpt(text string, limit int) string {
	text = strings.TrimSpace(text)
	units := 0
	for i, r := range text {
		units += utf16.RuneLen(r)
		if units > limit {
			return text[:i] + fmt.Sprintf("\n[truncated %d chars]", utf16Length(text[i:]))
		}
	}
	return text
}

type watch struct {
	subscriber, target, owner, notice string
	pending                           bool
}

// A setting or account change may remove a live grant. Re-enabling it
// must not revive an approval request or a previously revoked subscription.
func (a *access) narrowAgentTools() {
	if a.db == nil || a.sessions.running == nil {
		return
	}
	for _, run := range a.sessions.running {
		for name := range run.allowed {
			if !run.permitsTool(name) {
				delete(run.allowed, name)
				run.staleRuntime = true
			}
		}
	}
	a.settleWatches()
	rows, err := a.db.Query("SELECT DISTINCT parent FROM host_watches")
	if err != nil {
		return
	}
	var parents []string
	for rows.Next() {
		var parent string
		if rows.Scan(&parent) == nil {
			parents = append(parents, parent)
		}
	}
	rows.Close()
	owner := a.data.account("owner")
	for _, id := range parents {
		s, e := a.loadAgent(id)
		if e == nil && (owner == nil || !(&agentRun{a: a, owner: *owner, agent: s}).permitsTool("subscribe_agent")) {
			a.db.Exec("DELETE FROM host_watches WHERE parent=?", id)
			a.settleWatches(id)
		}
	}
}

// Propagate actual work backwards. A cycle with no real work remaining
// cannot keep itself alive. Notifications are timeline entries, never a new
// prompt, and therefore cannot recursively launch another turn.
func (a *access) settleWatches(detached ...string) {
	rows, e := a.db.Query("SELECT subscriber,target,owner,pending,notice FROM agent_watches")
	if e != nil {
		return
	}
	var edges []watch
	for rows.Next() {
		var w watch
		if rows.Scan(&w.subscriber, &w.target, &w.owner, &w.pending, &w.notice) != nil {
			rows.Close()
			return
		}
		edges = append(edges, w)
	}
	rows.Close()
	if rows.Err() != nil {
		return
	}
	remote, err := a.pendingHosts("")
	if err != nil {
		return
	}
	for parent := range remote {
		detached = append(detached, parent)
	}
	nodes := map[string]result{}
	busy := map[string]bool{}
	incoming := map[string][]string{}
	var stack []string
	live := edges[:0]
	for _, w := range edges {
		for _, id := range []string{w.subscriber, w.target} {
			if nodes[id] != nil {
				continue
			}
			s, err := a.loadAgent(id)
			if err != nil {
				return
			}
			q, err := a.queueFor(id)
			if err != nil {
				return
			}
			nodes[id] = s
			if s["archivedAt"] == nil && a.activeWorkspace(s) && (a.sessions.running[id] != nil || s["status"] == "running" || len(q.Items) > 0 || len(array(s["pendingPermissions"])) > 0 || waitingCount(object(s["backgroundWork"])["count"]) > 0) {
				busy[id] = true
				stack = append(stack, id)
			}
		}
		account := a.data.account(w.owner)
		if account == nil || !(&agentRun{a: a, owner: *account, agent: nodes[w.subscriber]}).permitsTool("subscribe_agent") {
			a.db.Exec("DELETE FROM agent_watches WHERE subscriber=? AND target=?", w.subscriber, w.target)
			continue
		}
		live = append(live, w)
		incoming[w.target] = append(incoming[w.target], w.subscriber)
	}
	propagate := func(stack []string) {
		for i := 0; i < len(stack); i++ {
			for _, sub := range incoming[stack[i]] {
				if !busy[sub] {
					busy[sub] = true
					stack = append(stack, sub)
				}
			}
		}
	}
	propagate(stack)
	// Never echo a remote dependency back to its origin through local observers.
	localBusy := busy
	if len(remote) > 0 {
		busy = maps.Clone(localBusy)
		stack = nil
		for id := range remote {
			busy[id] = true
			stack = append(stack, id)
		}
		propagate(stack)
	}
	localWaits := map[string]int{}
	waits := map[string]int{}
	for _, w := range live {
		s := nodes[w.subscriber]
		target := nodes[w.target]
		closed := target["archivedAt"] != nil || !a.activeWorkspace(target)
		pending := busy[w.target] && !closed
		if pending {
			waits[w.subscriber]++
			if localBusy[w.target] {
				localWaits[w.subscriber]++
			}
		}
		reason := ""
		if len(array(target["pendingPermissions"])) > 0 {
			reason = "needs permission"
		} else if w.pending && !pending {
			reason = "finished"
			if closed || target["status"] == "closed" {
				reason = "was closed"
			} else if target["status"] == "error" {
				reason = "errored"
			}
		}
		token := reason
		var request result
		if reason == "needs permission" {
			request = object(array(target["pendingPermissions"])[0])
			token += ":" + str(request["id"])
		}
		if reason != "" && token != w.notice {
			msg := "Agent " + w.target + " (" + str(target["title"]) + ") " + reason + "."
			if request != nil {
				data, err := json.MarshalIndent(result{"agentId": w.target, "requestId": request["id"], "request": request}, "", "  ")
				if err == nil {
					if labels := object(target["labels"]); labels[parentAgentLabel] == w.subscriber && labels[parentHostLabel] == a.serverID && request["name"] != "respond_to_permission" {
						msg += "\n\nUse respond_to_permission to propose an answer for user approval."
					}
					msg += "\n\n<permission-request>\n" + string(data) + "\n</permission-request>"
				}
			}
			if reason == "finished" {
				last := a.lastAssistantMessage(w.target, str(target["lastSettledTurnId"]))
				if excerpt := notificationExcerpt(last, 4000); excerpt != "" {
					if utf16Length(strings.TrimSpace(last)) > 4000 {
						excerpt = strings.TrimSuffix(excerpt, "]") + "; use get_agent_activity for the full response]"
					}
					msg += "\n\n<agent-response>\n" + excerpt + "\n</agent-response>"
				}
			} else if reason == "errored" {
				if detail := notificationExcerpt(str(target["lastError"]), 2000); detail != "" {
					msg += "\n\nError: " + detail
				}
			}
			w.pending, w.notice = pending, token
			if a.commitAgent(s, result{"type": "notification", "level": "info", "message": msg, "watchDelivery": w}, false) != nil {
				continue
			}
		}
		if closed {
			a.db.Exec("DELETE FROM agent_watches WHERE subscriber=? AND target=?", w.subscriber, w.target)
		} else if w.pending != pending || w.notice != token {
			a.db.Exec("UPDATE agent_watches SET pending=?,notice=? WHERE subscriber=? AND target=?", pending, token, w.subscriber, w.target)
		}
	}
	// The last edge may already be gone. Recompute its subscriber too.
	for _, id := range detached {
		if nodes[id] == nil {
			if s, err := a.loadAgent(id); err == nil {
				nodes[id] = s
			}
		}
	}
	for id, s := range nodes {
		if !a.activeWorkspace(s) || s["archivedAt"] != nil {
			continue
		}
		background := waitingCount(object(s["backgroundWork"])["count"])
		n, local := background+waits[id]+remote[id], background+localWaits[id]
		if n == waitingCount(s["waitingOn"]) && local == waitingCount(s["localWaitingOn"]) {
			continue
		}
		s["waitingOn"], s["localWaitingOn"] = n, local
		if run := a.sessions.running[id]; run != nil {
			run.agent["waitingOn"], run.agent["localWaitingOn"] = n, local
		}
		if n > 0 && s["attentionReason"] == "finished" {
			s["attentionReason"], s["requiresAttention"] = nil, false
		}
		if n == 0 && s["status"] == "idle" {
			s["attentionReason"], s["requiresAttention"], s["attentionTimestamp"] = "finished", true, nowISO()
		}
		a.commitAgent(s, nil, false)
	}
}

func (a *access) archiveChildren(parent result) error {
	rows, e := a.db.Query(`SELECT id FROM agents WHERE json_extract(snapshot,'$.labels."paseo.parent-agent-id"')=? AND json_extract(snapshot,'$.archivedAt') IS NULL`, parent["id"])
	if e != nil {
		return e
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			rows.Close()
			return e
		}
		ids = append(ids, id)
	}
	rows.Close()
	if e = rows.Err(); e != nil {
		return e
	}
	for _, id := range ids {
		child, e := a.loadAgent(id)
		if e != nil {
			return e
		}
		labels := object(child["labels"])
		detach := child["workspaceId"] != parent["workspaceId"]
		for k, v := range labels {
			if strings.HasPrefix(k, openTabPrefix) && v == "true" {
				detach = true
			}
		}
		if detach {
			clearParent(labels)
			if run := a.sessions.running[id]; run != nil {
				run.agent["labels"] = labels
			}
		} else {
			a.releaseIdle(id)
			if e = a.hold(id, true); e != nil {
				return e
			}
			if run := a.sessions.running[id]; run != nil {
				run.disposed = true
				run.cancel()
				delete(a.sessions.running, id)
				run.finishControl("Agent archived")
			}
			child["archivedAt"], child["status"], child["requiresAttention"], child["attentionReason"], child["activeTurn"], child["pendingPermissions"] = parent["archivedAt"], "closed", false, nil, nil, []result{}
		}
		if e = a.commitAgent(child, nil, false); e != nil {
			return e
		}
		if !detach {
			if e = a.archiveChildren(child); e != nil {
				return e
			}
		}
	}
	return nil
}

func clearParent(labels result) {
	for k := range labels {
		if k == parentAgentLabel || k == parentHostLabel || strings.HasPrefix(k, openTabPrefix) {
			delete(labels, k)
		}
	}
}
