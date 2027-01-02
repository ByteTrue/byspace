package daemon

import (
	"cmp"
	"maps"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

var instanceName = regexp.MustCompile("^[a-z][a-z0-9-]*$")

// A name alone does not select another Codex home.
// A command, custom home or environment requires the provider configuration
// workflow. Never silently use the default account in place of an override.
func (a *access) codexInstance(id string) bool {
	_, err := a.codexSpecFor(id)
	return err == nil
}

func (a *access) validCodexInstance(id string) bool {
	v := object(a.sessions.instances[id])
	if id != "codex" && (!instanceName.MatchString(id) || v["extends"] != "codex" || registeredProvider(id)) {
		return false
	}
	if v["enabled"] == false {
		return false
	}
	for _, cfg := range []result{object(a.sessions.instances["codex"]), v} {
		for _, key := range []string{"options", "params", "disallowedTools", "paseoTools"} {
			if cfg[key] != nil {
				return false
			}
		}
	}
	return supportedToolSettings("codex", v)
}
func (a *access) codexDir(id string) (string, error) {
	spec, err := a.codexLaunch(id)
	return spec.dir, err
}

func (a *access) prepareCodexDir(id string) (string, error) {
	if path := str(object(a.codexConfig(id)["env"])["CODEX_HOME"]); path != "" {
		return path, nil
	}
	if path := customDirectory(object(a.sessions.instances[id])); path != "" {
		return path, nil
	}
	if !a.managedCodex(id) {
		return "", nil
	}
	dir := profileHome(a.home, id, object(a.sessions.instances[id]))
	return dir, prepareProviderHome("codex", object(a.sessions.instances[id]), dir)
}

func (a *access) managedCodex(id string) bool {
	return object(object(object(a.sessions.instances[id])["instanceSettings"])["codexHome"])["mode"] == "managed"
}

// Resolve ownership without creating a directory or starting a disabled profile.
func (a *access) codexStore(id string) string {
	cfg := object(a.sessions.instances[id])
	if id != "codex" && (registeredProvider(id) || cfg["extends"] != "codex") {
		return ""
	}
	home := customDirectory(cfg)
	if a.managedCodex(id) {
		home = profileHome(a.home, id, cfg)
	}
	if override, ok := object(a.codexConfig(id)["env"])["CODEX_HOME"].(string); ok {
		home = override
	}
	home = effectiveCodexHome(home)
	if !filepath.IsAbs(home) {
		return ""
	}
	if runtime.GOOS == "windows" {
		home = strings.ToLower(home)
	}
	return filepath.Clean(home)
}

// Only describe the profile class. Never send a home path or login state.
func codexProfileLabel(id string) string {
	if id == "codex" {
		return "managed-default"
	}
	return "managed-instance"
}

func (a *access) instanceEntries(base result, cwd string) []result {
	return a.orderedProviderEntries(base, cwd, false)
}

// Keep display metadata independent of tool selection and dispatch. Apply saved
// ordering and group derived instances after the manifest's default order.
func (a *access) orderedProviderEntries(base result, cwd string, display bool) []result {
	entries := []result{}
	parent := object(a.sessions.instances["codex"])
	for _, id := range append([]string{"codex"}, slices.Sorted(maps.Keys(a.sessions.instances))...) {
		cfg := object(a.sessions.instances[id])
		if id == "codex" && len(entries) > 0 || id != "codex" && (registeredProvider(id) || cfg["extends"] != "codex" || !instanceName.MatchString(id)) {
			continue
		}
		item := maps.Clone(base)
		item["enabled"] = cfg["enabled"] != false
		if id != "codex" {
			item["provider"], item["extends"], item["source"], item["label"] = id, "codex", "custom", id
			if item["signInCommand"] != nil {
				item["signInCommand"] = "byspace provider login " + id
			}
		}
		if label := str(cfg["label"]); label != "" {
			item["label"] = label
		}
		if cfg["shownModels"] != nil {
			item["shownModels"] = cfg["shownModels"]
		}
		if explicitCredential(cfg) {
			delete(item, "signInCommand")
		}
		spec, err := a.codexSpecFor(id)
		if err != nil {
			delete(item, "signInCommand")
			item["status"], item["error"] = "unavailable", err.Error()
		} else if spec.path != "" {
			item["status"] = "ready"
			delete(item, "error")
			delete(item, "signInCommand")
		} else if display && a.managedCodex(id) {
			item["codexProfile"] = codexProfileLabel(id)
		}
		var discovered []result
		if catalog := a.sessions.codexCatalogs[id]; catalog != nil && err == nil {
			discovered = catalog.entries
			if catalog.failure != "" && item["status"] == "ready" {
				item["status"], item["error"] = "error", catalog.failure
			}
		}
		if choices := catalogModels(id, combineProvider(parent, cfg), discovered); choices != nil {
			item["models"] = choices
		}
		entries = append(entries, item)
	}
	entries = append(entries, a.toolEntries(cwd)...)
	for _, entry := range entries {
		id := str(entry["provider"])
		cfg := object(a.sessions.instances[id])
		if entry["enabled"] == false || !explicitCredential(cfg) {
			continue
		}
		base := cmp.Or(str(entry["extends"]), id)
		key := "apiKey"
		if credentialSource(cfg) == "oauth_token" {
			key = "oauthToken"
		}
		if (base == "claude" || base == "codex") && a.profileSecretStatus(id, base, cfg)[key] != true {
			entry["status"], entry["error"] = "unavailable", missingProfileCredential
		}
	}
	return a.arrangeProviders(entries, display)
}

func (a *access) arrangeProviders(entries []result, display bool) []result {
	if display {
		orderProviderDisplay(entries)
	}
	order := func(row result) (float64, bool) {
		v, ok := object(a.sessions.instances[str(row["provider"])])["order"].(float64)
		return v, ok
	}
	slices.SortStableFunc(entries, func(x, y result) int {
		l, ok := order(x)
		r, other := order(y)
		if ok && !other {
			return -1
		}
		if other && !ok {
			return 1
		}
		return cmp.Compare(l, r)
	})
	for i, row := range entries {
		if _, ok := order(row); ok || row["extends"] == nil {
			continue
		}
		for j := 0; j < i; j++ {
			if entries[j]["provider"] == row["extends"] {
				j++
				for j < i && entries[j]["extends"] == row["extends"] {
					j++
				}
				copy(entries[j+1:i+1], entries[j:i])
				entries[j] = row
				break
			}
		}
	}
	return entries
}
func (a *access) switchInstance(s, target result) error {
	id := str(target["provider"])
	if _, e := a.providerLaunch(id); e != nil {
		return e
	}
	if id == s["provider"] {
		return applySettings(s, target)
	}
	old, model, thread := s["provider"], s["model"], object(s["persistence"])["sessionId"]
	s["provider"], s["model"], s["thinkingOptionId"], s["persistence"] = id, nil, nil, nil
	s["currentModeId"], s["availableModes"] = "auto", codexModes
	if !a.codexInstance(id) {
		s["currentModeId"], s["availableModes"] = nil, []result{}
		for _, entry := range a.toolEntries(str(s["cwd"])) {
			if entry["provider"] == id {
				s["currentModeId"] = entry["defaultModeId"]
				if entry["modes"] != nil {
					s["availableModes"] = entry["modes"]
				}
				break
			}
		}
	}
	s["capabilities"] = result{"supportsRewindConversation": a.codexInstance(id), "supportsStreaming": true, "supportsSessionPersistence": true, "supportsDynamicModes": !a.codexInstance(id), "supportsMcpServers": false, "supportsReasoningStream": true, "supportsToolInvocations": true}
	delete(s, "providerCommands")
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
