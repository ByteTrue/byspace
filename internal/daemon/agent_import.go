package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// Registration and all imported messages commit together. Reading an existing
// timeline never replaces it with an unrelated provider snapshot.
func importRows(tx *sql.Tx, s result, items []historyItem) error {
	id := str(s["id"])
	for i, msg := range items {
		if msg.id == "" || msg.turn == "" {
			return errors.New("Provider history lacks message identity")
		}
		seq := i + 1
		item := result{"type": msg.kind, "messageId": msg.id, "text": msg.text}
		entry := result{"item": item, "timestamp": s["updatedAt"], "provider": s["provider"], "turnId": msg.turn, "seqStart": seq, "seqEnd": seq, "sourceSeqRanges": []result{{"startSeq": seq, "endSeq": seq}}, "collapsed": []string{}}
		b, e := json.Marshal(entry)
		if e != nil {
			return e
		}
		if msg.kind == "user_message" {
			if _, e = tx.Exec("INSERT INTO prompt_turns VALUES(?,?,?)", id, msg.id, msg.turn); e != nil {
				return e
			}
			if _, e = tx.Exec("INSERT INTO agent_messages VALUES(?,?,?,?,'')", id, msg.id, "", msg.text); e != nil {
				return e
			}
		}
		if _, e = tx.Exec("INSERT INTO agent_events VALUES(?,?,?)", id, seq, string(b)); e != nil {
			return e
		}
		if e = projectEvent(tx, id, seq, entry); e != nil {
			return e
		}
	}
	return nil
}
func (a *access) imported(provider, thread string) bool {
	var n int
	return a.db.QueryRow(`SELECT count(*) FROM agents WHERE json_extract(snapshot,'$.provider')=? AND json_extract(snapshot,'$.persistence.sessionId')=?`, provider, thread).Scan(&n) != nil || n != 0
}
func (a *access) providerHistory(p *peer, r agentRead, raw []byte) {
	var req struct {
		Provider, ProviderID, SessionID, ProviderHandleID, Cwd, WorkspaceID, Since string
		Providers                                                                  []string
		NewWorkspace                                                               bool
	}
	json.Unmarshal(raw, &req)
	importing := r.Type == "import_agent_request"
	permission := "workspace.read"
	if importing {
		permission = "workspace.write"
	}
	reply := func(kind string, out result) {
		if a.peers[p] && a.caller(p).can(permission) {
			out["requestId"] = r.RequestID
			p.emit(kind, out)
		}
	}
	fail := func(reason string) {
		if importing {
			reply("status", result{"status": "agent_create_failed", "error": reason})
			return
		}
		reply("fetch_recent_provider_sessions_response", result{"entries": []result{}, "providerErrors": []result{{"provider": "codex", "message": reason}}})
	}
	// Only an existing authorized workspace can identify an import root. Never
	// launch a provider in a caller-supplied, unregistered working directory.
	var workspace string
	if req.NewWorkspace || a.db.QueryRow("SELECT id FROM workspaces WHERE cwd=? AND archived IS NULL AND (?='' OR id=?) ORDER BY seq DESC LIMIT 1", req.Cwd, req.WorkspaceID, req.WorkspaceID).Scan(&workspace) != nil {
		fail("Select an active workspace for provider history")
		return
	}
	provider, thread := req.ProviderID, req.ProviderHandleID
	if provider == "" {
		provider = req.Provider
	}
	if thread == "" {
		thread = req.SessionID
	}
	if !importing {
		provider = "codex"
		if len(req.Providers) > 0 && !slices.Contains(req.Providers, provider) {
			provider = req.Providers[0]
		}
	} else if !agentUUID.MatchString(thread) || a.imported(provider, thread) {
		fail("Invalid or already imported thread")
		return
	}
	dir, e := a.codexDir(provider)
	if e != nil {
		fail(e.Error())
		return
	}
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		c, err := startCodex(a.sessions.ctx, dir, req.Cwd, true)
		var items []historyItem
		var list result
		if err == nil {
			if importing {
				items, err = c.history(thread, req.Cwd)
			} else {
				limit := r.Limit
				if limit <= 0 || limit > 200 {
					limit = 200
				}
				list, err = c.request("thread/list", result{"cwd": req.Cwd, "limit": limit, "archived": false}, nil)
			}
			c.close()
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.peers[p] || !a.caller(p).can(permission) {
			return
		}
		if err != nil {
			fail(err.Error())
			return
		}
		if !importing {
			entries := []result{}
			filtered := 0
			for _, entry := range array(list["data"]) {
				t := object(entry)
				id := str(t["id"])
				if t["cwd"] != req.Cwd || !agentUUID.MatchString(id) {
					continue
				}
				if a.imported(provider, id) {
					filtered++
					continue
				}
				text := str(t["preview"])
				if !strings.Contains(normalizeSearch(text), normalizeSearch(r.Query)) {
					continue
				}
				stamp, _ := t["updatedAt"].(float64)
				at := time.Unix(int64(stamp), 0).UTC().Format(time.RFC3339Nano)
				if req.Since != "" && at < req.Since {
					continue
				}
				entries = append(entries, result{"providerId": provider, "providerLabel": "Codex", "providerHandleId": id, "cwd": req.Cwd, "title": nullable(text), "firstPromptPreview": nullable(text), "lastPromptPreview": nil, "lastActivityAt": at})
			}
			reply("fetch_recent_provider_sessions_response", result{"entries": entries, "filteredAlreadyImportedCount": filtered})
			return
		}
		if a.imported(provider, thread) || len(items) == 0 {
			fail("Empty or already imported thread")
			return
		}
		in := agentInput{AgentID: newAgentID(), Labels: map[string]string{}}
		in.Config.Provider = provider
		in.Config.ModeID = "read-only"
		in.InitialPrompt = items[0].text
		s := agentSnapshot(&in, result{"id": workspace, "workspaceDirectory": req.Cwd})
		s["persistence"] = result{"provider": provider, "sessionId": thread}
		if e := a.persistAgent(s, nil, true, 0, items...); e != nil {
			fail(e.Error())
			return
		}
		reply("status", result{"status": "agent_resumed", "agent": s, "agentId": s["id"], "timelineSize": len(items)})
	}()
}
