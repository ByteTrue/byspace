package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func mcpJSONRoundTrip(value any) any {
	if value == nil {
		return nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var out any
	if err := json.Unmarshal(encoded, &out); err != nil {
		return nil
	}
	return out
}

func mcpJSONSlice(value any) []any {
	switch out := mcpJSONRoundTrip(value).(type) {
	case []any:
		return out
	case nil:
		return []any{}
	default:
		return []any{out}
	}
}

func (r *mcpServerRuntime) mcpProviderEntries() []map[string]any {
	s := r.s
	catalog := s.buildCatalog(s.store.LoadDaemonConfig(), nil)
	if catalog == nil {
		return nil
	}
	return catalog.entries
}

func mcpFindProviderEntry(entries []map[string]any, providerID string) map[string]any {
	for _, entry := range entries {
		if id, _ := entry["provider"].(string); id == providerID {
			return entry
		}
	}
	return nil
}

func mcpProviderEnabled(entry map[string]any) bool {
	if enabled, ok := entry["enabled"].(bool); ok {
		return enabled
	}
	return true
}

func mcpProviderStatus(entry map[string]any) string {
	status, _ := entry["status"].(string)
	if status == "ready" {
		return "available"
	}
	return status
}

func mcpProviderSummary(entry map[string]any) map[string]any {
	id, _ := entry["provider"].(string)
	label, _ := entry["label"].(string)
	if strings.TrimSpace(label) == "" {
		label = id
	}
	description, _ := entry["description"].(string)
	modes := mcpJSONSlice(entry["modes"])
	out := map[string]any{
		"id":          id,
		"label":       label,
		"description": description,
		"enabled":     mcpProviderEnabled(entry),
		"modes":       modes,
		"status":      mcpProviderStatus(entry),
	}
	if message, _ := entry["error"].(string); strings.TrimSpace(message) != "" {
		out["error"] = message
	}
	return out
}

func (r *mcpServerRuntime) mcpListProviders() (map[string]any, error) {
	entries := r.mcpProviderEntries()
	providersList := make([]any, 0, len(entries))
	for _, entry := range entries {
		providersList = append(providersList, mcpProviderSummary(entry))
	}
	return map[string]any{"providers": providersList}, nil
}

func (r *mcpServerRuntime) mcpProviderReadyEntry(providerID string, inspect bool) (map[string]any, error) {
	entries := r.mcpProviderEntries()
	entry := mcpFindProviderEntry(entries, providerID)
	if entry == nil {
		return nil, fmt.Errorf("Provider %s is not configured", providerID)
	}
	if !mcpProviderEnabled(entry) {
		return nil, fmt.Errorf("Provider '%s' is disabled", providerID)
	}
	status, _ := entry["status"].(string)
	if status != "ready" {
		if message, _ := entry["error"].(string); strings.TrimSpace(message) != "" {
			return nil, fmt.Errorf("%s", message)
		}
		if inspect {
			return nil, fmt.Errorf("Provider '%s' is unavailable", providerID)
		}
		return nil, fmt.Errorf("Provider '%s' is not available", providerID)
	}
	return entry, nil
}

func (r *mcpServerRuntime) mcpListModels(ctx context.Context, input map[string]any) (map[string]any, error) {
	providerID := strings.TrimSpace(mcpStringField(input, "provider"))
	if providerID == "" {
		return nil, fmt.Errorf("provider is required")
	}
	entries := r.mcpProviderEntries()
	entry := mcpFindProviderEntry(entries, providerID)
	if entry == nil {
		return nil, fmt.Errorf("Provider %s is not configured", providerID)
	}
	if !mcpProviderEnabled(entry) {
		return nil, fmt.Errorf("Provider '%s' is disabled", providerID)
	}
	status, _ := entry["status"].(string)
	rawModels := mcpJSONSlice(entry["models"])
	if status != "ready" || len(rawModels) == 0 {
		// An enabled provider whose CLI is not installed still advertises its static or
		// configured catalog, mirroring list_provider_models_request.
		spec, _, specErr := providers.ProviderSpecForLaunch(providerID, r.s.providerConfigFor(providerID))
		if specErr != nil {
			return nil, specErr
		}
		rawModels = mcpJSONSlice(spec.Models)
		if len(rawModels) == 0 && status != "ready" {
			if message, _ := entry["error"].(string); strings.TrimSpace(message) != "" {
				return nil, fmt.Errorf("%s", message)
			}
			return nil, fmt.Errorf("Provider '%s' is not available", providerID)
		}
	}
	models := make([]any, 0, len(rawModels))
	for _, raw := range rawModels {
		model, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if selectable, present := model["isSelectable"]; present {
			if flag, ok := selectable.(bool); ok && !flag {
				continue
			}
		}
		if existing, _ := model["provider"].(string); strings.TrimSpace(existing) == "" {
			model["provider"] = providerID
		}
		models = append(models, model)
	}
	return map[string]any{
		"provider": providerID,
		"models":   models,
	}, nil
}

func (r *mcpServerRuntime) mcpListProfiles() (map[string]any, error) {
	raw := r.s.store.LoadDaemonConfig()["agentProfiles"]
	if raw == nil {
		return map[string]any{"profiles": []any{}}, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid Agent profiles: %w", err)
	}
	profiles := make([]any, 0)
	if entries, ok := raw.(map[string]any); ok {
		keys := make([]string, 0, len(entries))
		for key := range entries {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var all map[string]map[string]any
		if err := json.Unmarshal(data, &all); err != nil {
			return nil, fmt.Errorf("invalid Agent profiles: %w", err)
		}
		for _, key := range keys {
			entry := all[key]
			if entry == nil {
				entry = map[string]any{}
			}
			normalizeMCPProfile(entry, key)
			profiles = append(profiles, entry)
		}
		return map[string]any{"profiles": profiles}, nil
	}
	var list []map[string]any
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("invalid Agent profiles: %w", err)
	}
	for _, profile := range list {
		normalizeMCPProfile(profile, "")
		profiles = append(profiles, profile)
	}
	return map[string]any{"profiles": profiles}, nil
}

func normalizeMCPProfile(profile map[string]any, key string) {
	if profile == nil {
		return
	}
	id, _ := profile["id"].(string)
	name, _ := profile["name"].(string)
	id = firstNonEmptyTrimmed(id, key)
	name = firstNonEmptyTrimmed(name, key)
	profile["id"] = id
	profile["name"] = name
	if _, exists := profile["provider"]; !exists {
		profile["provider"] = ""
	}
	delete(profile, "hasSystemPrompt")
	if value, ok := profile["systemPrompt"].(string); ok && strings.TrimSpace(value) == "" {
		delete(profile, "systemPrompt")
	}
	if value, ok := profile["notes"].(string); ok && strings.TrimSpace(value) == "" {
		delete(profile, "notes")
	}
}

func mcpParseProviderModel(input string) (string, string, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", "", fmt.Errorf("provider is required")
	}
	slash := strings.Index(trimmed, "/")
	if slash == -1 {
		return trimmed, "", nil
	}
	provider := strings.TrimSpace(trimmed[:slash])
	model := strings.TrimSpace(trimmed[slash+1:])
	if provider == "" || model == "" {
		return "", "", fmt.Errorf("provider must be <provider> or <provider>/<model>")
	}
	return provider, model, nil
}

func mcpFeatureValue(def providers.FeatureDefinition, overrides map[string]any) any {
	if overrides != nil {
		if value, exists := overrides[def.ID]; exists {
			return value
		}
	}
	if def.DefaultValue == nil {
		if def.Kind == "select" {
			return nil
		}
		return false
	}
	return def.DefaultValue
}

func mcpFeaturePayload(def providers.FeatureDefinition, overrides map[string]any) map[string]any {
	kind := strings.TrimSpace(def.Kind)
	if kind == "" {
		kind = "toggle"
	}
	label := strings.TrimSpace(def.Label)
	if label == "" {
		label = def.ID
	}
	value := mcpFeatureValue(def, overrides)
	if kind == "toggle" {
		if _, ok := value.(bool); !ok {
			value = false
		}
	} else if kind == "select" {
		if value != nil {
			if _, ok := value.(string); !ok {
				value = fmt.Sprint(value)
			}
		}
	}
	feature := map[string]any{
		"type":  kind,
		"id":    def.ID,
		"label": label,
		"value": value,
	}
	if desc := strings.TrimSpace(def.Description); desc != "" {
		feature["description"] = desc
	}
	return feature
}

func (r *mcpServerRuntime) mcpInspectProvider(ctx context.Context, input map[string]any) (map[string]any, error) {
	s := r.s
	providerInput, _ := input["provider"].(string)
	providerID, inputModel, err := mcpParseProviderModel(providerInput)
	if err != nil {
		return nil, err
	}
	if _, err := r.mcpResolveCwd(ctx, input); err != nil {
		return nil, err
	}
	entries := r.mcpProviderEntries()
	entry := mcpFindProviderEntry(entries, providerID)
	if entry == nil {
		return nil, fmt.Errorf("Provider %s is not configured", providerID)
	}
	if !mcpProviderEnabled(entry) {
		return nil, fmt.Errorf("Provider '%s' is disabled", providerID)
	}
	summary := mcpProviderSummary(entry)
	var settings map[string]any
	if raw, ok := input["settings"].(map[string]any); ok {
		settings = raw
	}
	selectedModel := any(nil)
	if settings != nil {
		if model, ok := settings["model"].(string); ok && strings.TrimSpace(model) != "" {
			selectedModel = strings.TrimSpace(model)
		}
	}
	if selectedModel == nil && inputModel != "" {
		selectedModel = inputModel
	}
	var featureOverrides map[string]any
	if settings != nil {
		featureOverrides, _ = settings["features"].(map[string]any)
	}
	spec, _, err := s.resolveConfiguredProvider(providerID)
	if err != nil {
		return nil, err
	}
	modelID := ""
	if selectedModel != nil {
		modelID, _ = selectedModel.(string)
	}
	defs := providers.ProviderFeaturesForSpec(spec, providerID, modelID)
	features := make([]any, 0, len(defs))
	for _, def := range defs {
		features = append(features, mcpFeaturePayload(def, featureOverrides))
	}
	modes := mcpJSONSlice(entry["modes"])
	if len(modes) == 0 {
		modes = mcpJSONSlice(spec.Modes)
	}
	label := summary["label"]
	description := summary["description"]
	return map[string]any{
		"provider":      providerID,
		"label":         label,
		"description":   description,
		"enabled":       summary["enabled"],
		"status":        summary["status"],
		"modes":         modes,
		"selectedModel": selectedModel,
		"features":      features,
	}, nil
}

func sanitizeMCPPermissionRequest(request map[string]any) map[string]any {
	out := make(map[string]any, len(request))
	for key, value := range request {
		if value == nil {
			continue
		}
		out[key] = value
	}
	if id, _ := out["id"].(string); strings.TrimSpace(id) == "" {
		if requestID, _ := request["requestId"].(string); strings.TrimSpace(requestID) != "" {
			out["id"] = requestID
		}
	}
	return out
}

func (r *mcpServerRuntime) mcpListPendingPermissions() map[string]any {
	s := r.s
	s.mu.Lock()
	ids := make([]string, 0, len(s.agents))
	for id := range s.agents {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	sort.Strings(ids)
	permissions := make([]any, 0)
	for _, id := range ids {
		s.mu.Lock()
		mp := s.agents[id]
		s.mu.Unlock()
		if mp == nil || mp.session == nil {
			continue
		}
		pending := mp.session.PendingPermissions()
		if len(pending) == 0 {
			continue
		}
		rec := mp.recordSnapshot()
		if rec.ArchivedAt != nil {
			continue
		}
		payload := s.buildAgentSnapshotPayload(rec)
		status, _ := payload["status"].(string)
		if strings.TrimSpace(status) == "" {
			status = "idle"
		}
		for _, request := range pending {
			if request == nil {
				continue
			}
			permissions = append(permissions, map[string]any{
				"agentId": id,
				"status":  status,
				"request": sanitizeMCPPermissionRequest(request),
			})
		}
	}
	return map[string]any{"permissions": permissions}
}

var _ = store.WorkspaceRecord{}
