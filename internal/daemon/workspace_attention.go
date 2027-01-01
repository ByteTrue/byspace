package daemon

import (
	"encoding/json"
	"errors"
	"strings"
)

func (a *access) workspaceAttention(p *peer, raw []byte) bool {
	var r struct {
		Type, RequestID string
		WorkspaceID     json.RawMessage
	}
	if json.Unmarshal(raw, &r) != nil || r.Type != "workspace.clear_attention.request" && r.Type != "workspace.mark_unread.request" {
		return false
	}
	fail := func(code string) {
		p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": code, "error": code})
	}
	if !a.caller(p).can("workspace.write") || !a.caller(p).can("workspace.read") {
		fail("permission_denied")
		return true
	}
	mark := r.Type == "workspace.mark_unread.request"
	var ids []string
	var id string
	if json.Unmarshal(r.WorkspaceID, &id) == nil && id != "" {
		ids = []string{id}
	} else if mark || json.Unmarshal(r.WorkspaceID, &ids) != nil || len(ids) == 0 {
		fail("invalid_request")
		return true
	}
	out := result{"requestId": r.RequestID, "workspaceId": r.WorkspaceID, "success": true, "error": nil}
	var failures []string
	results := []result{}
	cleared := []string{}
	for _, wid := range ids {
		var updated []string
		var err error
		if mark && p.localConnection() && p.account == "owner" {
			updated, err = a.changeAttention(wid, mark)
		} else {
			updated, err = a.changeAttentionScoped(wid, mark, false)
		}
		item := result{"workspaceId": wid, "clearedAgentIds": updated, "success": err == nil, "error": nil}
		if err != nil {
			item["error"] = err.Error()
			failures = append(failures, err.Error())
		}
		results = append(results, item)
		cleared = append(cleared, updated...)
	}
	if len(failures) > 0 {
		out["success"], out["error"] = false, strings.Join(failures, "; ")
	}
	if mark {
		out["markedAgentId"] = nil
		if len(cleared) > 0 {
			out["markedAgentId"] = cleared[0]
		}
	} else {
		out["clearedAgentIds"], out["results"] = cleared, results
	}
	p.emit(strings.TrimSuffix(r.Type, "request")+"response", out)
	return true
}

func (a *access) changeAttention(wid string, mark bool) ([]string, error) {
	return a.changeAttentionScoped(wid, mark, true)
}

func (a *access) changeAttentionScoped(wid string, mark, resolveLocalParents bool) ([]string, error) {
	updated := []string{}
	var active bool
	if err := a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM workspaces WHERE id=? AND archived IS NULL)", wid).Scan(&active); err != nil || !active {
		return updated, errors.New("Workspace not found: " + wid)
	}
	rows, err := a.db.Query("SELECT snapshot FROM agents WHERE workspace=? AND json_extract(snapshot,'$.archivedAt') IS NULL ORDER BY json_extract(snapshot,'$.updatedAt') DESC,id", wid)
	if err != nil {
		return updated, err
	}
	defer rows.Close()
	var agents []result
	visible := map[string]bool{}
	for rows.Next() {
		var raw []byte
		var s result
		if err = rows.Scan(&raw); err != nil {
			return updated, err
		}
		if err = json.Unmarshal(raw, &s); err != nil {
			return updated, err
		}
		// Index only ordinary active rows in this workspace, before testing
		// eligibility. A read or busy parent still makes its child ineligible.
		if mark && resolveLocalParents {
			if s["workspaceId"] != wid || s["internal"] == true || s["background"] == true {
				continue
			}
			visible[str(s["id"])] = true
		}
		if len(array(s["pendingPermissions"])) != 0 || s["attentionReason"] == "permission" || s["internal"] == true || (s["requiresAttention"] == true) == mark {
			continue
		}
		if mark && (s["background"] == true || (!resolveLocalParents && object(s["labels"])[parentAgentLabel] != nil) || s["status"] != "idle" && s["status"] != "closed" && s["status"] != "error") {
			continue
		}
		agents = append(agents, s)
	}
	if err = rows.Err(); err != nil {
		return updated, err
	}
	if mark && resolveLocalParents {
		// Only a root can be selected. A visible direct parent rules out
		// the child even in a cycle. Never look up a label outside this set.
		for len(agents) > 0 {
			parent := strings.TrimSpace(str(object(agents[0]["labels"])[parentAgentLabel]))
			if parent == "" || !visible[parent] {
				break
			}
			agents = agents[1:]
		}
	}
	if mark && len(agents) == 0 {
		return updated, errors.New("Workspace has no read agent to mark unread: " + wid)
	}
	for _, s := range agents {
		id := str(s["id"])
		var reason, stamp any
		if mark {
			reason, stamp = "finished", nowISO()
		}
		apply := func(target result) {
			target["requiresAttention"], target["attentionReason"], target["attentionTimestamp"] = mark, reason, stamp
		}
		apply(s)
		if err = a.saveAgentState(s, nil, false, 0, false, nil); err != nil {
			return updated, err
		}
		if run := a.sessions.running[id]; run != nil {
			apply(run.agent)
		}
		if idle := a.sessions.idle[id]; idle != nil {
			apply(idle.agent)
		}
		updated = append(updated, id)
		if mark {
			break
		}
	}
	return updated, nil
}
