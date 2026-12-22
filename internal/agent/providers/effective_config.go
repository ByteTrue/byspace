package providers

import "maps"

// EffectiveProviderConfigs resolves launch inheritance without materializing it in saved config.
// Command, environment, tool restrictions and native option defaults cross the boundary.
// Display metadata and a base's disabled state are local to each entry.
func EffectiveProviderConfigs(configured map[string]any) map[string]any {
	if configured == nil {
		return nil
	}
	resolved := make(map[string]any, len(configured))
	for id, raw := range configured {
		config, ok := raw.(map[string]any)
		if !ok {
			resolved[id] = raw
			continue
		}
		effective := maps.Clone(config)
		baseID := configStringField(config, "extends")
		base, _ := configured[baseID].(map[string]any)
		if baseID == "acp" || baseID == id || base == nil {
			resolved[id] = effective
			continue
		}
		protocol := ResolveProviderSpecWithConfig(id, config).Protocol
		if protocol != "acp" {
			baseOptions, baseOK := configuredOptions(base).(map[string]any)
			ownOptions, ownOK := configuredOptions(config).(map[string]any)
			if configuredOptions(config) == nil && baseOK {
				effective["options"] = cloneOptionValue(normalizeNativeOptions(protocol, baseOptions))
			} else if configuredOptions(config) == nil && configuredOptions(base) != nil {
				effective["options"] = cloneOptionValue(configuredOptions(base))
			} else if baseOK && ownOK {
				effective["options"] = mergeProviderOptions(normalizeNativeOptions(protocol, baseOptions), normalizeNativeOptions(protocol, ownOptions))
			}
		}
		if _, set := config["command"]; !set {
			if command, exists := base["command"]; exists {
				effective["command"] = command
			}
		}
		baseEnv, _ := base["env"].(map[string]any)
		ownEnv, _ := config["env"].(map[string]any)
		if baseEnv != nil || ownEnv != nil {
			effective["env"] = mergeProviderEnvironmentConfig(baseEnv, ownEnv)
		}
		for _, key := range []string{"unsetEnv", "disallowedTools"} {
			baseValues := optionStringList(base[key])
			if len(baseValues) == 0 {
				continue
			}
			values := appendUniqueStrings(baseValues, optionStringList(config[key]))
			merged := make([]any, len(values))
			for i, value := range values {
				merged[i] = value
			}
			effective[key] = merged
		}
		resolved[id] = effective
	}
	return resolved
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
