package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
)

type prompt struct {
	Receipt, Device                                                 string
	Text, MessageID, SourceAgentID, SessionMode, ActiveTurnBehavior string
	Attachments, Images                                             []result
	ProviderSwitch                                                  result
}

type queuedPrompt struct {
	prompt
	Owner, State, At string
	Seq              int
}
type agentQueue struct {
	ID    string
	Held  bool
	Head  int
	Items []queuedPrompt
}

func (a *access) queueFor(id string) (agentQueue, error) {
	q := agentQueue{ID: id}
	err := a.db.QueryRow("SELECT coalesce(head,0),coalesce(held,0) FROM agents LEFT JOIN queue_heads ON agent=id WHERE id=?", id).Scan(&q.Head, &q.Held)
	if err != nil {
		return q, err
	}
	rows, err := a.db.Query("SELECT body,owner,state,created,seq FROM queue_messages WHERE agent=? AND state IN ('queued','dispatching') ORDER BY seq", id)
	if err != nil {
		return q, err
	}
	defer rows.Close()
	for rows.Next() {
		var m queuedPrompt
		var b []byte
		if err = rows.Scan(&b, &m.Owner, &m.State, &m.At, &m.Seq); err != nil {
			return q, err
		}
		if err = json.Unmarshal(b, &m.prompt); err != nil {
			return q, err
		}
		q.Items = append(q.Items, m)
	}
	return q, rows.Err()
}
func (q agentQueue) item(m queuedPrompt) result {
	item := result{"id": m.MessageID, "seq": m.Seq, "state": m.State, "text": m.Text, "held": q.Held, "enqueuedAt": m.At, "sender": result{"kind": "user"}}
	if m.SourceAgentID != "" {
		item["sender"] = result{"kind": "agent_message", "agentId": m.SourceAgentID}
	}
	if len(m.Attachments) > 0 {
		item["attachments"] = m.Attachments
	}
	if m.ProviderSwitch != nil {
		item["providerSwitch"] = m.ProviderSwitch
	}
	return item
}
func (q agentQueue) snapshot() result {
	items := []result{}
	for _, m := range q.Items {
		items = append(items, result{"seq": q.Head, "value": q.item(m)})
	}
	return result{"items": items, "meta": result{"held": q.Held}}
}

// Each revision is committed before publication. Only the active, bounded
// collection is sent to clients. Finished receipts still deduplicate retries.
func (a *access) changeQueue(q agentQueue, held bool, m queuedPrompt, state string) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	prev := q.Head
	q.Head++
	q.Held = held
	_, err = tx.Exec("INSERT INTO queue_heads VALUES(?,?,?) ON CONFLICT(agent) DO UPDATE SET head=excluded.head,held=excluded.held", q.ID, q.Head, held)
	if err != nil {
		return err
	}
	removals := []result{}
	if state != "" {
		if m.Seq == 0 {
			if len(q.Items) >= 100 {
				return errors.New("Agent message queue is full")
			}
			body, e := json.Marshal(m.prompt)
			if e != nil {
				return e
			}
			m.At, m.Seq, m.State = nowISO(), q.Head, state
			_, err = tx.Exec("INSERT INTO queue_messages VALUES(?,?,?,?,?,?,?)", q.ID, m.MessageID, m.Owner, body, state, m.At, m.Seq)
			q.Items = append(q.Items, m)
		} else {
			_, err = tx.Exec("UPDATE queue_messages SET state=? WHERE agent=? AND message=?", state, q.ID, m.MessageID)
			for i := range q.Items {
				if q.Items[i].MessageID == m.MessageID {
					if state == "queued" || state == "dispatching" {
						q.Items[i].State = state
					} else {
						q.Items = append(q.Items[:i], q.Items[i+1:]...)
						removals = append(removals, result{"id": m.MessageID, "seq": q.Head})
					}
					break
				}
			}
		}
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if state == "withdrawn" || state == "queued" {
		a.settleWatches()
	}
	snap := q.snapshot()
	for p := range a.peers {
		if !a.caller(p).can("workspace.read") {
			continue
		}
		for sub, topic := range p.subscriptions {
			if topic == "queue/"+q.ID {
				p.emit("agent.queue.update", result{"epoch": q.ID, "subscriptionId": sub, "prevSeq": prev, "seq": q.Head, "event": result{"meta": snap["meta"], "upserts": snap["items"], "removals": removals}})
			}
		}
	}
	return nil
}
func (a *access) queuedReceipt(id, owner string, m prompt) (bool, error) {
	var who, state string
	var raw []byte
	err := a.db.QueryRow("SELECT owner,body,state FROM queue_messages WHERE agent=? AND message=?", id, m.MessageID).Scan(&who, &raw, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var saved prompt
	if json.Unmarshal(raw, &saved) != nil || who != owner || (saved.Receipt != "" && saved.Receipt != m.Receipt || saved.Receipt == "" && messageContent(saved.Text, saved.Attachments, saved.Images) != m.Receipt) {
		return false, errors.New("message_id_conflict")
	}
	if state == "withdrawn" {
		return false, errors.New("Message withdrawn")
	}
	return state != "delivered", nil
}
func (a *access) queueRPC(p *peer, r agentRead) (result, error) {
	if r.Type == "agent.queue.sync.request" {
		r.AgentID = r.Args.AgentID
	}
	q, e := a.queueFor(r.AgentID)
	if e != nil {
		return nil, e
	}
	out := result{"error": nil}
	if r.Type == "agent.queue.sync.request" {
		out["snapshot"] = q.snapshot()
		out["sync"] = result{"headSeq": q.Head, "mode": "snapshot", "epoch": q.ID}
		if len(r.Subscribe) > 0 {
			p.subscribe(out, "queue/"+q.ID)
		}
		return out, nil
	}
	out["agentId"], out["messageId"], out["withdrawn"], out["reason"] = q.ID, r.MessageID, false, "not_found"
	for _, m := range q.Items {
		if m.MessageID != r.MessageID {
			continue
		}
		if m.State == "dispatching" {
			out["reason"] = "already_dispatching"
			break
		}
		if e = a.changeQueue(q, q.Held, m, "withdrawn"); e != nil {
			return nil, e
		}
		out["withdrawn"], out["item"], out["reason"] = true, q.item(m), nil
		break
	}
	return out, nil
}
