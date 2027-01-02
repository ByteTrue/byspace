package daemon

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
)

type catalogProbe struct {
	id, key string
	waiters map[*peer][]func()
}

func (job *catalogProbe) authorized(a *access) bool {
	for p := range job.waiters {
		if a.peers[p] && p.account == a.data.Accounts[0].ID && a.caller(p).can("workspace.write") {
			return true
		}
	}
	return false
}

// Only a refresh may probe tools that pass providerLaunch. Listing
// the registry must not execute a configured command or package runner.
func (a *access) refreshTools(p *peer, ids []string, cwd string, done func()) {
	if len(ids) == 0 || p.account != a.data.Accounts[0].ID || !a.caller(p).can("workspace.write") {
		done()
		return
	}
	if cwd != "" {
		// The app uses slash-normalized snapshot keys. Match the native
		// workspace path before authorizing a provider launch.
		cwd = filepath.FromSlash(cwd)
		// The new-workspace picker needs models before a workspace exists.
		// Only accept the registered project root or an active workspace.
		var known bool
		if a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM projects WHERE root=? UNION ALL SELECT 1 FROM workspaces WHERE cwd=? AND archived IS NULL)", cwd, cwd).Scan(&known) != nil || !known {
			done()
			return
		}
		root, err := a.openWorkspaceRoot(cwd)
		if err != nil {
			done()
			return
		}
		root.Close()
	}
	if a.sessions.probes == nil {
		a.sessions.probes = map[string]*catalogProbe{}
		a.sessions.probeSlots = make(chan struct{}, 4)
	}
	// A selector may request several providers while another device is
	// loading just one. Wait for the intersection and start only missing jobs.
	var jobs []*catalogProbe
	remaining := 0
	complete := func() {
		remaining--
		if !a.peers[p] || !a.caller(p).can("daemon.read") {
			return
		}
		if remaining == 0 {
			done()
		} else if p.wants(providerSnapshotEvent) {
			a.sendProviderSnapshot(p, cwd)
		}
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		t, cfg, ok := a.resolveTool(id)
		if !ok || cfg["enabled"] == false || t.id == "hoplite" && cwd == "" {
			continue
		}
		key := a.catalogKey(id, cwd)
		job := a.sessions.probes[key]
		if job == nil {
			job = &catalogProbe{id: id, key: key, waiters: map[*peer][]func(){}}
			a.sessions.probes[key] = job
			jobs = append(jobs, job)
		}
		remaining++
		job.waiters[p] = append(job.waiters[p], complete)
	}
	if remaining == 0 {
		done()
	}
	// Keep CLI concurrency bounded across devices. A slow provider must
	// neither consume another's timeout nor hide a completed catalog.
	slots := a.sessions.probeSlots
	for _, job := range jobs {
		a.sessions.group.Go(func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-a.sessions.ctx.Done():
				return
			}
			ctx, cancel := context.WithTimeout(a.sessions.ctx, 20*time.Second)
			defer cancel()
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.sessions.probes[job.key] == job {
				a.runCatalogProbe(ctx, job, cwd)
				if a.sessions.probes[job.key] == job {
					delete(a.sessions.probes, job.key)
				}
			}
			for _, callbacks := range job.waiters {
				for _, fn := range callbacks {
					fn()
				}
			}
		})
	}
}

func (a *access) runCatalogProbe(ctx context.Context, job *catalogProbe, cwd string) {
	id, key := job.id, job.key
	if !job.authorized(a) || ctx.Err() != nil {
		return
	}
	t, cfg, ok := a.resolveTool(id)
	if !ok {
		return
	}
	launch, e := a.providerLaunch(id)
	if e != nil {
		return
	}
	dir := cwd
	if dir == "" {
		dir = profileHome(a.home, id, cfg)
	}
	a.mu.Unlock()
	catalog, err := probeTool(ctx, launch, dir, t.id)
	a.mu.Lock()
	if a.sessions.probes[key] != job || !job.authorized(a) {
		return
	}
	if _, current, valid := a.resolveTool(id); !valid || !reflect.DeepEqual(cfg, current) {
		return
	}
	if a.sessions.catalogs == nil {
		a.sessions.catalogs = map[string]toolCatalog{}
	}
	prev := a.sessions.catalogs[key]
	if err != nil {
		prev.failure = "Catalog refresh failed for " + t.label
		a.sessions.catalogs[key] = prev
		return
	}
	if len(catalog.models) > 0 {
		if key == id {
			a.saveToolCatalog(id, catalog)
		}
	} else if catalog.models != nil || t.id == "opencode" {
		// A successful empty snapshot supersedes the last connected account.
		// Transport failures return above and keep its last known catalog.
		if key == id {
			a.forgetToolCatalog(id)
		}
	} else {
		catalog.models = prev.models
	}
	a.sessions.catalogs[key] = catalog
}
func probeTool(ctx context.Context, launch launchProvider, dir, base string) (toolCatalog, error) {
	c, e := launch(ctx, dir, nil)
	if e != nil {
		return toolCatalog{}, e
	}
	defer c.close()
	if _, _, ok := nativeModes(c.protocol); ok {
		return c.nativeCatalog()
	}
	if c.protocol == "MSP" {
		if e = c.initMSP(); e != nil {
			return toolCatalog{}, e
		}
		data, e := c.request("model/list", result{}, nil)
		if e != nil {
			return toolCatalog{}, e
		}
		out := toolCatalog{modes: museModes, mode: "onRequest", models: initialModels(data["models"])}
		for _, raw := range array(data["models"]) {
			m := object(raw)
			if str(m["modelId"]) == "" {
				continue
			}
			item := result{"id": m["modelId"], "label": str(m["displayLabel"]), "isDefault": m["isDefault"] == true}
			var levels []result
			for _, x := range array(m["variants"]) {
				if str(x) != "" {
					levels = append(levels, result{"id": x, "label": x})
				}
			}
			if len(levels) > 0 {
				item["thinkingOptions"] = levels
			}
			if str(m["defaultReasoningEffort"]) != "" {
				item["defaultThinkingOptionId"] = m["defaultReasoningEffort"]
			}
			out.models = append(out.models, item)
		}
		return out, nil
	}
	if _, e = c.openTool(result{"cwd": dir, "provider": base}); e != nil {
		return toolCatalog{}, e
	}
	out := acpCatalog(c.catalog)
	if base == "goose" {
		if models, e := c.gooseModels(); e == nil && models != nil {
			out.models = models
		}
	}
	return out, nil
}

func (c *codexProcess) gooseModels() ([]result, error) {
	data, e := c.request("_goose/unstable/providers/list", result{"providerIds": []string{}}, nil)
	if e != nil {
		return nil, e
	}
	if array(data["entries"]) == nil {
		return nil, errors.New("Invalid goose provider list")
	}
	rows := []result{}
	for _, raw := range array(data["entries"]) {
		entry := object(raw)
		if entry["configured"] != true || str(entry["providerId"]) == "" {
			continue
		}
		for _, model := range array(entry["models"]) {
			m := object(model)
			if str(m["id"]) != "" {
				rows = append(rows, result{"id": str(entry["providerId"]) + "/" + str(m["id"]), "label": str(m["name"]), "description": str(entry["providerName"])})
			}
		}
	}
	return rows, nil
}
func (c *codexProcess) selectGoose(session, value string) error {
	provider, model, _ := strings.Cut(value, "/")
	rows, e := c.gooseModels()
	if e != nil {
		return e
	}
	if !slices.ContainsFunc(rows, func(row result) bool { return row["id"] == value }) {
		return errors.New("Unknown goose provider/model")
	}
	for _, pair := range [][2]string{{"provider", provider}, {"model", model}} {
		if _, e := c.request("session/set_config_option", result{"sessionId": session, "configId": pair[0], "value": pair[1]}, nil); e != nil {
			return e
		}
	}
	return nil
}

func (c *codexProcess) nativeCatalog() (toolCatalog, error) {
	modes, mode, _ := nativeModes(c.protocol)
	out := toolCatalog{modes: modes, mode: mode}
	add := func(id, label string) {
		if id == "" {
			return
		}
		if label == "" {
			label = id
		}
		out.models = append(out.models, result{"id": id, "label": label})
	}
	if c.openCode != nil {
		if catalog, supported, err := c.openCode.v2Catalog(out); supported {
			return catalog, err
		}
		var data result
		if e := c.openCode.call("/provider", nil, &data); e != nil {
			return out, e
		}
		return openCodeCatalog(data, out)
	}
	frame := result{"type": "get_available_models"}
	if c.protocol == "claude" {
		frame = result{"subtype": "initialize"}
	}
	data, e := c.exchange(frame)
	if e != nil {
		return out, e
	}
	out.models = initialModels(data["models"])
	for _, raw := range array(data["models"]) {
		model := object(raw)
		if c.protocol == "claude" {
			add(str(model["value"]), str(model["displayName"]))
		} else if str(model["provider"]) != "" && str(model["id"]) != "" {
			add(str(model["provider"])+"/"+str(model["id"]), str(model["name"]))
		}
	}
	return out, nil
}

// OpenCode also lists console-managed API providers outside "connected".
// These are catalog entries, not a claim that an account is signed in.
func openCodeCatalog(data result, out toolCatalog) (toolCatalog, error) {
	providers, ok := data["all"].([]any)
	if !ok {
		return out, errors.New("Invalid OpenCode provider catalog")
	}
	connected := array(data["connected"])
	accessible := false
	for _, raw := range providers {
		v := object(raw)
		provider := str(v["id"])
		if provider == "" || (v["source"] != "api" && !slices.Contains(connected, any(provider))) {
			continue
		}
		accessible = true
		models := object(v["models"])
		for _, key := range slices.Sorted(maps.Keys(models)) {
			m := object(models[key])
			if key == "" || m == nil {
				continue
			}
			id := provider + "/" + key
			label := str(m["name"])
			if label == "" {
				label = id
			}
			out.models = append(out.models, result{"id": id, "label": label})
		}
	}
	if !accessible {
		out.failure = "OpenCode reports no connected providers. Check the provider configuration in this host's OpenCode profile."
	} else if len(out.models) == 0 {
		out.failure = "OpenCode reported no models for this profile."
	}
	return out, nil
}
