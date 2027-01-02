package daemon

import (
	"cmp"
	"encoding/json"
	"errors"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

const codexInstallURL = "https://developers.openai.com/codex/cli"
const providerSnapshotEvent = "providers_snapshot_update"

// The settings page reads the global snapshot while a model picker reads
// the workspace snapshot. Keep recent scopes on the physical connection
// and never forward another device's paths or private profile fields.
func (p *peer) observeProviderDir(cwd string) {
	if cwd == "" {
		return
	}
	p.providerDirs = slices.DeleteFunc(p.providerDirs, func(dir string) bool { return dir == cwd })
	p.providerDirs = append(p.providerDirs, cwd)
	if len(p.providerDirs) > 8 {
		p.providerDirs = p.providerDirs[1:]
	}
}

func (a *access) publishProviderSnapshots() {
	for p := range a.peers {
		if !p.wants(providerSnapshotEvent) || !a.caller(p).can("daemon.read") {
			continue
		}
		for _, dir := range append([]string{""}, p.providerDirs...) {
			a.sendProviderSnapshot(p, dir)
		}
	}
}

func (a *access) sendProviderSnapshot(p *peer, dir string) {
	entry, _ := codexEntry()
	rows := a.orderedProviderEntries(entry, dir, true)
	if p.account == "owner" {
		a.describeProfileDirectories(rows, p.private)
	}
	snapshot := result{"entries": rows, "generatedAt": entry["fetchedAt"]}
	if dir != "" {
		snapshot["cwd"] = dir
	}
	p.emitEvent(providerSnapshotEvent, providerSnapshotEvent, snapshot)
}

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
	case "provider.instance.secrets.set.request":
		var update struct{ Secrets result }
		var status result
		var err error
		if json.Unmarshal(raw, &update) != nil {
			err = invalid
		} else {
			status, err = a.saveProfileSecrets(p, r.Provider, update.Secrets)
		}
		out := result{"provider": r.Provider, "requestId": r.RequestID, "secretStatus": nil, "error": nil}
		if err != nil {
			out["error"] = "Cannot save provider credential. Use the host desktop and a supported field."
		} else {
			out["secretStatus"] = status
		}
		p.emit("provider.instance.secrets.set.response", out)
		if err == nil {
			a.publishProviderSnapshots()
		}
		return true
	case "list_available_providers_request", "get_providers_snapshot_request", "refresh_providers_snapshot_request", "list_provider_models_request", "list_provider_modes_request", "list_provider_features_request", "provider.controls.list.request", "provider.installation.inspect.request", "provider.installation.check_updates.request", "provider_diagnostic_request", "provider.installation.update.subscribe.request", "provider.installation.update.request":
	default:
		return false
	}
	if !a.caller(p).can("daemon.read") {
		p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": "permission_denied", "error": "Provider unavailable"})
		return true
	}
	entry, _ := codexEntry()
	now := entry["fetchedAt"]
	deliver := func() {
		display := r.Type == "get_providers_snapshot_request" || r.Type == "refresh_providers_snapshot_request"
		entries := a.orderedProviderEntries(entry, r.Cwd, display)
		if display && p.account == "owner" {
			a.describeProfileDirectories(entries, p.private)
		}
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
			p.observeProviderDir(r.Cwd)
			out = result{"entries": entries, "generatedAt": now}
			if r.Cwd != "" {
				out["cwd"] = r.Cwd
			}
			if r.Type == "refresh_providers_snapshot_request" {
				if !p.wants(providerSnapshotEvent) {
					p.emit(providerSnapshotEvent, out)
				}
				a.publishProviderSnapshots()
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
	switch r.Type {
	case "list_provider_models_request":
		if a.codexAvailable(entry, r.Provider) {
			a.discoverModels(p, r.Provider, false, deliver)
		} else if _, cfg, ok := a.resolveTool(r.Provider); ok && cfg["models"] == nil && len(a.sessions.catalogs[a.catalogKey(r.Provider, r.Cwd)].models) == 0 {
			a.refreshTools(p, []string{r.Provider}, r.Cwd, deliver)
		} else {
			deliver()
		}
	case "get_providers_snapshot_request", "refresh_providers_snapshot_request":
		if r.Type == "refresh_providers_snapshot_request" {
			// PASEO treats omitted and empty provider filters as refresh-all.
			if len(r.Providers) == 0 {
				for _, row := range a.orderedProviderEntries(entry, r.Cwd, false) {
					if row["enabled"] == true && row["status"] != "unavailable" {
						r.Providers = append(r.Providers, str(row["provider"]))
					}
				}
			}
			a.refreshProviderCatalogs(p, r.Providers, r.Cwd, deliver)
		} else if entry["status"] == "ready" && a.codexInstance("codex") && !hasProviderOverride(a.codexConfig("codex")) {
			a.discoverModels(p, "codex", false, deliver)
		} else {
			deliver()
		}
	default:
		deliver()
	}
	return true
}

// Explicit picker refreshes can include both native tools and Codex profiles.
// Keep Codex profile launches sequential, but let unrelated tools return
// their models independently. Passive snapshots don't start custom CLIs.
func (a *access) refreshProviderCatalogs(p *peer, ids []string, cwd string, done func()) {
	var codex, tools []string
	for _, id := range ids {
		if a.codexInstance(id) {
			if !slices.Contains(codex, id) {
				codex = append(codex, id)
			}
		} else {
			tools = append(tools, id)
		}
	}
	if len(codex) == 0 || p.account != a.data.Accounts[0].ID || !a.caller(p).can("workspace.write") {
		a.refreshTools(p, tools, cwd, done)
		return
	}
	pending := len(codex)
	complete := func(count int) {
		pending -= count
		if pending == 0 {
			done()
		} else if p.wants(providerSnapshotEvent) {
			a.sendProviderSnapshot(p, cwd)
		}
	}
	if len(tools) > 0 {
		pending++
		a.refreshTools(p, tools, cwd, func() { complete(1) })
	}
	var next func()
	next = func() {
		if len(codex) == 0 {
			return
		}
		if p.account != a.data.Accounts[0].ID || !a.caller(p).can("workspace.write") {
			complete(len(codex))
			return
		}
		id := codex[0]
		codex = codex[1:]
		a.discoverModels(p, id, true, func() {
			complete(1)
			next()
		})
	}
	next()
}

type modelCatalog struct {
	entries []result
	failure string
	expires time.Time
	waiters []func()
}

// Only concurrent requests for the same profile share an app-server process.
// Replacing a profile detaches its catalog, including any in-flight results.
func (a *access) discoverModels(p *peer, id string, refresh bool, done func()) {
	if a.sessions.ctx.Err() != nil {
		return
	}
	if !a.codexInstance(id) || !a.canProbeCodex(p, id) || object(a.sessions.instances[id])["models"] != nil {
		done()
		return
	}
	if a.sessions.codexCatalogs == nil {
		a.sessions.codexCatalogs = map[string]*modelCatalog{}
	}
	catalog := a.sessions.codexCatalogs[id]
	if catalog == nil {
		catalog = &modelCatalog{}
		a.sessions.codexCatalogs[id] = catalog
	}
	if !refresh && time.Now().Before(catalog.expires) {
		done()
		return
	}
	catalog.waiters = append(catalog.waiters, func() {
		if a.peers[p] && a.caller(p).can("daemon.read") {
			done()
		}
	})
	if len(catalog.waiters) > 1 {
		return
	}
	dir, dirErr := a.codexLaunch(id)
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		var models []result
		err := dirErr
		if err == nil {
			models, err = a.codexModels(dir)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if err == nil {
			catalog.entries = models
			catalog.failure = ""
			catalog.expires = time.Now().Add(5 * time.Minute)
		} else {
			catalog.failure = "Catalog refresh failed for Codex"
			catalog.expires = time.Time{}
		}
		waiters := catalog.waiters
		catalog.waiters = nil
		for _, fn := range waiters {
			fn()
		}
	}()
}
func (a *access) codexModels(dir codexSpec) ([]result, error) {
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
		rows := array(out["data"])
		if rows == nil {
			return nil, errors.New("Invalid Codex model list")
		}
		for _, raw := range rows {
			v := object(raw)
			if v["hidden"] == true {
				continue
			}
			id := cmp.Or(str(v["id"]), str(v["model"]))
			if id == "" {
				continue
			}
			v["id"] = id
			models = append(models, v)
		}
		if str(out["nextCursor"]) == "" {
			if len(models) == 0 {
				return models, nil
			}
			configured, effort := codexDefaults(c)
			useConfigured := slices.ContainsFunc(models, func(v result) bool { return v["id"] == configured })
			for i, v := range models {
				label := cmp.Or(str(v["displayName"]), str(v["id"]))
				selected := v["isDefault"] == true
				if useConfigured {
					selected = v["id"] == configured
				}
				model := result{"id": v["id"], "provider": "codex", "label": codexGPTLabel.ReplaceAllString(label, "GPT"), "description": str(v["description"]), "isDefault": selected}
				applyCodexEfforts(model, v, effort)
				models[i] = model
			}
			return models, nil
		}
		params["cursor"] = out["nextCursor"]
	}
	return nil, errors.New("Codex model list exceeds page limit")
}

var codexGPTLabel = regexp.MustCompile(`(?i)\bgpt\b`)

func codexEffort(value any) string {
	id := strings.TrimSpace(str(value))
	if id == "default" {
		return ""
	}
	return id
}

// Read only the model preferences from the selected app server. Older
// versions may implement only one of these methods, or return partial values.
func codexDefaults(c *codexProcess) (model, effort string) {
	saved, _ := c.request("getUserSavedConfig", result{}, nil)
	cfg := object(saved["config"])
	model = strings.TrimSpace(str(cfg["model"]))
	effort = codexEffort(cfg["modelReasoningEffort"])
	if model == "" || effort == "" {
		resolved, _ := c.request("config/read", result{}, nil)
		cfg = object(resolved["config"])
		model = cmp.Or(model, strings.TrimSpace(str(cfg["model"])))
		effort = cmp.Or(effort, codexEffort(cfg["model_reasoning_effort"]))
	}
	return
}

func applyCodexEfforts(model, raw result, configured string) {
	fallback := codexEffort(raw["defaultReasoningEffort"])
	byID := map[string]result{}
	var ids []string
	for _, v := range array(raw["supportedReasoningEfforts"]) {
		entry := object(v)
		id := codexEffort(entry["reasoningEffort"])
		if id == "" {
			continue
		}
		if byID[id] == nil {
			ids = append(ids, id)
		}
		byID[id] = result{"id": id, "label": id, "description": str(entry["description"])}
	}
	// An explicit empty array disables reasoning options. Only older
	// servers that omit the list need a synthetic default.
	if _, listed := raw["supportedReasoningEfforts"]; !listed {
		if id := cmp.Or(configured, fallback); id != "" {
			description := "Model default reasoning effort"
			if id == configured {
				description = "Configured default reasoning effort"
			}
			ids = append(ids, id)
			byID[id] = result{"id": id, "label": id, "description": description}
		}
	}
	if len(ids) == 0 {
		return
	}
	selected := ids[0]
	if byID[configured] != nil {
		selected = configured
	} else if byID[fallback] != nil {
		selected = fallback
	}
	options := make([]result, 0, len(ids))
	for _, id := range ids {
		byID[id]["isDefault"] = id == selected
		options = append(options, byID[id])
	}
	model["thinkingOptions"], model["defaultThinkingOptionId"] = options, selected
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
