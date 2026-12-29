package server

import (
	"maps"
	"sync"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Provider RPC IDs can repeat even within a session. Only expose an occurrence
// handle. A response must claim that exact occurrence before calling the adapter.
// Provider callbacks may be synchronous, so this lock never spans adapter I/O.
type permissionOccurrences struct {
	mu   sync.Mutex
	live map[string]*permissionOccurrence
}
type permissionOccurrence struct {
	handle  string
	request map[string]any
	claimed bool
}

func (o *permissionOccurrences) project(request map[string]any) map[string]any {
	raw, _ := request["id"].(string)
	if raw == "" {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.live == nil {
		o.live = make(map[string]*permissionOccurrence)
	}
	entry := o.live[raw]
	if entry == nil || !sdk.SamePermission(entry.request, request) {
		entry = &permissionOccurrence{handle: newAgentID(), request: request}
		o.live[raw] = entry
	}

	view := maps.Clone(request)
	view["id"] = entry.handle
	return view
}

func (mp *managedAgent) pendingCard(raw string) map[string]any {
	for _, p := range mp.session.PendingPermissions() {
		if p["id"] == raw {
			return p
		}
	}
	return nil
}

func (mp *managedAgent) extensionPermission(request map[string]any) map[string]any {
	if request == nil {
		return nil
	}
	raw, _ := request["id"].(string)
	return mp.permissions.project(mp.pendingCard(raw))
}

func (mp *managedAgent) visiblePermissions() []map[string]any {
	pending := mp.session.PendingPermissions()
	visible := make([]map[string]any, 0, len(pending))
	for _, request := range pending {
		if view := mp.permissions.project(request); view != nil {
			visible = append(visible, view)
		}
	}
	return visible
}

func (o *permissionOccurrences) claim(raw, handle string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	current := o.live[raw]
	if current == nil || current.handle != handle || current.claimed {
		return false
	}
	current.claimed = true
	return true
}

// Resolution notifications close the public occurrence. Adapter metadata and
// native error messages belong to the provider and are never echoed.
func permissionResolution(value any) map[string]any {
	response, _ := value.(map[string]any)
	if response["behavior"] == "allow" {
		return map[string]any{"behavior": "allow"}
	}
	return map[string]any{"behavior": "deny"}
}

func (o *permissionOccurrences) finish(raw, handle string, retry bool) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	entry := o.live[raw]
	if entry == nil || handle != "" && entry.handle != handle {
		return ""
	}
	if retry {
		entry.claimed = false
	} else {
		delete(o.live, raw)
	}
	return entry.handle
}
