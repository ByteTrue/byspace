package daemon

import (
	"errors"
	"strings"
)

type historyItem struct{ turn, kind, text, id string }

// Codex caps each response at 100. Scan a bounded window before applying
// workspace, search and ownership filters and the user's display limit.
func (c *codexProcess) recentThreads(cwd string) (result, error) {
	params := result{"sortKey": "updated_at", "archived": false}
	if cwd != "" {
		params["cwd"] = cwd
	}
	var rows []any
	seen, cursors := map[string]bool{}, map[string]bool{}
	for len(rows) < 500 {
		params["limit"] = min(100, 500-len(rows))
		page, err := c.request("thread/list", params, nil)
		if err != nil {
			return nil, err
		}
		before := len(rows)
		for _, row := range array(page["data"]) {
			id := str(object(row)["id"])
			if id != "" && !seen[id] {
				seen[id] = true
				rows = append(rows, row)
				if len(rows) == 500 {
					break
				}
			}
		}
		next := str(page["nextCursor"])
		if next == "" || cursors[next] || before == len(rows) {
			break
		}
		cursors[next], params["cursor"] = true, next
	}
	return result{"data": rows}, nil
}

// Read the provider's private thread through its supported API. The client
// cannot supply a file path or the executable for a history read.
func (c *codexProcess) history(id, cwd string) ([]historyItem, error) {
	read := func(full bool) (result, error) {
		out, e := c.request("thread/read", result{"threadId": id, "includeTurns": full}, nil)
		if e != nil {
			return nil, e
		}
		t := object(out["thread"])
		if t["id"] != id || t["cwd"] != nil && t["cwd"] != cwd {
			return nil, errors.New("Provider history identity mismatch")
		}
		return t, nil
	}
	t, e := read(false)
	if e != nil {
		return nil, e
	}
	var items []historyItem
	add := func(turn string, item result) {
		msg := historyItem{turn: turn, id: str(item["id"])}
		switch item["type"] {
		case "userMessage":
			msg.kind = "user_message"
			for _, block := range array(item["content"]) {
				if object(block)["type"] == "text" {
					msg.text = str(object(block)["text"])
				}
			}
		case "agentMessage":
			msg.kind = "assistant_message"
			msg.text = str(item["text"])
		default:
			return
		}
		if msg.text != "" {
			items = append(items, msg)
		}
	}
	if t["historyMode"] != "paginated" {
		t, e = read(true)
		if e != nil {
			return nil, e
		}
		for _, turn := range array(t["turns"]) {
			for _, item := range array(object(turn)["items"]) {
				add(str(object(turn)["id"]), object(item))
			}
		}
		return items, nil
	}
	seen := map[string]bool{}
	cursor := ""
	for {
		params := result{"threadId": id, "limit": 100, "sortDirection": "asc"}
		if cursor != "" {
			params["cursor"] = cursor
		}
		out, e := c.request("thread/items/list", params, nil)
		if e != nil {
			return nil, e
		}
		if out["threadId"] != nil && out["threadId"] != id || out["data"] == nil {
			return nil, errors.New("Invalid thread history")
		}
		for _, entry := range array(out["data"]) {
			add(str(object(entry)["turnId"]), object(object(entry)["item"]))
		}
		cursor = str(out["nextCursor"])
		if cursor == "" {
			return items, nil
		}
		if seen[cursor] {
			return nil, errors.New("Repeated history cursor")
		}
		seen[cursor] = true
	}
}
func (a *access) verifyHistory(id string, items []historyItem) (bool, error) {
	rows, e := a.db.Query(`SELECT coalesce(t.turn,''),json_extract(v.entry,'$.item.text') FROM visible_rows v LEFT JOIN prompt_turns t ON v.agent=t.agent AND t.message=json_extract(v.entry,'$.item.messageId') WHERE v.agent=? AND json_extract(v.entry,'$.item.type')='user_message' ORDER BY anchor`, id)
	if e != nil {
		return false, e
	}
	defer rows.Close()
	for _, item := range items {
		if item.kind != "user_message" {
			continue
		}
		if !rows.Next() {
			return false, rows.Err()
		}
		var turn, text string
		if e = rows.Scan(&turn, &text); e != nil {
			return false, e
		}
		if turn != item.turn || strings.TrimSpace(text) != strings.TrimSpace(item.text) {
			return false, nil
		}
	}
	return !rows.Next(), rows.Err()
}
func (a *access) refreshAgent(p *peer, r agentRead) {
	id := r.AgentID
	fail := func(reason string) {
		if a.peers[p] {
			p.emit("rpc_error", result{"requestType": r.Type, "requestId": r.RequestID, "code": "agent_refresh_failed", "error": reason})
		}
	}
	s, e := a.loadAgent(id)
	if e != nil || a.rewindPending(id) {
		fail("Agent unavailable")
		return
	}
	if run := a.sessions.running[id]; run != nil {
		run.controlTurn("", func(reason string) {
			if reason != "" {
				fail(reason)
				return
			}
			if a.peers[p] && a.caller(p).can("workspace.write") {
				a.refreshAgent(p, r)
			}
		})
		return
	}
	dir, dirErr := a.codexDir(str(s["provider"]))
	if dirErr != nil {
		fail(dirErr.Error())
		return
	}
	a.releaseIdle(id)
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		thread := str(object(s["persistence"])["sessionId"])
		proc, err := startCodex(a.sessions.ctx, dir, str(s["cwd"]), true)
		var items []historyItem
		if err == nil {
			items, err = proc.history(thread, str(s["cwd"]))
			proc.close()
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.peers[p] || !a.caller(p).can("workspace.write") {
			return
		}
		if err != nil {
			fail(err.Error())
			return
		}
		now, e := a.loadAgent(id)
		if e != nil || now["updatedAt"] != s["updatedAt"] || a.rewindPending(id) {
			fail("History changed during reload")
			return
		}
		verified, e := a.verifyHistory(id, items)
		if e != nil {
			fail(e.Error())
			return
		}
		var size int
		if e = a.db.QueryRow("SELECT count(*) FROM visible_rows WHERE agent=?", id).Scan(&size); e != nil {
			fail(e.Error())
			return
		}
		p.emit("status", result{"status": "agent_refreshed", "agentId": id, "requestId": r.RequestID, "timelineSize": size, "historyDiverged": !verified})
		a.drain(id)
	}()
}
