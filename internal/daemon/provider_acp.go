package daemon

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func (c *codexProcess) openTool(s result) (string, error) {
	if c.protocol == "MSP" {
		return c.openMuse(s)
	}
	if e := c.initACP(); e != nil {
		return "", e
	}
	method := "session/new"
	params := result{"cwd": s["cwd"], "mcpServers": []result{}}
	id := str(object(s["persistence"])["sessionId"])
	if id != "" {
		if c.caps["loadSession"] != true {
			return "", errors.New("Provider does not support session/load")
		}
		method = "session/load"
		params["sessionId"] = id
	}
	out, e := c.request(method, params, nil)
	if e != nil {
		return "", e
	}
	if id == "" {
		id = str(out["sessionId"])
	}
	if id == "" || out["sessionId"] != nil && out["sessionId"] != id {
		return "", errors.New("Invalid ACP session identity")
	}
	c.catalog = out
	s["capabilities"] = result{"supportsStreaming": true, "supportsSessionPersistence": c.caps["loadSession"] == true, "supportsDynamicModes": true, "supportsMcpServers": false, "supportsReasoningStream": true, "supportsToolInvocations": true}
	modes := object(out["modes"])
	catalog := acpCatalog(out)
	s["availableModes"] = append([]result{}, catalog.modes...)
	if s["currentModeId"] == "auto" || s["currentModeId"] == nil {
		s["currentModeId"] = nullable(catalog.mode)
	}
	for _, key := range []string{"model", "mode", "thought_level"} {
		v := str(s[map[string]string{"model": "model", "mode": "currentModeId", "thought_level": "thinkingOptionId"}[key]])
		if v == "" {
			continue
		}
		if key == "model" && c.adapter == "goose" && strings.Contains(v, "/") {
			if e := c.selectGoose(id, v); e != nil {
				return "", e
			}
			continue
		}
		var option result
		for _, entry := range array(out["configOptions"]) {
			cfg := object(entry)
			if cfg["category"] == key || cfg["id"] == key {
				option = cfg
				break
			}
		}
		if option != nil {
			if option["currentValue"] != v || key == "model" && c.adapter == "copilot" {
				_, e = c.request("session/set_config_option", result{"sessionId": id, "configId": option["id"], "value": v}, nil)
			}
		} else if key == "mode" {
			if v != modes["currentModeId"] {
				_, e = c.request("session/set_mode", result{"sessionId": id, "modeId": v}, nil)
			}
		} else if key == "model" {
			_, e = c.request("session/set_model", result{"sessionId": id, "modelId": v}, nil)
		} else {
			return "", errors.New("Provider does not support thinking options")
		}
		if e != nil {
			return "", e
		}
	}
	return id, nil
}

// ACP's prompt reply ends the turn. Waiting for it synchronously would block
// the permission response required to finish that same turn.
func (c *codexProcess) promptTool(id string, input result) (result, error) {
	var blocks []result
	for _, block := range input["input"].([]result) {
		if block["type"] == "localImage" {
			if c.protocol == "ACP" && object(c.caps["promptCapabilities"])["image"] != true {
				return nil, errors.New("Provider does not support images")
			}
			image, e := toolImage(str(block["path"]), c.protocol)
			if e != nil {
				return nil, e
			}
			blocks = append(blocks, image)
			continue
		}
		if block["type"] != "text" {
			return nil, errors.New("Unsupported ACP attachment")
		}
		blocks = append(blocks, result{"type": "text", "text": block["text"]})
	}
	if c.protocol == "MSP" {
		return c.musePrompt(id, blocks, input)
	}
	c.next++
	c.promptID = fmt.Sprint(c.next)
	select {
	case c.send <- result{"id": c.next, "method": "session/prompt", "params": result{"sessionId": id, "prompt": blocks}}:
		return result{"turn": result{"id": newAgentID()}}, nil
	case <-c.done:
		return nil, errors.New("ACP exited")
	}
}

func (r *agentRun) acceptTool(m codexMessage) bool {
	if r.client.protocol == "MSP" {
		return r.acceptMuse(m)
	}
	session := object(r.agent["persistence"])["sessionId"]
	turn := object(r.agent["activeTurn"])["turnId"]
	if m.Method == "" && string(m.ID) == r.client.promptID {
		if m.Error != nil {
			r.fail(m.Error.Message)
			return true
		}
		status := "completed"
		if m.Result["stopReason"] == "cancelled" {
			status = "interrupted"
		}
		if str(m.Result["stopReason"]) == "" {
			r.fail("Missing ACP stop reason")
			return true
		}
		return r.accept(codexMessage{Method: "turn/completed", Params: result{"turn": result{"id": turn, "status": status}}})
	}
	if m.Method != "" && m.ID != nil {
		if m.Method != "session/request_permission" {
			select {
			case r.client.send <- result{"id": m.ID, "error": result{"code": -32601, "message": "Unsupported ACP request"}}:
				return false
			default:
				r.fail("ACP response queue full")
				return true
			}
		}
		if m.Method == "session/request_permission" {
			if m.Params["sessionId"] != session || str(object(m.Params["toolCall"])["toolCallId"]) == "" {
				return !r.writeResult(m.ID, result{"outcome": result{"outcome": "cancelled"}})
			}
			m.Params["itemId"] = object(m.Params["toolCall"])["toolCallId"]
			m.Params["approvalId"] = newAgentID()
		}
		return !r.ask(m)
	}
	if m.Method != "session/update" || m.Params["sessionId"] != session {
		return false
	}
	u := object(m.Params["update"])
	method := "item/agentMessage/delta"
	switch u["sessionUpdate"] {
	case "available_commands_update":
		commands := []result{}
		for _, raw := range array(u["availableCommands"]) {
			cmd := object(raw)
			if str(cmd["name"]) == "" {
				continue
			}
			commands = append(commands, result{"name": cmd["name"], "description": str(cmd["description"]), "argumentHint": str(object(cmd["input"])["hint"]), "kind": "command"})
		}
		r.agent["providerCommands"] = commands
		return false
	case "tool_call", "tool_call_update":
		id := str(u["toolCallId"])
		if id == "" {
			return false
		}
		if r.client.tools == nil {
			r.client.tools = map[string]result{}
		}
		tool := combineProvider(r.client.tools[id], u)
		r.client.tools[id] = tool
		status := "running"
		if u["status"] == "completed" || u["status"] == "failed" {
			status = str(u["status"])
			delete(r.client.tools, id)
		}
		detail := str(tool["title"])
		for _, raw := range array(tool["content"]) {
			part := object(object(raw)["content"])
			if part["type"] == "text" {
				detail += "\n" + str(part["text"])
			}
		}
		item := result{"type": "tool_call", "callId": id, "name": str(tool["title"]), "status": status, "error": nil, "detail": result{"type": "plain_text", "text": detail}}
		if status == "failed" {
			item["error"] = detail
		}
		if e := r.a.commitAgent(r.agent, item, false); e != nil {
			r.fail("Could not persist ACP tool call")
			return true
		}
		return false
	case "agent_message_chunk":
	case "agent_thought_chunk":
		method = "item/reasoning/textDelta"
	default:
		return false
	}
	return r.accept(codexMessage{Method: method, Params: result{"itemId": turn, "delta": object(u["content"])["text"]}})
}

// Only called on image paths prepared by prepareAttachments. Limit the new
// read even if the file grows after validation.
func toolImage(path, protocol string) (result, error) {
	invalid := errors.New("Invalid uploaded image")
	real, e := filepath.EvalSymlinks(path)
	if e != nil || real != path {
		return nil, invalid
	}
	file, e := os.Open(path)
	if e != nil {
		return nil, invalid
	}
	defer file.Close()
	info, e := file.Stat()
	if e != nil || !info.Mode().IsRegular() || !singleFileLink(file, info) {
		return nil, invalid
	}
	data, e := io.ReadAll(io.LimitReader(file, (50<<20)+1))
	if e != nil || len(data) > 50<<20 {
		return nil, invalid
	}
	mime := http.DetectContentType(data)
	if !strings.HasPrefix(mime, "image/") {
		return nil, invalid
	}
	value := base64.StdEncoding.EncodeToString(data)
	if protocol == "MSP" {
		return result{"type": "image", "base64Data": value, "mediaType": mime}, nil
	}
	return result{"type": "image", "data": value, "mimeType": mime}, nil
}

func (c *codexProcess) initACP() error {
	out, e := c.request("initialize", result{"protocolVersion": 1, "clientCapabilities": result{}, "clientInfo": result{"name": "byspace", "version": "1"}}, nil)
	if e != nil {
		return e
	}
	if out["protocolVersion"] != float64(1) {
		return errors.New("Unsupported ACP protocol version")
	}
	c.caps = object(out["agentCapabilities"])
	return nil
}
