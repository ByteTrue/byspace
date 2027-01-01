package daemon

import (
	"fmt"
	"time"
)

func (r *agentRun) liveCommand(m prompt) bool {
	if r.client == nil || m.SourceAgentID != "" || m.ProviderSwitch != nil || len(m.Attachments) != 0 {
		return false
	}
	if r.client.protocol == "pi" || r.client.protocol == "omp" {
		return piCommandFrame(r.client.protocol, m.Text) != nil
	}
	name, _ := slashCommandParts(m.Text)
	return r.client.protocol == "" && (name == "/goal" || name == "/compact")
}

// The foreground reader owns the provider connection. Route the reply by
// request ID without starting a second reader or replacing the active turn.
func (r *agentRun) sendLiveCommand(input *agentRun, done func(string)) {
	if r.control != nil || r.commandReply != nil || str(object(r.agent["activeTurn"])["turnId"]) == "" {
		done("Agent busy")
		return
	}
	c := r.client
	var frame result
	var status string
	if c.protocol == "" {
		thread := str(object(r.agent["persistence"])["sessionId"])
		method, params, msg, err := c.codexCommandFrame(thread, input.text, false)
		if err != nil {
			done(err.Error())
			return
		}
		status = msg
		if method != "" {
			frame = result{"method": method, "params": params}
		}
	} else {
		frame = piCommandFrame(c.protocol, input.text)
		if len(frame) == 0 {
			status = autoCompactUsage
		}
	}
	if len(frame) > 0 && len(c.send) == cap(c.send) {
		done("Provider busy")
		return
	}
	item := input.userMessage()
	item["outOfBand"] = true
	if err := r.a.commitAgent(r.agent, item, false); err != nil {
		done("Command not saved")
		return
	}
	r.commandReply = &commandReply{done: done, status: status}
	if len(frame) == 0 {
		r.endCommand("")
		return
	}
	r.writeCommand(frame)
}

// Commands have a separate response slot so stopping a turn is still
// possible while a provider is compacting its context.
type commandReply struct {
	id, status string
	frame      result
	done       func(string)
	timer      *time.Timer
}

func (r *agentRun) writeCommand(frame result) {
	c, request := r.client, r.commandReply
	c.next++
	request.id = fmt.Sprint(c.next)
	request.frame = frame
	frame["id"] = request.id
	if c.protocol == "" {
		frame["id"] = c.next
	}
	select {
	case c.send <- frame:
		if request.timer != nil {
			return
		}
		request.timer = time.AfterFunc(25*time.Second, func() {
			r.a.mu.Lock()
			defer r.a.mu.Unlock()
			if r.commandReply == request {
				r.endCommand("Command outcome unknown")
			}
		})
	default:
		r.endCommand("Provider unavailable")
	}
}

func (r *agentRun) receiveCommand(msg codexMessage) bool {
	cmd := r.commandReply
	if cmd == nil {
		return false
	}
	if r.client.protocol == "" {
		if msg.Method != "" || string(msg.ID) != cmd.id {
			return false
		}
		if msg.Error != nil {
			r.endCommand(msg.Error.Message)
			return true
		}
	} else {
		if msg.Method != "response" || msg.Params["id"] != cmd.id {
			return false
		}
		if msg.Params["success"] != true {
			reason := str(msg.Params["error"])
			if reason == "" {
				reason = "Provider rejected command"
			}
			r.endCommand(reason)
			return true
		}
		switch cmd.frame["type"] {
		case "get_state":
			state, ok := object(msg.Params["data"])["autoCompactionEnabled"].(bool)
			if ok {
				r.writeCommand(result{"type": "set_auto_compaction", "enabled": !state})
				return true
			}
			cmd.status = autoCompactUnknown
		case "set_auto_compaction":
			cmd.status = autoCompactStatus(cmd.frame)
		}
	}
	r.endCommand("")
	return true
}

func (r *agentRun) endCommand(reason string) {
	cmd := r.commandReply
	if cmd == nil {
		return
	}
	r.commandReply = nil
	if cmd.timer != nil {
		cmd.timer.Stop()
	}
	if r.disposed {
		cmd.done("Agent unavailable")
		return
	}
	var item result
	if reason != "" {
		cmd.status = "[Error] " + reason
	}
	if cmd.status != "" {
		item = result{"type": "assistant_message", "text": cmd.status, "messageId": newAgentID()}
	} else if cmd.frame["type"] == "compact" {
		item = result{"type": "compaction", "status": "completed", "trigger": "manual"}
	}
	if item != nil && r.a.commitAgent(r.agent, item, false) != nil {
		cmd.done("Command outcome unknown")
		return
	}
	cmd.done("")
}
