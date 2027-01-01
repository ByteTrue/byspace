package daemon

import (
	"fmt"
	"strings"
)

const rewindSchema = `
 CREATE TABLE IF NOT EXISTS prompt_turns(agent TEXT REFERENCES agents(id) ON DELETE CASCADE,message TEXT,turn TEXT,PRIMARY KEY(agent,message));
 CREATE TABLE IF NOT EXISTS rewinds(agent TEXT REFERENCES agents(id) ON DELETE CASCADE,seq INTEGER,first INTEGER,PRIMARY KEY(agent,seq));
 CREATE TABLE IF NOT EXISTS pending_rewind(agent TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,first INTEGER,turn TEXT);
 CREATE VIEW IF NOT EXISTS timeline_sequence AS SELECT agent,seq FROM agent_events UNION ALL SELECT agent,seq FROM rewinds;
 CREATE VIEW IF NOT EXISTS visible_events AS SELECT * FROM agent_events e WHERE NOT EXISTS (SELECT 1 FROM rewinds r WHERE r.agent=e.agent AND e.seq>=r.first AND e.seq<r.seq);
 CREATE VIEW IF NOT EXISTS visible_rows AS SELECT * FROM agent_rows e WHERE NOT EXISTS (SELECT 1 FROM rewinds r WHERE r.agent=e.agent AND e.anchor>=r.first AND e.anchor<r.seq);`

func (a *access) epoch(id string, legacy bool) string {
	if legacy {
		var n int
		if a.db.QueryRow("SELECT coalesce(max(seq),0) FROM rewinds WHERE agent=?", id).Scan(&n) == nil && n > 0 {
			return fmt.Sprintf("%s-r%d", id, n)
		}
	}
	return id
}
func (a *access) rewindPending(id string) bool {
	var n int
	return a.db.QueryRow("SELECT count(*) FROM pending_rewind WHERE agent=?", id).Scan(&n) != nil || n != 0
}
func (a *access) rewind(p *peer, r agentRead) {
	id := r.AgentID
	reply := func(reason string) {
		if a.peers[p] && a.caller(p).can("workspace.write") {
			p.emit("agent.rewind.response", result{"requestId": r.RequestID, "agentId": id, "ok": reason == "", "error": nullable(reason)})
		}
	}
	s, e := a.loadAgent(id)
	if e != nil || s["archivedAt"] != nil || r.Mode != "conversation" || a.sessions.running[id] != nil || a.rewindPending(id) {
		reply("Conversation rewind unavailable")
		return
	}
	var turn string
	var first int
	e = a.db.QueryRow(`SELECT t.turn,min(v.anchor) FROM prompt_turns t JOIN visible_rows v ON v.agent=t.agent AND json_extract(v.entry,'$.item.messageId')=t.message
 WHERE t.agent=? AND t.turn=(SELECT turn FROM prompt_turns WHERE agent=? AND message=?) AND json_extract(v.entry,'$.item.type')='user_message'
 GROUP BY t.turn HAVING max(t.message=?)=1`, id, id, r.MessageID, r.MessageID).Scan(&turn, &first)
	if e != nil || turn == "" {
		reply("Selected prompt is no longer available")
		return
	}
	if _, e = a.db.Exec("INSERT INTO pending_rewind VALUES(?,?,?)", id, first, turn); e != nil {
		reply("Rewind conflict")
		return
	}
	a.releaseIdle(id)
	// A fork never overwrites the source thread. Keep the durable barrier until
	// its new thread handle and retirement can be committed in one transaction.
	dir, dirErr := a.codexLaunch(str(s["provider"]))
	if dirErr != nil {
		reply(dirErr.Error())
		return
	}
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		proc, err := startCodex(a.sessions.ctx, dir, str(s["cwd"]), true)
		var fork string
		old := object(s["persistence"])["sessionId"]
		if err == nil {
			defer proc.close()
			out, e := proc.request("thread/fork", result{"threadId": old, "cwd": s["cwd"], "model": s["model"], "beforeTurnId": turn, "excludeTurns": true, "persistExtendedHistory": true, "sandbox": "read-only", "approvalPolicy": "on-request"}, nil)
			err = e
			fork = str(object(out["thread"])["id"])
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if proc == nil {
			a.db.Exec("DELETE FROM pending_rewind WHERE agent=?", id)
			reply(err.Error())
			return
		}
		if err != nil || fork == "" || fork == old {
			reply("Rewind outcome unknown")
			return
		}
		if !a.peers[p] || !a.caller(p).can("workspace.write") {
			return
		}
		object(s["persistence"])["sessionId"] = fork
		delete(s, "lastSettledTurnId")
		delete(s, "lastUsage")
		if e := a.persistAgent(s, nil, false, first); e != nil {
			reply("Rewind outcome unknown")
			return
		}
		reply("")
	}()
}
func (a *access) publishRetirement(id string, seq, first int) {
	for p := range a.peers {
		if !a.caller(p).can("workspace.read") {
			continue
		}
		for sub, topic := range p.subscriptions {
			if !strings.HasPrefix(topic, "timeline/") || !strings.Contains(topic, "/"+id+"/") {
				continue
			}
			out := result{"agentId": id, "subscriptionId": sub, "epoch": a.epoch(id, !p.rewindOps)}
			if p.rewindOps {
				out["seq"], out["retireFromSeq"] = seq, first
				p.emit("agent.timeline.rewind", out)
			} else {
				p.emit("agent.timeline.replacement", out)
			}
		}
	}
}
