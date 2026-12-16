//go:build providercompat

package compatibility

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

type object = map[string]any

func asJSON(value any) string {
	b, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(b)
}

type loopbackModel struct {
	provider, cwd string
	turn          atomic.Pointer[modelTurn]
	requests      atomic.Int32
}

type modelTurn struct {
	step                             string
	held                             chan struct{}
	received, context, image, result atomic.Bool
	sent                             atomic.Bool
}

func (m *loopbackModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Model           string
		Stream          bool
		Messages, Input json.RawMessage
	}
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
		http.Error(w, "invalid model request", 400)
		return
	}
	n := m.requests.Add(1)
	if n > 40 {
		http.Error(w, "request cap reached", 400)
		return
	}
	// Non-streaming title and other auxiliary calls do not advance the script.
	if !q.Stream {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"msg_aux","type":"message","role":"assistant","model":%q,"usage":{"input_tokens":2,"output_tokens":1},"content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`, q.Model)
		return
	}
	body := string(q.Messages) + string(q.Input)
	turn := m.turn.Load()
	if turn == nil || !strings.Contains(body, "prompt-"+turn.step) {
		http.Error(w, "unexpected prompt", 400)
		return
	}
	turn.received.Store(true)
	turn.context.Store(strings.Contains(body, "reply-seed"))
	turn.image.Store(strings.Contains(body, "iVBORw0KGgo"))
	if turn.step == "stop" {
		select {
		case turn.held <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-time.After(25 * time.Second):
		}
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	tool, args := m.tool(turn.step)
	if tool != "" && turn.sent.Swap(true) {
		switch {
		case turn.step == "form":
			// In the options Azure47 comes first; only the answer repeats it after Gold47.
			turn.result.Store(strings.LastIndex(body, "Azure47") > strings.LastIndex(body, "Gold47"))
		case m.provider == "codex":
			turn.result.Store(strings.Contains(body, "rejected by user"))
		case m.provider == "opencode" || m.provider == "acp":
			turn.result.Store(strings.Contains(body, "sapphire-fixture"))
		default:
			turn.result.Store(strings.Contains(body, "output.txt"))
		}
		tool = ""
	}
	streamReply(w, m.provider, fmt.Sprint(n), q.Model, "reply-"+turn.step, tool, args)
}

func (m *loopbackModel) tool(step string) (string, object) {
	switch step {
	case "tool":
		switch m.provider {
		case "claude":
			return "Write", object{"file_path": filepath.Join(m.cwd, "output.txt"), "content": "fixture"}
		case "codex":
			return "exec_command", object{"cmd": "echo fixture", "sandbox_permissions": "require_escalated", "justification": "Run fixture?"}
		case "pi":
			return "write", object{"path": "output.txt", "content": "fixture"}
		default:
			return "read", object{"path": filepath.Join(m.cwd, "input.txt")}
		}
	case "form":
		question := object{"header": "Shade", "question": "Choose color?", "options": []any{object{"label": "Azure47", "description": "Blue"}, object{"label": "Gold47", "description": "Yellow"}}}
		args := object{"questions": []any{question}}
		switch m.provider {
		case "claude":
			question["multiSelect"] = false
			return "AskUserQuestion", args
		case "codex":
			question["id"] = "shade"
			return "request_user_input", args
		case "pi":
			return "fixture_question", object{}
		default:
			return "question", args
		}
	}
	return "", nil
}

// The real CLIs consume three different SSE dialects: Responses, Messages,
// and OpenAI-compatible chat completions (Pi and OpenCode).
func streamReply(w http.ResponseWriter, p, id, model, msg, tool string, args object) {
	seq := 0
	emit := func(k string, a object) {
		if k != "" {
			a["type"] = k
			fmt.Fprintln(w, "event: "+k)
		}
		if p == "codex" {
			a["sequence_number"] = seq
			seq++
		}
		fmt.Fprint(w, "data: "+asJSON(a)+"\n\n")
	}
	if p == "codex" {
		rid := "resp_" + id
		mid := "msg_" + id
		resp := object{"id": rid, "object": "response", "status": "in_progress", "model": model, "output": []any{}}
		emit("response.created", object{"response": resp})
		item := object{"type": "message", "id": mid, "role": "assistant", "status": "in_progress", "content": []any{}}
		if tool != "" {
			mid = "fc_" + id
			item = object{"type": "function_call", "name": tool, "arguments": "", "id": mid, "call_id": "call_" + id, "status": "in_progress"}
		}
		emit("response.output_item.added", object{"output_index": 0, "item": item})
		if tool == "" {
			emit("response.output_text.delta", object{"item_id": mid, "output_index": 0, "content_index": 0, "delta": msg})
			item["content"] = []any{object{"type": "output_text", "text": msg, "annotations": []any{}}}
		} else {
			item["arguments"] = asJSON(args)
			emit("response.function_call_arguments.delta", object{"item_id": mid, "output_index": 0, "delta": asJSON(args)})
		}
		item["status"] = "completed"
		emit("response.output_item.done", object{"output_index": 0, "item": item})
		resp["status"] = "completed"
		resp["output"] = []any{item}
		resp["usage"] = object{"input_tokens": 100, "output_tokens": 10, "total_tokens": 110}
		emit("response.completed", object{"response": resp})
		return
	}
	if p == "claude" {
		emit("message_start", object{"message": object{"id": "msg_" + id, "type": "message", "role": "assistant", "content": []any{}, "model": model, "usage": object{"input_tokens": 100, "output_tokens": 0}}})
		reason := "end_turn"
		block := object{"type": "text", "text": ""}
		delta := object{"type": "text_delta", "text": msg}
		if tool != "" {
			reason = "tool_use"
			block = object{"type": "tool_use", "id": "toolu_" + id, "name": tool, "input": object{}}
			delta = object{"type": "input_json_delta", "partial_json": asJSON(args)}
		}
		emit("content_block_start", object{"index": 0, "content_block": block})
		emit("content_block_delta", object{"index": 0, "delta": delta})
		emit("content_block_stop", object{"index": 0})
		emit("message_delta", object{"delta": object{"stop_reason": reason, "stop_sequence": nil}, "usage": object{"output_tokens": 10}})
		emit("message_stop", object{})
		return
	}
	chunk := func(delta object, reason any) {
		emit("", object{"id": "chatcmpl-" + id, "object": "chat.completion.chunk", "created": 1, "model": model, "choices": []any{object{"index": 0, "delta": delta, "finish_reason": reason}}})
	}
	if tool != "" {
		chunk(object{"role": "assistant", "tool_calls": []any{object{"index": 0, "id": "call_" + id, "type": "function", "function": object{"name": tool, "arguments": asJSON(args)}}}}, nil)
		chunk(object{}, "tool_calls")
	} else {
		chunk(object{"role": "assistant", "content": msg}, nil)
		chunk(object{}, "stop")
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}
