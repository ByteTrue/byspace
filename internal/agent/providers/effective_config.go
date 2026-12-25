package providers

import "github.com/ByteTrue/byspace/internal/agent/sdk"

// EffectiveProviderConfigs projects the configured selections for catalog and cache callers.
// Keep invalid settings visible so the user can diagnose or repair them, never inherit from them.
func EffectiveProviderConfigs(configured map[string]any) map[string]any {
	if configured == nil {
		return nil
	}
	entries := make(map[string]any, len(configured))
	for id, raw := range configured {
		resolved, err := ResolveProvider(id, configured)
		if err != nil && resolved.config == nil {
			entries[id] = cloneOptionValue(raw)
			continue
		}
		entries[id] = resolved.config
	}
	return entries
}

// Only launch settings cross an extends edge. Labels, models and the enabled switch are local.
func inheritLaunchSettings(effective, base map[string]any, protocol sdk.Protocol) {
	if protocol != "acp" {
		baseOptions, baseOK := configuredOptions(base).(map[string]any)
		ownOptions, ownOK := configuredOptions(effective).(map[string]any)
		if configuredOptions(effective) == nil && baseOK {
			effective["options"] = cloneOptionValue(normalizeNativeOptions(protocol, baseOptions))
		} else if configuredOptions(effective) == nil && configuredOptions(base) != nil {
			effective["options"] = cloneOptionValue(configuredOptions(base))
		} else if baseOK && ownOK {
			effective["options"] = mergeProviderOptions(normalizeNativeOptions(protocol, baseOptions), normalizeNativeOptions(protocol, ownOptions))
		}
	}
	if _, set := effective["command"]; !set {
		if command, exists := base["command"]; exists {
			effective["command"] = cloneOptionValue(command)
		}
	}
	baseEnv, _ := base["env"].(map[string]any)
	ownEnv, _ := effective["env"].(map[string]any)
	if baseEnv != nil || ownEnv != nil {
		effective["env"] = mergeProviderEnvironmentConfig(baseEnv, ownEnv)
	}
	for _, key := range []string{"unsetEnv", "disallowedTools"} {
		baseValues := optionStringList(base[key])
		if len(baseValues) == 0 {
			continue
		}
		values := appendUniqueStrings(baseValues, optionStringList(effective[key]))
		merged := make([]any, len(values))
		for i, value := range values {
			merged[i] = value
		}
		effective[key] = merged
	}
}

func mergeProviderEnvironmentConfig(base, own map[string]any) map[string]any {
	env := make(map[string]any, len(base)+len(own))
	spellings := make(map[string]string, len(base)+len(own))
	for _, layer := range []map[string]any{base, own} {
		for key, value := range layer {
			canonical := providerEnvironmentKey(key)
			if previous, exists := spellings[canonical]; exists {
				delete(env, previous)
			}
			spellings[canonical] = key
			env[key] = value
		}
	}
	return env
}
