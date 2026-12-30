package daemon

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/terminal"
)

type presence struct {
	at              time.Time
	visible         bool
	agent, terminal string
}

func (a *access) agentAttention(s result) {
	id, reason := str(s["id"]), str(s["attentionReason"])
	var title, body, preview string
	switch reason {
	case "permission":
		title, body = "Agent needs permission", "Permission requested."
		if pending, ok := s["pendingPermissions"].([]result); ok && len(pending) > 0 {
			req := pending[len(pending)-1]
			preview = str(req["title"])
			if preview == "" {
				preview = str(req["name"])
			}
		}
	case "error":
		title, body = "Agent needs attention", "Encountered an error."
	case "finished":
		title, body = "Agent finished", "Finished working."
		if turn := str(s["lastSettledTurnId"]); turn != "" {
			a.db.QueryRow(`SELECT json_extract(entry,'$.item.text') FROM visible_rows
 WHERE agent=? AND json_extract(entry,'$.turnId')=? AND json_extract(entry,'$.item.type')='assistant_message'
 ORDER BY anchor DESC LIMIT 1`, id, turn).Scan(&preview)
		}
	default:
		return
	}
	if preview = strings.Join(strings.Fields(preview), " "); preview != "" {
		body = preview
		if text := []rune(body); len(text) > 220 {
			body = strings.TrimSpace(string(text[:217])) + "..."
		}
	}
	data := result{"serverId": a.serverID, "agentId": id, "workspaceId": s["workspaceId"], "reason": reason}
	notification := result{"title": title, "body": body, "data": data}
	a.attention("agent_attention_required", result{"agentId": id, "reason": reason, "timestamp": nowISO(), "notification": notification})
}

// A passive feed still receives the event. Only a subscription that opted
// into notifications participates in presence, independently per account.
func (a *access) attention(kind string, event result) {
	now := time.Now()
	present := map[string]*peer{}
	for p := range a.peers {
		state := p.presence
		if now.Sub(state.at) > 3*time.Minute || !a.caller(p).can("workspace.read") {
			continue
		}
		for sub := range p.notices {
			if !slices.Contains(p.events[sub], kind) {
				continue
			}
			current, ok := present[p.account]
			if state.visible && (event["agentId"] == state.agent || event["terminalId"] == state.terminal) {
				present[p.account] = nil // Focus suppresses banners and pushes for this account.
			} else if !ok || current != nil && state.at.After(current.presence.at) {
				present[p.account] = p
			}
			break
		}
	}
	for p := range a.peers {
		if !a.caller(p).can("workspace.read") {
			continue
		}
		notify := present[p.account] == p
		for sub, events := range p.events {
			if !slices.Contains(events, kind) {
				continue
			}
			out := maps.Clone(event)
			out["subscriptionId"], out["shouldNotify"] = sub, notify && p.notices[sub]
			p.emit(kind, out)
			if p.notices[sub] {
				notify = false
			}
		}
	}
	a.queuePush(event, present)
}

func (a *access) terminalAttention(info terminal.Info) {
	if info.Activity == nil || info.Activity.Attention == "" {
		return
	}
	title := "Terminal finished"
	if info.Activity.Attention == "needs_input" {
		title = "Terminal needs input"
	}
	a.attention("terminal_attention_required", result{"serverId": a.serverID, "terminalId": info.ID, "workspaceId": info.WorkspaceID, "cwd": info.Cwd, "reason": info.Activity.Attention, "title": title, "body": info.Name})
}
