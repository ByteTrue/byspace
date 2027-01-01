package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Distinguish an absent built-in CLI from configured tools or failed history reads.
type missingProviderCLI string

func (e missingProviderCLI) Error() string { return string(e) + " CLI not found" }

func emptyDefaultListing(err error, configured, importing bool) bool {
	var missing missingProviderCLI
	return !configured && !importing && errors.As(err, &missing)
}

// Registration and all imported messages commit together. Reading an existing
// timeline never replaces it with an unrelated provider snapshot.
func (h *historyImport) writeRows(tx *sql.Tx, s result) error {
	id := str(s["id"])
	var offset int
	if err := tx.QueryRow("SELECT coalesce(max(seq),0) FROM timeline_sequence WHERE agent=?", id).Scan(&offset); err != nil {
		return err
	}
	for i, msg := range h.items {
		if msg.id == "" || msg.turn == "" {
			return errors.New("Provider history lacks message identity")
		}
		seq := offset + i + 1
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
		if offset > 0 {
			h.entries = append(h.entries, entry)
		}
	}
	return nil
}
func (a *access) imported(provider, thread string) bool {
	rows, err := a.db.Query(`SELECT DISTINCT json_extract(snapshot,'$.provider') FROM agents WHERE json_extract(snapshot,'$.persistence.sessionId')=?`, thread)
	if err != nil {
		return true
	}
	defer rows.Close()
	store := a.codexStore(provider)
	for rows.Next() {
		var owner string
		if rows.Scan(&owner) != nil || owner == provider || store != "" && store == a.codexStore(owner) {
			return true
		}
	}
	return rows.Err() != nil
}

// Snapshot only existing workspace directory keys. No filesystem discovery.
// Refresh this set after a scan so a workspace archived meanwhile stays hidden.
func (a *access) activeHistoryDirs(cwd string) (map[string]bool, error) {
	rows, err := a.db.Query("SELECT DISTINCT cwd FROM workspaces WHERE archived IS NULL AND cwd<>'' AND (?='' OR cwd=?) LIMIT 8193", cwd, cwd)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	dirs := map[string]bool{}
	for rows.Next() {
		var cwd string
		if err := rows.Scan(&cwd); err != nil {
			return nil, err
		}
		if len(dirs) >= 8192 {
			return nil, errors.New("Too many active workspaces")
		}
		dirs[cwd] = true
	}
	return dirs, rows.Err()
}

type historySource struct {
	provider, tool, home string
	config               result
	launch               launchProvider
}

func (h historySource) read(ctx context.Context, cwd, thread string, scope map[string]bool, importing bool) (result, []historyItem, string, error) {
	if hasLocalTranscripts(h.tool) {
		root, err := configuredTranscriptRoot(h.tool, h.config, profileHome(h.home, h.provider, h.config))
		if err != nil {
			return nil, nil, "", err
		}
		return localToolHistory(ctx, root, h.tool, cwd, thread, scope)
	}
	// Global metadata requests must not pick an arbitrary project to launch in.
	dir := cwd
	if scope != nil {
		dir = h.home
	}
	c, err := h.launch(ctx, dir, nil)
	if err != nil {
		return nil, nil, "", err
	}
	defer c.close()
	var items []historyItem
	var list result
	switch {
	case c.openCode != nil:
		list, items, err = c.openCode.history(thread, scope != nil)
	case h.tool != "":
		list, items, err = c.toolHistory(cwd, thread)
	case thread == "":
		list, err = c.recentThreads(cwd)
	default:
		items, err = c.history(thread, cwd)
		if importing && err == nil && len(items) > 0 {
			var reply result
			reply, err = c.openThread(result{"cwd": cwd, "currentModeId": "read-only", "persistence": result{"sessionId": thread}}, nil)
			if err == nil {
				list = result{"config": result{"title": str(object(reply["thread"])["name"]), "model": str(reply["model"]), "thinking": str(reply["reasoningEffort"])}}
			}
		}
	}
	return list, items, "", err
}

func (a *access) providerHistory(p *peer, r agentRead, raw []byte) {
	var req struct {
		Provider, ProviderID, SessionID, ProviderHandleID, Cwd, WorkspaceID, Since string
		Providers                                                                  []string
		NewWorkspace                                                               bool
	}
	json.Unmarshal(raw, &req)
	req.Cwd = filepath.FromSlash(req.Cwd)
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
	provider := "codex"
	fail := func(reason string) {
		if importing {
			reply("status", result{"status": "agent_create_failed", "error": reason})
			return
		}
		reply("fetch_recent_provider_sessions_response", result{"entries": []result{}, "providerErrors": []result{{"provider": provider, "message": reason}}})
	}
	provider, thread := req.ProviderID, req.ProviderHandleID
	if provider == "" {
		provider = req.Provider
	}
	if thread == "" {
		thread = req.SessionID
	}
	if !importing && thread != "" {
		fail("Unexpected session handle in listing")
		return
	}
	if !importing {
		provider = "codex"
		if len(req.Providers) > 0 && !slices.Contains(req.Providers, provider) {
			provider = req.Providers[0]
		}
	}
	tool, cfg, custom := a.resolveTool(provider)
	_, configured := a.sessions.instances[provider]
	reportListingError := func(err error) {
		if emptyDefaultListing(err, configured, importing) {
			reply("fetch_recent_provider_sessions_response", result{"entries": []result{}, "filteredAlreadyImportedCount": 0})
			return
		}
		fail(err.Error())
	}
	// Limit cross-workspace listings to the local owner on desktop or direct loopback.
	// Imports always require the original exact workspace and launch checks.
	localPeer := p.localConnection()
	localList := !importing && localPeer && p.account == a.data.Accounts[0].ID && a.caller(p).can("workspace.write") && !req.NewWorkspace && thread == ""
	all := localList && req.Cwd == "" && req.WorkspaceID == "" && len(req.Providers) == 1
	localHistory := custom && hasLocalTranscripts(tool.id)
	staticList := localList && localHistory
	var workspace string
	var scope map[string]bool
	if all {
		var err error
		scope, err = a.activeHistoryDirs("")
		if err != nil || len(scope) == 0 {
			fail("Select an active workspace for provider history")
			return
		}
	} else if (req.NewWorkspace && (!importing || req.WorkspaceID != "")) || a.db.QueryRow("SELECT id FROM workspaces WHERE cwd=? AND archived IS NULL AND (?='' OR id=?) ORDER BY seq DESC LIMIT 1", req.Cwd, req.WorkspaceID, req.WorkspaceID).Scan(&workspace) != nil {
		fail("Select an active workspace for provider history")
		return
	}
	if importing && ((!custom && !agentUUID.MatchString(thread)) || thread == "" || len(thread) > 1024 || a.imported(provider, thread)) {
		fail("Invalid or already imported thread")
		return
	}
	label := "Codex"
	var launch launchProvider
	if custom {
		if p.account != a.data.Accounts[0].ID || !a.caller(p).can("workspace.write") || cfg["command"] != nil || len(object(cfg["env"])) > 0 {
			fail("Provider history requires an authorized built-in tool")
			return
		}
		label = tool.label
		var e error
		launch, e = a.providerLaunch(provider)
		if e != nil && !(staticList && emptyDefaultListing(e, configured, importing)) {
			reportListingError(e)
			return
		}
	} else {
		if configuredLabel := str(object(a.sessions.instances[provider])["label"]); configuredLabel != "" {
			label = configuredLabel
		} else if provider != "codex" {
			label = provider
		}
		dir, err := a.codexDir(provider)
		if err != nil {
			fail(err.Error())
			return
		}
		launch = func(ctx context.Context, cwd string, _ result) (*codexProcess, error) {
			return startCodex(ctx, dir, cwd, true)
		}
	}
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		ctx, cancel := context.WithTimeout(a.sessions.ctx, 30*time.Second)
		defer cancel()
		source := historySource{provider: provider, tool: tool.id, home: a.home, config: cfg, launch: launch}
		list, items, nativeHandle, err := source.read(ctx, req.Cwd, thread, scope, importing)
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.peers[p] || !a.caller(p).can(permission) || custom && !a.caller(p).can("workspace.write") {
			return
		}
		if err != nil {
			reportListingError(err)
			return
		}
		if !importing {
			var active map[string]bool
			if all || staticList {
				active, err = a.activeHistoryDirs(req.Cwd)
				if err != nil {
					fail("Cannot verify active workspaces")
					return
				}
			}
			entries := []result{}
			filtered := 0
			query := normalizeSearch(r.Query)
			for _, entry := range array(list["data"]) {
				t := object(entry)
				id := str(t["id"])
				cwd := filepath.FromSlash(str(t["cwd"]))
				if (scope == nil && cwd != req.Cwd) || (scope != nil && !scope[cwd]) || (active != nil && !active[cwd]) {
					continue
				}
				if id == "" || !custom && !agentUUID.MatchString(id) {
					continue
				}
				if a.imported(provider, id) {
					filtered++
					continue
				}
				text, last := str(t["preview"]), ""
				if staticList && tool.id == "pi" {
					text, last = str(t["firstPreview"]), str(t["lastPreview"])
				}
				title := str(t["title"])
				if title == "" {
					title = text
				}
				matches := func(s string) bool { return strings.Contains(normalizeSearch(s), query) }
				if !matches(title) && !matches(text) && !(staticList && (matches(last) || matches(filepath.Base(cwd)))) {
					continue
				}
				stamp, _ := t["updatedAt"].(float64)
				at := time.Unix(int64(stamp), 0).UTC().Format(time.RFC3339Nano)
				if req.Since != "" && at < req.Since {
					continue
				}
				entries = append(entries, result{"providerId": provider, "providerLabel": label, "providerHandleId": id, "cwd": cwd, "title": nullable(title), "firstPromptPreview": nullable(text), "lastPromptPreview": nullable(last), "lastActivityAt": at})
			}
			if r.Limit > 0 && len(entries) > r.Limit {
				entries = entries[:r.Limit]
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
		config := object(list["config"])
		in.Config.Title = str(config["title"])
		in.Config.Model = str(config["model"])
		in.Config.ThinkingOptionID = str(config["thinking"])
		s := agentSnapshot(&in, result{"id": workspace, "workspaceDirectory": req.Cwd})
		if !a.activeWorkspace(s) {
			fail("Workspace archived")
			return
		}
		if custom {
			s["currentModeId"], s["availableModes"] = nullable(str(config["mode"])), []result{}
			s["capabilities"] = result{"supportsStreaming": true, "supportsSessionPersistence": true, "supportsDynamicModes": true, "supportsMcpServers": false, "supportsReasoningStream": true, "supportsToolInvocations": true}
		}
		s["persistence"] = result{"provider": provider, "sessionId": thread}
		if nativeHandle != "" {
			object(s["persistence"])["nativeHandle"] = nativeHandle
		}
		if e := a.saveAgentState(s, nil, true, 0, true, &historyImport{items: items, newWorkspace: req.NewWorkspace}); e != nil {
			fail(e.Error())
			return
		}
		reply("status", result{"status": "agent_resumed", "agent": s, "agentId": s["id"], "timelineSize": len(items)})
	}()
}
