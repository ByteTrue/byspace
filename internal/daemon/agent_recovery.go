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
 WHERE w.archived IS NULL AND json_extract(snapshot,'$.status')='running' ORDER BY a.seq`)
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
	for _, c := range work {
		s := c.s
		id := str(s["id"])
		q, e := a.queueFor(id)
		if e != nil {
			return e
		}
		resume := enabled && text != "" && !q.Held && s["archivedAt"] == nil && s["activeTurn"] != nil && len(array(s["pendingPermissions"])) == 0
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
