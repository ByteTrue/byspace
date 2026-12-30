package daemon

import (
	"crypto/rand"
	"errors"
	"maps"
	"strings"
	"time"
)

// Providers get only the identity of a managed service, never a destination.
// The production registry stays unavailable until a native provider can
// attest listener ownership and revoke access on loss of that ownership.
type ownedService struct{ workspaceID, terminalID string }
type serviceProvider func(string, ownedService) (url string, close func(), err error)
type serviceGrant struct {
	owner   *peer
	service ownedService
	close   func()
	view    result
}

func (a *access) detachService(id string) {
	a.releaseService(id)
	delete(a.scriptRevision, id)
	delete(a.serviceHealth, id)
}
func (a *access) releaseService(id string) {
	if grant, ok := a.exposures[id]; ok {
		delete(a.exposures, id)
		grant.close()
	}
}
func (a *access) releaseServices(p *peer) {
	for id, grant := range a.exposures {
		if grant.owner == p {
			a.releaseService(id)
		}
	}
}
func (a *access) canExpose(p *peer) bool {
	if p == nil || !a.peers[p] || p.account != "owner" || p.ws.link != nil && p.ws.link != a.relay.link {
		return false
	}
	current := a.caller(p)
	return current.can("tunnel.manage") && current.can("workspace.write") && current.can("workspace.read")
}
func (a *access) scriptFor(p *peer, row result) result {
	if grant, ok := a.exposures[str(row["terminalId"])]; ok && grant.owner == p && a.canExpose(p) {
		row = maps.Clone(row)
		row["tunnel"] = grant.view
	}
	return row
}
func (a *access) serviceFrame(p *peer, r scriptRequest) {
	if r.Type == "tunnel.providers.list.request" {
		providers := []result{}
		for _, kind := range []string{"cloudflared", "tailscale-funnel"} {
			label := "Cloudflare Quick Tunnel"
			if kind == "tailscale-funnel" {
				label = "Tailscale Funnel"
			}
			availability := result{"status": "unavailable", "reason": "Verified local service provider unavailable"}
			if a.serviceProvider != nil && a.canExpose(p) {
				availability = result{"status": "available"}
			}
			providers = append(providers, result{"id": kind, "pluginId": kind, "label": label, "availability": availability})
		}
		p.emit("tunnel.providers.list.response", result{"requestId": r.RequestID, "providers": providers})
		return
	}
	out := result{"requestId": r.RequestID, "workspaceId": r.WorkspaceID, "scriptName": r.ScriptName, "error": nil}
	row, e := a.changeService(p, r)
	if e != nil {
		out["error"] = e.Error()
	} else {
		out["script"] = a.scriptFor(p, row)
	}
	p.emit(strings.TrimSuffix(r.Type, "request")+"response", out)
	if e == nil {
		a.scriptsChanged(r.WorkspaceID)
	}
}
func (a *access) changeService(p *peer, r scriptRequest) (result, error) {
	if !a.canExpose(p) {
		return nil, denied
	}
	h := a.scriptHandle(r.WorkspaceID, r.ScriptName)
	if h == nil || h.Info.ExitCode != nil || h.Info.Port == 0 {
		return nil, errors.New("service_not_running")
	}
	id := h.Info.ID
	previous, ok := a.exposures[id]
	if ok && previous.owner != p {
		return nil, denied
	}
	closing := r.Type == "workspace.script.tunnel.close.request"
	if closing {
		a.releaseService(id)
	}
	if _, _, e := a.terminalDirectory(r.WorkspaceID, h.Info.Cwd); e != nil {
		return nil, e
	}
	cfg, e := readScripts(h.Info.Cwd)
	if e != nil || cfg.scripts[r.ScriptName]["type"] != "service" || !a.approved(h.Info.Cwd, r.ScriptName, cfg) || a.scriptRevision[id] != cfg.digest {
		a.releaseService(id)
		return nil, denied
	}
	if !closing {
		if r.ProviderID != "cloudflared" && r.ProviderID != "tailscale-funnel" || a.serviceProvider == nil {
			return nil, errors.New("provider_unavailable")
		}
		if ok {
			return nil, errors.New("service_already_exposed")
		}
		service := ownedService{r.WorkspaceID, id}
		url, stop, e := a.serviceProvider(r.ProviderID, service)
		if e != nil {
			if stop != nil {
				stop()
			}
			return nil, e
		}
		if stop == nil {
			return nil, errors.New("provider_missing_revocation")
		}
		stability := "ephemeral"
		if r.ProviderID == "tailscale-funnel" {
			stability = "stable"
		}
		if a.exposures == nil {
			a.exposures = map[string]serviceGrant{}
		}
		generation := rand.Text()
		a.exposures[id] = serviceGrant{p, service, stop, result{"exposureId": generation, "providerId": r.ProviderID, "state": "ready", "stability": stability, "url": url, "error": nil, "detail": nil}}
		a.watchService(id, generation)
	}
	for _, row := range a.scriptRows(r.WorkspaceID, cfg) {
		if row["scriptName"] == r.ScriptName {
			return row, nil
		}
	}
	return nil, invalid
}

// A positive decision belongs to a single launch and a live session. Re-read
// the private grant even when no client is asking for status.
func (a *access) watchService(id, generation string) {
	time.AfterFunc(time.Second, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		grant, ok := a.exposures[id]
		if !ok || grant.view["exposureId"] != generation {
			return
		}
		h := a.terminals[id]
		if h != nil && h.Info.ExitCode == nil && a.canExpose(grant.owner) {
			cfg, e := readScripts(h.Info.Cwd)
			if e == nil && cfg.digest == a.scriptRevision[id] && a.approved(h.Info.Cwd, h.Info.Name, cfg) {
				a.watchService(id, generation)
				return
			}
		}
		a.releaseService(id)
		a.scriptsChanged(grant.service.workspaceID)
	})
}
