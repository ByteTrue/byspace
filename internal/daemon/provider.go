package daemon

import (
	"cmp"
	"encoding/json"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"time"
)

const codexInstallURL = "https://developers.openai.com/codex/cli"

// Built-in order and documentation from packages/protocol/src/provider-manifest.ts.
func orderProviderDisplay(entries []result) {
	manifest := []struct{ id, slug string }{
		{"claude", "claude-code"}, {"codex", "codex"}, {"copilot", "github-copilot"},
		{"opencode", "opencode"}, {"pi", "pi"}, {"omp", "omp"},
	}
	ranks := map[string]int{}
	for i, item := range manifest {
		ranks[item.id] = i + 1
	}
	rank := func(row result) int {
		if n := ranks[str(row["provider"])]; n != 0 {
			return n
		}
		return len(manifest) + 1
	}
	slices.SortStableFunc(entries, func(x, y result) int { return cmp.Compare(rank(x), rank(y)) })
	for _, entry := range entries {
		if n := ranks[str(entry["provider"])]; n != 0 {
			entry["docsUrl"] = "https://paseo.sh/docs/supported-providers/" + manifest[n-1].slug
		}
	}
}

func codexEntry() (result, error) {
	_, err := exec.LookPath("codex")
	status, reason := "ready", ""
	if err != nil {
		status, reason = "unavailable", "Codex CLI not found. Install Codex and run byspace provider login codex."
	}
	now := nowISO()
	entry := result{"provider": "codex", "label": "Codex", "enabled": true, "source": "builtin", "status": status, "fetchedAt": now, "signInCommand": "byspace provider login codex"}
	entry["modes"], entry["defaultModeId"] = codexModes, "auto"
	if reason != "" {
		entry["error"] = reason
	}

	return entry, err
}

func (a *access) providerFrame(p *peer, raw []byte) bool {
	var r struct {
		Type, RequestID, Provider, Cwd string
		Providers                      []string
	}
	if json.Unmarshal(raw, &r) != nil {
		return false
	}
	switch r.Type {
	case "list_available_providers_request", "get_providers_snapshot_request", "refresh_providers_snapshot_request", "list_provider_models_request", "list_provider_modes_request", "list_provider_features_request", "provider.controls.list.request", "provider.installation.inspect.request", "provider.installation.check_updates.request", "provider_diagnostic_request", "provider.installation.update.subscribe.request", "provider.installation.update.request":
	default:
		return false
	}
	if !a.caller(p).can("daemon.read") {
		p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": "permission_denied", "error": "Provider unavailable"})
		return true
	}
	entry, err := codexEntry()
	now := entry["fetchedAt"]
	deliver := func(models []result, discoveryErr error) {
		if discoveryErr != nil {
			entry["error"], entry["status"] = discoveryErr.Error(), "error"
			models = a.sessions.models.entries
		} else if models != nil {
			entry["models"] = models
		}
		display := r.Type == "get_providers_snapshot_request" || r.Type == "refresh_providers_snapshot_request"
		entries := a.orderedProviderEntries(entry, models, r.Cwd, display)
		selected := entry
		if r.Provider != "" {
			selected = nil
			for _, row := range entries {
				if row["provider"] == r.Provider {
					selected = row
					break
				}
			}
			if selected == nil {
				p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": "provider_unavailable", "error": "Unknown provider"})
				return
			}
		}
		out := result{"requestId": r.RequestID, "provider": selected["provider"], "fetchedAt": now, "error": selected["error"]}
		switch r.Type {
		case "list_provider_models_request":
			if selected["models"] != nil {
				out["models"] = selected["models"]
			}
		case "list_provider_modes_request":
			if selected["modes"] != nil {
				out["modes"] = selected["modes"]
			}
		case "get_providers_snapshot_request", "refresh_providers_snapshot_request":
			out = result{"entries": entries, "generatedAt": now}
			if r.Cwd != "" {
				out["cwd"] = r.Cwd
			}
			if r.Type == "refresh_providers_snapshot_request" {
				p.emit("providers_snapshot_update", out)
				out = result{"acknowledged": true}
			}
		case "list_available_providers_request":
			available := []result{}
			for _, row := range entries {
				available = append(available, result{"provider": row["provider"], "available": row["status"] == "ready" && row["enabled"] == true, "error": row["error"]})
			}
			out = result{"providers": available, "error": nil, "fetchedAt": now}
		case "provider.installation.inspect.request":
			url := codexInstallURL
			if tool, _, ok := a.resolveTool(r.Provider); ok {
				url = tool.install
			}
			out["installation"], out["error"] = nil, nil
			if url != "" {
				inspection := a.installationInspection(r.Provider, selected, entry, p.localConnection() && p.account == "owner")
				out["installation"] = result{"inspection": inspection, "installUrl": url, "updateUrl": url, "canUpdate": selected["status"] != "unavailable" && a.canUpdateTool(p, r.Provider)}
			}
		case "provider.installation.update.subscribe.request":
			out["update"], out["error"] = a.sessions.updates[r.Provider], nil
			p.subscribe(out, "provider-update/"+r.Provider)
		case "provider.installation.update.request":
			a.updateTool(p, r.Provider, out)
		case "provider.installation.check_updates.request":
			out["updateCheck"] = result{"status": "unknown", "message": "Check for updates in " + str(selected["label"]) + " CLI"}
			out["error"] = nil
		case "provider_diagnostic_request":
			out["diagnostic"] = strings.TrimSpace(str(selected["status"]) + " " + str(selected["error"]))
		case "list_provider_features_request":
			out["features"] = []result{}
		case "provider.controls.list.request":
			out["controls"] = []result{}
		}
		out["requestId"] = r.RequestID
		p.emit(strings.TrimSuffix(r.Type, "request")+"response", out)
	}
	if r.Type == "list_provider_models_request" && r.Provider != "" && !a.codexInstance(r.Provider) {
		// A named request can be the first interaction on a fresh daemon.
		// Keep passive snapshots and configured model lists free of probes.
		_, cfg, ok := a.resolveTool(r.Provider)
		cached := a.sessions.catalogs[a.catalogKey(r.Provider, r.Cwd)]
		if ok && cfg["models"] == nil && len(cached.models) == 0 {
			a.refreshTools(p, []string{r.Provider}, r.Cwd, func() { deliver(nil, nil) })
		} else {
			deliver(nil, nil)
		}
	} else if r.Type == "refresh_providers_snapshot_request" && len(r.Providers) > 0 {
		a.refreshTools(p, r.Providers, r.Cwd, func() { deliver(a.sessions.models.entries, nil) })
	} else if err == nil && a.codexInstance("codex") && (r.Provider == "" || a.codexInstance(r.Provider)) && (r.Type == "get_providers_snapshot_request" || r.Type == "list_provider_models_request" || r.Type == "refresh_providers_snapshot_request") {
		a.discoverModels(p, r.Type == "refresh_providers_snapshot_request", deliver)
	} else {
		deliver(nil, nil)
	}
	return true
}

type modelCatalog struct {
	entries []result
	expires time.Time
	waiters []func([]result, error)
}

// Codex model/list is global. Concurrent Composer views share one bounded
// discovery process, unrelated to any conversation or workspace.
func (a *access) discoverModels(p *peer, refresh bool, deliver func([]result, error)) {
	dir, err := a.codexDir("codex")
	if err != nil {
		deliver(nil, err)
		return
	}
	catalog := &a.sessions.models
	if !refresh && time.Now().Before(catalog.expires) {
		deliver(catalog.entries, nil)
		return
	}
	if a.sessions.ctx.Err() != nil {
		return
	}
	catalog.waiters = append(catalog.waiters, func(models []result, err error) {
		if a.peers[p] && a.caller(p).can("daemon.read") {
			deliver(models, err)
		}
	})
	if len(catalog.waiters) > 1 {
		return
	}
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		models, err := a.codexModels(dir)
		a.mu.Lock()
		defer a.mu.Unlock()
		if err == nil {
			catalog.entries = models
			catalog.expires = time.Now().Add(5 * time.Minute)
		}
		for _, fn := range catalog.waiters {
			fn(models, err)
		}
		catalog.waiters = nil
	}()
}
func (a *access) codexModels(dir string) ([]result, error) {
	c, err := startCodex(a.sessions.ctx, dir, a.home, false)
	if err != nil {
		return nil, err
	}
	defer c.close()
	params := result{"limit": 100}
	models := []result{}
	for page := 0; page < 32; page++ {
		out, err := c.request("model/list", params, nil)
		if err != nil {
			return nil, err
		}
		for _, raw := range array(out["data"]) {
			v := object(raw)
			if v["hidden"] == true {
				continue
			}
			id := str(v["model"])
			if id == "" {
				id = str(v["id"])
			}
			if id == "" {
				continue
			}
			label := str(v["displayName"])
			if label == "" {
				label = id
			}
			model := result{"id": id, "provider": "codex", "label": label, "description": str(v["description"]), "isDefault": v["isDefault"] == true}
			options := []result{}
			for _, choice := range array(v["supportedReasoningEfforts"]) {
				effort := str(object(choice)["reasoningEffort"])
				if effort != "" {
					options = append(options, result{"id": effort, "label": effort, "description": str(object(choice)["description"])})
				}
			}
			if len(options) > 0 {
				model["thinkingOptions"] = options
			}
			if effort := str(v["defaultReasoningEffort"]); effort != "" {
				model["defaultThinkingOptionId"] = effort
			}
			models = append(models, model)
		}
		if str(out["nextCursor"]) == "" {
			return models, nil
		}
		params["cursor"] = out["nextCursor"]
	}
	return nil, errors.New("Codex model list exceeds page limit")
}

// The built-in Codex CLI lookup precedes the runtime configuration checks.
// Keep the snapshot and update eligibility tied to the selected runtime row.
func (a *access) installationInspection(id string, selected, codexCLI result, showVersion bool) result {
	source := selected
	if id == "codex" {
		source = codexCLI
	}
	if source["status"] == "unavailable" {
		return result{"status": "not_installed"}
	}
	inspection := result{"status": "installed"}
	if showVersion {
		if version := a.providerVersion(id); version != "" {
			inspection["version"] = version
		}
	}
	return inspection
}

func (a *access) providerVersion(id string) string {
	if id == "codex" {
		cfg := object(a.sessions.instances[id])
		if cfg["command"] != nil || cfg["env"] != nil {
			return ""
		}
		path, err := exec.LookPath(id)
		if err != nil {
			return ""
		}
		return installedFileVersion(id, path)
	}
	if id != "pi" && id != "antigravity" && id != "opencode" {
		return ""
	}
	tool, cfg, ok := a.resolveTool(id)
	if !ok || tool.id != id || cfg["command"] != nil || len(object(cfg["env"])) != 0 {
		return ""
	}
	path, err := a.toolPath(id, tool, cfg)
	if err != nil {
		return ""
	}
	return installedFileVersion(id, path)
}
