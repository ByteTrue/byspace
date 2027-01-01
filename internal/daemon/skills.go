package daemon

import (
	"encoding/json"
	"slices"
	"strings"
)

// Built-in skills are text, scoped to this daemon. Activation never scans or
// deletes a user's external provider directories or executes skill scripts.
var skillIndex = []string{"byspace", "byspace-advisor", "byspace-committee", "byspace-handoff", "byspace-help"}
var skillInstructions = map[string]string{
	"byspace":           "Coordinate local agents. Inspect available profiles first. Delegate only the requested work in approved workspaces. Subscribe to relevant agents and report results and unresolved issues.",
	"byspace-advisor":   "Obtain one independent second opinion. List profiles, choose the requested or best matching reviewer and share only the question and necessary context. Ask for advice, not changes. Report where the advice affects your judgment.",
	"byspace-committee": "Ask a small set of requested reviewers for independent opinions. List profiles first. Keep their reviews read-only, wait for each answer, then synthesize agreements and unresolved disagreements.",
	"byspace-handoff":   "Prepare a handoff with scope, decisions, evidence and remaining work. Confirm the intended recipient and workspace. Use a detached agent for an independent handoff only when requested.",
	"byspace-help":      "Describe the BySpace tools available in this session and their approval requirements. Explain how to choose a profile, delegate, subscribe and check progress without taking action.",
}

func skillNames(selection result) ([]string, bool) {
	if selection["mode"] == "all" {
		return slices.Clone(skillIndex), true
	}
	raw, ok := selection["skills"].([]any)
	if !ok || selection["mode"] != "custom" {
		return nil, false
	}
	names := []string{}
	for _, v := range raw {
		n := str(v)
		if !slices.Contains(skillIndex, n) {
			return nil, false
		}
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names, true
}
func (a *access) skillStatus() result {
	v, _ := a.relay.live.Value("agents.skills.selection")
	selection := object(v)
	if selection == nil {
		selection = result{"mode": "all"}
	}
	wanted, _ := skillNames(selection)
	raw, _ := a.relay.live.Value("agents.skills.installed")
	installed := []string{}
	ops := []result{}
	for _, name := range skillIndex {
		has := slices.Contains(array(raw), any(name))
		want := slices.Contains(wanted, name)
		if has {
			installed = append(installed, name)
		}
		if has != want {
			kind := "add"
			if has {
				kind = "delete"
			}
			ops = append(ops, result{"kind": kind, "name": name})
		}
	}
	state := "up-to-date"
	if len(installed) == 0 {
		state = "not-installed"
	} else if len(ops) > 0 {
		state = "drift"
	}
	return result{"selection": selection, "installed": installed, "available": skillIndex, "ops": ops, "state": state}
}
func (a *access) skillFrame(p *peer, raw []byte) bool {
	var req struct {
		Type, RequestID, AgentID string
		Selection, DraftConfig   result
		ConfirmedRemovals        []string
	}
	if json.Unmarshal(raw, &req) != nil {
		return false
	}
	op := strings.TrimSuffix(strings.TrimPrefix(req.Type, "agent.skills."), ".request")
	perm := "daemon.manage"
	switch op {
	case "list_commands_request":
		perm = "daemon.read"
	case "get_status":
		perm = "daemon.read"
	case "save_selection", "uninstall", "import_legacy_selection", "reconcile":
	default:
		return false
	}
	fail := func(reason string) bool {
		p.emit("rpc_error", result{"requestId": req.RequestID, "requestType": req.Type, "code": reason, "error": reason})
		return true
	}
	if !a.caller(p).can(perm) || op == "list_commands_request" && !a.caller(p).can("workspace.read") {
		return fail("permission_denied")
	}
	out := a.skillStatus()
	save := func(fields result) bool {
		if a.savePreferences(fields) != nil {
			fail("storage_error")
			return false
		}
		out = a.skillStatus()
		return true
	}
	switch op {
	case "list_commands_request":
		var session result
		provider := str(req.DraftConfig["provider"])
		if req.DraftConfig == nil {
			s, e := a.loadAgent(req.AgentID)
			if e != nil || !a.activeWorkspace(s) {
				return fail("agent_not_found")
			}
			session = s
			provider = str(s["provider"])
		}
		commands := []result{}
		for _, raw := range array(session["providerCommands"]) {
			if command := object(raw); command != nil {
				commands = append(commands, command)
			}
		}
		if a.codexInstance(provider) {
			commands = append(commands, command("compact", "Summarize conversation to prevent hitting the context limit", "", "command"))
			for _, n := range out["installed"].([]string) {
				commands = append(commands, result{"name": n, "kind": "skill", "description": skillInstructions[n], "argumentHint": ""})
			}
		}
		out = result{"requestId": req.RequestID, "agentId": req.AgentID, "commands": commands, "error": nil}
		if a.codexInstance(provider) {
			if a.canProbeCodex(p, provider) && (session != nil || a.commandDraftAllowed(p, str(req.DraftConfig["cwd"]))) {
				a.sessionCommands(p, session, req.DraftConfig, out)
				return true
			}
		} else if tool, cfg, ok := a.resolveTool(provider); ok && cfg["enabled"] != false && cfg["command"] == nil && len(object(cfg["env"])) == 0 {
			cwd := str(req.DraftConfig["cwd"])
			if session != nil {
				cwd = str(session["cwd"])
			}
			if _, _, native := nativeModes(tool.id); native && a.commandDraftAllowed(p, cwd) {
				a.sessionCommands(p, session, req.DraftConfig, out)
				return true
			}
		}
	case "import_legacy_selection":
		if _, ok := skillNames(req.Selection); !ok {
			return fail("invalid_selection")
		}
		_, set := a.relay.live.Value("agents.skills.selection")
		if !set && !save(result{"agents.skills.selection": req.Selection}) {
			return true
		}
		out = result{"imported": !set, "selection": out["selection"]}
	case "reconcile", "uninstall", "save_selection":
		selection := object(out["selection"])
		if op == "save_selection" {
			selection = req.Selection
		}
		names, ok := skillNames(selection)
		if !ok {
			return fail("invalid_selection")
		}
		if op == "uninstall" {
			names = []string{}
		}
		removals := []string{}
		for _, name := range out["installed"].([]string) {
			if !slices.Contains(names, name) && !slices.Contains(req.ConfirmedRemovals, name) {
				removals = append(removals, name)
			}
		}
		if op == "save_selection" && len(removals) > 0 {
			out["confirmationRequired"] = result{"removals": removals}
			break
		}
		items := []any{}
		for _, n := range names {
			items = append(items, n)
		}
		if !save(result{"agents.skills.selection": selection, "agents.skills.installed": items}) {
			return true
		}
		if op == "save_selection" {
			out["confirmationRequired"] = nil
		}
	}
	out["requestId"] = req.RequestID
	p.emit(strings.TrimSuffix(req.Type, "request")+"response", out)
	return true
}
