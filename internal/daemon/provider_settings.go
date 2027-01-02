package daemon

import (
	"errors"
	"github.com/ByteTrue/byspace/internal/config"
	"maps"
	"slices"
	"strings"
)

// Keep launch credentials and arbitrary runtime options off the public config.
func (a *access) providerSettings() result {
	out := result{}
	for id, v := range a.sessions.instances {
		cfg := object(v)
		row := result{}
		for _, k := range []string{"label", "description", "extends", "enabled", "order", "shownModels", "models", "additionalModels", "disallowedTools"} {
			if value, ok := cfg[k]; ok {
				row[k] = value
			}
		}
		if settings := directoryValues(cfg, false); len(settings) > 0 {
			row["instanceSettings"] = settings
		}
		out[id] = row
	}
	// Tool policy is hot-reloadable. Other CLI edits, including executables
	// and environment, must not change the running provider until restart.
	if a.relay.live != nil {
		raw, _ := a.relay.live.Value("agents.providers")
		for id, v := range object(raw) {
			policy := object(v)["byspaceTools"]
			if policy == nil || out[id] == nil && !registeredProvider(id) {
				continue
			}
			if out[id] == nil {
				out[id] = result{}
			}
			object(out[id])["paseoTools"] = policy
		}
	}
	return out
}

func combineProvider(base, patch result) result {
	out := result{}
	maps.Copy(out, base)
	for k, v := range patch {
		if object(v) != nil && object(out[k]) != nil {
			v = combineProvider(object(out[k]), object(v))
		}
		out[k] = v
	}
	return out
}

func stringList(v any) bool {
	if array(v) == nil {
		return false
	}
	for _, s := range array(v) {
		if strings.TrimSpace(str(s)) == "" || strings.ContainsRune(str(s), 0) {
			return false
		}
	}
	return true
}
func validProviderPatch(id string, cfg result) bool {
	if !instanceName.MatchString(id) || id == "acp" || id == "constructor" || id == "prototype" || cfg == nil {
		return false
	}
	for k, v := range cfg {
		switch k {
		case "extends", "label", "description":
			if _, ok := v.(string); !ok {
				return false
			}
		case "enabled":
			if _, ok := v.(bool); !ok {
				return false
			}
		case "order":
			if _, ok := v.(float64); !ok {
				return false
			}
		case "disallowedTools", "shownModels", "command":
			if !stringList(v) || k == "command" && len(array(v)) == 0 {
				return false
			}
		case "models", "additionalModels":
			if array(v) == nil {
				return false
			}
			for _, x := range array(v) {
				m := object(x)
				if !validModelOption(m, true) {
					return false
				}
			}
		case "paseoTools":
			if object(v) == nil {
				return false
			}
			for key, value := range object(v) {
				switch key {
				case "enabled":
					if _, ok := value.(bool); !ok {
						return false
					}
				case "disabledTools":
					if !stringList(value) {
						return false
					}
				default:
					return false
				}
			}
		case "env", "params", "options", "instanceSettings":
			if object(v) == nil {
				return false
			}
			if k == "instanceSettings" {
				for field := range object(v) {
					if field == "apiKey" || field == "oauthToken" {
						return false
					}
				}
			}
			if k == "env" {
				for key, item := range object(v) {
					if _, ok := item.(string); !ok || key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(str(item), 0) {
						return false
					}
				}
			}
		default:
			return false
		}
	}
	return true
}
func (a *access) patchProviders(p *peer, patch result) (result, error) {
	private := p.private && p.account == "owner"
	for key := range patch {
		if key != "providers" && key != "removeProviders" {
			return nil, invalid
		}
	}
	changes := object(patch["providers"])
	if patch["providers"] != nil && changes == nil || patch["removeProviders"] != nil && !stringList(patch["removeProviders"]) {
		return nil, invalid
	}
	var saved result
	var retired []string
	var removed []string
	err := config.Edit(a.home, func(d config.Document) error {
		prev, _ := d.Get("agents.providers")
		saved = combineProvider(object(prev), nil)
		for _, item := range array(patch["removeProviders"]) {
			id := str(item)
			if !instanceName.MatchString(id) || changes[id] != nil || registeredProvider(id) && !optionalProvider(id) {
				return invalid
			}
			if dir := profileGeneration(object(saved[id])); dir != "" {
				for _, r := range a.sessions.running {
					if r.agent["provider"] == id {
						return errors.New("PROVIDER_BUSY: Stop the running agent before removing this provider")
					}
				}
				catalog, usage := a.sessions.codexCatalogs[id], a.usage[id]
				if catalog != nil && len(catalog.waiters) > 0 || a.sessions.probes[id] != nil || usage != nil && usage.cancel != nil {
					return errors.New("PROVIDER_BUSY: Wait for the provider check to finish")
				}
				retired = append(retired, dir)
			}
			if saved[id] != nil {
				removed = append(removed, id)
				if err := d.Set("agents.approvedProviderCommands."+id, nil, true); err != nil {
					return err
				}
			}
			delete(saved, id)
		}
		for id, raw := range changes {
			v := object(raw)
			if !validProviderPatch(id, v) {
				return invalid
			}
			if value, ok := v["paseoTools"]; ok {
				v["byspaceTools"] = value
				delete(v, "paseoTools")
			}
			cfg := combineProvider(object(saved[id]), v)
			// The settings form submits all fields, omitting cleared values.
			if settings, ok := v["instanceSettings"]; ok {
				if !private && (privateProfile(cfg) || privateProfile(object(saved[id]))) {
					return denied
				}
				if v, ok := object(settings)["baseUrl"]; ok && !validEndpoint(v) {
					return invalid
				}
				cfg["instanceSettings"] = settings
				if path := customDirectory(cfg); path != "" && !validProfilePath(path) {
					return invalid
				}
			}
			base := str(cfg["extends"])
			if previous := str(object(saved[id])["extends"]); previous != "" && base != previous && profileGeneration(cfg) != "" {
				return errors.New("PROVIDER_CONFLICT: Remove the managed instance before changing its base provider")
			}
			if registeredProvider(id) {
				if base != "" {
					return invalid
				}
			} else if strings.TrimSpace(str(cfg["label"])) == "" || !registeredProvider(base) && base != "acp" || base == "acp" && len(array(cfg["command"])) == 0 {
				return invalid
			}
			if (base == "codex" || base == "claude") && cfg["managedProfileId"] == nil {
				// Existing managed directories predate ownership tracking.
				// Keep them in place and never guess they are safe to delete.
				key := "codexHome"
				if base == "claude" {
					key = "configDir"
				}
				before := object(object(object(saved[id])["instanceSettings"])[key])
				if saved[id] == nil || before["mode"] != "managed" && object(object(cfg["instanceSettings"])[key])["mode"] == "managed" {
					cfg["managedProfileId"] = newAgentID()
				}
			}
			saved[id] = cfg
		}
		return d.Set("agents.providers", saved, false)
	})
	if err != nil {
		return nil, err
	}
	live := a.relay.live
	doc := maps.Clone(live.Current)
	doc["agents"] = combineProvider(object(doc["agents"]), nil)
	if err = doc.Set("agents.providers", saved, false); err != nil {
		return nil, err
	}
	// Remove only these grants from the running configuration. Unrelated
	// local command edits must still wait for an explicit daemon restart.
	if len(removed) > 0 {
		if raw, ok := doc.Get("agents.approvedProviderCommands"); ok {
			grants := maps.Clone(object(raw))
			for _, id := range removed {
				delete(grants, id)
			}
			if err = doc.Set("agents.approvedProviderCommands", grants, false); err != nil {
				return nil, err
			}
		}
	}
	live.Current = doc
	var refresh []string
	for id, raw := range changes {
		if object(raw)["instanceSettings"] == nil {
			continue
		}
		if a.sessions.codexCatalogs[id] != nil || len(a.sessions.catalogs[id].models) > 0 {
			refresh = append(refresh, id)
		}
	}
	a.replaceInstances(saved)
	a.settings(live.ClientSettings())
	a.configureUsage(live)
	if len(refresh) > 0 && p.wants(providerSnapshotEvent) {
		a.refreshProviderCatalogs(p, refresh, "", a.publishProviderSnapshots)
	} else {
		a.publishProviderSnapshots()
	}
	for _, item := range array(patch["removeProviders"]) {
		if _, err := a.db.Exec("DELETE FROM provider_instance_secrets WHERE instance=?", str(item)); err != nil {
			return nil, errors.New("PROFILE_CLEANUP_FAILED: Could not clear the removed profile credentials")
		}
	}
	if err := retireProfiles(a.home, retired); err != nil {
		return nil, errors.New("PROFILE_CLEANUP_FAILED: Provider removed but its managed folder could not be deleted")
	}
	return result{"config": a.clientSettings}, nil
}

func registeredProvider(id string) bool {
	return slices.Contains([]string{"codex", "claude", "opencode", "pi", "omp"}, id) || slices.ContainsFunc(providerTools, func(t providerTool) bool { return t.id == id })
}
func optionalProvider(id string) bool {
	return slices.ContainsFunc(providerTools, func(t providerTool) bool { return t.id == id && t.optional })
}

func validModelOption(v result, model bool) bool {
	if str(v["id"]) == "" || str(v["label"]) == "" {
		return false
	}
	for k, value := range v {
		switch k {
		case "isDefault", "isSelectable", "legacy":
			if _, ok := value.(bool); !ok {
				return false
			}
		case "description", "defaultThinkingOptionId":
			if _, ok := value.(string); !ok {
				return false
			}
		case "thinkingOptions":
			if !model || array(value) == nil {
				return false
			}
			for _, raw := range array(value) {
				if !validModelOption(object(raw), false) {
					return false
				}
			}
		case "contextWindowMaxTokens":
			if _, ok := value.(float64); !ok {
				return false
			}
		case "aliases":
			if !stringList(value) {
				return false
			}
		case "metadata":
			if object(value) == nil {
				return false
			}
		}
	}
	return true
}
