package daemon

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"time"
)

type backgroundStop struct {
	id, token string
	done      func(string)
}

func (a *access) backgroundRPC(p *peer, r agentRead) {
	run := a.sessions.running[r.AgentID]
	out := result{"agentId": r.AgentID, "requestId": r.RequestID, "error": nil}
	if r.Type == "agent.background_work.list.request" {
		out["items"] = []result{}
		if run != nil && run.background != nil {
			out["items"] = run.background
		}
		p.emit("agent.background_work.list.response", out)
		return
	}
	done := func(reason string) {
		if a.peers[p] && a.caller(p).can("workspace.write") {
			out["error"], out["itemId"] = nullable(reason), r.ItemID
			p.emit("agent.background_work.stop.response", out)
		}
	}
	if run != nil {
		for _, item := range run.background {
			if item["id"] == r.ItemID && item["stopToken"] == r.StopToken && r.StopToken != "" {
				select {
				case run.stopBackground <- backgroundStop{r.ItemID, r.StopToken, done}:
				default:
					done("Background work busy")
				}
				return
			}
		}
	}
	done("Background terminal is no longer available")
}

func (r *agentRun) inventory(thread string) (map[string]result, error) {
	found := map[string]result{}
	cursor := ""
	for page := 0; page < 32; page++ {
		params := result{"threadId": thread}
		if cursor != "" {
			params["cursor"] = cursor
		}
		out, e := r.client.request("thread/backgroundTerminals/list", params, nil)
		if e != nil {
			return nil, e
		}
		for _, v := range array(out["data"]) {
			process := str(object(v)["processId"])
			if process == "" {
				continue
			}
			key, _ := json.Marshal([]string{thread, process})
			found[string(key)] = result{"id": string(key), "kind": "shell", "description": nil, "startedAt": nowISO(), "command": str(object(v)["command"]), "canStop": true, "stopToken": rand.Text()}
		}
		cursor = str(out["nextCursor"])
		if cursor == "" {
			return found, nil
		}
	}
	return nil, errors.New("Background inventory too large")
}

// The session remains the sole owner of the process after a foreground
// command settles. Only provider-confirmed survivors may be stopped. The
// client never supplies a process ID or a thread on which to terminate it.
func (r *agentRun) watchBackground() {
	a := r.a
	id := str(r.agent["id"])
	thread := str(object(r.agent["persistence"])["sessionId"])
	r.stopBackground = make(chan backgroundStop, 1)
	var prior map[string]result
	var stop backgroundStop
	defer func() {
		if stop.done != nil {
			stop.done("Background terminal disconnected")
		}
		select {
		case pending := <-r.stopBackground:
			pending.done("Background terminal disconnected")
		default:
		}
	}()
	for {
		a.mu.Unlock()
		current, e := r.inventory(thread)
		a.mu.Lock()
		if r.disposed || a.sessions.ctx.Err() != nil {
			return
		}
		if e != nil {
			if stop.done != nil {
				stop.done("Could not confirm background stop")
				stop = backgroundStop{}
			}
			current = prior
		}
		changed := prior == nil || len(prior) != len(current)
		for key, entry := range current {
			if old := prior[key]; old != nil && old["command"] == entry["command"] {
				current[key] = old
			} else {
				changed = true
			}
		}
		if changed {
			r.background = []result{}
			for _, entry := range current {
				r.background = append(r.background, entry)
			}
			s := r.agent
			delta := len(current) - waitingCount(object(s["backgroundWork"])["count"])
			s["backgroundWork"] = result{"count": len(current)}
			s["waitingOn"] = waitingCount(s["waitingOn"]) + delta
			s["localWaitingOn"] = waitingCount(s["localWaitingOn"]) + delta
			s["requiresAttention"] = s["waitingOn"] == 0 && s["nextTurnPending"] != true
			if s["requiresAttention"] != true {
				s["attentionReason"] = nil
			} else {
				s["attentionReason"] = "finished"
			}
			if a.commitAgent(s, nil, false) != nil {
				return
			}
			for p := range a.peers {
				if a.caller(p).can("workspace.read") && p.wants("agent.background_work.update") {
					p.emitEvent("agent.background_work.update", "agent.background_work.update", result{"agentId": id, "items": r.background})
				}
			}
		}
		if stop.done != nil {
			if current[stop.id] != nil {
				stop.done("Background terminal is still active")
			} else {
				stop.done("")
			}
			stop = backgroundStop{}
		}
		if len(current) == 0 {
			return
		}
		prior = current
		a.mu.Unlock()
		select {
		case <-a.sessions.ctx.Done():
			a.mu.Lock()
			return
		case <-r.client.done:
			a.mu.Lock()
			if !r.disposed {
				r.fail("Provider disconnected during background work")
			}
			return
		case <-time.After(3 * time.Second):
			a.mu.Lock()
		case stop = <-r.stopBackground:
			item := prior[stop.id]
			if item == nil || item["stopToken"] != stop.token {
				a.mu.Lock()
				stop.done("Background terminal changed")
				stop = backgroundStop{}
				continue
			}
			var ids []string
			json.Unmarshal([]byte(stop.id), &ids)
			out, e := r.client.request("thread/backgroundTerminals/terminate", result{"threadId": thread, "processId": ids[1]}, nil)
			a.mu.Lock()
			if e != nil || out["terminated"] != true {
				stop.done("Background terminal was not terminated")
				stop = backgroundStop{}
			}
		}
	}
}
