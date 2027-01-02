package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
)

const agentSchema = providerChildrenSchema + hostSchema + subscriptionSchema + rewindSchema + `
 CREATE TABLE IF NOT EXISTS queue_heads(agent TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,head INTEGER,held INTEGER);
 CREATE TABLE IF NOT EXISTS queue_messages(agent TEXT REFERENCES agents(id) ON DELETE CASCADE,message TEXT,owner TEXT,body BLOB,state TEXT,created TEXT,seq INTEGER,PRIMARY KEY(agent,message));
 CREATE INDEX IF NOT EXISTS active_queue ON queue_messages(agent,seq) WHERE state IN ('queued','dispatching');
 CREATE TABLE IF NOT EXISTS creations(owner TEXT,kind TEXT,key TEXT,fingerprint BLOB NOT NULL,snapshot TEXT NOT NULL,PRIMARY KEY(owner,kind,key));
 CREATE TABLE IF NOT EXISTS agents(id TEXT PRIMARY KEY,workspace TEXT NOT NULL REFERENCES workspaces(id),seq INTEGER NOT NULL UNIQUE,snapshot TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS agents_by_workspace ON agents(workspace);
 CREATE TABLE IF NOT EXISTS agent_instructions(agent TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,prompt TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS removed_agents(id TEXT PRIMARY KEY, seq INTEGER UNIQUE);
 CREATE VIEW IF NOT EXISTS agent_directory AS SELECT id,seq FROM agents UNION ALL SELECT id,seq FROM removed_agents;
 CREATE TABLE IF NOT EXISTS agent_events(agent TEXT REFERENCES agents(id),seq INTEGER,entry TEXT NOT NULL,PRIMARY KEY(agent,seq));
 CREATE TABLE IF NOT EXISTS agent_rows(agent TEXT REFERENCES agents(id),anchor INTEGER,seq INTEGER,entry TEXT NOT NULL,PRIMARY KEY(agent,anchor),UNIQUE(agent,seq));
 CREATE INDEX IF NOT EXISTS agent_provider_switches ON agent_rows(agent,anchor) WHERE json_extract(entry,'$.item.type')='provider_switch';
 CREATE TABLE IF NOT EXISTS agent_messages(agent TEXT REFERENCES agents(id),message TEXT,owner TEXT NOT NULL,content TEXT NOT NULL,outcome TEXT,PRIMARY KEY(agent,message));`

var codexModes = []result{{"id": "auto", "label": "Default Permissions"}, {"id": "read-only", "label": "Read Only"}}

func agentSnapshot(in *agentInput, ws result) result {
	// Live and reloaded agents must expose the same label representation.
	labels := result{}
	for k, v := range in.Labels {
		labels[k] = v
	}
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
	return result{"background": in.Background, "id": in.AgentID, "provider": in.Config.Provider, "model": nullable(in.Config.Model), "thinkingOptionId": nullable(in.Config.ThinkingOptionID), "title": nullable(title), "currentModeId": mode, "availableModes": codexModes, "pendingPermissions": []result{}, "workspaceId": ws["id"], "cwd": ws["workspaceDirectory"], "status": "idle", "createdAt": now, "updatedAt": now, "lastUserMessageAt": nil, "persistence": nil, "labels": labels, "capabilities": result{"supportsRewindConversation": true, "supportsStreaming": true, "supportsSessionPersistence": true, "supportsDynamicModes": false, "supportsMcpServers": false, "supportsReasoningStream": true, "supportsToolInvocations": true}}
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
	return a.persistAgent(s, item, register, 0)
}
func (a *access) persistAgent(s, item result, register bool, retireFrom int) error {
	return a.saveAgentState(s, item, register, retireFrom, true, nil)
}

type historyImport struct {
	items        []historyItem
	newWorkspace bool
	restore      bool
	entries      []result
}

func (a *access) saveAgentState(s, item result, register bool, retireFrom int, notify bool, imported *historyImport) error {
	return a.writeAgentState(s, item, register, retireFrom, notify, imported, "")
}

func (a *access) writeAgentState(s, item result, register bool, retireFrom int, notify bool, imported *historyImport, profilePrompt string) error {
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
	if imported != nil && imported.newWorkspace {
		var r directoryRequest
		r.Source.Kind, r.Source.Path = "directory", str(w["workspaceDirectory"])
		out, err := d.createWorkspace(r)
		if err != nil {
			return err
		}
		if out["error"] != nil {
			return errors.New(str(out["error"]))
		}
		w = object(out["workspace"])
		s["workspaceId"] = w["id"]
	}
	now := nowISO()
	s["updatedAt"] = now
	var seq int64
	if e = tx.QueryRow("SELECT coalesce(max(seq),0)+1 FROM agent_directory").Scan(&seq); e != nil {
		return e
	}
	// Outgoing grants belong to this provider session. Revoke them atomically
	// with archive or switch, leaving inbound observers to receive completion.
	if s["archivedAt"] != nil || item["type"] == "provider_switch" {
		if _, e = tx.Exec("DELETE FROM agent_watches WHERE subscriber=?", s["id"]); e != nil {
			return e
		}
		if _, e = tx.Exec("DELETE FROM host_watches WHERE parent=?", s["id"]); e != nil {
			return e
		}
		s["waitingOn"], s["localWaitingOn"] = 0, 0
	}
	if waitingCount(s["waitingOn"]) > 0 && s["attentionReason"] == "finished" {
		s["requiresAttention"], s["attentionReason"] = false, nil
	}
	raw, e := json.Marshal(s)
	if e != nil {
		return e
	}
	// Only a new attention transition may alert devices. Later timeline
	// writes and edits can persist the same unread snapshot repeatedly.
	alert := notify && s["requiresAttention"] == true && s["archivedAt"] == nil && s["background"] != true && w["background"] != true
	if alert && !register {
		if e = tx.QueryRow(`SELECT json_extract(snapshot,'$.attentionReason') IS NOT ?
   OR json_extract(snapshot,'$.attentionTimestamp') IS NOT ? FROM agents WHERE id=?`, s["attentionReason"], s["attentionTimestamp"], s["id"]).Scan(&alert); e != nil {
			return e
		}
	}
	query := "INSERT INTO agents(seq,snapshot,id,workspace) VALUES(?,?,?,?)"
	args := []any{seq, string(raw), s["id"], s["workspaceId"]}
	if !register {
		query = "UPDATE agents SET seq=?,snapshot=? WHERE id=? AND workspace=?"
		if imported != nil && imported.restore {
			query = "UPDATE agents SET seq=?,snapshot=?,workspace=? WHERE id=? AND json_extract(snapshot,'$.archivedAt') IS NOT NULL"
			args[2], args[3] = args[3], args[2]
		}
	}
	res, e := tx.Exec(query, args...)
	if e != nil {
		return e
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return sql.ErrNoRows
	}
	// Store only the agent's own prompt. Host preferences, Codex config and
	// per-turn skill content are resolved again and never enter the snapshot.
	if register && profilePrompt != "" {
		if _, e = tx.Exec("INSERT INTO agent_instructions(agent,prompt) VALUES(?,?)", s["id"], profilePrompt); e != nil {
			return e
		}
	}
	if imported != nil {
		if e = imported.writeRows(tx, s); e != nil {
			return e
		}
	}
	var retirement int
	if retireFrom > 0 {
		if e = tx.QueryRow("SELECT coalesce(max(seq),0)+1 FROM timeline_sequence WHERE agent=?", s["id"]).Scan(&retirement); e != nil {
			return e
		}
		if _, e = tx.Exec("INSERT INTO rewinds VALUES(?,?,?)", s["id"], retirement, retireFrom); e != nil {
			return e
		}
		if _, e = tx.Exec("DELETE FROM pending_rewind WHERE agent=?", s["id"]); e != nil {
			return e
		}
	}
	var entry result
	if item != nil {
		// Settle the durable watch in the same transaction as its notification.
		if remote, ok := item["remoteDelivery"].(hostWatch); ok {
			delete(item, "remoteDelivery")
			if _, e = tx.Exec("UPDATE host_watches SET notice=? WHERE host=? AND parent=? AND child=?", remote.notice, remote.id, remote.parent, remote.child); e != nil {
				return e
			}
		}
		if delivery, ok := item["watchDelivery"].(watch); ok {
			delete(item, "watchDelivery")
			if _, e = tx.Exec("UPDATE agent_watches SET pending=?,notice=? WHERE subscriber=? AND target=?", delivery.pending, delivery.notice, delivery.subscriber, delivery.target); e != nil {
				return e
			}
		}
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
		if item["type"] == "user_message" && s["activeTurn"] != nil {
			outcome := ":steered"
			if item["outOfBand"] == true {
				delete(item, "outOfBand")
				outcome = ":out_of_band"
			}
			if _, e = tx.Exec("UPDATE agent_messages SET outcome=? WHERE agent=? AND message=?", outcome, s["id"], item["messageId"]); e != nil {
				return e
			}
		}
		if item["type"] == "user_message" && s["activeTurn"] != nil {
			if _, e = tx.Exec("INSERT INTO prompt_turns VALUES(?,?,?)", s["id"], item["messageId"], object(s["activeTurn"])["turnId"]); e != nil {
				return e
			}
		}
		var eventSeq int
		if e = tx.QueryRow("SELECT coalesce(max(seq),0)+1 FROM timeline_sequence WHERE agent=?", s["id"]).Scan(&eventSeq); e != nil {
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
	if e = tx.QueryRow(`SELECT coalesce(max(CASE WHEN json_array_length(snapshot,'$.pendingPermissions')>0 THEN 4
 WHEN json_extract(snapshot,'$.attentionReason')='error' THEN 3
 WHEN json_extract(snapshot,'$.status')='running' OR json_extract(snapshot,'$.waitingOn')>0 THEN 2
 WHEN json_extract(snapshot,'$.attentionReason')='finished' THEN 1 ELSE 0 END),0),max(json_extract(snapshot,'$.lastUserMessageAt'))
 FROM agents WHERE workspace=? AND json_extract(snapshot,'$.archivedAt') IS NULL
 AND coalesce(json_extract(snapshot,'$.background'),0)=0`, s["workspaceId"]).Scan(&bucket, &recent); e != nil {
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
	a.agentChanged(str(s["id"]))
	if alert {
		a.agentAttention(s)
	}
	if len(d.changes) > 0 {
		a.publishWorkspaces(d.changes)
	}
	for p := range a.peers {
		if !a.caller(p).can("workspace.read") {
			continue
		}
		for sub, topic := range p.subscriptions {
			if topic == "agents" && (s["background"] == true || w["background"] == true) {
				continue
			}
			if topic == "agents" || topic == "agents.all" {
				if s["archivedAt"] != nil {
					p.emit("agent_update", result{"subscriptionId": sub, "kind": "remove", "agentId": s["id"], "generation": d.generation, "seq": seq})
					continue
				}
				p.emit("agent_update", result{"subscriptionId": sub, "kind": "upsert", "agent": json.RawMessage(raw), "project": nil, "generation": d.generation, "seq": seq})
			}
		}
	}
	if retirement != 0 {
		a.publishRetirement(str(s["id"]), retirement, retireFrom)
	}
	if entry != nil {
		a.agentEvent(str(s["id"]), result{"type": "timeline", "provider": s["provider"], "item": item}, entry)
	}
	if imported != nil {
		for _, row := range imported.entries {
			a.agentEvent(str(s["id"]), result{"type": "timeline", "provider": s["provider"], "item": row["item"]}, row)
		}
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
					out["seq"], out["seqStart"], out["epoch"], out["timestamp"] = entry["seqEnd"], entry["seqStart"], a.epoch(id, !p.rewindOps), entry["timestamp"]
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
	TerminalIDs       []string
	ItemID, StopToken string
	TimeoutMs         int
	Mode              string
	legacyRewind      bool
	Search            string
	Page              struct {
		Limit  int
		Cursor string
	}
	Sort                                            []struct{ Key, Direction string }
	ActiveTurnBehavior                              string
	MessageID                                       string
	Args                                            struct{ AgentID string }
	Type, RequestID, AgentID, Direction, Projection string
	AgentIDs                                        []string
	Subscribe                                       json.RawMessage
	Cursor                                          timelineCursor
	Cursors                                         map[string]timelineCursor
	BoundaryCursor                                  *timelineCursor
	Query, BoundaryMessageID                        string
	IncludeBackground                               bool
	WholeTurns, MergeWindow, legacy                 bool

	Limit int
	Sync  *struct {
		Generation string
		AfterSeq   int
	}
	Filter struct {
		Statuses                                                           []string
		RequiresAttention                                                  *bool
		WorkspaceID, Cwd                                                   string
		ArchivedOnly, IncludeArchived, ExcludeSubagents, IncludeBackground bool
		Query                                                              string
	}
}

// Paging walks the same history repeatedly. Events and rewinds both append
// a new sequence, so visible counts stay valid until the high-water mark moves.
// Keep only the last read, never the message bodies.
type timelineStats struct {
	agent, table          string
	maxSeq, total, minSeq int
}

func (a *access) timeline(r agentRead) (result, error) {
	s, e := a.loadAgent(r.AgentID)
	if e != nil {
		return nil, e
	}
	id := r.AgentID
	var maxSeq int
	if e = a.db.QueryRow("SELECT coalesce((SELECT seq FROM timeline_sequence WHERE agent=? ORDER BY seq DESC LIMIT 1),0)", id).Scan(&maxSeq); e != nil {
		return nil, e
	}
	epoch := a.epoch(id, r.legacyRewind)
	complete := r.legacy && (r.Limit == 0 || r.WholeTurns)
	requested := r.Limit
	if complete {
		r.Limit = -1
	} else if r.Limit <= 0 || r.Limit > 200 {
		r.Limit = 200
	}
	if r.Direction == "" && (r.Cursor.Epoch != "" || r.Cursor.Seq != 0) {
		r.Direction = "after"
	}
	reset := r.Cursor.Epoch != "" && (r.Cursor.Epoch != epoch || r.Cursor.Seq > maxSeq+1 || r.Direction == "after" && r.Cursor.Seq > maxSeq)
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
		// Omitted cursors start at the latest entry. An explicit zero is before the first.
		if r.Cursor.supplied || r.Cursor.Epoch != "" || r.Cursor.Seq != 0 {
			bound = r.Cursor.Seq
		}
	}
	table, anchor := "visible_rows", "anchor"
	if r.Projection == "canonical" {
		table, anchor = "visible_events", "seq"
	}
	stats := a.sessions.lastPageStats
	if stats.agent != id || stats.table != table || stats.maxSeq != maxSeq {
		stats = timelineStats{agent: id, table: table, maxSeq: maxSeq}
		if e = a.db.QueryRow("SELECT count(*),coalesce(min("+anchor+"),0) FROM "+table+" WHERE agent=?", id).Scan(&stats.total, &stats.minSeq); e != nil {
			return nil, e
		}
		a.sessions.lastPageStats = stats
	}
	total, minSeq := stats.total, stats.minSeq
	compare := anchor
	if r.Direction == "after" {
		compare = "seq"
	}
	limit := r.Limit
	if r.WholeTurns && order == "DESC" && !complete {
		limit = 200
	}
	// The provider assigns turn IDs after the user prompt is committed. Join
	// the immutable prompt to its receipt when serving either history view.
	// Return stored JSON unchanged unless the receipt supplies a missing turn.
	// Decoding whole messages into map[string]any also rounds large integers.
	base := "SELECT " + anchor + `,seq,
		CASE WHEN t.turn IS NOT NULL AND t.turn<>'' THEN json_set(entry,'$.turnId',t.turn) ELSE entry END,
		coalesce(json_extract(entry,'$.turnId'),t.turn,'')
		FROM ` + table + ` v LEFT JOIN prompt_turns t ON t.agent=v.agent AND t.message=CASE
			WHEN json_extract(entry,'$.turnId') IS NULL AND json_extract(entry,'$.item.type')='user_message'
			THEN json_extract(entry,'$.item.messageId') END
		WHERE v.agent=?`
	// A whole-turn jump points just past the target prompt. Extend through
	// its contiguous reply before using the remaining budget for earlier turns.
	if r.MergeWindow && r.WholeTurns && r.Direction == "before" && bound > 0 {
		next, err := a.db.Query(base+" AND "+anchor+">=? ORDER BY "+anchor+" LIMIT 200", id, bound-1)
		if err != nil {
			return nil, err
		}
		var target string
		for next.Next() {
			var start, seq int
			var entry []byte
			var turn string
			if err = next.Scan(&start, &seq, &entry, &turn); err != nil {
				next.Close()
				return nil, err
			}
			if start == bound-1 && target == "" {
				target = turn
			}
			if target == "" || turn != target {
				break
			}
			bound = start + 1
		}
		next.Close()
		if err = next.Err(); err != nil {
			return nil, err
		}
	}
	query := base + " AND " + compare + cmp + "? ORDER BY " + compare + " " + order + " LIMIT ?"
	rows, e := a.db.Query(query, id, bound, limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	entries := []json.RawMessage{}
	var previousTurn string
	size, first, last := 0, 0, 0
	for rows.Next() {
		var b []byte
		var start, seq int
		var turn string
		if e = rows.Scan(&start, &seq, &b, &turn); e != nil {
			return nil, e
		}
		if requested > 0 && len(entries) >= requested && order == "DESC" && r.WholeTurns && (turn == "" || turn != previousTurn) {
			break
		}
		previousTurn = turn
		size += len(b)
		if !complete && size > 512<<10 && first > 0 {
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
	if e = rows.Err(); e != nil {
		return nil, e
	}
	rows.Close()
	low, high := first, last
	if r.Direction == "after" {
		low = r.Cursor.Seq + 1
		if last == 0 {
			last = r.Cursor.Seq
		}
	}
	if r.Direction != "before" && (last == 0 || last < maxSeq) {
		var newer int
		if e = a.db.QueryRow("SELECT count(*) FROM "+table+" WHERE agent=? AND seq>?", id, last).Scan(&newer); e != nil {
			return nil, e
		}
		if newer == 0 {
			high = maxSeq
		}
	}
	if low == 0 {
		low = 1
	}
	var retirements []result
	if !r.legacyRewind {
		rs, e := a.db.Query("SELECT seq,first FROM rewinds WHERE agent=? AND seq BETWEEN ? AND ? ORDER BY seq", id, low, high)
		if e != nil {
			return nil, e
		}
		defer rs.Close()
		for rs.Next() {
			var seq, from int
			if e = rs.Scan(&seq, &from); e != nil {
				return nil, e
			}
			retirements = append(retirements, result{"seq": seq, "retireFromSeq": from})
		}
		if e = rs.Err(); e != nil {
			return nil, e
		}
	}
	cursor := func(n int) any {
		if n == 0 {
			return nil
		}
		return result{"epoch": epoch, "seq": n}
	}
	hasOlder, hasNewer := first > minSeq, high > 0 && high < maxSeq
	if r.Direction == "before" && first == 0 && total > 0 {
		hasNewer = bound <= maxSeq
	}
	if r.Projection == "projected" && total > 0 {
		switch r.Direction {
		case "after":
			// An extended row keeps its anchor, but the page only covers new sequences.
			// Even an empty page at the end still has earlier history.
			hasOlder = low > minSeq
			if first != 0 {
				first = max(first, low)
			}
		}
	}
	out := result{"agentId": id, "agent": s, "mergeWindow": r.MergeWindow, "entries": entries, "direction": r.Direction, "projection": r.Projection, "epoch": epoch, "reset": reset, "gap": false, "staleCursor": reset, "window": result{"minSeq": minSeq, "maxSeq": maxSeq, "nextSeq": maxSeq + 1}, "startCursor": cursor(first), "endCursor": cursor(high), "hasOlder": hasOlder, "hasNewer": hasNewer, "totalCount": total, "error": nil}
	if len(retirements) > 0 {
		out["retirements"] = retirements
	}
	return out, nil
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
