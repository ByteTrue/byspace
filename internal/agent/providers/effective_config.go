package providers

import "maps"

// EffectiveProviderConfigs resolves launch inheritance without materializing it in saved config.
// Only command, environment and tool restrictions cross the boundary: a base's disabled state,
// models, labels and privilege-related options are not defaults for an independently chosen alias.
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
