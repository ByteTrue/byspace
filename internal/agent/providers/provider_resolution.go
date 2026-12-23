package providers

import (
	"fmt"
	"strings"
)

// ResolveConfiguredProviderSpec resolves a provider and its extends chain against the configured
// provider map without launching or probing anything. Configured optional bases must be enabled
// and launchable; a built-in/served base keeps the documented independence from its own enabled
// state. Unknown, disabled optional, cyclic and commandless ACP bases are rejected.
func ResolveConfiguredProviderSpec(providerID string, config map[string]any, configured map[string]any) (ProviderSpec, error) {
	id := strings.TrimSpace(providerID)
	if id == "" {
		id = "pi"
	}
	if config == nil && configured != nil {
		if entry, ok := configured[id].(map[string]any); ok {
			config = entry
		}
	}
	return resolveConfiguredProviderSpec(id, config, configured, make(map[string]bool))
}

func resolveConfiguredProviderSpec(id string, config map[string]any, configured map[string]any, stack map[string]bool) (ProviderSpec, error) {
	if stack[id] {
		return ProviderSpec{}, fmt.Errorf("provider %q has a cyclic extends chain", id)
	}
	extends := configStringField(config, "extends")
	if extends == "" {
		return applySpecOverrides(GetProviderSpec(id), id, config), nil
	}
	if extends == "acp" {
		return applySpecOverrides(genericACPProviderSpec(id), id, config), nil
	}
	if extends == id {
		base := GetProviderSpec(id)
		if base.genericACP {
			return ProviderSpec{}, fmt.Errorf("provider %q has an unknown base %q", id, extends)
		}
		return applySpecOverrides(base, id, config), nil
	}

	var baseConfig map[string]any
	rawBase, basePresent := configured[extends]
	if basePresent {
		var ok bool
		baseConfig, ok = rawBase.(map[string]any)
		if !ok || baseConfig == nil {
			return ProviderSpec{}, fmt.Errorf("provider %q has an invalid base %q", id, extends)
		}
	}
	baseDefault := GetProviderSpec(extends)
	knownBase := !baseDefault.genericACP
	served := ServedProviderIDs()[extends]
	if basePresent {
		if baseConfig["enabled"] == false && !served {
			return ProviderSpec{}, fmt.Errorf("provider %q has a disabled base %q", id, extends)
		}
	} else if !knownBase {
		return ProviderSpec{}, fmt.Errorf("provider %q has an unknown base %q", id, extends)
	}

	stack[id] = true
	baseSpec, err := resolveConfiguredProviderSpec(extends, baseConfig, configured, stack)
	delete(stack, id)
	if err != nil {
		return ProviderSpec{}, err
	}
	if basePresent && baseSpec.Protocol == "acp" && !configChainHasCommand(extends, configured, make(map[string]bool)) {
		return ProviderSpec{}, fmt.Errorf("provider %q has an invalid base %q", id, extends)
	}
	derived := baseSpec
	derived.ID = id
	return applySpecOverrides(derived, id, config), nil
}

func configChainHasCommand(id string, configured map[string]any, seen map[string]bool) bool {
	if seen[id] {
		return false
	}
	seen[id] = true
	config, ok := configured[id].(map[string]any)
	if !ok || config == nil {
		return false
	}
	if argv, err := configCommandArgv(config); err == nil && len(argv) > 0 && strings.TrimSpace(argv[0]) != "" {
		return true
	}
	base := configStringField(config, "extends")
	if base == "" || base == "acp" || base == id {
		return false
	}
	return configChainHasCommand(base, configured, seen)
}
