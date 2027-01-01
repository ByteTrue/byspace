package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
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
	case "wait":
		request["type"] = "wait_for_finish_request"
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
	connect := ctx
	if o.agentWait() {
		var cancel context.CancelFunc
		connect, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	status, e := daemon.Status(connect, o.home)
	if e != nil {
		return nil, e
	}
	server, _ := status["serverId"].(string)
	ws, e := daemon.DialDesktop(connect, o.home, server)
	if e != nil {
		return nil, e
	}
	defer ws.Close()
	stopClose := context.AfterFunc(ctx, func() { ws.Close() })
	defer stopClose()
	deadline, _ := connect.Deadline()
	ws.SetReadDeadline(deadline)
	ws.SetWriteDeadline(deadline)
	if e = ws.WriteJSON(result{"type": "hello", "protocolVersion": 1, "clientId": rand.Text(), "clientType": "cli"}); e != nil {
		return nil, e
	}
	read := func(requestID any) (result, error) {
		var frame struct{ Message struct{ Payload result } }
		if err := ws.ReadJSON(&frame); err != nil {
			return nil, err
		}
		p := frame.Message.Payload
		if requestID != nil && p["requestId"] != requestID {
			return p, nil
		}
		if _, hasFinal := p["final"]; o.agentWait() && hasFinal && p["status"] == "error" {
			return p, nil
		}
		if reason, _ := p["error"].(string); reason != "" && !(o.cmd == "agent" && o.args[0] == "send" && p["status"] == "error") {
			if o.directoryMutation() {
				return p, errors.New(reason)
			}
			if code, _ := p["code"].(string); o.cmd == "host" && code != "" {
				reason = code + ": " + reason
			}
			return nil, errors.New(reason)
		}
		return p, nil
	}
	info, e := read(nil)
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
			out, err := read(req["requestId"])
			if err != nil || out["requestId"] == req["requestId"] {
				return out, err
			}
		}
	}
	if o.cmd == "schedule" || o.cmd == "heartbeat" {
		return scheduleResponse(o, request, call)
	}
	if o.agentWait() {
		return waitForFinish(o, request, func(req result, budget time.Duration) (result, error) {
			end := time.Now().Add(budget)
			ws.SetReadDeadline(end)
			ws.SetWriteDeadline(end)
			return call(req)
		})
	}
	out, e := call(request)
	if e != nil || o.args[0] != "send" {
		return out, e
	}
	out["status"] = "sent"
	if o.noWait && out["deliveryStatus"] == "queued" {
		out["status"] = "queued"
		return out, nil
	}
	if o.noWait {
		return out, nil
	}
	state, err := call(result{"type": "wait_for_finish_request", "agentId": request["agentId"], "requestId": rand.Text(), "timeoutMs": max(1, o.timeout.Milliseconds())})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
			out["status"] = "timeout"
			return out, nil
		}
		return nil, err
	}
	switch state["status"] {
	case "permission", "timeout":
		out["status"] = state["status"]
	case "error":
		out["status"] = "error"
		out["error"] = state["error"]
	case "idle":
		out["status"] = "completed"
	default:
		return nil, errors.New("Invalid wait-for-finish response")
	}
	return out, nil
}
