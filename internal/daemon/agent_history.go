package daemon

import (
	"context"
	"errors"
	"strings"
	"time"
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

// Reconcile only the current provider segment. Preserve every existing row,
// including local tool output and assistant messages, on a mismatch.
func (a *access) historyContinuation(s result, items []historyItem, codex bool) ([]historyItem, bool, error) {
	id := str(s["id"])
	rows, e := a.db.Query(`SELECT coalesce(t.turn,''),json_extract(v.entry,'$.item.text') FROM visible_rows v
 LEFT JOIN prompt_turns t ON v.agent=t.agent AND t.message=json_extract(v.entry,'$.item.messageId')
 WHERE v.agent=? AND json_extract(v.entry,'$.item.type')='user_message'
 AND v.anchor > (SELECT coalesce(max(anchor),0) FROM visible_rows WHERE agent=? AND json_extract(entry,'$.item.type')='provider_switch')
 ORDER BY v.anchor`, id, id)
	if e != nil {
		return nil, false, e
	}
	defer rows.Close()
	for i, item := range items {
		if item.kind != "user_message" {
			continue
		}
		if !rows.Next() {
			if err := rows.Err(); err != nil {
				return nil, false, err
			}
			return items[i:], true, nil
		}
		var turn, text string
		if e = rows.Scan(&turn, &text); e != nil {
			return nil, false, e
		}
		// Native adapters synthesize turn IDs on each read. Codex persists its own.
		if turn == "" || codex && turn != item.turn || strings.TrimSpace(text) != strings.TrimSpace(item.text) {
			return nil, false, nil
		}
	}
	return nil, !rows.Next(), rows.Err()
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
	provider := str(s["provider"])
	thread := str(object(s["persistence"])["sessionId"])
	if thread == "" || !a.activeWorkspace(s) || s["archivedAt"] != nil {
		fail("No active provider session to reload")
		return
	}
	tool, cfg, custom := a.resolveTool(provider)
	if !custom && !a.canProbeCodex(p, provider) || custom && (p.account != a.data.Accounts[0].ID || cfg["command"] != nil || len(object(cfg["env"])) > 0) {
		fail("Provider history requires an authorized built-in tool")
		return
	}
	launch, err := a.providerLaunch(provider)
	if err != nil {
		fail(err.Error())
		return
	}
	source := historySource{provider: provider, tool: tool.id, home: a.home, config: cfg, launch: launch}
	a.releaseIdle(id)
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		ctx, cancel := context.WithTimeout(a.sessions.ctx, 30*time.Second)
		defer cancel()
		_, items, file, err := source.read(ctx, str(s["cwd"]), thread, nil, false)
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
		if e != nil || now["updatedAt"] != s["updatedAt"] || a.rewindPending(id) || a.sessions.running[id] != nil || !a.activeWorkspace(now) {
			fail("History changed during reload")
			return
		}
		if original := str(object(s["persistence"])["nativeHandle"]); file != "" && original != "" && file != original {
			fail("Provider transcript changed during reload")
			return
		}
		extra, verified, e := a.historyContinuation(now, items, !custom)
		if e == nil && len(extra) > 0 {
			e = a.saveAgentState(now, nil, false, 0, false, &historyImport{items: extra})
		}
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
