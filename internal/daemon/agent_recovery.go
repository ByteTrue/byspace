package daemon

import "encoding/json"

// Consume each previous worker's intent before starting a replacement. A held
// queue is a durable Stop, even if the process died before the interrupt ack.
func (a *access) recoverAgents(enabled bool, text string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, e := a.db.Exec(`UPDATE queue_messages SET state=CASE WHEN EXISTS(SELECT 1 FROM agent_messages m WHERE m.agent=queue_messages.agent AND m.message=queue_messages.message) THEN 'delivered' ELSE 'queued' END WHERE state='dispatching'`); e != nil {
		return e
	}
	rows, e := a.db.Query(`SELECT snapshot,coalesce((SELECT owner FROM agent_messages WHERE agent=a.id ORDER BY rowid DESC LIMIT 1),'')
 FROM agents a JOIN workspaces w ON w.id=a.workspace
 WHERE w.archived IS NULL AND (json_extract(snapshot,'$.status')='running' OR json_extract(snapshot,'$.waitingOn')>0) ORDER BY a.seq`)
	if e != nil {
		return e
	}
	type candidate struct {
		s     result
		owner string
	}
	var work []candidate
	for rows.Next() {
		var c candidate
		var raw []byte
		if e = rows.Scan(&raw, &c.owner); e == nil {
			e = json.Unmarshal(raw, &c.s)
		}
		if e != nil {
			rows.Close()
			return e
		}
		work = append(work, c)
	}
	if e = rows.Close(); e != nil {
		return e
	}
	if e = rows.Err(); e != nil {
		return e
	}
	defer a.settleWatches()
	for _, c := range work {
		s := c.s
		id := str(s["id"])
		q, e := a.queueFor(id)
		if e != nil {
			return e
		}
		resume := enabled && text != "" && !q.Held && s["archivedAt"] == nil && s["activeTurn"] != nil && len(array(s["pendingPermissions"])) == 0
		// A scheduled slot is consumed before launch, even if its schedule
		// has since been deleted. Never replay it as an ordinary user turn.
		resume = resume && object(s["activeTurn"])["scheduled"] != true
		if resume {
			var delegated bool
			resume = a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM host_children WHERE agent=?)", id).Scan(&delegated) == nil && !delegated
		}
		if s["status"] == "idle" && waitingCount(object(s["backgroundWork"])["count"]) == 0 {
			// A subscriber has no local turn to interrupt. Restore its dependencies below.
			continue
		}
		delete(s, "localWaitingOn")
		delete(s, "waitingOn")
		delete(s, "backgroundWork")
		s["status"], s["activeTurn"], s["pendingPermissions"] = "closed", nil, []result{}
		if s["attentionReason"] == "permission" {
			s["requiresAttention"], s["attentionReason"] = false, nil
		}
		if e = a.commitAgent(s, nil, false); e != nil {
			return e
		}
		if resume {
			a.dispatchPrompt(id, c.owner, prompt{Text: text, MessageID: newAgentID()}, func(string) {})
		} else if !q.Held && len(q.Items) > 0 {
			if e = a.changeQueue(q, true, queuedPrompt{}, ""); e != nil {
				return e
			}
		}
	}
	return nil
}

// The workspace transaction consumes all resume intents and holds queued
// work before its directory can disappear. Undo restores history only.
func (d *directoryTx) suspendAgents(w result) error {
	if _, e := d.Exec(`INSERT INTO queue_heads(agent,head,held)
 SELECT id,1,1 FROM agents WHERE workspace=?
 ON CONFLICT(agent) DO UPDATE SET head=queue_heads.head+1,held=1`, w["id"]); e != nil {
		return e
	}
	_, e := d.Exec(`UPDATE agents SET snapshot=json_set(snapshot,
 '$.status','closed','$.pendingPermissions',json('[]'),'$.activeTurn',NULL,
 '$.waitingOn',0,'$.localWaitingOn',0,'$.backgroundWork',json('{"count":0}'),'$.nextTurnPending',json('false'),
 '$.requiresAttention',json('false'),'$.attentionReason',NULL) WHERE workspace=?`, w["id"])
	if e == nil {
		w["status"] = "done"
	}
	return e
}

func (a *access) suspendRuntimes(workspace string) {
	a.finishHeartbeats("", workspace)
	defer a.settleWatches()
	for id, idle := range a.sessions.idle {
		if idle.agent["workspaceId"] == workspace {
			a.releaseIdle(id)
		}
	}
	for id, run := range a.sessions.running {
		if run.agent["workspaceId"] != workspace {
			continue
		}
		run.disposed = true
		run.cancel()
		delete(a.sessions.running, id)
		run.finishControl("Workspace archived")
		a.agentChanged(id)
	}
}
func (a *access) activeWorkspace(s result) bool {
	var exists bool
	return a.db.QueryRow("SELECT archived IS NULL FROM workspaces WHERE id=?", s["workspaceId"]).Scan(&exists) == nil && exists
}
