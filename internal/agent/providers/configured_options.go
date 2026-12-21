package providers

import (
	"fmt"
	"strings"
)

func effectiveLaunchConfig(cfg LaunchConfig) (LaunchConfig, error) {
	options, err := EffectiveProviderOptions(cfg.Provider, cfg.ProviderConfig, cfg.ProviderOptions)
	if err != nil {
		return cfg, err
	}
	cfg.FeatureValues = EffectiveProviderFeatureValues(ResolveProviderSpecWithConfig(cfg.Provider, cfg.ProviderConfig), options, cfg.FeatureValues, cfg.ProviderOptions)
	cfg.ProviderOptions = options
	return cfg, nil
}

// EffectiveProviderOptions is a disposable native view. Callers persist the original options,
// never this result. Config is an entry from EffectiveProviderConfigs; own is raw Agent input.
// ACP params remain host configuration, not session option defaults.
func EffectiveProviderOptions(provider string, config, own map[string]any) (map[string]any, error) {
	spec := ResolveProviderSpecWithConfig(provider, config)
	var defaults map[string]any
	if spec.Protocol != "acp" {
		raw := configuredOptions(config)
		if raw != nil {
			var ok bool
			defaults, ok = raw.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("provider %q options must be an object", provider)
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
	switch spec.Protocol {
	case "claude-stream":
		if _, present := options["extraArgs"]; present {
			return fmt.Errorf("provider %q option extraArgs is not supported by the CLI adapter", spec.ID)
		}
		for _, key := range []string{"fast_mode", "ultracode", "independentUltracode"} {
			if value := options[key]; value != nil {
				if _, ok := value.(bool); !ok {
					return invalidProviderOption(spec.ID, key, "a boolean")
				}
			}
		}
		for _, key := range []string{"allowedTools", "disallowedTools", "additionalDirectories"} {
			if err := validateStringArray(spec.ID, key, options[key]); err != nil {
				return err
			}
		}
		for _, key := range []string{"settings", "sandbox"} {
			if value := options[key]; value != nil {
				if _, ok := value.(map[string]any); !ok {
					return invalidProviderOption(spec.ID, key, "an object")
				}
			}
		}
		settings, _ := options["settings"].(map[string]any)
		for _, key := range []string{"env", "hooks", "mcpServers", "model", "permissions.defaultMode", "permissionMode", "defaultMode"} {
			if _, exists := settings[key]; exists {
				return fmt.Errorf("provider %q option settings.%s is owned by the host", spec.ID, key)
			}
		}
		permissions, _ := settings["permissions"].(map[string]any)
		for _, key := range []string{"defaultMode", "disableBypassPermissionsMode"} {
			if _, exists := permissions[key]; exists {
				return fmt.Errorf("provider %q option settings.permissions.%s is owned by the host", spec.ID, key)
			}
		}
	case "codex-rpc":
		for _, key := range []string{"fast_mode", "plan_mode"} {
			if value := options[key]; value != nil {
				if _, ok := value.(bool); !ok {
					return invalidProviderOption(spec.ID, key, "a boolean")
				}
			}
		}
		if value := options["service_tier"]; value != nil {
			if _, ok := value.(string); !ok {
				return invalidProviderOption(spec.ID, "service_tier", "a string")
			}
		}
		if value := options["sandbox_mode"]; value != nil {
			if value != "read-only" && value != "workspace-write" && value != "danger-full-access" {
				return invalidProviderOption(spec.ID, "sandbox_mode", "a native sandbox mode")
			}
		}
		for _, key := range []string{"sandbox_workspace_write", "features"} {
			if value := options[key]; value != nil {
				if _, ok := value.(map[string]any); !ok {
					return invalidProviderOption(spec.ID, key, "an object")
				}
			}
		}
	case "pi-rpc":
		for _, key := range []string{"sessionDir", "rpcTimeoutMs", "extensionTimeoutMs"} {
			if _, present := options[key]; present {
				return fmt.Errorf("provider %q option %s is not supported by the RPC adapter", spec.ID, key)
			}
		}
	case "omp-rpc":
		for _, key := range []string{"sessionDir", "rpcTimeoutMs"} {
			if _, present := options[key]; present {
				return fmt.Errorf("provider %q option %s is not supported by the RPC adapter", spec.ID, key)
			}
		}
		for _, key := range []string{"smolModel", "slowModel", "planModel"} {
			if value := options[key]; value != nil {
				text, ok := value.(string)
				if !ok || strings.TrimSpace(text) == "" {
					return invalidProviderOption(spec.ID, key, "a nonblank string")
				}
			}
		}
		if value := options["fast_mode"]; value != nil {
			if _, ok := value.(bool); !ok {
				return invalidProviderOption(spec.ID, "fast_mode", "a boolean")
			}
		}
	case "opencode-http":
		if value := options["agent"]; value != nil {
			if _, ok := value.(string); !ok {
				return invalidProviderOption(spec.ID, "agent", "a string")
			}
		}
	case "msp":
		_, err := museLaunchArgs(nil, options)
		return err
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
	switch spec.Protocol {
	case "claude-stream":
		keys = []string{"fast_mode", "ultracode"}
	case "codex-rpc":
		keys = []string{"service_tier", "plan_mode", "fast_mode"}
	case "omp-rpc":
		keys = []string{"fast_mode"}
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
	if spec.Protocol == "codex-rpc" {
		values = resetCodexControls(values)
	}
	return values
}

// Convert each layer before merging so an explicit legacy reset beats a base's current spelling.
func normalizeNativeOptions(protocol string, options map[string]any) map[string]any {
	options = normalizeModelSelectors(options)
	if protocol != "codex-rpc" {
		return options
	}
	legacy, present := options["fast_mode"]
	if !present {
		return options
	}
	fast, valid := legacy.(bool)
	if legacy != nil && !valid {
		return options
	}
	normalized := mergeProviderOptions(nil, options)
	delete(normalized, "fast_mode")
	if _, present := normalized["service_tier"]; !present {
		switch {
		case legacy == nil:
			normalized["service_tier"] = nil
		case fast:
			normalized["service_tier"] = "fast"
		default:
			normalized["service_tier"] = "default"
		}
	}
	return normalized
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
	result := append([]FeatureDefinition(nil), features...)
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
