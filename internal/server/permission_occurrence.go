package server

import (
	"maps"
	"sync"
)

// Provider RPC IDs can repeat even within a session. Only expose an occurrence
// handle. A response must claim that exact occurrence before calling the adapter.
// Provider callbacks may be synchronous, so this lock never spans adapter I/O.
type permissionOccurrences struct {
	mu   sync.Mutex
	live map[string]*permissionOccurrence
}
type permissionOccurrence struct {
	handle    string
	announced bool
	claimed   bool
}

func (o *permissionOccurrences) project(request map[string]any, announced bool) map[string]any {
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
	if entry == nil || (announced && entry.announced) {
		entry = &permissionOccurrence{handle: newAgentID()}
		o.live[raw] = entry
	}
	entry.announced = entry.announced || announced
	view := maps.Clone(request)
	view["id"] = entry.handle
	return view
}

func (mp *managedAgent) visiblePermissions() []map[string]any {
	pending := mp.session.PendingPermissions()
	visible := make([]map[string]any, 0, len(pending))
	for _, request := range pending {
		if view := mp.permissions.project(request, false); view != nil {
			visible = append(visible, view)
		}
	}
	return visible
}

func (o *permissionOccurrences) claim(raw, handle string, currentAccess func() bool) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	current := o.live[raw]
	if current == nil || current.handle != handle || current.claimed || !currentAccess() {
		return false
	}
	current.claimed = true
	return true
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
