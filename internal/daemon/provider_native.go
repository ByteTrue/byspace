package daemon

import (
	"cmp"
	"errors"
	"path/filepath"
	"strings"
	"time"
)

func nativeMode(id string, s result) (string, error) {
	modes, def, _ := nativeModes(id)
	mode := str(s["currentModeId"])
	if mode == "" || mode == "auto" {
		return def, nil
	}
	for _, row := range modes {
		if mode == row["id"] {
			return mode, nil
		}
	}
	return "", errors.New("Unsupported provider permission mode")
}

func nativeArgs(id, home string, s result) ([]string, error) {
	mode, e := nativeMode(id, s)
	if e != nil {
		return nil, e
	}
	args := []string{}
	switch id {
	case "claude":
		sources := "user"
		if s != nil {
			sources = "user,project,local"
		}
		args = []string{"--print", "--output-format", "stream-json", "--verbose", "--input-format", "stream-json", "--permission-prompt-tool=stdio", "--include-partial-messages", "--strict-mcp-config", "--setting-sources=" + sources, "--permission-mode", mode}
		if old := object(s["persistence"]); old != nil {
			if !agentUUID.MatchString(str(old["sessionId"])) {
				return nil, errors.New("Invalid Claude session ID")
			}
			args = append(args, "--resume", str(old["sessionId"]))
		} else if s != nil {
			args = append(args, "--session-id", str(s["id"]))
		} else {
			args = append(args, "--no-session-persistence")
		}
	case "pi":
		// Discovery stays read-only. Session tools require the extension handshake.
		args = []string{"--mode", "rpc", "--no-extensions", "--tools", "read,grep,find,ls"}
	case "omp":
		approval := "always-ask"
		if mode == "write" {
			approval = "write"
		}
		args = []string{"--mode", "rpc-ui", "--approval-mode", approval, "--no-skills", "--no-title"}
	default:
		return nil, errors.New("Provider protocol unavailable")
	}
	for _, key := range []string{"model", "thinkingOptionId"} {
		if value := str(s[key]); value != "" {
			if strings.HasPrefix(value, "-") || strings.ContainsRune(value, 0) {
				return nil, errors.New("Invalid model or thinking level")
			}
			flag := "--model"
			if key == "thinkingOptionId" {
				flag = "--thinking"
				if id == "claude" {
					switch value {
					case "default":
						continue
					case "off":
						args = append(args, "--thinking=disabled")
						continue
					case "ultracode":
						value = "xhigh"
					case "low", "medium", "high", "xhigh", "max":
					default:
						return nil, errors.New("Unsupported Claude effort")
					}
					args = append(args, "--thinking=adaptive", "--thinking-display=summarized")
					flag = "--effort"
				}
			}
			args = append(args, flag, value)
		}
	}
	if id == "claude" {
		return args, nil
	}
	if s == nil {
		args = append(args, "--no-session")
	} else if p := object(s["persistence"]); p != nil {
		file := str(p["nativeHandle"])
		if !validPiFile(home, file) {
			return nil, errors.New("Invalid Pi session file")
		}
		args = append(args, "--session", file)
	}
	return args, nil
}
func validPiFile(home, file string) bool {
	rel, e := filepath.Rel(home, file)
	if e != nil || !filepath.IsLocal(rel) || !filepath.IsAbs(file) || filepath.Ext(file) != ".jsonl" || filepath.Clean(file) != file {
		return false
	}
	real, e := filepath.EvalSymlinks(file)
	return e == nil && real == file
}

func (c *codexProcess) exchange(frame result) (result, error) {
	id := newAgentID()
	if c.protocol == "claude" {
		frame = result{"type": "control_request", "request_id": id, "request": frame}
	} else {
		frame["id"] = id
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case c.send <- frame:
	case <-c.done:
		return nil, errors.New(c.protocol + " disconnected")
	case <-timer.C:
		return nil, errors.New("Provider write timed out")
	}
	for {
		select {
		case <-timer.C:
			return nil, errors.New(c.protocol + " initialization timed out")
		case m, ok := <-c.messages:
			if !ok {
				return nil, errors.New(c.protocol + " disconnected")
			}
			p := m.Params
			if c.protocol == "pi" && m.Method == "extension_ui_request" && p["method"] == "setStatus" && p["statusKey"] == "byspace.confirm" && p["statusText"] == "ready" {
				c.piConfirmReady = true
				continue
			}
			if m.Method == "control_response" {
				v := object(p["response"])
				if v["request_id"] != id {
					continue
				}
				if v["subtype"] != "success" {
					return nil, errors.New("Claude initialization failed")
				}
				return object(v["response"]), nil
			}
			if m.Method == "response" && p["id"] == id {
				if p["success"] != true {
					return nil, errors.New(c.protocol + " rejected " + str(frame["type"]))
				}
				return object(p["data"]), nil
			}
			if m.Method == "control_request" && c.isClaudeMCP(p) {
				select {
				case c.send <- c.claudeMCPInfo(p):
					continue
				case <-c.done:
					return nil, errors.New("Claude disconnected")
				case <-timer.C:
					return nil, errors.New("Claude tool setup timed out")
				}
			}
			if m.Method == "control_request" || m.Method == "extension_ui_request" {
				return nil, errors.New("Unexpected provider request during setup")
			}
		}
	}
}

func nativeCommands(provider string, rows []any) []result {
	commands := []result{}
	if provider == "pi" || provider == "omp" {
		commands = append(commands, command("compact", "Manually compact the session context", "[instructions]", "command"), command("autocompact", "Toggle automatic context compaction", "[on|off|toggle]", "command"))
	}
	if provider == "omp" {
		commands = append(commands,
			command("handoff", "Hand off from planning to implementation", "[instructions]", "command"),
			command("steer", "Steer the active OMP turn", "<message>", "command"),
			command("follow-up", "Queue a follow-up message for OMP", "<message>", "command"))
	}
	indexes := map[string]int{}
	for i, entry := range commands {
		indexes[str(entry["name"])] = i
	}
	for _, raw := range rows {
		v := object(raw)
		name := str(v["name"])
		if name == "" {
			name = str(raw)
		}
		if name != "" {
			desc, hint, kind := str(v["description"]), str(v["argumentHint"]), "command"
			if desc == "" {
				desc = str(v["source"])
			}
			if v["source"] == "skill" {
				kind = "skill"
			}
			if h := str(object(v["input"])["hint"]); h != "" {
				hint = h
			}
			if i, ok := indexes[name]; ok {
				if hint == "" {
					hint = str(commands[i]["argumentHint"])
				}
				commands[i] = command(name, desc, hint, kind)
			} else {
				indexes[name] = len(commands)
				commands = append(commands, command(name, desc, hint, kind))
			}
		}
	}
	return commands
}

// Discover commands with persistence disabled. Opening a draft must not
// create or resume a provider session.
func (c *codexProcess) discoverNativeCommands() ([]result, error) {
	if c.openCode != nil {
		if err := c.openCode.detectVersion(); err != nil {
			return nil, err
		}
		return c.openCode.listCommands(), nil
	}
	frame := result{"type": "get_commands"}
	switch c.protocol {
	case "omp":
		frame["type"] = "get_available_commands"
	case "claude":
		frame = result{"subtype": "initialize"}
		if len(c.claudeTools) > 0 {
			frame["sdkMcpServers"] = []string{"byspace"}
		}
	case "pi":
	default:
		return nil, errors.New("Provider command discovery unavailable")
	}
	data, err := c.exchange(frame)
	if err != nil {
		return nil, err
	}
	return nativeCommands(c.protocol, array(data["commands"])), nil
}

func (c *codexProcess) openNative(s result) (string, error) {
	modes, _, _ := nativeModes(c.protocol)
	mode, e := nativeMode(c.protocol, s)
	if e != nil {
		return "", e
	}
	s["availableModes"], s["currentModeId"] = modes, nullable(mode)
	s["capabilities"] = result{"supportsStreaming": true, "supportsSessionPersistence": true, "supportsDynamicModes": true, "supportsMcpServers": false, "supportsReasoningStream": true, "supportsToolInvocations": true}
	if c.openCode != nil {
		return c.openCode.open(s)
	}
	if c.protocol == "claude" {
		commands, e := c.discoverNativeCommands()
		if e != nil {
			return "", e
		}
		s["providerCommands"] = commands
		id := str(s["id"])
		if old := object(s["persistence"]); old != nil {
			id = str(old["sessionId"])
		}
		return id, nil
	}
	state, e := c.exchange(result{"type": "get_state"})
	if e != nil {
		return "", e
	}
	if c.protocol == "pi" && !c.piConfirmReady {
		return "", errors.New("Pi did not load the BySpace tool confirmation extension")
	}
	id := str(state["sessionId"])
	old := object(s["persistence"])
	if id == "" || old != nil && (old["sessionId"] != id || old["nativeHandle"] != state["sessionFile"]) {
		return "", errors.New("Provider session mismatch")
	}
	file := str(state["sessionFile"])
	rel, err := filepath.Rel(c.home, file)
	if err != nil || !filepath.IsLocal(rel) || filepath.Ext(file) != ".jsonl" {
		return "", errors.New("Provider returned invalid session file")
	}
	c.handle = file
	commands, e := c.discoverNativeCommands()
	if e != nil {
		return "", e
	}
	s["providerCommands"] = commands
	return id, nil
}

func (c *codexProcess) promptNative(id string, blocks []result, userBlock int) (result, error) {
	if c.openCode != nil {
		if e := c.subscribeOpenCode(); e != nil {
			return nil, e
		}
		return c.openCode.prompt(blocks, userBlock)
	}
	c.promptID = newAgentID()
	var texts []string
	var images []result
	for _, v := range blocks {
		if v["type"] == "text" {
			texts = append(texts, str(v["text"]))
		} else {
			images = append(images, v)
		}
	}
	frame := result{"type": "prompt", "id": c.promptID, "message": strings.Join(texts, "\n"), "streamingBehavior": "followUp"}
	if userBlock == 0 && len(blocks) == 1 && (c.protocol == "pi" || c.protocol == "omp") {
		if command := piCommandFrame(c.protocol, texts[0]); command != nil {
			frame = command
			frame["id"] = c.promptID
		}
	}
	if len(images) > 0 {
		frame["images"] = images
	}
	if c.protocol == "claude" {
		for i, b := range blocks {
			if b["type"] == "image" {
				blocks[i] = result{"type": "image", "source": result{"type": "base64", "media_type": b["mimeType"], "data": b["data"]}}
			}
		}
		frame = result{"type": "user", "session_id": id, "message": result{"role": "user", "content": blocks}, "parent_tool_use_id": nil}
	}
	select {
	case c.send <- frame:
		return result{"turn": result{"id": newAgentID()}}, nil
	case <-c.done:
		return nil, errors.New(c.protocol + " disconnected")
	}
}

func (r *agentRun) nativeEnd(status string) bool {
	if r.control != nil && !r.control.steer {
		status = "interrupted"
	}
	return r.accept(codexMessage{Method: "turn/completed", Params: result{"turn": result{"id": object(r.agent["activeTurn"])["turnId"], "status": status}}})
}
func (r *agentRun) nativeText(text string, thinking bool) bool {
	return r.nativePart(r.nativeMessageID, text, thinking)
}

// A single turn may contain multiple assistant messages, especially when
// the user steers it. Merge deltas only within the same provider message.
func (r *agentRun) nativePart(id, text string, thinking bool) bool {
	if id == "" {
		id = str(object(r.agent["activeTurn"])["turnId"])
	}
	method := "item/agentMessage/delta"
	if thinking {
		method = "item/reasoning/textDelta"
		id += ":reasoning"
	}
	return r.accept(codexMessage{Method: method, Params: result{"itemId": id, "delta": text}})
}
func (r *agentRun) acceptNative(m codexMessage) bool {
	p := m.Params
	if r.client.openCode != nil {
		return r.acceptOpenCode(m)
	}
	if r.client.protocol == "claude" {
		return r.acceptClaude(m)
	}
	switch m.Method {
	case "host_tool_call", "host_tool_cancel":
		if r.client.protocol == "omp" {
			return r.ompTool(m.Method, p)
		}
	case "tool_execution_start", "tool_execution_end":
		status := "running"
		if m.Method == "tool_execution_end" {
			status = "completed"
			if p["isError"] == true {
				status = "failed"
			}
		}
		return r.nativeTool(str(p["toolCallId"]), str(p["toolName"]), p["args"], p["result"], status)
	case "extension_ui_request":
		return r.nativeUI(p)
	case "message_start":
		if object(p["message"])["role"] == "assistant" {
			r.nativeMessageID = newAgentID()
		}
	case "message_update":
		delta := object(p["assistantMessageEvent"])
		if delta["type"] == "text_delta" || delta["type"] == "thinking_delta" {
			return r.nativeText(str(delta["delta"]), delta["type"] == "thinking_delta")
		}
	case "response":
		if ctrl := r.control; ctrl != nil && p["id"] == ctrl.id {
			if p["success"] != true {
				r.finishControl("Provider rejected control")
			} else if ctrl.steer {
				r.finishControl("")
			}
			return false
		}
		if p["id"] == r.client.promptID {
			if p["command"] == "handoff" {
				if p["success"] != true && r.nativeText("[Error] Failed to hand off turn: "+str(p["error"]), false) {
					return true
				}
				return r.nativeEnd("completed")
			}
			if p["command"] == "compact" {
				if p["success"] != true {
					reason := strings.TrimSpace(str(p["error"]))
					if reason == "" {
						reason = "Provider rejected compaction"
					}
					if r.nativeText("[Error] Failed to compact context: "+reason, false) {
						return true
					}
					return r.nativeEnd("completed")
				}
				if err := r.a.commitAgent(r.agent, result{"type": "compaction", "status": "completed", "trigger": "manual"}, false); err != nil {
					r.fail(err.Error())
					return true
				}
				return r.nativeEnd("completed")
			}
			if p["success"] != true {
				r.fail("Provider rejected prompt")
				return true
			}
			data := object(p["data"])
			if data["agentInvoked"] == false || data["disposition"] == "handled" {
				return r.nativeEnd("completed")
			}
		}
	case "agent_end":
		if p["isTerminal"] == false || p["willRetry"] != nil {
			return false
		}
		return r.nativeEnd("completed")
	case "agent_settled":
		return r.nativeEnd("completed")
	}
	return false
}

// A tool notification only updates the timeline. Execution and approval are
// separate protocol events, and never inferred from a displayed tool name.
func (r *agentRun) nativeTool(id, name string, input, output any, status string) bool {
	if id == "" {
		return false
	}
	if r.client.tools == nil {
		r.client.tools = map[string]result{}
	}
	prior := r.client.tools[id]
	if input == nil {
		input = prior["input"]
	}
	if name == "" {
		name = str(prior["name"])
	}
	if name == "" {
		return false
	}
	detail := nativeToolDetail(name, input, output)
	item := result{"type": "tool_call", "callId": id, "name": name, "status": status, "detail": detail, "error": nil}
	if status == "failed" {
		item["error"] = cmp.Or(nativeOutputText(output), "Tool failed")
	}
	if status == "running" {
		r.client.tools[id] = result{"name": name, "input": input}
	} else {
		delete(r.client.tools, id)
	}
	if r.a.commitAgent(r.agent, item, false) != nil {
		r.fail("Could not persist tool event")
		return true
	}
	return false
}
