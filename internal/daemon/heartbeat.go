package daemon

import (
	"errors"
	"fmt"
	"maps"
	"time"
	"unicode/utf16"
)

// A heartbeat is a transient turn on its original provider thread. It
// cannot interrupt another turn, consume the held queue or act as a user.
func (a *access) startHeartbeat(s scheduleRecord, run result, done func(string)) error {
	id := s.agent()
	ag, e := a.loadAgent(id)
	if e != nil || ag["archivedAt"] != nil || !a.activeWorkspace(ag) || ag["persistence"] == nil {
		return errors.New("Agent unavailable")
	}
	q, e := a.queueFor(id)
	if e != nil || q.Held || len(q.Items) > 0 || a.sessions.running[id] != nil || ag["status"] == "running" || waitingCount(ag["waitingOn"]) > 0 || len(array(ag["pendingPermissions"])) > 0 || a.rewindPending(id) {
		return errors.New("Agent busy or queue held")
	}
	run["agentId"] = id
	if e = a.saveSchedule(s, false); e != nil {
		return e
	}
	name := ""
	if n := str(s.Summary["name"]); n != "" {
		name = " \"" + n + "\""
	}
	body := fmt.Sprintf("Schedule%s fired (id=%s, run=%s).\n%s", name, s.id(), run["id"], s.Summary["prompt"])
	text := fmt.Sprintf("%s\n\n<paseo-message kind=\"schedule\" message-id=\"%s\" length=\"%d\"/>", body, run["id"], len(utf16.Encode([]rune(body))))
	r := &agentRun{a: a, agent: ag, owner: *a.data.account(s.Owner), messageID: str(run["id"]), text: text, heartbeat: body}
	a.launchScheduled(s, r, false, done)
	return nil
}
func (r *agentRun) heartbeatPrompt() error {
	r.agent["status"] = "running"
	delete(r.agent, "lastError")
	return r.a.commitAgent(r.agent, result{"type": "tool_call", "callId": "paseo-system:" + r.messageID, "name": "heartbeat", "status": "completed", "error": nil, "detail": result{"type": "plain_text", "icon": "sparkles", "text": r.heartbeat}}, false)
}
func (a *access) finishHeartbeats(agent, workspace string) {
	list, e := a.schedules("")
	if e != nil {
		return
	}
	for _, s := range list {
		if s.agent() == "" || s.Summary["status"] == "completed" {
			continue
		}
		if workspace != "" {
			ag, e := a.loadAgent(s.agent())
			if e != nil || ag["workspaceId"] != workspace {
				continue
			}
		} else if s.agent() != agent {
			continue
		}
		s.complete(time.Now())
		a.saveSchedule(s, false)
	}
}
func (a *access) liveHeartbeats(p *peer, req result) (result, error) {
	c := a.caller(p)
	if !c.can("automation.manage") || !c.can("workspace.read") {
		return nil, denied
	}
	list, e := a.schedules("")
	if e != nil {
		return nil, e
	}
	items := []result{}
	for _, s := range list {
		if s.agent() != "" && s.Summary["status"] != "completed" {
			items = append(items, result{"seq": a.heartbeatSeq, "value": s.Summary})
		}
	}
	out := result{"snapshot": result{"items": items, "meta": nil}, "sync": result{"epoch": a.heartbeatEpoch, "mode": "snapshot", "headSeq": a.heartbeatSeq}}
	if req["subscribe"] != nil {
		p.subscribe(out, "heartbeat.live")
	}
	return out, nil
}
func (a *access) publishHeartbeat(s scheduleRecord, remove bool) {
	a.heartbeatSeq++
	event := result{"upserts": []result{}, "removals": []result{}}
	if remove || s.Summary["status"] == "completed" {
		event["removals"] = []result{{"id": s.id(), "seq": a.heartbeatSeq}}
	} else {
		event["upserts"] = []result{{"seq": a.heartbeatSeq, "value": maps.Clone(s.Summary)}}
	}
	for p := range a.peers {
		c := a.caller(p)
		if !c.can("automation.manage") || !c.can("workspace.read") {
			continue
		}
		for sub, topic := range p.subscriptions {
			if topic == "heartbeat.live" {
				p.emit("heartbeat.live.update", result{"subscriptionId": sub, "epoch": a.heartbeatEpoch, "seq": a.heartbeatSeq, "prevSeq": a.heartbeatSeq - 1, "event": event})
			}
		}
	}
}
