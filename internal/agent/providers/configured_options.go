package providers

import (
	"fmt"
	"strings"
)

func effectiveLaunchConfig(cfg LaunchConfig) (LaunchConfig, error) {
	p, err := resolveLaunchEntry(cfg.Provider, cfg.ProviderConfig)
	if err != nil {
		return cfg, err
	}
	options, err := effectiveOptions(p.spec, p.config, cfg.ProviderOptions)
	if err != nil {
		return cfg, err
	}
	cfg.FeatureValues = EffectiveProviderFeatureValues(p.spec, options, cfg.FeatureValues, cfg.ProviderOptions)
	cfg.ProviderOptions = options
	return cfg, nil
}

// EffectiveProviderOptions is a disposable native view. Callers persist the original options,
// never this result. Config is an entry from EffectiveProviderConfigs; own is raw Agent input.
// ACP params remain host configuration, not session option defaults.
func EffectiveProviderOptions(provider string, config, own map[string]any) (map[string]any, error) {
	p, err := resolveLaunchEntry(provider, config)
	if err != nil {
		return nil, err
	}
	return effectiveOptions(p.spec, p.config, own)
}

func effectiveOptions(spec ProviderSpec, config, own map[string]any) (map[string]any, error) {
	var defaults map[string]any
	if spec.Protocol != "acp" {
		raw := configuredOptions(config)
		if raw != nil {
			var ok bool
			defaults, ok = raw.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("provider %q options must be an object", spec.ID)
			}
		}
	}
	options := mergeProviderOptions(normalizeNativeOptions(spec.Protocol, defaults), normalizeNativeOptions(spec.Protocol, own))
	if err := validateProviderOptions(spec, options); err != nil {
		return nil, err
	}
	return options, nil
}

func validateProviderOptions(spec ProviderSpec, options map[string]any) error {
	for key, value := range options {
		root, _, _ := strings.Cut(key, ".")
		switch root {
		case "command", "args", "env", "cwd", "model", "provider", "commandOverride", "modeId", "mode", "thinkingOptionId", "permissionMode", "permission_mode", "systemPrompt", "prompt", "sessionId", "sessionHandle", "resume", "applyResumeOverrides", "noSession", "homeDir", "providerConfig", "featureValues", "hooks", "mcpServers", "mcp_servers", "model_providers", "clientCapabilities", "client_capabilities", "toolPolicy", "protectedPaths", "disableTools", "allowDangerouslySkipPermissions", "allowBypassPermissions":
			return fmt.Errorf("provider %q option %q is owned by the host", spec.ID, key)
		case "model_provider", "modelProvider", "providerID":
			if key != root {
				return fmt.Errorf("provider %q option %q is an owned identity namespace", spec.ID, key)
			}
		}
		if value == nil {
			continue
		}
		switch key {
		case "modelProvider", "model_provider", "providerID":
			text, ok := value.(string)
			if !ok || strings.TrimSpace(text) == "" || strings.ContainsRune(text, 0) {
				return invalidProviderOption(spec.ID, key, "a nonblank string")
			}
		}
	}
	if adapter, ok := DriverForProtocol(spec.Protocol); ok {
		if err := adapter.ValidateOptions(spec, options); err != nil {
			return err
		}
	}
	return nil
}

func invalidProviderOption(provider, key, kind string) error {
	return fmt.Errorf("provider %q option %s must be %s", provider, key, kind)
}

func validateStringArray(provider, key string, value any) error {
	if value == nil {
		return nil
	}
	switch values := value.(type) {
	case []string:
		for _, text := range values {
			if strings.TrimSpace(text) == "" {
				return invalidProviderOption(provider, key, "an array of nonblank strings")
			}
		}
		return nil
	case []any:
		for _, item := range values {
			text, ok := item.(string)
			if !ok || strings.TrimSpace(text) == "" {
				return invalidProviderOption(provider, key, "an array of nonblank strings")
			}
		}
		return nil
	default:
		return invalidProviderOption(provider, key, "an array of nonblank strings")
	}
}

// launchFeatureValue keeps an explicit per-agent reset above a configured default.
func launchFeatureValue(cfg LaunchConfig, key string) (any, bool) {
	if value, present := cfg.FeatureValues[key]; present {
		return value, true
	}
	value, present := cfg.ProviderOptions[key]
	return value, present
}

// EffectiveProviderFeatureValues maps only controls consumed by the adapter. ACP capability
// grants never enter this path. A present nil or false remains a reset, not an omitted preference.
// The last two maps must be raw Agent input: explicit providerOptions wins over legacy featureValues.
func EffectiveProviderFeatureValues(spec ProviderSpec, options, own, ownOptions map[string]any) map[string]any {
	var keys []string
	if adapter, ok := DriverForProtocol(spec.Protocol); ok {
		keys = adapter.FeatureKeys()
	}
	defaults := map[string]any{}
	for _, key := range keys {
		if value, present := options[key]; present {
			defaults[key] = value
		}
	}
	values := mergeProviderOptions(defaults, normalizeNativeOptions(spec.Protocol, own))
	ownOptions = normalizeNativeOptions(spec.Protocol, ownOptions)
	for _, key := range keys {
		if value, present := ownOptions[key]; present {
			values[key] = cloneOptionValue(value)
		}
	}
	if adapter, ok := DriverForProtocol(spec.Protocol); ok {
		values = adapter.NormalizeFeatureValues(values)
	}
	return values
}

// Canonicalize within each layer before inheritance; a null selector clears lower aliases too.
func normalizeModelSelectors(options map[string]any) map[string]any {
	for _, key := range []string{"modelProvider", "model_provider", "providerID"} {
		if value, present := options[key]; present {
			normalized := mergeProviderOptions(nil, options)
			delete(normalized, "model_provider")
			delete(normalized, "providerID")
			normalized["modelProvider"] = value
			return normalized
		}
	}
	return options
}

// FeaturesWithValues overlays the effective view without changing shared spec definitions.
// Null resets to the control's native default; omission leaves configured defaults in place.
func FeaturesWithValues(features []FeatureDefinition, values map[string]any) []FeatureDefinition {
	if features == nil {
		return nil
	}
	result := make([]FeatureDefinition, len(features))
	copy(result, features)
	for i := range result {
		if value, present := values[result[i].ID]; present && value != nil {
			if result[i].ID == "service_tier" {
				requested, _ := value.(string)
				value = "default"
				for _, option := range result[i].Options {
					if option.ID == requested {
						value = option.ID
						break
					}
					if requested == "fast" && strings.EqualFold(option.Label, "Fast") {
						value = option.ID
					}
				}
			}
			result[i].DefaultValue = value
		}
	}
	return result
}

func configuredOptions(config map[string]any) any {
	if options := config["options"]; options != nil {
		return options
	}
	return config["params"]
}

func mergeProviderOptions(base, own map[string]any) map[string]any {
	if base == nil && own == nil {
		return nil
	}
	merged := make(map[string]any, len(base)+len(own))
	for key, value := range base {
		merged[key] = cloneOptionValue(value)
	}
	for key, value := range own {
		previous, previousObject := merged[key].(map[string]any)
		next, nextObject := value.(map[string]any)
		if previousObject && nextObject {
			merged[key] = mergeProviderOptions(previous, next)
		} else {
			merged[key] = cloneOptionValue(value)
		}
	}
	return merged
}

func cloneOptionValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return mergeProviderOptions(nil, value)
	case []any:
		cloned := make([]any, len(value))
		for i, item := range value {
			cloned[i] = cloneOptionValue(item)
		}
		return cloned
	case []string:
		return append([]string{}, value...)
	default:
		return value
	}
}
