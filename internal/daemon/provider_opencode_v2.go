package daemon

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (o *openCodeConnection) historyV2(handle string, all bool) (result, []historyItem, error) {
	var sessions []any
	query := url.Values{"directory": {o.cwd}, "limit": {"100"}}
	if all {
		query.Del("directory")
	}
	for page := 0; page < 10; page++ {
		var reply struct {
			Data   []result
			Cursor struct{ Next string }
		}
		if err := o.call("/api/session?"+query.Encode(), nil, &reply); err != nil {
			return nil, nil, err
		}
		for _, s := range reply.Data {
			id := str(s["id"])
			stamps := object(s["time"])
			dir := str(object(s["location"])["directory"])
			if !openCodeID.MatchString(id) || s["parentID"] != nil || stamps["archived"] != nil || dir == "" || !all && filepath.Clean(dir) != filepath.Clean(o.cwd) {
				continue
			}
			if id == handle {
				items, err := o.messagesV2(id)
				return result{"config": openCodeImportConfig(s)}, items, err
			}
			stamp, _ := stamps["updated"].(float64)
			sessions = append(sessions, result{"id": id, "cwd": filepath.Clean(dir), "preview": str(s["title"]), "updatedAt": stamp / 1000})
		}
		if reply.Cursor.Next == "" {
			break
		}
		query = url.Values{"cursor": {reply.Cursor.Next}, "limit": {"100"}}
	}
	if handle != "" {
		return nil, nil, errors.New("OpenCode session unavailable")
	}
	return result{"data": sessions}, nil, nil
}

func (o *openCodeConnection) messagesV2(id string) ([]historyItem, error) {
	var items []historyItem
	query := url.Values{"order": {"asc"}, "limit": {"200"}}
	for page := 0; page < 32; page++ {
		var reply struct {
			Data   []result
			Cursor struct{ Next string }
		}
		if err := o.call("/api/session/"+id+"/message?"+query.Encode(), nil, &reply); err != nil {
			return nil, err
		}
		for _, m := range reply.Data {
			switch m["type"] {
			case "user":
				items = nativeMessage(items, "user", m["text"])
			case "assistant":
				items = nativeMessage(items, "assistant", m["content"])
			}
		}
		if reply.Cursor.Next == "" {
			return items, nil
		}
		query = url.Values{"cursor": {reply.Cursor.Next}, "limit": {"200"}}
	}
	return nil, errors.New("OpenCode history limit exceeded")
}

// v2 exposes a location-scoped snapshot. Wait for the initial plugin list
// before reading models, since the first snapshot can otherwise be empty.
func (o *openCodeConnection) detectVersion() error {
	var health struct{ Version string }
	if o.call("/global/health", nil, &health) == nil && strings.HasPrefix(health.Version, "1.") {
		return nil
	}
	var plugins struct{ Data []result }
	if err := o.call("/api/plugin", nil, &plugins); err != nil {
		return err
	}
	if plugins.Data == nil {
		return errors.New("Invalid OpenCode plugin inventory")
	}
	o.v2 = true
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for len(plugins.Data) == 0 {
		select {
		case <-o.ctx.Done():
			return o.ctx.Err()
		case <-deadline.C:
			return errors.New("OpenCode location did not become ready")
		case <-time.After(150 * time.Millisecond):
		}
		if err := o.call("/api/plugin", nil, &plugins); err != nil {
			return err
		}
	}
	return nil
}

func (o *openCodeConnection) v2Catalog(out toolCatalog) (toolCatalog, bool, error) {
	if err := o.detectVersion(); err != nil {
		return out, true, err
	}
	if !o.v2 {
		return out, false, nil
	}
	get := func(path string) ([]result, error) {
		var reply struct{ Data []result }
		if err := o.call(path, nil, &reply); err != nil {
			return nil, err
		}
		if reply.Data == nil {
			return nil, errors.New("Invalid OpenCode snapshot")
		}
		return reply.Data, nil
	}
	providers, err := get("/api/provider")
	if err != nil {
		return out, true, err
	}
	if len(providers) == 0 {
		out.failure = "OpenCode reports no connected providers. Check the provider configuration in this host's OpenCode profile."
		return out, true, nil
	}
	models, err := get("/api/model")
	if err != nil {
		return out, true, err
	}
	for _, m := range models {
		provider, id := str(m["providerID"]), str(m["id"])
		if m["enabled"] != true || provider == "" || id == "" {
			continue
		}
		caps := object(m["capabilities"])
		meta := result{"modelId": id, "providerId": provider, "supportsAttachments": slices.Contains(array(caps["input"]), any("image")), "supportsToolCall": caps["tools"] == true}
		item := result{"id": provider + "/" + id, "label": m["name"], "metadata": meta}
		if limit, ok := object(m["limit"])["context"].(float64); ok && limit > 0 {
			item["contextWindowMaxTokens"], meta["contextWindowMaxTokens"] = limit, limit
		}
		if variants := array(m["variants"]); len(variants) > 0 {
			choices := []result{{"id": "default", "label": "Default", "isDefault": true}}
			for _, v := range variants {
				if key := str(object(v)["id"]); key != "" && key != "default" {
					choices = append(choices, result{"id": key, "label": key})
				}
			}
			item["thinkingOptions"], item["defaultThinkingOptionId"] = choices, "default"
		}
		out.models = append(out.models, item)
	}
	agents, err := get("/api/agent")
	if err != nil {
		return out, true, err
	}
	out.modes = nil
	for _, a := range agents {
		if a["hidden"] != true && a["mode"] != "subagent" && str(a["id"]) != "" {
			mode := result{"id": a["id"], "label": a["name"]}
			if desc := str(a["description"]); desc != "" {
				mode["description"] = desc
			}
			out.modes = append(out.modes, mode)
		}
	}
	if len(out.models) == 0 {
		out.failure = "OpenCode reported no enabled models for this profile."
	}
	return out, true, nil
}

func (o *openCodeConnection) openV2(s result) (string, error) {
	id := str(object(s["persistence"])["sessionId"])
	agent := str(s["currentModeId"])
	var ref result
	if model := str(s["model"]); model != "" {
		provider, key, ok := strings.Cut(model, "/")
		if !ok || provider == "" || key == "" {
			return "", errors.New("OpenCode model must be provider/model")
		}
		ref = result{"providerID": provider, "id": key}
		if v := str(s["thinkingOptionId"]); v != "" && v != "default" {
			ref["variant"] = v
		}
	}
	path := "/api/session"
	var body result
	if id != "" {
		if !openCodeID.MatchString(id) {
			return "", errors.New("Invalid OpenCode session ID")
		}
		path += "/" + id
	} else {
		body = result{"location": result{"directory": o.cwd}, "permissions": []result{{"action": "*", "resource": "*", "effect": "ask"}}}
		if agent != "" {
			body["agent"] = agent
		}
		if ref != nil {
			body["model"] = ref
		}
	}
	var reply struct {
		Data struct {
			ID       string
			Agent    string
			Model    result
			Location struct{ Directory string }
		}
	}
	if err := o.call(path, body, &reply); err != nil {
		return "", err
	}
	session := reply.Data
	if !openCodeID.MatchString(session.ID) || id != "" && session.ID != id || filepath.Clean(session.Location.Directory) != filepath.Clean(o.cwd) {
		return "", errors.New("OpenCode session mismatch")
	}
	// In v2 prompts carry no model or agent. Apply changes only after
	// verifying the resumed session belongs to this workspace.
	if id != "" {
		modeChanged := agent != "" && session.Agent != agent
		if modeChanged {
			if err := o.call(path+"/agent", result{"agent": agent}, nil); err != nil {
				return "", err
			}
		}
		// Changing agent may also select its preferred model.
		if ref != nil && (modeChanged || ref["providerID"] != session.Model["providerID"] || ref["id"] != session.Model["id"] || str(ref["variant"]) != str(session.Model["variant"])) {
			if err := o.call(path+"/model", result{"model": ref}, nil); err != nil {
				return "", err
			}
		}
	}
	if err := o.syncInstructions(session.ID, id != ""); err != nil {
		return "", err
	}
	o.id = session.ID
	return o.id, nil
}

// V2 instructions persist across turns. Only modify the entry we own, and
// only after checking the session's workspace. Imported entries stay intact.
func (o *openCodeConnection) syncInstructions(id string, resume bool) error {
	path := "/api/experimental/session/" + id + "/instructions/entries"
	if o.instructions != "" {
		return o.callMethod("PUT", path+"/byspace", result{"value": o.instructions}, nil)
	}
	if !resume {
		return nil
	}
	var list struct{ Data []struct{ Key string } }
	if err := o.call(path, nil, &list); err != nil {
		return err
	}
	for _, entry := range list.Data {
		if entry.Key == "byspace" {
			return o.callMethod("DELETE", path+"/byspace", nil, nil)
		}
	}
	return nil
}

func (o *openCodeConnection) promptV2(blocks []result, userBlock int) (result, error) {
	var texts []string
	var files []result
	var skills []result
	var name string
	for i, b := range blocks {
		switch b["type"] {
		case "text":
			text := str(b["text"])
			if i == userBlock {
				if i == 0 {
					if cmd, args, ok := o.commandInput(text); ok {
						name, text = cmd, args
					}
				}
				offset := 0
				for _, prior := range texts {
					offset += utf16Length(prior) + 1
				}
				text, skills = o.skillContent(text, offset, name == "")
				if name != "" && text == "" {
					continue
				}
			}
			texts = append(texts, text)
		case "image":
			files = append(files, result{"uri": "data:" + str(b["mimeType"]) + ";base64," + str(b["data"])})
		default:
			return nil, errors.New("Unsupported OpenCode prompt block")
		}
	}
	body := result{"text": strings.Join(texts, "\n")}
	if len(files) > 0 {
		body["files"] = files
	}
	if len(skills) > 0 {
		body["skills"] = skills
	}
	action := "/prompt"
	if name == "compact" || name == "summarize" {
		action = "/compact"
		body = result{}
	} else if name != "" {
		action = "/command"
		body["name"] = name
	}
	if err := o.call("/api/session/"+o.id+action, body, nil); err != nil {
		return nil, err
	}
	return result{"turn": result{"id": newAgentID()}}, nil
}

func (r *agentRun) acceptOpenCodeV2(method string, p result) bool {
	o := r.client.openCode
	switch method {
	case "form.created":
		return r.openCodeForm(object(p["form"]))
	case "session.execution.succeeded":
		return r.nativeEnd("completed")
	case "session.execution.interrupted":
		return r.nativeEnd("interrupted")
	case "session.execution.failed":
		r.fail("OpenCode session failed")
		return true
	case "session.text.delta", "session.text.ended", "session.reasoning.delta", "session.reasoning.ended":
		key := fmt.Sprint(p["assistantMessageID"], ":", p["ordinal"])
		text := str(p["delta"])
		if strings.HasSuffix(method, ".ended") {
			full := str(p["text"])
			if !strings.HasPrefix(full, o.parts[key]) {
				return false
			}
			text = full[len(o.parts[key]):]
		}
		if text != "" {
			o.parts[key] += text
			return r.nativePart(key, text, strings.HasPrefix(method, "session.reasoning."))
		}
	case "permission.asked":
		if !openCodeID.MatchString(str(p["id"])) {
			r.fail("Invalid OpenCode permission")
			return true
		}
		// An explicit provider deny still stops the call before this point.
		// For our registered bridge, the actual call goes through r.ask.
		if name, ok := strings.CutPrefix(str(p["action"]), "byspace_"); ok && o.dispatch != "" && object(p["metadata"])["byspaceDispatch"] == o.dispatch {
			decision := "deny"
			if r.allowed[name] && r.permitsTool(name) {
				decision = "allow"
			}
			return !r.writeNative(r.nativeAnswer(result{"request": p["id"], "once": "permission"}, result{"behavior": decision}))
		}
		return r.nativePermission(str(p["id"]), str(p["action"]), result{"patterns": p["resources"], "metadata": p["metadata"]}, nil, "permission")
	case "session.tool.input.started":
		return r.nativeTool(str(p["id"]), str(p["name"]), nil, nil, "running")
	case "session.tool.called":
		return r.nativeTool(str(p["id"]), "", p["input"], nil, "running")
	case "session.tool.success":
		return r.nativeTool(str(p["id"]), "", nil, p["content"], "completed")
	case "session.tool.failed", "session.tool.error":
		if object(p["error"])["type"] == "aborted" {
			return r.nativeTool(str(p["id"]), "", nil, p["error"], "canceled")
		}
		return r.nativeTool(str(p["id"]), "", nil, p["error"], "failed")
	}
	return false
}
