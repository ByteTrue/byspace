package daemon

import (
	"errors"
	"maps"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/ByteTrue/byspace/internal/local"
)

var instanceName = regexp.MustCompile("^[a-z][a-z0-9-]*$")

// Only explicitly configured, managed Codex instances are available here.
// A command, custom home or environment requires the provider configuration
// workflow. Never silently use the default account in place of an override.
func (a *access) codexInstance(id string) bool {
	v := object(a.sessions.instances[id])
	if id != "codex" && (!instanceName.MatchString(id) || v["extends"] != "codex" || slices.Contains([]string{"claude", "copilot", "opencode", "pi", "omp"}, id)) {
		return false
	}
	if v["enabled"] == false {
		return false
	}
	for _, cfg := range []result{object(a.sessions.instances["codex"]), v} {
		for _, key := range []string{"command", "env", "options", "params", "disallowedTools", "paseoTools"} {
			if cfg[key] != nil {
				return false
			}
		}
		if dir := object(cfg["instanceSettings"])["codexHome"]; dir != nil && object(dir)["mode"] != "managed" {
			return false
		}
	}
	return true
}
func (a *access) codexDir(id string) (string, error) {
	if !a.codexInstance(id) {
		return "", errors.New("Unsupported Codex provider configuration")
	}
	if id == "codex" {
		return filepath.Join(a.home, id), nil
	}
	root := filepath.Join(a.home, "providers")
	if e := local.Prepare(root); e != nil {
		return "", e
	}
	dir := filepath.Join(root, id)
	return dir, local.Prepare(dir)
}
func (a *access) instanceEntries(base result, models []result) []result {
	entries := []result{}
	if a.codexInstance("codex") {
		entries = append(entries, base)
	}
	for _, id := range slices.Sorted(maps.Keys(a.sessions.instances)) {
		if id == "codex" || !a.codexInstance(id) {
			continue
		}
		cfg := object(a.sessions.instances[id])
		item := maps.Clone(base)
		item["provider"], item["extends"], item["source"], item["label"] = id, "codex", "custom", id
		delete(item, "signInCommand")
		if label := str(cfg["label"]); label != "" {
			item["label"] = label
		}
		choices := []result{}
		defs := cfg["models"]
		if defs == nil {
			defs = object(a.sessions.instances["codex"])["models"]
		}
		if defs == nil {
			choices = slices.Clone(models)
		}
		for _, v := range append(slices.Clone(array(defs)), array(cfg["additionalModels"])...) {
			if model := object(v); model != nil {
				choices = append(choices, model)
			}
		}
		adjusted := []result{}
		for _, v := range choices {
			model := maps.Clone(v)
			model["provider"] = id
			adjusted = append(adjusted, model)
		}
		item["models"] = adjusted
		entries = append(entries, item)
	}
	return entries
}
func (a *access) switchInstance(s, target result) error {
	id := str(target["provider"])
	if _, e := a.codexDir(id); e != nil {
		return e
	}
	if id == s["provider"] {
		return applySettings(s, target)
	}
	old, model, thread := s["provider"], s["model"], object(s["persistence"])["sessionId"]
	s["provider"], s["model"], s["thinkingOptionId"], s["persistence"] = id, nil, nil, nil
	delete(s, "lastUsage")
	delete(s, "lastSettledTurnId")
	if e := applySettings(s, target); e != nil {
		return e
	}
	context, e := a.forkContext(agentRead{AgentID: str(s["id"])}, s)
	if e != nil {
		return e
	}
	text := str(object(context["attachment"])["text"])
	marker := result{"type": "provider_switch", "fromProvider": old, "fromModel": model, "fromSessionId": thread, "toProvider": id, "toModel": s["model"], "context": result{"includedItems": context["itemCount"], "charCount": len([]rune(text)), "budgetChars": 100000, "truncated": len(text) >= 99900}}
	return a.commitAgent(s, marker, false)
}
