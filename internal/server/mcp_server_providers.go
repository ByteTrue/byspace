package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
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
	return r.s.queries().providerEntries()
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
	rawModels, err := r.s.queries().providerModels(ctx, providerID, "")
	if err != nil {
		return nil, err
	}
	if len(rawModels) == 0 && status != "ready" {
		if message, _ := entry["error"].(string); strings.TrimSpace(message) != "" {
			return nil, fmt.Errorf("%s", message)
		}
		return nil, fmt.Errorf("Provider '%s' is not available", providerID)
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
	profiles, err := r.s.queries().agentProfiles("")
	if err != nil {
		if strings.Contains(err.Error(), "invalid Agent profiles") {
			return nil, err
		}
		return nil, fmt.Errorf("invalid Agent profiles: %w", err)
	}
	out := make([]any, 0, len(profiles))
	for _, profile := range profiles {
		entry := mcpMapStringAny(profile)
		if entry == nil {
			entry = map[string]any{}
		}
		delete(entry, "hasSystemPrompt")
		if strings.TrimSpace(profile.SystemPrompt) == "" {
			delete(entry, "systemPrompt")
		}
		out = append(out, entry)
	}
	return map[string]any{"profiles": out}, nil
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
	spec, _, err := r.s.queries().configuredProvider(providerID)
	if err != nil {
		return nil, err
	}
	modelID := ""
	if selectedModel != nil {
		modelID, _ = selectedModel.(string)
	}
	defs := providers.ProviderFeaturesForSpec(spec, modelID)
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

func (r *mcpServerRuntime) mcpListPendingPermissions() map[string]any {
	return r.s.queries().pendingPermissions()
}
