package providers

import (
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// BuildSnapshotEntries builds the `entries` array for `provider.snapshot.get.response`,
// including the 4 built-in providers plus any custom/derived providers configured in config.json.
//
// discoverCatalog is called only for an enabled provider whose binary resolved, and may be nil.
// Runtime metadata wins over the static spec list; a failed or empty probe keeps the configured fallback.
func BuildSnapshotEntries(discoverCatalog func(providerID string) ProviderCatalog, piCommandOverride string, customProviders map[string]any) []map[string]any {
	return buildSnapshotEntries(discoverCatalog, piCommandOverride, customProviders, nil, isProviderLaunchAvailable, ClaudeModelsWithSettings)
}

// BuildSnapshotEntriesFor probes only the requested providers, leaving unrelated entries to the caller's cache.
func BuildSnapshotEntriesFor(discoverCatalog func(providerID string) ProviderCatalog, piCommandOverride string, customProviders map[string]any, only []string) []map[string]any {
	return buildSnapshotEntries(discoverCatalog, piCommandOverride, customProviders, only, isProviderLaunchAvailable, ClaudeModelsWithSettings)
}

// BuildSnapshotMetadata uses executable presence and local settings without executing provider commands.
// It supplies a preliminary catalog while runtime discovery runs independently.
func BuildSnapshotMetadata(piCommandOverride string, customProviders map[string]any) []map[string]any {
	claudeModels := func(cfg map[string]any) []sdk.CatalogModel {
		return ClaudeModelsWithSettingsVersion(cfg, "", map[string]struct{}{})
	}
	effective := EffectiveProviderConfigs(customProviders)
	entries := buildSnapshotEntries(nil, piCommandOverride, effective, nil, isProviderLaunchAvailable, claudeModels)
	for _, entry := range entries {
		id, _ := entry["provider"].(string)
		config, _ := effective[id].(map[string]any)
		spec, _, err := ProviderSpecForLaunch(id, config)
		if err != nil || !HasDynamicModes(spec) {
			continue
		}
		// Only explicit ACP overrides of the core built-ins have an accepted placeholder
		// metadata shape. Other dynamic providers stay unknown until their workspace session
		// advertises models and modes; explicit empty runtime inventories remain explicit.
		if spec.genericACP && configStringField(config, "extends") == "acp" && isCoreBuiltinProvider(id) {
			continue
		}
		delete(entry, "models")
		delete(entry, "modes")
	}
	return entries
}

func buildSnapshotEntries(discoverCatalog func(providerID string) ProviderCatalog, piCommandOverride string, customProviders map[string]any, only []string, available func(LaunchConfig) bool, claudeModels func(map[string]any) []sdk.CatalogModel) []map[string]any {
	customProviders = EffectiveProviderConfigs(customProviders)
	selected := func(id string) bool { return len(only) == 0 || slices.Contains(only, id) }
	now := time.Now().UTC().Format(time.RFC3339Nano)
	builtins := append(BuiltinProviders(), registeredTestProviders()...)
	entries := make([]map[string]any, 0, len(builtins)+len(customProviders))
	catalog := snapshotBuilder{now: now, piCommand: piCommandOverride, discover: discoverCatalog, available: available, claudeModels: claudeModels}
	for _, spec := range builtins {
		if selected(spec.ID) {
			cfg, _ := customProviders[spec.ID].(map[string]any)
			entries = append(entries, catalog.entry(spec.ID, cfg, "builtin"))
		}
	}
	for id, raw := range customProviders {
		if !selected(id) || IsKnownProvider(id) {
			continue
		}
		if cfg, ok := raw.(map[string]any); ok {
			entries = append(entries, catalog.entry(id, cfg, "custom"))
		}
	}
	return entries
}

type snapshotBuilder struct {
	now          string
	piCommand    string
	discover     func(string) ProviderCatalog
	available    func(LaunchConfig) bool
	claudeModels func(map[string]any) []sdk.CatalogModel
}

func (b snapshotBuilder) entry(id string, cfg map[string]any, source string) map[string]any {
	launch := LaunchConfig{Provider: id, ProviderConfig: cfg, PiCommand: b.piCommand}
	spec, _, _, err := ProviderCommandForLaunch(launch)
	if spec.ID == "" {
		spec = applySpecOverrides(ProviderSpec{}, id, cfg, nil)
	}
	// Enabled is a user preference, not executable availability: even an uninstalled
	// provider can have history to import.
	enabled := cfg["enabled"] != false
	entry := withShownModels(map[string]any{
		"provider": id, "label": spec.Label, "description": spec.Description, "source": source,
		"status": "unavailable", "enabled": enabled, "fetchedAt": b.now,
		"supportsChief": spec.SupportsChief(), "defaultModeId": spec.DefaultModeID,
	}, cfg)
	if err != nil {
		entry["status"] = "error"
		entry["error"] = err.Error()
		return entry
	}
	scripted := spec.Protocol == sdk.ProtocolMockNative || (id == MockSlowProviderID && source == "builtin" && !spec.genericACP)
	if !enabled || (!scripted && !b.available(launch)) {
		return entry
	}
	entry["status"] = "ready"
	models, modes := spec.Models, spec.Modes
	modesKnown := !HasDynamicModes(spec) || b.discover == nil || (spec.Protocol == sdk.ProtocolACP && !spec.genericACP && len(spec.Modes) > 0)
	if !scripted && !hasConfiguredCatalog(spec, cfg) {
		var observed ProviderCatalog
		if b.discover != nil {
			observed = b.discover(id)
		} else if spec.Protocol == sdk.ProtocolClaudeStream {
			observed.Models, observed.ModelsProvided = b.claudeModels(cfg), true
		}
		if observed.Error != "" {
			entry["status"], entry["error"] = "error", observed.Error
			// Claude and Pi can supply a fallback alongside a probe error.
			if spec.Protocol != sdk.ProtocolClaudeStream && !(spec.Protocol == sdk.ProtocolPiRPC && len(observed.Models) > 0) {
				return entry
			}
		}
		if observed.ModelsProvided || len(observed.Models) > 0 {
			models = MergeProviderModels(id, cfg, observed.Models)
		}
		if observed.ModesProvided || len(observed.Modes) > 0 {
			modes, modesKnown = observed.Modes, true
		}
		if observed.DefaultModeID != "" {
			entry["defaultModeId"] = observed.DefaultModeID
		}
	}
	entry["models"] = models
	if modesKnown {
		entry["modes"] = DecorateModes(modes, spec.Modes)
	}
	return entry
}

// Only native runtimes with static modes can supply a complete configured catalog.
// OpenCode agents and explicit ACP overrides still negotiate their modes at runtime.
func hasConfiguredCatalog(spec ProviderSpec, cfg map[string]any) bool {
	if HasDynamicModes(spec) || configStringField(cfg, "extends") == "acp" {
		return false
	}
	return len(spec.Modes) > 0 && len(catalogModelsFromConfig(cfg["models"], spec.ID)) > 0
}

func withShownModels(entry map[string]any, cfg map[string]any) map[string]any {
	if shown := shownModelsFromConfig(cfg); len(shown) > 0 {
		entry["shownModels"] = shown
	}
	return entry
}

func shownModelsFromConfig(cfg map[string]any) []string {
	if cfg == nil {
		return nil
	}
	raw := cfg["shownModels"]
	if raw == nil {
		return nil
	}
	seen := make(map[string]bool)
	out := make([]string, 0)
	add := func(id string) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || seen[trimmed] {
			return
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	switch list := raw.(type) {
	case []string:
		for _, id := range list {
			add(id)
		}
	case []any:
		for _, item := range list {
			if id, ok := item.(string); ok {
				add(id)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
