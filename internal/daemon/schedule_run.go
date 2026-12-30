package daemon

import (
	"errors"
	"path/filepath"
	"time"
)

func (s scheduleRecord) authorized(a *access) bool {
	c := a.data.account(s.Owner)
	if c == nil || !s.allowed(*c) {
		return false
	}
	if s.Source != "" {
		agent, e := a.loadAgent(s.Source)
		origin := agentRun{a: a, agent: agent, owner: *c}
		name := "create_schedule"
		if s.agent() != "" {
			name = "create_heartbeat"
		}
		if e != nil || !origin.permitsTool(name) || !s.inToolScope(&origin, s.agent() != "") {
			return false
		}
	}
	if s.Device != "" {
		for _, d := range a.data.Credentials {
			if d.ID == s.Device && d.AccountID == s.Owner {
				return d.RevokedAt == nil
			}
		}
		return false
	}
	return s.Private || a.password != "" && s.PasswordRevision == digest(a.password)
}
func (s scheduleRecord) running() result {
	if n := len(s.Runs); n > 0 && s.Runs[n-1]["status"] == "running" {
		return s.Runs[n-1]
	}
	return nil
}
func (s scheduleRecord) expired(now time.Time) bool {
	limit, _ := s.Summary["maxRuns"].(float64)
	expiry, e := time.Parse(time.RFC3339, str(s.Summary["expiresAt"]))
	return limit > 0 && len(s.Runs) >= int(limit) || e == nil && !expiry.After(now)
}
func (s scheduleRecord) complete(now time.Time) {
	m := s.Summary
	m["updatedAt"], m["status"], m["nextRunAt"], m["pausedAt"] = slot(now), "completed", nil, nil
}

// Each slot is recorded before any side effect. An interrupted slot must
// never be replayed as either another workspace or a startup resume prompt.
func (a *access) startSchedules() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.heartbeatEpoch, a.heartbeatSeq = newAgentID(), 1
	a.revokeSchedules()
	records, e := a.schedules("")
	if e != nil {
		return e
	}
	for _, s := range records {
		if run := s.running(); run != nil {
			if e = a.finishSchedule(s, run, "Interrupted by daemon restart", nil); e != nil {
				return e
			}
			continue
		}
		a.trackSchedule(s)
	}
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-a.sessions.ctx.Done():
				return
			case <-ticker.C:
				a.mu.Lock()
				a.tickSchedules(time.Now())
				a.mu.Unlock()
			}
		}
	}()
	return nil
}
func (a *access) trackSchedule(s scheduleRecord) {
	delete(a.scheduleDue, s.id())
	if s.Summary["status"] != "active" || s.running() != nil {
		return
	}
	if a.scheduleDue == nil {
		a.scheduleDue = map[string]time.Time{}
	}
	t, _ := time.Parse(time.RFC3339, str(s.Summary["nextRunAt"]))
	if end, e := time.Parse(time.RFC3339, str(s.Summary["expiresAt"])); e == nil && end.Before(t) {
		t = end
	}
	a.scheduleDue[s.id()] = t
}
func (a *access) tickSchedules(now time.Time) {
	for id, t := range a.scheduleDue {
		if now.Before(t) {
			continue
		}
		records, e := a.schedules(id)
		if e != nil || len(records) == 0 {
			continue
		}
		s := records[0]
		if !s.authorized(a) || s.expired(now) {
			s.complete(now)
			a.saveSchedule(s, false)
			continue
		}
		a.dispatchSchedule(s, now, nil)
	}
}

type scheduleReply func(scheduleRecord, error)

func (a *access) dispatchSchedule(s scheduleRecord, now time.Time, reply scheduleReply) error {
	m := s.Summary
	if !s.authorized(a) {
		return denied
	}
	if m["status"] == "completed" || s.expired(now) {
		return errors.New("Schedule is already completed")
	}
	if s.running() != nil {
		return errors.New("Schedule is already running")
	}
	at := slot(now)
	scheduled := m["nextRunAt"]
	s.Manual = reply != nil
	if s.Manual {
		scheduled = at
	} else {
		next, e := s.next(now)
		if e != nil {
			return e
		}
		m["nextRunAt"] = next
		if limit, _ := m["maxRuns"].(float64); limit > 0 && int(limit) == len(s.Runs)+1 {
			m["nextRunAt"] = nil
		}
	}
	run := result{"id": newAgentID(), "agentId": nil, "workspaceId": nil, "startedAt": at, "scheduledFor": scheduled, "endedAt": nil, "output": nil, "error": nil, "status": "running"}
	s.Runs = append(s.Runs, run)
	m["updatedAt"] = at
	if e := a.saveSchedule(s, false); e != nil {
		return e
	}
	done := func(reason string) {
		e := a.finishSchedule(s, run, reason, reply)
		if e != nil && reply != nil {
			reply(s, e)
		}
	}
	if e := a.startScheduledAgent(s, run, done); e != nil {
		done(e.Error())
	}
	return nil
}

func (a *access) startScheduledAgent(s scheduleRecord, run result, done func(string)) error {
	if s.agent() != "" {
		return a.startHeartbeat(s, run, done)
	}
	in, e := s.input()
	if e != nil {
		return e
	}
	cfg := s.config()
	cwd := str(cfg["cwd"])
	path, e := filepath.EvalSymlinks(cwd)
	if e != nil || cwd != path || !isDir(path) {
		return errors.New("Schedule directory unavailable")
	}
	if mode := in.Config.ModeID; a.codexInstance(in.Config.Provider) && mode != "" && mode != "auto" && mode != "read-only" {
		return errors.New("Unsupported Codex approval mode")
	}
	source := workspaceSource{Kind: "directory", Path: cwd}
	if cfg["isolation"] == "worktree" {
		source = workspaceSource{Kind: "worktree", Cwd: cwd}
	}
	wid := opaque("wks")
	run["workspaceId"] = wid
	if e = a.saveSchedule(s, false); e != nil {
		return e
	}
	out, e := a.directory(nil, directoryRequest{Type: "workspace.create.request", Source: source, WorkspaceID: wid})
	if e != nil {
		return e
	}
	ws := object(out["workspace"])
	if ws == nil {
		return errors.New("Schedule workspace unavailable")
	}
	in.Labels["paseo.schedule-id"], in.Labels["paseo.schedule-run"] = s.id(), str(run["id"])
	r := &agentRun{a: a, owner: *a.data.account(s.Owner), agent: agentSnapshot(in, ws), systemPrompt: in.Config.SystemPrompt, text: in.InitialPrompt, messageID: str(run["id"])}
	r.registered = func() error {
		current, e := a.schedules(s.id())
		if e != nil || len(current) != 1 || current[0].running()["id"] != run["id"] {
			return errors.New("Schedule changed before registration")
		}
		run["agentId"] = in.AgentID
		current[0].running()["agentId"] = in.AgentID
		return a.saveSchedule(current[0], false)
	}
	a.launchScheduled(s, r, true, done)
	return nil
}
func (a *access) launchScheduled(s scheduleRecord, r *agentRun, register bool, done func(string)) {
	r.scheduled = true
	r.authorized = func() bool {
		records, e := a.schedules(s.id())
		return e == nil && len(records) == 1 && records[0].running()["id"] == r.messageID && records[0].Summary["status"] != "completed" && (s.Manual || records[0].Summary["status"] == "active") && s.authorized(a) && a.activeWorkspace(r.agent)
	}
	a.runAgent(r, register, func(e error) {
		if e != nil {
			if r.agent["persistence"] != nil && r.agent["status"] == "running" {
				r.fail(e.Error())
			}
			done(e.Error())
			return
		}
		r.onExit = func() {
			reason := str(r.agent["lastError"])
			if r.disposed || r.interrupted || r.agent["status"] != "idle" {
				if reason == "" {
					reason = "Scheduled agent interrupted"
				}
			}
			if register && reason == "" {
				a.afterScheduledTurn(str(r.agent["id"]), done)
				return
			}
			done(reason)
		}
	})
}
func (a *access) finishSchedule(s scheduleRecord, run result, reason string, reply scheduleReply) error {
	if wid := str(run["workspaceId"]); wid != "" && (run["agentId"] == nil || s.config()["archiveOnFinish"] != false) {
		out, e := a.directory(nil, directoryRequest{Type: "archive_workspace_request", WorkspaceID: wid})
		if reason == "" && (e != nil || out["error"] != nil || out["directoryLeftBehind"] != nil) {
			reason = "Workspace archive incomplete"
		}
	}
	records, e := a.schedules(s.id())
	if e != nil {
		return e
	}
	if len(records) == 0 {
		return errors.New("Schedule deleted")
	}
	current := records[0]
	last := current.running()
	if last == nil || last["id"] != run["id"] {
		return errors.New("Run no longer active")
	}
	now := time.Now()
	last["endedAt"], last["status"] = slot(now), "succeeded"
	if reason != "" {
		last["status"], last["error"] = "failed", reason
	} else {
		var text string
		a.db.QueryRow(`SELECT json_extract(entry,'$.item.text') FROM visible_rows WHERE agent=? AND json_extract(entry,'$.item.type')='assistant_message'
 AND anchor>(SELECT coalesce(max(anchor),0) FROM visible_rows WHERE agent=? AND json_extract(entry,'$.item.callId')=?) ORDER BY anchor DESC LIMIT 1`, last["agentId"], last["agentId"], "paseo-system:"+str(last["id"])).Scan(&text)
		last["output"] = nullable(text)
	}
	m := current.Summary
	m["updatedAt"], m["lastRunAt"] = slot(now), slot(now)
	if !current.Manual {
		if current.expired(now) {
			current.complete(now)
		} else if m["status"] == "active" && str(m["nextRunAt"]) <= slot(now) {
			next, err := current.next(now)
			if err != nil {
				return err
			}
			m["nextRunAt"] = next
		}
	}
	if e = a.saveSchedule(current, false); e != nil {
		return e
	}
	if reply != nil {
		reply(current, nil)
	}
	return nil
}

// Invalidate even paused schedules at revocation time. Restoring a role
// later must not silently restore a previous recurring grant.
func (a *access) revokeSchedules() {
	if a.heartbeatEpoch == "" {
		return
	}
	records, e := a.schedules("")
	if e != nil {
		return
	}
	for _, s := range records {
		if s.Summary["status"] == "completed" || s.authorized(a) {
			continue
		}
		s.complete(time.Now())
		a.saveSchedule(s, false)
		if active := s.running(); active != nil {
			for _, r := range a.sessions.running {
				if r.messageID == active["id"] && r.authorized != nil {
					r.cancel()
				}
			}
		}
	}
}

// A completed provider turn can still own watched work or a queued
// follow-up. Do not archive the workspace until both have settled.
func (a *access) afterScheduledTurn(id string, done func(string)) {
	s, e := a.loadAgent(id)
	if e != nil || s["archivedAt"] != nil || !a.activeWorkspace(s) {
		done("Scheduled agent unavailable")
		return
	}
	if s["status"] == "error" {
		done(str(s["lastError"]))
		return
	}
	q, e := a.queueFor(id)
	if e != nil || q.Held && len(q.Items) > 0 {
		done("Scheduled agent queue held")
		return
	}
	if a.sessions.running[id] == nil && s["status"] != "running" && waitingCount(s["waitingOn"]) == 0 {
		done("")
		return
	}
	ch := a.sessions.waiting[id]
	if ch == nil {
		ch = make(chan struct{})
		a.sessions.waiting[id] = ch
	}
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		select {
		case <-ch:
			a.mu.Lock()
			defer a.mu.Unlock()
			a.afterScheduledTurn(id, done)
		case <-a.sessions.ctx.Done():
		}
	}()
}
