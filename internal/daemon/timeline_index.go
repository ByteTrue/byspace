package daemon

import (
	"encoding/json"
	"slices"
	"strings"
)

type timelineCursor struct {
	supplied bool
	Epoch    string `json:"epoch"`
	Seq      int    `json:"seq"`
}

func (c *timelineCursor) UnmarshalJSON(b []byte) error {
	c.supplied = string(b) != "null"
	type cursor timelineCursor
	if len(b) > 0 && b[0] == '{' {
		return json.Unmarshal(b, (*cursor)(c))
	}
	return json.Unmarshal(b, &c.Seq)
}
func (a *access) freshness(r agentRead, out result) {
	if r.Cursors == nil {
		return
	}
	states, agents := result{}, result{}
	for _, id := range r.AgentIDs {
		cursor, ok := r.Cursors[id]
		if !ok {
			continue
		}
		states[id] = "behind"
		var seq int
		if run := a.sessions.running[id]; run != nil && cursor.Epoch == a.epoch(id, r.legacyRewind) && a.db.QueryRow("SELECT coalesce(max(seq),0) FROM timeline_sequence WHERE agent=?", id).Scan(&seq) == nil && cursor.Seq == seq {
			if s, e := a.loadAgent(id); e == nil {
				states[id] = "current"
				agents[id] = s
			}
		}
	}
	out["timelines"], out["agents"] = states, agents
}
func normalizeSearch(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}
func (a *access) timelineIndex(r agentRead) (result, error) {
	id := r.AgentID
	s, e := a.loadAgent(id)
	if e != nil {
		return nil, e
	}
	out := result{"agentId": id, "epoch": a.epoch(id, r.legacyRewind), "error": nil}
	if r.Type == "agent.fork_context.request" {
		return a.forkContext(r, s)
	}
	prompts, locations := []result{}, []result{}
	query := timelineKey(r.Query)
	out["nextCursor"] = nil
	rows, e := a.db.Query("SELECT seq,entry FROM visible_rows WHERE agent=? AND anchor>? ORDER BY anchor", id, r.Cursor.Seq)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var seq int
		var raw []byte
		var row result
		if e = rows.Scan(&seq, &raw); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(raw, &row); e != nil {
			return nil, e
		}
		item := object(row["item"])
		text := str(item["text"])
		if item["type"] != "user_message" && item["type"] != "assistant_message" {
			continue
		}
		if r.Type == "agent.timeline.list_prompts.request" {
			if item["type"] == "user_message" {
				prompts = append(prompts, result{"seq": seq, "timestamp": row["timestamp"], "preview": promptPreview(text)})
			}
			continue
		}
		if query == "" {
			break
		}
		if len(raw) > 256<<10 {
			text = searchPrefix(item, text)
		}
		text = strings.ReplaceAll(text, "\r", "")
		count := 0
		if item["type"] == "assistant_message" {
			count = markdownMatches(text, query)
		} else {
			count = strings.Count(timelineKey(text), query)
		}
		if count == 0 {
			continue
		}
		if len(locations) == 200 {
			out["nextCursor"] = locations[199]["seq"]
			break
		}
		locations = append(locations, result{"seq": seq, "role": strings.TrimSuffix(str(item["type"]), "_message"), "count": count})
	}
	out["locations"], out["prompts"] = locations, prompts
	return out, rows.Err()
}
func (a *access) forkContext(r agentRead, s result) (result, error) {
	out := result{"agentId": r.AgentID, "itemCount": 0, "attachment": nil, "boundaryMessageId": nullable(r.BoundaryMessageID), "boundaryCursor": r.BoundaryCursor, "error": "Selected timeline position is no longer available."}
	if r.BoundaryCursor != nil && r.BoundaryCursor.Epoch != a.epoch(r.AgentID, r.legacyRewind) {
		return out, nil
	}
	rows, err := a.db.Query("SELECT seq,entry FROM visible_rows WHERE agent=? ORDER BY anchor DESC", r.AgentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := r.BoundaryCursor == nil && r.BoundaryMessageID == ""
	var lines []string
	header := "<chat-history-summary>\nChat history from a previous BySpace agent.\nSource agent: " + str(s["title"]) + "\nSource directory: " + str(s["cwd"]) + "\n\n"
	budget := 100000 - len(header) - 64
	for rows.Next() {
		var seq int
		var raw []byte
		var row result
		if err = rows.Scan(&seq, &raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &row); err != nil {
			return nil, err
		}
		item := object(row["item"])
		if !found {
			if r.BoundaryCursor != nil {
				found = seq == r.BoundaryCursor.Seq
			} else {
				found = item["type"] == "assistant_message" && item["messageId"] == r.BoundaryMessageID
			}
			if !found {
				continue
			}
		}
		var line string
		switch item["type"] {
		case "user_message":
			line = "User: " + str(item["text"])
		case "assistant_message":
			line = "Assistant: " + str(item["text"])
		case "tool_call":
			line = "Tool: " + str(item["name"]) + " (" + str(item["status"]) + ")"
		default:
			continue
		}
		if len(line)+2 > budget {
			header += "[Earlier chat history omitted]\n"
			break
		}
		lines = append(lines, line)
		budget -= len(line) + 2
	}
	if !found {
		return out, rows.Err()
	}
	slices.Reverse(lines)
	out["attachment"] = result{"type": "text", "mimeType": "text/plain", "contextKind": "chat_history", "title": "Chat history", "text": header + strings.Join(lines, "\n\n") + "\n</chat-history-summary>"}
	out["itemCount"], out["error"] = len(lines), nil
	return out, rows.Err()
}
