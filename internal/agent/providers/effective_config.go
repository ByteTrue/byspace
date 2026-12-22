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
	memo := make(map[string]map[string]any, len(configured))
	visiting := make(map[string]bool)
	var resolve func(id string) map[string]any
	resolve = func(id string) map[string]any {
		if effective, ok := memo[id]; ok {
			return effective
		}
		raw, ok := configured[id].(map[string]any)
		if !ok || raw == nil {
			return nil
		}
		if visiting[id] {
			// A configured cycle is invalid; keep the raw entry visible so validation can report it.
			return maps.Clone(raw)
		}
		visiting[id] = true
		defer delete(visiting, id)

		effective := maps.Clone(raw)
		baseID := configStringField(raw, "extends")
		baseRaw, baseIsMap := configured[baseID].(map[string]any)
		if baseID == "acp" || baseID == id || !baseIsMap || baseRaw == nil {
			memo[id] = effective
			return effective
		}
		base := resolve(baseID)
		if base == nil {
			base = baseRaw
		}
		// Resolve the effective extends to the nearest non-acp ancestor. Existing
		// single-config callers can then follow a multi-hop chain without siblings.
		if baseExtends := configStringField(base, "extends"); baseExtends != "" && baseExtends != "acp" && baseExtends != baseID {
			effective["extends"] = baseExtends
		}
		protocol := ResolveProviderSpecWithConfig(id, raw).Protocol
		if spec, err := ResolveConfiguredProviderSpec(id, raw, configured); err == nil {
			protocol = spec.Protocol
		}
		if protocol != "acp" {
			baseOptions, baseOK := configuredOptions(base).(map[string]any)
			ownOptions, ownOK := configuredOptions(raw).(map[string]any)
			if configuredOptions(raw) == nil && baseOK {
				effective["options"] = cloneOptionValue(normalizeNativeOptions(protocol, baseOptions))
			} else if configuredOptions(raw) == nil && configuredOptions(base) != nil {
				effective["options"] = cloneOptionValue(configuredOptions(base))
			} else if baseOK && ownOK {
				effective["options"] = mergeProviderOptions(normalizeNativeOptions(protocol, baseOptions), normalizeNativeOptions(protocol, ownOptions))
			}
		}
		if _, set := raw["command"]; !set {
			if command, exists := base["command"]; exists {
				effective["command"] = command
			}
		}
		baseEnv, _ := base["env"].(map[string]any)
		ownEnv, _ := raw["env"].(map[string]any)
		if baseEnv != nil || ownEnv != nil {
			effective["env"] = mergeProviderEnvironmentConfig(baseEnv, ownEnv)
		}
		for _, key := range []string{"unsetEnv", "disallowedTools"} {
			baseValues := optionStringList(base[key])
			if len(baseValues) == 0 {
				continue
			}
			values := appendUniqueStrings(baseValues, optionStringList(raw[key]))
			merged := make([]any, len(values))
			for i, value := range values {
				merged[i] = value
			}
			effective[key] = merged
		}
		memo[id] = effective
		return effective
	}
	for id, raw := range configured {
		if _, ok := raw.(map[string]any); !ok {
			resolved[id] = raw
			continue
		}
		resolved[id] = resolve(id)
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
