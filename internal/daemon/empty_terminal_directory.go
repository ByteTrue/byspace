package daemon

import "encoding/json"

// Until the terminal manager takes ownership, a fresh daemon has no terminal
// sessions. Expo waits for its initial scoped inventory before opening a tab.
func (a *access) emptyTerminalDirectory(p *peer, raw []byte) bool {
	var r struct{ Type, RequestID, WorkspaceID, Cwd string }
	if json.Unmarshal(raw, &r) != nil {
		return false
	}
	switch r.Type {
	case "list_terminals_request", "subscribe_terminals_request", "unsubscribe_terminals_request":
	default:
		return false
	}
	fail := func(code string) {
		p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": code, "error": code})
	}
	if !a.caller(p).can("workspace.read") {
		fail("permission_denied")
		return true
	}
	topic := "terminals/" + r.WorkspaceID + "/" + r.Cwd
	if r.Type == "unsubscribe_terminals_request" {
		for id, t := range p.subscriptions {
			if t == topic {
				delete(p.subscriptions, id)
			}
		}
		return true
	}
	if r.WorkspaceID != "" {
		var cwd string
		if err := a.db.QueryRow("SELECT cwd FROM workspaces WHERE id=? AND archived IS NULL", r.WorkspaceID).Scan(&cwd); err != nil || r.Cwd != "" && cwd != r.Cwd {
			fail("workspace_not_found")
			return true
		}
	}
	out := result{"terminals": []result{}}
	if r.Cwd != "" {
		out["cwd"] = r.Cwd
	}
	if r.RequestID != "" {
		out["requestId"] = r.RequestID
	}
	if r.Type == "list_terminals_request" {
		p.emit("list_terminals_response", out)
		return true
	}
	if r.WorkspaceID != "" {
		out["workspaceId"] = r.WorkspaceID
	}
	p.subscribe(out, topic)
	p.emit("terminals_changed", out)
	return true
}
