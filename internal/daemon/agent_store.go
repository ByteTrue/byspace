package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
)

const agentSchema = `
 CREATE TABLE IF NOT EXISTS creations(owner TEXT,kind TEXT,key TEXT,fingerprint BLOB NOT NULL,snapshot TEXT NOT NULL,PRIMARY KEY(owner,kind,key));
 CREATE TABLE IF NOT EXISTS agents(id TEXT PRIMARY KEY,workspace TEXT NOT NULL REFERENCES workspaces(id),seq INTEGER NOT NULL UNIQUE,snapshot TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS agents_by_workspace ON agents(workspace);
 CREATE TABLE IF NOT EXISTS agent_events(agent TEXT REFERENCES agents(id),seq INTEGER,entry TEXT NOT NULL,PRIMARY KEY(agent,seq));
 CREATE TABLE IF NOT EXISTS agent_rows(agent TEXT REFERENCES agents(id),anchor INTEGER,seq INTEGER,entry TEXT NOT NULL,PRIMARY KEY(agent,anchor),UNIQUE(agent,seq));
 CREATE TABLE IF NOT EXISTS agent_messages(agent TEXT REFERENCES agents(id),message TEXT,owner TEXT NOT NULL,content TEXT NOT NULL,outcome TEXT,PRIMARY KEY(agent,message));`

var codexModes = []result{{"id": "auto", "label": "Default Permissions"}, {"id": "read-only", "label": "Read Only"}}

func agentSnapshot(in *agentInput, ws result) result {
	now := nowISO()
	mode := in.Config.ModeID
	if mode == "" {
		mode = "auto"
	}
	title := strings.TrimSpace(in.Config.Title)
	if title == "" {
		first, _, _ := strings.Cut(strings.TrimSpace(in.InitialPrompt), "\n")
		chars := []rune(strings.Join(strings.Fields(first), " "))
		title = strings.TrimSpace(string(chars[:min(60, len(chars))]))
	}
	return result{"id": in.AgentID, "provider": "codex", "model": nullable(in.Config.Model), "thinkingOptionId": nullable(in.Config.ThinkingOptionID), "title": nullable(title), "currentModeId": mode, "availableModes": codexModes, "pendingPermissions": []result{}, "workspaceId": ws["id"], "cwd": ws["workspaceDirectory"], "status": "idle", "createdAt": now, "updatedAt": now, "lastUserMessageAt": nil, "persistence": nil, "labels": in.Labels, "capabilities": result{"supportsStreaming": true, "supportsSessionPersistence": true, "supportsDynamicModes": false, "supportsMcpServers": false, "supportsReasoningStream": true, "supportsToolInvocations": true}}
}

func (a *access) loadAgent(id string) (result, error) {
	var raw []byte
	err := a.db.QueryRow("SELECT snapshot FROM agents WHERE id=?", id).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var s result
	err = json.Unmarshal(raw, &s)
	return s, err
}

// Agent state, prompt identity, timeline and workspace projection become visible
// together. All callers serialize writes and delivery under access.mu.
func (a *access) commitAgent(s, item result, register bool) error {
	tx, e := a.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	d := directoryTx{Tx: tx, a: a}
	if e = tx.QueryRow("SELECT generation,head FROM directory_state").Scan(&d.generation, &d.head); e != nil {
		return e
	}
	w, e := d.loadWorkspace(str(s["workspaceId"]))
	if e != nil {
		return e
	}
	now := nowISO()
	s["updatedAt"] = now
	var seq int64
	if e = tx.QueryRow("SELECT coalesce(max(seq),0)+1 FROM agents").Scan(&seq); e != nil {
		return e
	}
	raw, e := json.Marshal(s)
	if e != nil {
		return e
	}
	query := "INSERT INTO agents(seq,snapshot,id,workspace) VALUES(?,?,?,?)"
	if !register {
		query = "UPDATE agents SET seq=?,snapshot=? WHERE id=? AND workspace=?"
	}
	res, e := tx.Exec(query, seq, string(raw), s["id"], s["workspaceId"])
	if e != nil {
		return e
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return sql.ErrNoRows
	}
	var entry result
	if item != nil {
		if item["type"] == "user_message" {
			content := item["text"]
			if item["receipt"] != nil {
				content = item["receipt"]
				delete(item, "receipt")
			}
			if _, e = tx.Exec("INSERT INTO agent_messages(agent,message,owner,content) VALUES(?,?,?,?)", s["id"], item["messageId"], object(item["author"])["accountId"], content); e != nil {
				return e
			}
		}
		var eventSeq int
		if e = tx.QueryRow("SELECT coalesce(max(seq),0)+1 FROM agent_events WHERE agent=?", s["id"]).Scan(&eventSeq); e != nil {
			return e
		}
		entry = result{"item": item, "timestamp": now, "provider": s["provider"], "seqStart": eventSeq, "seqEnd": eventSeq, "sourceSeqRanges": []result{{"startSeq": eventSeq, "endSeq": eventSeq}}, "collapsed": []string{}}
		if turn := object(s["activeTurn"])["turnId"]; turn != nil {
			entry["turnId"] = turn
		}
		b, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		if _, e = tx.Exec("INSERT INTO agent_events VALUES(?,?,?)", s["id"], eventSeq, string(b)); e != nil {
			return e
		}
		if e = projectEvent(tx, str(s["id"]), eventSeq, entry); e != nil {
			return e
		}
	}
	var bucket int
	var recent sql.NullString
	if e = tx.QueryRow(`SELECT max(CASE WHEN json_array_length(snapshot,'$.pendingPermissions')>0 THEN 4
 WHEN json_extract(snapshot,'$.attentionReason')='error' THEN 3
 WHEN json_extract(snapshot,'$.status')='running' THEN 2
 WHEN json_extract(snapshot,'$.attentionReason')='finished' THEN 1 ELSE 0 END),max(json_extract(snapshot,'$.lastUserMessageAt')) FROM agents WHERE workspace=?`, s["workspaceId"]).Scan(&bucket, &recent); e != nil {
		return e
	}
	state := []string{"done", "attention", "running", "failed", "needs_input"}[bucket]
	changed := w["status"] != state || w["lastUserMessageAt"] != nullable(recent.String)
	if changed {
		if w["status"] != state {
			w["statusEnteredAt"] = now
		}
		w["status"], w["activityAt"], w["lastUserMessageAt"] = state, now, nullable(recent.String)
		if e = d.storeWorkspace(w, nil); e != nil {
			return e
		}
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	if changed {
		a.publishWorkspaces(d.changes)
	}
	for p := range a.peers {
		if !a.caller(p).can("workspace.read") {
			continue
		}
		for sub, topic := range p.subscriptions {
			if topic == "agents" {
				p.emit("agent_update", result{"subscriptionId": sub, "kind": "upsert", "agent": json.RawMessage(raw), "project": nil, "generation": d.generation, "seq": seq})
			}
		}
	}
	if entry != nil {
		a.agentEvent(str(s["id"]), result{"type": "timeline", "provider": "codex", "item": item}, entry)
	}
	return nil
}
func (a *access) agentEvent(id string, event, entry result) {
	for p := range a.peers {
		if !a.caller(p).can("workspace.read") {
			continue
		}
		for sub, topic := range p.subscriptions {
			if strings.HasPrefix(topic, "timeline/") && strings.Contains(topic, "/"+id+"/") {
				out := result{"agentId": id, "event": event, "timestamp": nowISO(), "subscriptionId": sub}
				if entry != nil {
					out["seq"], out["seqStart"], out["epoch"], out["timestamp"] = entry["seqEnd"], entry["seqStart"], id, entry["timestamp"]
					if entry["turnId"] != nil {
						event["turnId"] = entry["turnId"]
					}
				}
				p.emit("agent_stream", out)
			}
		}
	}
}

type agentRead struct {
	Type, RequestID, AgentID, Direction, Projection string
	AgentIDs                                        []string
	Subscribe                                       json.RawMessage
	Cursor                                          struct {
		Epoch string
		Seq   int
	}
	Limit int
	Sync  *struct {
		Generation string
		AfterSeq   int
	}
	Filter struct {
		WorkspaceID, Cwd string
		ArchivedOnly     bool
	}
}

func (a *access) timeline(r agentRead) (result, error) {
	s, e := a.loadAgent(r.AgentID)
	if e != nil {
		return nil, e
	}
	id := r.AgentID
	var maxSeq int
	if e = a.db.QueryRow("SELECT coalesce(max(seq),0) FROM agent_events WHERE agent=?", id).Scan(&maxSeq); e != nil {
		return nil, e
	}
	if r.Limit <= 0 || r.Limit > 200 {
		r.Limit = 200
	}
	reset := r.Cursor.Epoch != "" && r.Cursor.Epoch != id
	if r.Direction == "" || reset {
		r.Direction = "tail"
	}
	if r.Projection == "" {
		r.Projection = "projected"
	}
	cmp, order, bound := "<", "DESC", maxSeq+1
	switch r.Direction {
	case "after":
		cmp, order, bound = ">", "ASC", r.Cursor.Seq
	case "before":
		bound = r.Cursor.Seq
	}
	table, anchor := "agent_rows", "anchor"
	total := maxSeq
	if r.Projection == "canonical" {
		table, anchor = "agent_events", "seq"
	} else if e = a.db.QueryRow("SELECT count(*) FROM agent_rows WHERE agent=?", id).Scan(&total); e != nil {
		return nil, e
	}
	compare := anchor
	if r.Direction == "after" {
		compare = "seq"
	}
	rows, e := a.db.Query("SELECT "+anchor+",seq,entry FROM "+table+" WHERE agent=? AND "+compare+cmp+"? ORDER BY "+compare+" "+order+" LIMIT ?", id, bound, r.Limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	entries := []json.RawMessage{}
	size, first, last := 0, 0, 0
	for rows.Next() {
		var b []byte
		var start, seq int
		if e = rows.Scan(&start, &seq, &b); e != nil {
			return nil, e
		}
		size += len(b)
		if size > 512<<10 && first > 0 {
			break
		}
		if first == 0 || start < first {
			first = start
		}
		if seq > last {
			last = seq
		}
		entries = append(entries, b)
	}
	if order == "DESC" {
		slices.Reverse(entries)
	}
	cursor := func(n int) any {
		if n == 0 {
			return nil
		}
		return result{"epoch": id, "seq": n}
	}
	return result{"agentId": id, "agent": s, "entries": entries, "direction": r.Direction, "projection": r.Projection, "epoch": id, "reset": reset, "gap": false, "staleCursor": reset, "window": result{"minSeq": min(1, maxSeq), "maxSeq": maxSeq, "nextSeq": maxSeq + 1}, "startCursor": cursor(first), "endCursor": cursor(last), "hasOlder": first > 1, "hasNewer": last > 0 && last < maxSeq, "totalCount": total, "error": nil}, rows.Err()
}

// Keep every delta in agent_events. A live delta names the same anchor as the
// projected row returned on reconnect, even when the cursor is inside a reply.
func projectEvent(tx *sql.Tx, id string, seq int, entry result) error {
	item := object(entry["item"])
	projected := maps.Clone(entry)
	anchor := seq
	var raw []byte
	var prior int
	err := tx.QueryRow("SELECT anchor,entry FROM agent_rows WHERE agent=? AND seq=?", id, seq-1).Scan(&prior, &raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		var previous result
		if err = json.Unmarshal(raw, &previous); err != nil {
			return err
		}
		old := object(previous["item"])
		if old["type"] == item["type"] && entry["turnId"] != nil && previous["turnId"] == entry["turnId"] {
			merge := ""
			switch item["type"] {
			case "assistant_message", "reasoning":
				if old["messageId"] == item["messageId"] && len(str(old["text"]))+len(str(item["text"])) <= 256<<10 {
					merged := maps.Clone(item)
					merged["text"] = str(old["text"]) + str(item["text"])
					projected["item"] = merged
					merge = "assistant_merge"
					if item["type"] == "reasoning" {
						merge = "reasoning_merge"
					}
				}
			case "tool_call":
				if old["callId"] == item["callId"] {
					merge = "tool_lifecycle"
				}
			}
			if merge != "" {
				anchor = prior
				entry["seqStart"], projected["seqStart"] = anchor, anchor
				projected["sourceSeqRanges"] = []result{{"startSeq": anchor, "endSeq": seq}}
				projected["collapsed"] = []string{merge}
			}
		}
	}
	b, e := json.Marshal(projected)
	if e != nil {
		return e
	}
	_, e = tx.Exec("INSERT INTO agent_rows VALUES(?,?,?,?) ON CONFLICT(agent,anchor) DO UPDATE SET seq=excluded.seq,entry=excluded.entry", id, anchor, seq, string(b))
	return e
}
