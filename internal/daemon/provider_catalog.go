package daemon

import (
	"maps"
	"path/filepath"
	"slices"
)

// A catalog row describes a supported tool. Inspecting or adding it never
// launches the tool or a package installer.
type providerTool struct {
	id, label string
	argv      []string
	optional  bool
	install   string
}

var providerTools = []providerTool{
	{"claude", "Claude", []string{"claude"}, false, "https://code.claude.com/docs/en/setup#install-claude-code"},
	{"opencode", "OpenCode", []string{"opencode"}, false, "https://opencode.ai/docs/"},
	{"pi", "Pi", []string{"pi"}, false, "https://pi.dev/docs/latest/quickstart"},
	{"omp", "Oh My Pi", []string{"omp"}, false, "https://github.com/can1357/oh-my-pi#install"},
	{"copilot", "Copilot", []string{"copilot", "--acp"}, false, "https://docs.github.com/en/copilot/how-tos/copilot-cli/set-up-copilot-cli/install-copilot-cli"},
	{"antigravity", "Antigravity", []string{"agy", "acp"}, false, "https://antigravity.google/docs/getting-started?tab=cli"},
	{"mistral-vibe", "Mistral Vibe", []string{"vibe-acp"}, false, "https://docs.mistral.ai/mistral-vibe/introduction/install"},
	{"muse", "Muse Code", []string{"muse", "serve"}, false, "https://paseo.sh/docs/muse-code"},
	{"fx", "fx", []string{"fx", "acp"}, true, ""},
	{"goose", "goose", []string{"goose", "acp"}, true, ""},
	{"hermes", "Hermes", []string{"hermes", "acp"}, true, ""},
	{"hoplite", "Hoplite", []string{"hoplite", "acp"}, true, "https://hoplite.sh/docs/cli#install"},
}

func (a *access) resolveTool(id string) (providerTool, result, bool) {
	cfg := object(a.sessions.instances[id])
	base := str(cfg["extends"])
	if registeredProvider(id) {
		base = id
	} else if !instanceName.MatchString(id) || base == "" {
		return providerTool{}, nil, false
	}
	var t providerTool
	if base == "acp" {
		t.id = "acp"
	} else {
		for _, item := range providerTools {
			if item.id == base {
				t = item
				break
			}
		}
		if t.id == "" || t.optional && id == base && cfg == nil {
			return t, nil, false
		}
	}
	if id != base {
		parent := maps.Clone(object(a.sessions.instances[base]))
		delete(parent, "enabled")
		delete(parent, "order")
		// Instance directories belong to the selected account, not the base definition.
		delete(parent, "instanceSettings")
		blocked := append(slices.Clone(array(parent["disallowedTools"])), array(cfg["disallowedTools"])...)
		cfg = combineProvider(parent, cfg)
		if len(blocked) != 0 {
			cfg["disallowedTools"] = blocked
		}
	}
	if base == "omp" && cfg["enabled"] != true {
		cfg = combineProvider(cfg, result{"enabled": false})
	}
	if label := str(cfg["label"]); label != "" {
		t.label = label
	}
	if cfg["command"] != nil {
		if !stringList(cfg["command"]) {
			return t, nil, false
		}
		t.argv = nil
		for _, arg := range array(cfg["command"]) {
			t.argv = append(t.argv, str(arg))
		}
		if base == "muse" {
			t.argv = append(t.argv, "serve")
		}
	}
	return t, cfg, len(t.argv) > 0
}

func catalogModels(id string, cfg result, discovered []result) []result {
	var rows []result
	if discovered != nil || cfg["models"] != nil {
		rows = []result{}
	}
	if cfg["models"] == nil {
		for _, v := range discovered {
			m := maps.Clone(v)
			m["provider"] = id
			rows = append(rows, m)
		}
	}
	for _, key := range []string{"models", "additionalModels"} {
		for _, item := range array(cfg[key]) {
			m := object(item)
			if str(m["id"]) == "" || str(m["label"]) == "" {
				continue
			}
			idx := slices.IndexFunc(rows, func(x result) bool { return x["id"] == m["id"] })
			if idx < 0 {
				idx = len(rows)
				rows = append(rows, result{})
			}
			if m["isDefault"] == true {
				for _, row := range rows {
					row["isDefault"] = false
				}
			}
			maps.Copy(rows[idx], m)
			rows[idx]["provider"] = id
		}
	}
	return rows
}
func (a *access) toolEntries(cwd string) []result {
	var rows []result
	var ids []string
	for _, tool := range providerTools {
		ids = append(ids, tool.id)
	}
	for _, id := range slices.Sorted(maps.Keys(a.sessions.instances)) {
		if !registeredProvider(id) {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		tool, cfg, ok := a.resolveTool(id)
		if !ok {
			continue
		}
		row := result{"provider": id, "label": tool.label, "enabled": cfg["enabled"] != false, "source": "custom", "status": "ready", "fetchedAt": nowISO()}
		if tool.id == "copilot" {
			prefix := "https://agentclientprotocol.com/protocol/session-modes#"
			row["defaultModeId"] = prefix + "agent"
			row["modes"] = []result{{"id": prefix + "agent", "label": "Agent"}, {"id": prefix + "plan", "label": "Plan"}}
		} else if tool.id == "muse" {
			row["defaultModeId"] = "onRequest"
			row["modes"] = museModes
		}
		if !explicitCredential(cfg) && providerLogin[tool.id] != nil && cfg["enabled"] != false && supportedToolSettings(tool.id, cfg) && cfg["command"] == nil && len(object(cfg["env"])) == 0 {
			row["signInCommand"] = "byspace provider login " + id
		}
		if modes, mode, ok := nativeModes(tool.id); ok {
			row["modes"], row["defaultModeId"] = modes, nullable(mode)
			if id == tool.id {
				row["source"] = "builtin"
			}
		}
		if id == "copilot" {
			row["source"] = "builtin"
		}
		if id != tool.id {
			row["extends"] = tool.id
		}
		for _, key := range []string{"description", "shownModels"} {
			if cfg[key] != nil {
				row[key] = cfg[key]
			}
		}
		cached := a.sessions.catalogs[a.catalogKey(id, cwd)]
		if cached.failure != "" {
			row["error"], row["status"] = cached.failure, "error"
		}
		if len(cached.modes) > 0 {
			row["modes"], row["defaultModeId"] = cached.modes, nullable(cached.mode)
		}
		if models := catalogModels(id, cfg, cached.models); models != nil {
			row["models"] = models
		} else if cwd != "" && (tool.id == "pi" || tool.id == "omp" || tool.id == "opencode") && !hasProviderOverride(cfg) && !privateProfile(cfg) && cfg["enabled"] != false && cached.failure == "" {
			// Allow the active composer to request only its missing workspace catalog.
			// Passive snapshots and custom commands still never start a probe.
			row["refreshOnAgentOpen"] = true
		}
		if cfg["enabled"] == false {
			row["status"], row["error"] = "unavailable", "Provider disabled in host settings"
		} else if _, err := a.toolPath(id, tool, cfg); err != nil {
			row["status"], row["error"] = "unavailable", err.Error()
		}
		rows = append(rows, row)
	}
	return rows
}

var museModes = []result{{"id": "onRequest", "label": "Default"}, {"id": "promptUnmatched", "label": "Ask"}, {"id": "denyUnmatched", "label": "Strict"}}

type toolCatalog struct {
	failure string
	// nil means the response omitted models. An explicit empty list clears them.
	models, modes []result
	mode          string
}

func initialModels(value any) []result {
	if list := array(value); list != nil && len(list) == 0 {
		return []result{}
	}
	return nil
}

func acpCatalog(data result) toolCatalog {
	var out toolCatalog
	models, modes := object(data["models"]), object(data["modes"])
	out.mode = str(modes["currentModeId"])
	out.models = initialModels(models["availableModels"])
	for _, raw := range array(models["availableModels"]) {
		model := object(raw)
		if id := str(model["modelId"]); id != "" {
			out.models = append(out.models, result{"id": id, "label": str(model["name"]), "isDefault": id == models["currentModelId"]})
		}
	}
	for _, raw := range array(modes["availableModes"]) {
		m := object(raw)
		if id := str(m["id"]); id != "" {
			out.modes = append(out.modes, result{"id": id, "label": str(m["name"])})
		}
	}
	for _, raw := range array(data["configOptions"]) {
		cfg := object(raw)
		kind := str(cfg["category"])
		if kind == "" {
			kind = str(cfg["id"])
		}
		if cfg["type"] != "select" || kind != "mode" && kind != "model" {
			continue
		}
		var rows []result
		if kind == "model" && out.models == nil {
			out.models = initialModels(cfg["options"])
		}
		for _, item := range array(cfg["options"]) {
			choices := array(object(item)["options"])
			if choices == nil {
				choices = []any{item}
			}
			for _, option := range choices {
				v := object(option)
				id := str(v["value"])
				if id == "" {
					continue
				}
				row := result{"id": id, "label": str(v["name"])}
				if kind == "model" {
					row["isDefault"] = id == cfg["currentValue"]
				}
				rows = append(rows, row)
			}
		}
		if len(rows) > 0 {
			if kind == "model" {
				out.models = rows
			} else {
				out.modes = rows
				out.mode = str(cfg["currentValue"])
			}
		}
	}
	return out
}

// PASEO uses the snapshot directory unless the adapter advertises a
// shared catalog key. Resolve the base tool so copies keep the same scope.
func workspaceCatalog(base string) bool {
	switch base {
	case "opencode", "pi", "omp", "hoplite":
		return true
	}
	return false
}

func (a *access) catalogKey(id, cwd string) string {
	if cwd != "" {
		if t, _, ok := a.resolveTool(id); ok && workspaceCatalog(t.id) {
			return id + "\x00" + filepath.FromSlash(cwd)
		}
	}
	return id
}
func (a *access) rememberCatalog(id, cwd string, data result) {
	key := a.catalogKey(id, cwd)
	out := acpCatalog(data)
	if out.models == nil && len(out.modes) == 0 {
		return
	}
	if a.sessions.catalogs == nil {
		a.sessions.catalogs = map[string]toolCatalog{}
	}
	prev := a.sessions.catalogs[key]
	if out.models == nil {
		out.models = prev.models
	} else if key == id && len(out.models) == 0 {
		a.forgetToolCatalog(id)
	}
	if len(out.modes) == 0 {
		out.modes, out.mode = prev.modes, prev.mode
	}
	a.sessions.catalogs[key] = out
}

func nativeModes(id string) ([]result, string, bool) {
	switch id {
	case "omp":
		return []result{{"id": "ask", "label": "Always Ask"}, {"id": "write", "label": "Write Approval"}}, "ask", true
	case "pi":
		return []result{}, "", true
	case "claude":
		return []result{{"id": "default", "label": "Always Ask"}, {"id": "plan", "label": "Plan Mode"}}, "default", true
	case "opencode":
		return []result{{"id": "build", "label": "Build"}, {"id": "plan", "label": "Plan"}}, "", true
	}
	return nil, "", false
}
