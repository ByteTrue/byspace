package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
)

// Mutations use the same session protocol as the SDK. Never fall back to a
// public listener or an offline database when the local owner pipe is absent.
func agentCommand(ctx context.Context, o options) (result, error) {
	if len(o.args) < 2 {
		return nil, errors.New("INVALID_OPTIONS: expected agent ID")
	}
	id := o.args[1]
	request := result{"agentId": id, "requestId": rand.Text()}
	switch o.args[0] {
	case "stop":
		request["type"] = "cancel_agent_request"
	case "queue":
		request["type"] = "agent.queue.sync.request"
		request["args"] = result{"agentId": id}
	case "withdraw", "promote":
		if len(o.args) != 3 {
			return nil, errors.New("INVALID_OPTIONS: expected message ID")
		}
		request["type"] = "agent.queue." + o.args[0] + ".request"
		request["messageId"] = o.args[2]
		if o.behavior == "" {
			o.behavior = "steer"
		}
		request["activeTurnBehavior"] = o.behavior
	case "send":
		if len(o.args) != 3 {
			return nil, errors.New("INVALID_OPTIONS: expected prompt")
		}
		request["type"] = "send_agent_message_request"
		request["messageId"], request["text"], request["activeTurnBehavior"] = rand.Text(), o.args[2], o.behavior
	default:
		return nil, errors.New("INVALID_OPTIONS: unknown agent command")
	}
	return sessionCommand(ctx, o, request)
}
func sessionCommand(ctx context.Context, o options, request result) (result, error) {
	status, e := daemon.Status(ctx, o.home)
	if e != nil {
		return nil, e
	}
	server, _ := status["serverId"].(string)
	ws, e := daemon.DialDesktop(ctx, o.home, server)
	if e != nil {
		return nil, e
	}
	defer ws.Close()
	deadline, _ := ctx.Deadline()
	ws.SetReadDeadline(deadline)
	ws.SetWriteDeadline(deadline)
	if e = ws.WriteJSON(result{"type": "hello", "protocolVersion": 1, "clientId": rand.Text(), "clientType": "cli"}); e != nil {
		return nil, e
	}
	read := func() (result, error) {
		var frame struct{ Message struct{ Payload result } }
		if err := ws.ReadJSON(&frame); err != nil {
			return nil, err
		}
		p := frame.Message.Payload
		if reason, _ := p["error"].(string); reason != "" {
			if code, _ := p["code"].(string); o.cmd == "host" && code != "" {
				reason = code + ": " + reason
			}
			return nil, errors.New(reason)
		}
		return p, nil
	}
	info, e := read()
	if e != nil {
		return nil, e
	}
	if info["serverId"] != server || info["localCredentialAuth"] != true {
		return nil, errors.New("Local session verification failed")
	}
	call := func(req result) (result, error) {
		if err := ws.WriteJSON(result{"type": "session", "message": req}); err != nil {
			return nil, err
		}
		for {
			out, err := read()
			if err != nil || out["requestId"] == req["requestId"] {
				return out, err
			}
		}
	}
	if o.cmd == "schedule" || o.cmd == "heartbeat" {
		return scheduleResponse(o, request, call)
	}
	out, e := call(request)
	if e != nil || o.args[0] != "send" {
		return out, e
	}
	out["status"] = "sent"
	if out["deliveryStatus"] == "queued" {
		out["status"] = "queued"
		return out, nil
	}
	for !o.noWait {
		state, err := call(result{"type": "fetch_agent_request", "requestId": rand.Text(), "agentId": request["agentId"]})
		if err != nil {
			return nil, err
		}
		agent, _ := state["agent"].(result)
		pending, _ := agent["pendingPermissions"].([]any)
		if len(pending) > 0 {
			out["status"] = "permission"
			break
		}
		if agent["status"] == "error" {
			out["status"] = "error"
			out["error"] = agent["lastError"]
			break
		}
		if agent["status"] != "running" {
			out["status"] = "completed"
			break
		}
		select {
		case <-ctx.Done():
			out["status"] = "timeout"
			return out, nil
		case <-time.After(200 * time.Millisecond):
		}
	}
	return out, nil
}
