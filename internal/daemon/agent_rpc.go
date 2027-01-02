package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

func (a *access) agentList(r agentRead) (result, error) {
	var gen string
	var head int
	if e := a.db.QueryRow("SELECT generation,(SELECT coalesce(max(seq),0) FROM agent_directory) FROM directory_state").Scan(&gen, &head); e != nil {
		return nil, e
	}
	mode, after := "snapshot", 0
	if r.Sync != nil && r.Sync.Generation == gen && r.Sync.AfterSeq >= 0 && r.Sync.AfterSeq <= head {
		mode, after = "changes", r.Sync.AfterSeq
	}
	rows, e := a.db.Query("SELECT a.seq,a.snapshot,w.descriptor FROM agents a JOIN workspaces w ON a.workspace=w.id WHERE w.archived IS NULL AND a.seq>? AND (?='' OR a.workspace=?) AND (?='' OR w.cwd=?) ORDER BY a.seq DESC", after, r.Filter.WorkspaceID, r.Filter.WorkspaceID, r.Filter.Cwd, r.Filter.Cwd)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	// Snapshot reads use sorted cursors. Never cap a sync delta at the snapshot
	// page size, since doing so would acknowledge unseen changes.
	snapshot := r.Type == "fetch_agents_request" && r.Sync == nil
	var matchesHistoryName func(...string) bool
	if r.Type == "fetch_agent_history_request" {
		matchesHistoryName = prepareHistoryNameQuery(r.Search)
	}
	entries := []result{}
	removals := []result{}
	for rows.Next() {
		var raw, workspace []byte
		var seq int
		if e = rows.Scan(&seq, &raw, &workspace); e != nil {
			return nil, e
		}
		var agent, w result
		if json.Unmarshal(raw, &agent) != nil || json.Unmarshal(workspace, &w) != nil {
			return nil, errors.New("Invalid directory row")
		}
		if (agent["background"] == true || w["background"] == true) && !r.Filter.IncludeBackground {
			continue
		}
		if agent["archivedAt"] != nil && !r.Filter.IncludeArchived && !r.Filter.ArchivedOnly {
			if mode == "changes" {
				removals = append(removals, result{"id": agent["id"], "seq": seq})
			}
			continue
		}
		if r.Filter.ArchivedOnly && agent["archivedAt"] == nil || r.Filter.ExcludeSubagents && object(agent["labels"])[parentAgentLabel] != nil {
			continue
		}
		if snapshot {
			f := r.Filter
			if agent["internal"] == true || len(f.Statuses) > 0 && !slices.Contains(f.Statuses, str(agent["status"])) ||
				f.RequiresAttention != nil && (agent["requiresAttention"] == true) != *f.RequiresAttention {
				continue
			}
		}
		fields := []string{str(agent["title"])}
		if r.Filter.WorkspaceID == "" {
			fields = append(fields, str(w["name"]), str(w["branch"]), str(w["projectDisplayName"]))
		}
		text := normalizeSearch(strings.Join(fields, " "))
		if !strings.Contains(text, normalizeSearch(r.Filter.Query)) {
			continue
		}
		if matchesHistoryName != nil {
			if agent["internal"] == true || !matchesHistoryName(fields...) {
				continue
			}
		} else if !strings.Contains(text, normalizeSearch(r.Search)) {
			continue
		}
		entries = append(entries, result{"agent": agent, "project": nil, "syncSeq": seq})
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if snapshot {
		for _, k := range r.Sort {
			if !slices.Contains([]string{"created_at", "updated_at", "archived_at", "title", "status_priority"}, k.Key) {
				return nil, errors.New("invalid_sort: Invalid directory sort")
			}
		}
		return passiveHistoryPage(r, entries)
	}
	if r.Type == "fetch_agent_history_request" {
		// The passive history UI uses time order. Leave live status ranking alone.
		supported := true
		for _, s := range r.Sort {
			if !slices.Contains([]string{"created_at", "updated_at", "archived_at", "title"}, s.Key) {
				supported = false
				break
			}
		}
		if supported {
			return passiveHistoryPage(r, entries)
		}
	}
	if len(r.Sort) > 0 {
		slices.SortStableFunc(entries, func(l, h result) int {
			for _, k := range r.Sort {
				key := map[string]string{"created_at": "createdAt", "updated_at": "updatedAt", "title": "title", "archived_at": "archivedAt", "status_priority": "status"}[k.Key]
				cmp := strings.Compare(str(object(l["agent"])[key]), str(object(h["agent"])[key]))
				if cmp != 0 {
					if k.Direction == "desc" {
						return -cmp
					}
					return cmp
				}
			}
			return 0
		})
	}
	total := len(entries)
	var next any
	if r.Page.Limit > 0 {
		start, _ := strconv.Atoi(r.Page.Cursor)
		start = min(max(0, start), total)
		end := start + min(total-start, min(200, r.Page.Limit))
		if end < total {
			next = strconv.Itoa(end)
		}
		entries = entries[start:end]
	}
	out := result{"entries": entries, "pageInfo": result{"nextCursor": next, "prevCursor": nil, "hasMore": next != nil, "totalCount": total}}
	if r.Sync != nil {
		if mode == "changes" {
			deleted, err := a.db.Query("SELECT id,seq FROM removed_agents WHERE seq>?", after)
			if err != nil {
				return nil, err
			}
			defer deleted.Close()
			for deleted.Next() {
				var id string
				var seq int
				if err = deleted.Scan(&id, &seq); err != nil {
					return nil, err
				}
				removals = append(removals, result{"id": id, "seq": seq})
			}
			if err = deleted.Err(); err != nil {
				return nil, err
			}
		}
		out["sync"] = result{"generation": gen, "headSeq": head, "mode": mode, "removals": removals}
	}
	return out, rows.Err()
}
func (a *access) agentFrame(p *peer, raw []byte) bool {
	if a.clearAgentAttention(p, raw) || a.workspaceAttention(p, raw) {
		return true
	}
	var r agentRead
	if json.Unmarshal(raw, &r) != nil {
		return false
	}
	r.legacyRewind = !p.rewindOps
	if r.Type == "fetch_agents_request" && r.IncludeBackground {
		r.Filter.IncludeBackground = true
	}
	permission := "workspace.read"
	switch r.Type {
	case "agent.background_work.list.request", "fetch_recent_provider_sessions_request", "wait_for_finish_request", "fetch_agent_history_request", "agent.timeline.search.request", "agent.timeline.list_prompts.request", "agent.fork_context.request", "agent.queue.sync.request", "fetch_agent_request", "fetch_agents_request", "fetch_agent_timeline_request", "agent.timeline.set_subscription.request":
	case "close_items_request", "agent.background_work.stop.request", "import_agent_request", "refresh_agent_request", "agent.rewind.request", "agent.detach.request", "agent.config.apply.request", "set_agent_mode_request", "set_agent_model_request", "set_agent_thinking_request", "agent.provider.switch.request", "update_agent_request", "archive_agent_request", "delete_agent_request", "agent.unarchive.request", "agent.queue.promote.request", "cancel_agent_request", "agent.queue.withdraw.request", "agent_permission_response", "send_agent_message_request":
		permission = "workspace.write"
	default:
		return false
	}
	fail := func(code string) {
		p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": code, "error": code})
	}
	if !a.caller(p).can(permission) {
		fail("permission_denied")
		return true
	}
	var out result
	var err error
	switch r.Type {
	case "close_items_request":
		a.closeItems(p, r)
		return true
	case "agent.background_work.list.request", "agent.background_work.stop.request":
		a.backgroundRPC(p, r)
		return true
	case "agent.queue.sync.request", "agent.queue.withdraw.request":
		out, err = a.queueRPC(p, r)
	case "import_agent_request", "fetch_recent_provider_sessions_request":
		a.providerHistory(p, r, raw)
		return true
	case "refresh_agent_request":
		a.refreshAgent(p, r)
		return true
	case "agent.rewind.request":
		a.rewind(p, r)
		return true
	case "wait_for_finish_request":
		a.waitForAgent(p, r)
		return true
	case "fetch_agent_request":
		var s result
		s, err = a.loadAgent(r.AgentID)
		out = result{"agent": s, "project": nil, "error": nil}
		if errors.Is(err, sql.ErrNoRows) {
			out["error"] = "Agent not found"
			err = nil
		}
	case "agent.detach.request", "agent.config.apply.request", "set_agent_mode_request", "set_agent_model_request", "set_agent_thinking_request", "agent.provider.switch.request", "update_agent_request", "archive_agent_request", "delete_agent_request", "agent.unarchive.request":
		a.agentAction(p, r, raw, nil)
		switch r.Type {
		case "archive_agent_request", "delete_agent_request", "agent.unarchive.request", "update_agent_request":
			a.refreshArchiveViews()
		}
		return true
	case "fetch_agent_history_request", "fetch_agents_request":
		if r.Type == "fetch_agent_history_request" {
			// Only the passive list defaults to including archived records. Keep
			// explicit false (and malformed/null values) restrictive.
			var params struct {
				Filter struct{ IncludeArchived json.RawMessage }
			}
			if json.Unmarshal(raw, &params) == nil && len(params.Filter.IncludeArchived) == 0 {
				r.Filter.IncludeArchived = true
			}
		}
		out, err = a.agentList(r)
		if errors.Is(err, errDirectoryCursor) {
			fail("invalid_cursor")
			return true
		}
		if err != nil && r.Type == "fetch_agent_history_request" {
			fail("fetch_agent_history_failed")
			return true
		}
		if err == nil && len(r.Subscribe) > 0 {
			topic := "agents"
			if r.Filter.IncludeBackground {
				topic = "agents.all"
			}
			p.subscribe(out, topic)
		}
	case "agent.timeline.search.request", "agent.timeline.list_prompts.request", "agent.fork_context.request":
		out, err = a.timelineIndex(r)
	case "fetch_agent_timeline_request":
		r.legacy = !p.boundedTimeline
		out, err = a.timeline(r)
	case "agent.timeline.set_subscription.request":
		for _, id := range r.AgentIDs {
			if !agentUUID.MatchString(id) {
				fail("invalid_agent_id")
				return true
			}
		}
		out = result{"agentIds": r.AgentIDs}
		p.subscribe(out, "timeline/"+strings.Join(r.AgentIDs, "/")+"/")
		a.freshness(r, out)
	case "agent_permission_response":
		var v struct{ Response result }
		run := a.sessions.running[r.AgentID]
		if json.Unmarshal(raw, &v) != nil || run == nil || run.pending[r.RequestID].Method == "item/tool/call" && (p.account != run.owner.ID || !a.caller(p).can("daemon.read") || !a.caller(p).can("workspace.read")) || !run.answer(p, r.RequestID, v.Response) {
			fail("invalid_permission_response")
		} else if !p.wants("agent_permission_resolved") {
			p.emit("agent_permission_resolved", result{"agentId": r.AgentID, "requestId": r.RequestID, "resolution": v.Response})
		}
		return true
	case "agent.queue.promote.request":
		a.promote(p, r)
		return true
	case "cancel_agent_request":
		a.cancelAgent(p, r)
		return true
	case "send_agent_message_request":
		a.sendAgent(p, r, raw)
		return true
	}
	if err != nil {
		fail("agent_error")
		return true
	}
	out["requestId"] = r.RequestID
	p.emit(strings.TrimSuffix(r.Type, "request")+"response", out)
	return true
}
func (a *access) sendAgent(p *peer, r agentRead, raw []byte) {
	var m prompt
	queued := false
	disposition := "turn_started"
	reply := func(reason string) {
		out := result{"agentId": r.AgentID, "requestId": r.RequestID, "accepted": reason == "", "error": nullable(reason)}
		if reason == "" {
			if queued {
				out["deliveryStatus"] = "queued"
			} else {
				out["disposition"] = disposition
			}
			out["messageId"] = m.MessageID
		}
		if a.peers[p] && a.caller(p).can("workspace.write") {
			p.emit("send_agent_message_response", out)
		}
	}
	if json.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.Text) == "" && len(m.Images)+len(m.Attachments) == 0 || m.SourceAgentID != "" || m.ProviderSwitch != nil && (m.ActiveTurnBehavior != "queue" || !instanceName.MatchString(str(m.ProviderSwitch["provider"]))) {
		reply("Unsupported message")
		return
	}
	if m.MessageID == "" {
		m.MessageID = newAgentID()
	}
	var err error
	m.Receipt = messageContent(m.Text, m.Attachments, m.Images)
	m.Device = p.fileDevice()
	queued, err = a.queuedReceipt(r.AgentID, p.account, m)
	if err != nil {
		reply(err.Error())
		return
	}
	if queued {
		reply("")
		return
	}
	var who, text string
	var outcome sql.NullString
	e := a.db.QueryRow("SELECT owner,content,outcome FROM agent_messages WHERE agent=? AND message=?", r.AgentID, m.MessageID).Scan(&who, &text, &outcome)
	if e == nil {
		if who != p.account || text != m.Receipt {
			reply("message_id_conflict")
		} else if outcome.Valid {
			if outcome.String == ":steered" || outcome.String == ":out_of_band" {
				disposition = strings.TrimPrefix(outcome.String, ":")
				reply("")
			} else {
				reply(outcome.String)
			}
		} else if active := a.sessions.running[r.AgentID]; active != nil && active.messageID == m.MessageID {
			active.replies = append(active.replies, reply)
		} else {
			reply("Message outcome unknown")
		}
		return
	}
	if !errors.Is(e, sql.ErrNoRows) {
		reply("Message store unavailable")
		return
	}
	s, e := a.loadAgent(r.AgentID)
	if e != nil {
		reply("Agent not found")
		return
	}
	if m.SessionMode != "" && s["currentModeId"] != m.SessionMode {
		reply("Mode change not applied")
		return
	}
	if a.rewindPending(r.AgentID) {
		reply("Rewind outcome unknown")
		return
	}
	if s["archivedAt"] != nil || !a.activeWorkspace(s) {
		reply("Agent archived")
		return
	}
	q, e := a.queueFor(r.AgentID)
	if e != nil {
		reply("Queue unavailable")
		return
	}
	var valid bool
	m.Attachments, valid = a.prepareAttachments(p, str(s["workspaceId"]), m.Attachments, m.Images)
	if !valid {
		reply("Invalid attachment")
		return
	}
	m.Images = nil
	switch m.ActiveTurnBehavior {
	case "queue":
		if a.sessions.running[r.AgentID] != nil || len(q.Items) > 0 {
			if e = a.changeQueue(q, false, queuedPrompt{prompt: m, Owner: p.account}, "queued"); e != nil {
				reply(e.Error())
				return
			}
			queued = true
			reply("")
			a.drain(r.AgentID)
			return
		}
	case "steer":
		if active := a.sessions.running[r.AgentID]; active != nil {
			if active.liveCommand(m) {
				disposition = "out_of_band"
			} else if !active.replaceNativeSteer(m) {
				disposition = "steered"
			}
		}
	case "", "interrupt":
		if active := a.sessions.running[r.AgentID]; active != nil && active.liveCommand(m) {
			disposition = "out_of_band"
		}
	default:
		reply("Unsupported turn behavior")
		return
	}
	if q.Held && a.hold(r.AgentID, false) != nil {
		reply("Queue unavailable")
		return
	}
	a.dispatchPrompt(r.AgentID, p.account, m, reply)
}

func (a *access) clearAgentAttention(p *peer, raw []byte) bool {
	var v struct {
		Type, RequestID string
		AgentID         json.RawMessage
	}
	if json.Unmarshal(raw, &v) != nil || v.Type != "clear_agent_attention" {
		return false
	}
	fail := func(code string) {
		p.emit("rpc_error", result{"requestId": v.RequestID, "requestType": v.Type, "code": code, "error": code})
	}
	if !a.caller(p).can("workspace.write") {
		fail("permission_denied")
		return true
	}
	var ids []string
	var id string
	if json.Unmarshal(v.AgentID, &id) == nil {
		ids = []string{id}
	} else if json.Unmarshal(v.AgentID, &ids) != nil {
		fail("invalid_request")
		return true
	}
	agents := make([]result, 0, len(ids))
	for _, id := range ids {
		s, err := a.loadAgent(id)
		if err != nil {
			fail("agent_not_found")
			return true
		}
		agents = append(agents, s)
	}
	for _, s := range agents {
		if s["requiresAttention"] != true {
			continue
		}
		s["requiresAttention"], s["attentionReason"], s["attentionTimestamp"] = false, nil, nil
		if err := a.commitAgent(s, nil, false); err != nil {
			fail("agent_error")
			return true
		}
		if run := a.sessions.running[str(s["id"])]; run != nil {
			run.agent["requiresAttention"], run.agent["attentionReason"], run.agent["attentionTimestamp"] = false, nil, nil
		}
	}
	if v.RequestID != "" {
		p.emit("clear_agent_attention_response", result{"requestId": v.RequestID, "agentId": v.AgentID, "agents": agents})
	}
	return true
}
