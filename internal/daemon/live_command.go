package daemon

import (
	"fmt"
	"time"
)

func (r *agentRun) liveCommand(m prompt) bool {
	if r.client == nil || m.SourceAgentID != "" || m.ProviderSwitch != nil || len(m.Attachments) != 0 {
		return false
	}
	name, _ := piSlash(m.Text)
	return r.client.protocol == "" && (name == "/goal" || name == "/compact")
}

// The foreground reader owns the provider connection. Route the reply by
// request ID without starting a second reader or replacing the active turn.
func (r *agentRun) sendLiveCommand(input *agentRun, done func(string)) {
	if r.control != nil || str(object(r.agent["activeTurn"])["turnId"]) == "" {
		done("Agent busy")
		return
	}
	c := r.client
	thread := str(object(r.agent["persistence"])["sessionId"])
	method, params, status, err := c.codexCommandFrame(thread, input.text, false)
	if err != nil {
		done(err.Error())
		return
	}
	if method != "" && len(c.send) == cap(c.send) {
		done("Provider busy")
		return
	}
	item := input.userMessage()
	item["outOfBand"] = true
	if err := r.a.commitAgent(r.agent, item, false); err != nil {
		done("Command not saved")
		return
	}
	finish := func(reason string) {
		if r.disposed {
			done("Agent unavailable")
			return
		}
		if reason != "" {
			status = "[Error] " + reason
		}
		if err := r.a.commitAgent(r.agent, result{"type": "assistant_message", "text": status, "messageId": newAgentID()}, false); err != nil {
			done("Command outcome unknown")
			return
		}
		done("")
	}
	if method == "" {
		finish("")
		return
	}
	c.next++
	ctrl := &turnControl{id: fmt.Sprint(c.next), command: true, steer: true, done: finish}
	select {
	case c.send <- result{"id": c.next, "method": method, "params": params}:
		r.control = ctrl
		ctrl.timer = time.AfterFunc(4500*time.Millisecond, func() {
			r.a.mu.Lock()
			defer r.a.mu.Unlock()
			if r.control == ctrl {
				r.finishControl("Command outcome unknown")
			}
		})
	default:
		finish("Provider unavailable")
	}
}
