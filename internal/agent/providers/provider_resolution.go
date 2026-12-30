package providers

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// ResolvedProvider owns a selection and its inherited launch settings. It never
// holds caller-owned config, and callers receive disposable copies for adapters.
type ResolvedProvider struct {
	spec   ProviderSpec
	config map[string]any
	argv   []string
	baseID string
}

func (p ResolvedProvider) Spec() ProviderSpec     { return p.spec.clone() }
func (p ResolvedProvider) Config() map[string]any { return mergeProviderOptions(nil, p.config) }
func (p ResolvedProvider) BaseID() string         { return p.baseID }
func (p ResolvedProvider) HasCommand() bool {
	return len(p.argv) > 0 && strings.TrimSpace(p.argv[0]) != ""
}

// CheckSelection validates user-selectable entries without probing the launcher.
func (p ResolvedProvider) CheckSelection() error {
	id := p.spec.ID
	if id == "" {
		return fmt.Errorf("provider id is required")
	}
	if p.config["enabled"] == false {
		return fmt.Errorf("provider %q is disabled", id)
	}
	if p.config == nil && !IsKnownProvider(id) {
		return fmt.Errorf("provider %q is not configured", id)
	}
	if p.spec.Protocol == sdk.ProtocolACP && !p.HasCommand() {
		return fmt.Errorf("provider %q needs a configured command", id)
	}
	return nil
}

// ResolveProvider resolves raw settings without probing executables. An optional
// adapter can be a base without being a selectable, configured provider itself.
func ResolveProvider(providerID string, configured map[string]any) (ResolvedProvider, error) {
	id := strings.TrimSpace(providerID)
	if id == "" {
		return ResolvedProvider{}, fmt.Errorf("provider id is required")
	}
	return resolveProvider(id, configured, make(map[string]bool))
}

func resolveProvider(id string, configured map[string]any, visiting map[string]bool) (ResolvedProvider, error) {
	if visiting[id] {
		return ResolvedProvider{}, fmt.Errorf("provider %q has a cyclic extends chain", id)
	}
	raw, present := configured[id]
	entry, ok := raw.(map[string]any)
	if present && (!ok || entry == nil) {
		return ResolvedProvider{}, fmt.Errorf("provider %q has invalid settings", id)
	}
	config := mergeProviderOptions(nil, entry)
	extends := configStringField(config, "extends")
	if raw, present := config["extends"]; present && (extends == "" || raw != extends) {
		return ResolvedProvider{}, fmt.Errorf("provider %q has an invalid base", id)
	}
	var spec ProviderSpec
	baseID := id
	switch extends {
	case "", id:
		spec = GetProviderSpec(id)
		if extends == id && spec.genericACP {
			return ResolvedProvider{}, fmt.Errorf("provider %q has an unknown base %q", id, extends)
		}
	case "acp":
		spec = GetProviderSpec(id)
		if spec.Protocol != sdk.ProtocolACP {
			spec = genericACPProviderSpec(id)
			baseID = "acp"
		}
	default:
		rawBase, configuredBase := configured[extends]
		if configuredBase {
			base, ok := rawBase.(map[string]any)
			if !ok || base == nil {
				return ResolvedProvider{}, fmt.Errorf("provider %q has an invalid base %q", id, extends)
			}
			if base["enabled"] == false && !IsKnownProvider(extends) {
				return ResolvedProvider{}, fmt.Errorf("provider %q has a disabled base %q", id, extends)
			}
		} else if _, known := registeredProvider(extends); !known {
			return ResolvedProvider{}, fmt.Errorf("provider %q has an unknown base %q", id, extends)
		}
		visiting[id] = true
		base, err := resolveProvider(extends, configured, visiting)
		// A native child can replace a malformed command. Inherit the actual argv
		// value (even if invalid) and validate the child's final selection below.
		if err != nil && (base.spec.ID == "" || base.spec.Protocol == sdk.ProtocolACP) {
			return ResolvedProvider{}, err
		}
		if configuredBase && base.spec.Protocol == sdk.ProtocolACP && !base.HasCommand() {
			return ResolvedProvider{}, fmt.Errorf("provider %q has an invalid base %q", id, extends)
		}
		baseID = base.baseID
		// Rebuild static metadata from the adapter, not the parent's display overrides.
		spec = GetProviderSpec(baseID)
		if spec.genericACP {
			spec = acpSpecForPreset(id, baseID)
		}
		inheritLaunchSettings(config, base.config, spec.Protocol)
		// The standalone adapter input must not reinterpret a native ID overridden to ACP.
		if spec.genericACP {
			config["extends"] = resolvedACPBase(baseID)
		} else {
			config["extends"] = baseID
		}
	}
	return resolvedEntry(id, baseID, spec, config)
}

func resolvedEntry(id, baseID string, spec ProviderSpec, config map[string]any) (ResolvedProvider, error) {
	argv, err := configCommandArgv(config)
	spec = applySpecOverrides(spec, id, config, argv)
	p := ResolvedProvider{spec: spec, config: config, argv: argv, baseID: baseID}
	if err != nil {
		return p, fmt.Errorf("providers.%s.%w", id, err)
	}
	if err := validateCommandEnvironment(id, spec.Protocol, config); err != nil {
		return p, err
	}
	return p, nil
}

func validateCommandEnvironment(id string, protocol sdk.Protocol, config map[string]any) error {
	env, _ := config["env"].(map[string]any)
	override := providerCommandKey(id)
	for key, raw := range env {
		name := providerEnvironmentKey(key)
		if name != override && !(protocol == sdk.ProtocolPiRPC && (name == "PI_COMMAND" || name == "PI_ACP_PI_COMMAND")) {
			continue
		}
		value, ok := raw.(string)
		if !ok || value != "" && invalidExecutable(value) {
			return fmt.Errorf("providers.%s.command: invalid environment override", id)
		}
	}
	return nil
}

func invalidExecutable(command string) bool {
	return strings.TrimSpace(command) == "" || strings.ContainsRune(command, 0)
}

func providerCommandKey(id string) string {
	return strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + "_COMMAND"
}

// Only a resolved sibling can supply an ACP preset. A raw extends string
// must still pass graph validation, even if its name matches a known preset.
type resolvedACPBase string

// Adapter calls receive a single effective entry, not the daemon's sibling map.
func resolveLaunchEntry(id string, config map[string]any) (ResolvedProvider, error) {
	if config == nil {
		return ResolveProvider(id, nil)
	}
	id = strings.TrimSpace(id)
	if inherited, ok := config["extends"].(resolvedACPBase); ok && id != "" {
		base := string(inherited)
		return resolvedEntry(id, base, acpSpecForPreset(id, base), mergeProviderOptions(nil, config))
	}
	resolved, err := ResolveProvider(id, map[string]any{id: config})
	if err == nil && config["extends"] == "acp" && !resolved.HasCommand() {
		return resolved, fmt.Errorf("provider %q needs a configured command", id)
	}
	return resolved, err
}

func ProviderSpecForLaunch(id string, config map[string]any) (ProviderSpec, []string, error) {
	p, err := resolveLaunchEntry(id, config)
	if err != nil {
		return p.spec, nil, err
	}
	spec, argv := p.launchSpec()
	return spec, argv, nil
}

func (p ResolvedProvider) launchSpec() (ProviderSpec, []string) {
	spec := p.Spec()
	spec.Models = MergeProviderModels(spec.ID, p.config, spec.Models)
	return spec, slices.Clone(p.argv)
}

func (p ResolvedProvider) command(cfg LaunchConfig) string {
	if cmd := cfg.CommandOverride; cmd != "" {
		return cmd
	}
	if p.spec.ID == "pi" && p.spec.Protocol == sdk.ProtocolPiRPC {
		if cmd := cfg.PiCommand; cmd != "" {
			return cmd
		}
	}
	env := launchEnvironment(cfg)
	lookup := func(key string) string { return providerEnvironmentValue(env, key) }
	key := providerCommandKey(p.spec.ID)
	if cmd := lookup(key); cmd != "" {
		return cmd
	}
	if p.HasCommand() {
		return p.argv[0]
	}
	if p.spec.Protocol == sdk.ProtocolPiRPC {
		if cmd := lookup("PI_COMMAND"); cmd != "" {
			return cmd
		}
		if cmd := lookup("PI_ACP_PI_COMMAND"); cmd != "" {
			return cmd
		}
	}
	return p.spec.Binary
}

// applySpecOverrides stamps the cosmetic and launch overrides a config entry carries.
func applySpecOverrides(spec ProviderSpec, providerID string, cfg map[string]any, argv []string) ProviderSpec {
	spec.ID = providerID
	if label := configStringField(cfg, "label"); label != "" {
		spec.Label = label
	} else if spec.Label == "" {
		spec.Label = providerID
	}
	if description := configStringField(cfg, "description"); description != "" {
		spec.Description = description
	}
	if len(argv) > 0 {
		spec.Binary = argv[0]
		// An ACP provider's command names the exact argv that starts its stdio agent
		// (`hermes acp`, `npx -y pkg --acp`). The generic ACP spec defaults to `--acp`, which is
		// wrong for any agent whose ACP flag is a subcommand or whose launcher is a package runner.
		// The configured tail replaces the default; native protocols keep their own launch args.
		if spec.Protocol == sdk.ProtocolACP {
			spec.DefaultArgs = argv[1:]
		}
	}
	return spec
}
