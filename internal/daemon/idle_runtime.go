package daemon

import (
	"context"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// Only stdio sessions can be parked. OpenCode owns its server separately.
// No turn, callback or permission response survives the handoff.
type idleRuntime struct {
	probe               chan struct{}
	client              *codexProcess
	cancel              context.CancelFunc
	since               time.Time
	protected           bool
	owner, instructions string
	allowed             map[string]bool
	agent               result
}

func (a *access) releaseIdle(id string) {
	if idle := a.sessions.idle[id]; idle != nil {
		delete(a.sessions.idle, id)
		idle.cancel()
		if idle.client != nil {
			a.sessions.group.Add(1)
			go func() { defer a.sessions.group.Done(); <-idle.client.done }()
		}
	}
}
func (a *access) invalidateIdle() {

	for id := range a.sessions.idle {
		a.releaseIdle(id)
	}
}

// Renaming or reordering an entry never changes a running CLI. Copies
// inherit tool restrictions but select their own account and enabled state.
func runtimeSettings(raw any, inherited bool) result {
	cfg := maps.Clone(object(raw))
	for _, key := range []string{"label", "description", "shownModels", "order"} {
		delete(cfg, key)
	}
	if inherited {
		delete(cfg, "enabled")
		delete(cfg, "instanceSettings")
	}
	if len(cfg) == 0 {
		return nil
	}
	return cfg
}

func (a *access) replaceInstances(next result) {
	old := a.sessions.instances
	changes := map[string]bool{}
	changed := func(id string) bool {
		if v, ok := changes[id]; ok {
			return v
		}
		base := str(object(old[id])["extends"])
		removed := optionalProvider(id) && old[id] != nil && next[id] == nil
		changes[id] = removed || !reflect.DeepEqual(runtimeSettings(old[id], false), runtimeSettings(next[id], false)) ||
			base != "" && !reflect.DeepEqual(runtimeSettings(old[base], true), runtimeSettings(next[base], true))
		return changes[id]
	}
	a.invalidateProviders(changed)
	a.sessions.instances = next
}

func (a *access) invalidateProviders(changed func(string) bool) {
	for id, idle := range a.sessions.idle {
		if changed(str(idle.agent["provider"])) {
			a.releaseIdle(id)
		}
	}
	for _, r := range a.sessions.running {
		if changed(str(r.agent["provider"])) {
			r.staleRuntime = true
		}
	}
	for id := range a.sessions.codexCatalogs {
		if changed(id) {
			delete(a.sessions.codexCatalogs, id)
		}
	}
	for key := range a.sessions.probes {
		id, _, _ := strings.Cut(key, "\x00")
		if changed(id) {
			delete(a.sessions.probes, key)
		}
	}
	for key := range a.sessions.catalogs {
		id, _, _ := strings.Cut(key, "\x00")
		if changed(id) {
			delete(a.sessions.catalogs, key)
			a.forgetToolCatalog(id)
		}
	}
}

func (r *agentRun) reusable() bool {
	return !r.delegated && r.authorized == nil && !r.scheduled && r.heartbeat == "" && r.onExit == nil
}
func (r *agentRun) park() {
	a, s := r.a, r.agent
	if !r.reusable() || r.client.openCode != nil || r.staleRuntime || r.disposed || s["status"] != "idle" || s["activeTurn"] != nil || len(r.pending) > 0 || s["archivedAt"] != nil || a.sessions.ctx.Err() != nil {
		return
	}
	id := str(s["id"])
	if acct := a.data.account(r.owner.ID); acct == nil || !acct.can("workspace.write") || a.sessions.running[id] != r {
		return
	}
	a.sessions.idle[id] = &idleRuntime{client: r.client, cancel: r.cancel, since: time.Now(), agent: s, owner: r.owner.ID, instructions: r.instructions, allowed: maps.Clone(r.allowed)}
	r.parked = true
}
func (a *access) claimIdle(r *agentRun) *idleRuntime {
	id := str(r.agent["id"])
	idle := a.sessions.idle[id]
	if idle == nil {
		return nil
	}
	defer delete(a.sessions.idle, id)
	if r.reusable() && idle.owner == r.owner.ID && idle.instructions == r.instructions && maps.Equal(idle.allowed, r.allowed) && sameSession(idle.agent, r.agent) {
		select {
		case <-idle.client.done:
		default:
			return idle
		}
	}
	idle.cancel()
	return nil
}
func sameSession(a, b result) bool {
	for _, k := range []string{"provider", "cwd", "workspaceId", "model", "thinkingOptionId", "currentModeId", "persistence"} {
		if !reflect.DeepEqual(a[k], b[k]) {
			return false
		}
	}
	return true
}

func (a *access) watchIdle(ctx context.Context) {
	defer a.sessions.group.Done()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			a.mu.Lock()
			a.collectIdle(now)
			a.mu.Unlock()
		}
	}
}

// The same lock owns claims, queue mutations and collection. A protected
// family gets a full new hour once the last outstanding operation finishes.
func (a *access) collectIdle(now time.Time) {
	if len(a.sessions.idle) == 0 {
		return
	}
	if a.clientSettings["idleRuntimeCleanup"] == false {
		return
	}
	blocked := map[string]bool{}
	// No database lock is held across transport I/O. Claims remove the
	// captured session and wait only for its in-flight probe before use.
	captured := maps.Clone(a.sessions.idle)
	for id, idle := range captured {
		if a.sessions.idle[id] != idle || idle.client == nil || idle.client.protocol != "" || now.Sub(idle.since) < time.Hour {
			continue
		}
		thread := str(object(idle.agent["persistence"])["sessionId"])
		idle.probe = make(chan struct{})
		a.mu.Unlock()
		allowed := idle.client.safeToCollect(thread)
		a.mu.Lock()
		close(idle.probe)
		if !allowed {
			blocked[id] = true
		}
		if a.sessions.ctx.Err() != nil || a.clientSettings["idleRuntimeCleanup"] == false {
			return
		}
	}

	for id, r := range a.sessions.running {
		blocked[id] = true
		blocked[str(object(r.agent["labels"])[parentAgentLabel])] = true
	}
	snapshots := map[string]result{}
	for id, idle := range a.sessions.idle {
		if captured[id] != idle {
			blocked[id] = true
		}
		s, e := a.loadAgent(id)
		if e != nil {
			return
		}
		snapshots[id] = s
		q, e := a.queueFor(id)
		if e != nil {
			return
		}
		var child bool
		if a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM provider_children WHERE parent=? AND json_extract(descriptor,'$.status')='running')", id).Scan(&child) != nil {
			return
		}
		if child || len(q.Items) > 0 || s["status"] != "idle" || s["activeTurn"] != nil || len(array(s["pendingPermissions"])) != 0 || waitingCount(s["waitingOn"]) > 0 || a.rewindPending(id) || object(s["capabilities"])["supportsSessionPersistence"] != true || str(object(s["persistence"])["sessionId"]) == "" {
			blocked[id] = true
		}
		if updated, e := time.Parse(time.RFC3339Nano, str(s["updatedAt"])); e == nil && updated.After(idle.since) {
			idle.since = updated
		}
	}
	for id := range blocked {
		for parent := str(object(snapshots[id]["labels"])[parentAgentLabel]); parent != "" && !blocked[parent]; parent = str(object(snapshots[parent]["labels"])[parentAgentLabel]) {
			blocked[parent] = true
		}
	}
	for id, idle := range a.sessions.idle {
		if !idle.expired(now, blocked[id]) || a.clientSettings["idleRuntimeCleanup"] == false {
			continue
		}
		s := snapshots[id]
		s["status"] = "closed"
		if a.commitAgent(s, nil, false) == nil {
			a.releaseIdle(id)
		}
	}
}
func (i *idleRuntime) expired(now time.Time, protected bool) bool {
	if protected || i.protected {
		i.since = now
	}
	i.protected = protected
	return !protected && now.Sub(i.since) >= time.Hour
}

// No response or a malformed inventory is not permission to tear down a
// shell. Probe timeout leaves the transport alive, unlike a failed prompt.
func (c *codexProcess) safeToCollect(thread string) bool {
	select {
	case <-c.done:
		return true
	default:
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	ask := func(method string, params result) result {
		c.next++
		id := strconv.Itoa(c.next)
		select {
		case <-timer.C:
			return nil
		case <-c.done:
			return nil
		case c.send <- result{"id": c.next, "method": method, "params": params}:
		}
		for {
			select {
			case <-timer.C:
				return nil
			case msg, ok := <-c.messages:
				if !ok {
					return nil
				}
				if msg.Method != "" {
					if msg.ID != nil {
						select {
						case c.send <- result{"id": msg.ID, "error": result{"code": -32601, "message": "No active turn"}}:
						default:
						}
						return nil
					}
					continue
				}
				if string(msg.ID) == id {
					return msg.Result
				}
			}
		}
	}
	loaded, ok := ask("thread/loaded/list", result{})["data"].([]any)
	if !ok {
		return false
	}
	ids := []string{thread}
	for _, v := range loaded {
		id := str(v)
		if id == "" {
			return false
		}
		if id != thread {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		page := ask("thread/backgroundTerminals/list", result{"threadId": id})
		data, ok := page["data"].([]any)
		next, exists := page["nextCursor"]
		if !ok || len(data) > 0 || !exists || next != nil {
			return false
		}
	}
	return true
}
