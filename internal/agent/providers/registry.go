package providers

import (
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

var builtinThinkingOptions = []sdk.ThinkingOption{
	{ID: "off", Label: "Off"},
	{ID: "low", Label: "Low"},
	{ID: "medium", Label: "Medium"},
	{ID: "high", Label: "High"},
}

// Opt-in adapters can be inherited by name but are not served until configured.
type registration struct {
	spec  ProviderSpec
	optIn bool
}

var registry = []registration{
	{spec: ProviderSpec{
		ID:            "claude",
		Label:         "Claude",
		Description:   "Anthropic's official CLI for Claude models",
		Binary:        "claude",
		DefaultArgs:   []string{"-p", "--output-format", "stream-json", "--input-format", "stream-json", "--verbose"},
		Protocol:      "claude-stream",
		DefaultModeID: "default",
		Modes: []ModeDefinition{
			{ID: "plan", Label: "Plan Mode", Description: "Analyze the codebase without executing tools or edits", Icon: "ShieldEllipsis", ColorTier: "planning"},
			{ID: "default", Label: "Always Ask", Description: "Prompts for permission the first time a tool is used", Icon: "Shield", ColorTier: "safe"},
			{ID: "acceptEdits", Label: "Accept File Edits", Description: "Automatically approves edit-focused tools without prompting", Icon: "ShieldPlus", ColorTier: "moderate"},
			{ID: "auto", Label: "Auto mode", Description: "Uses a model classifier to review permission prompts automatically", Icon: "ShieldCheck", ColorTier: "moderate"},
			{ID: "bypassPermissions", Label: "Bypass", Description: "Skip all permission prompts (use with caution)", Icon: "ShieldOff", ColorTier: "dangerous", IsUnattended: true},
		},
		Features: []FeatureDefinition{
			{ID: "fast_mode", Label: "Fast Mode", Kind: "toggle", DefaultValue: false},
		},
		// The manifest, not a hand-written list: three models on one side and sixteen plus aliases on
		// the other meant the picker offered a fraction of what the provider has, missing every
		// long-context variant.
		Models: ClaudeManifestModels(),
	}},
	{spec: ProviderSpec{
		ID:            "codex",
		Label:         "Codex",
		Description:   "OpenAI's lightweight coding agent that runs in your terminal",
		Binary:        "codex",
		DefaultArgs:   []string{"app-server"},
		Protocol:      "codex-rpc",
		DefaultModeID: "auto",
		Modes: []ModeDefinition{
			{ID: "auto", Label: "Default Permissions", Description: "Edit files and run commands with Codex's default approval flow.", Icon: "Shield", ColorTier: "moderate"},
			{ID: "auto-review", Label: "Auto-review", Description: "Same workspace-write permissions as Default, routed through auto-reviewer.", Icon: "ShieldCheck", ColorTier: "moderate"},
			{ID: "full-access", Label: "Full Access", Description: "Edit files, run commands, and access the network without additional prompts.", Icon: "ShieldOff", ColorTier: "dangerous", IsUnattended: true},
		},
		Features: []FeatureDefinition{
			{ID: "plan_mode", Label: "Plan", Description: "Switch Codex into planning-only collaboration mode", Kind: "toggle", DefaultValue: false},
		},
		Models: []sdk.CatalogModel{
			{ID: "gpt-5.3-codex", Label: "GPT-5.3 Codex", Provider: "codex", IsDefault: true, IsSelectable: true, ThinkingOptions: builtinThinkingOptions, DefaultThinkingOptionID: "medium"},
			{ID: "gpt-5.2", Label: "GPT-5.2", Provider: "codex", IsSelectable: true, ThinkingOptions: builtinThinkingOptions, DefaultThinkingOptionID: "medium"},
		},
	}},
	{spec: ProviderSpec{
		ID:            "opencode",
		Label:         "OpenCode",
		Description:   "Open-source coding assistant with multi-provider model support",
		Binary:        "opencode",
		DefaultArgs:   []string{"serve"},
		Protocol:      "opencode-http",
		DefaultModeID: nil,
		Modes:         []ModeDefinition{},
		Features:      []FeatureDefinition{},
		Models:        []sdk.CatalogModel{},
	}},
	{spec: ProviderSpec{
		ID:          "pi",
		Label:       "Pi",
		Description: "Minimal terminal-based coding agent with multi-provider LLM support",
		Binary:      "pi",
		DefaultArgs: []string{"--mode", "rpc", "--approve"},
		Protocol:    "pi-rpc",
		Modes:       []ModeDefinition{},
		Features:    []FeatureDefinition{},
		Models:      pi.DefaultFallbackModels(),
	}},

	{spec: OMPProviderSpec(), optIn: true},
	{spec: MuseProviderSpec(), optIn: true},
	{spec: agyProviderSpec("agy"), optIn: true},
	{spec: agyProviderSpec("antigravity"), optIn: true},
}

func MuseProviderSpec() ProviderSpec {
	return ProviderSpec{ID: "muse", Label: "Muse Code", Description: "Meta Muse Code native MSP agent", Binary: "muse", Protocol: "msp", DefaultModeID: "onRequest", Modes: []ModeDefinition{{ID: "onRequest", Label: "Default", ColorTier: "safe"}, {ID: "promptUnmatched", Label: "Ask", ColorTier: "moderate"}, {ID: "denyUnmatched", Label: "Strict", ColorTier: "safe"}, {ID: "allowAll", Label: "Full Access", ColorTier: "dangerous", IsUnattended: true}}, Features: []FeatureDefinition{}, Models: []sdk.CatalogModel{{ID: "default", Label: "Muse Default", Provider: "muse", IsDefault: true, IsSelectable: true}}}
}

func OMPProviderSpec() ProviderSpec {
	return ProviderSpec{
		ID: "omp", Label: "Oh My Pi", Description: "Native JSONL RPC coding agent",
		Binary: "omp", DefaultArgs: []string{"--mode", "rpc-ui"}, Protocol: "omp-rpc",
		DefaultModeID: "full",
		Modes: []ModeDefinition{
			{ID: "full", Label: "Full Access", Description: "Launches OMP with yolo approval mode so tools run without prompts.", IsUnattended: true},
			{ID: "write", Label: "Write Approval", Description: "Launches OMP with write approval mode — reads are free, writes require approval."},
			{ID: "ask", Label: "Always Ask", Description: "Launches OMP with always-ask approval mode for write and exec tools."},
		},
		Features: []FeatureDefinition{{ID: "fast_mode", Label: "Fast Mode", Kind: "toggle", DefaultValue: false}},
		Models:   []sdk.CatalogModel{{ID: "default", Label: "OMP Default", Provider: "omp", IsDefault: true, IsSelectable: true}},
	}
}

func cloneThinkingOptions(options []sdk.ThinkingOption) []sdk.ThinkingOption {
	out := slices.Clone(options)
	for i := range out {
		out[i].Metadata = mergeProviderOptions(nil, out[i].Metadata)
	}
	return out
}

func (spec ProviderSpec) clone() ProviderSpec {
	spec.DefaultArgs = slices.Clone(spec.DefaultArgs)
	spec.Modes = slices.Clone(spec.Modes)
	spec.Features = slices.Clone(spec.Features)
	for i := range spec.Features {
		f := &spec.Features[i]
		f.Options = cloneThinkingOptions(f.Options)
		f.DefaultValue = cloneOptionValue(f.DefaultValue)
	}
	spec.Models = slices.Clone(spec.Models)
	for i := range spec.Models {
		m := &spec.Models[i]
		m.Aliases = slices.Clone(m.Aliases)
		m.Metadata = mergeProviderOptions(nil, m.Metadata)
		m.ThinkingOptions = cloneThinkingOptions(m.ThinkingOptions)
	}
	return spec
}

// BuiltinProviders returns an owned catalog in display order.
func BuiltinProviders() []ProviderSpec {
	var out []ProviderSpec
	for _, entry := range registry {
		if !entry.optIn {
			out = append(out, entry.spec.clone())
		}
	}
	return out
}

func registeredProvider(id string) (registration, bool) {
	for _, entry := range registry {
		if entry.spec.ID == id {
			return entry, true
		}
	}
	for _, spec := range registeredTestProviders() {
		if spec.ID == id {
			return registration{spec: spec}, true
		}
	}
	return registration{}, false
}

func isCoreBuiltinProvider(id string) bool {
	return slices.ContainsFunc(registry, func(r registration) bool { return !r.optIn && r.spec.ID == id })
}

// IsKnownProvider reports whether an ID can be used without a configuration entry.
func IsKnownProvider(id string) bool {
	entry, ok := registeredProvider(id)
	return ok && !entry.optIn
}

func ServedProviderIDs() map[string]bool {
	out := make(map[string]bool)
	for _, entry := range registry {
		if !entry.optIn {
			out[entry.spec.ID] = true
		}
	}
	for _, spec := range registeredTestProviders() {
		out[spec.ID] = true
	}
	return out
}

// GetProviderSpec returns static metadata only. Launch requires a non-empty selection.
func GetProviderSpec(providerID string) ProviderSpec {
	id := strings.TrimSpace(providerID)
	if id == "" {
		return ProviderSpec{}
	}
	if entry, ok := registeredProvider(id); ok {
		spec := entry.spec.clone()
		if spec.Protocol == "acp" {
			spec.acpPreset = id
		}
		return spec
	}
	return genericACPProviderSpec(id)
}

// These presets still require an explicit configured launcher. A derived entry
// inherits the preset, not the name under which the user saves it.
var acpPresets = map[string]struct {
	modeless        bool
	delayedCommands bool
}{
	"copilot": {}, "cursor": {delayedCommands: true}, "goose": {}, "kimi": {},
	"fx": {modeless: true}, "hermes": {modeless: true}, "hoplite": {modeless: true},
	"mistral-vibe": {modeless: true, delayedCommands: true},
	"kiro":         {delayedCommands: true}, "trae": {delayedCommands: true}, "traecli": {delayedCommands: true},
}

// UsesGooseConfig includes the configured Goose launcher even when its transport
// is overridden, as well as aliases inheriting the Goose preset.
func UsesGooseConfig(id string, entry map[string]any) bool {
	if id == "goose" {
		return true
	}
	base, ok := entry["extends"].(resolvedACPBase)
	return ok && base == "goose"
}

func genericACPProviderSpec(id string) ProviderSpec {
	return acpSpecForPreset(id, id)
}

func acpSpecForPreset(id, base string) ProviderSpec {
	// These integrations negotiate their modes with the native process. The generic
	// placeholder must not reject a mode already offered by their runtime catalog.
	modes := []ModeDefinition{{ID: "agent", Label: "Agent"}}
	if acpPresets[base].modeless {
		modes = []ModeDefinition{}
	}
	return ProviderSpec{
		ID:             id,
		Label:          id,
		Description:    "Custom ACP agent provider",
		Binary:         id,
		DefaultArgs:    []string{"--acp"},
		Protocol:       "acp",
		CatalogRefresh: CatalogRefreshOnDemand,
		Modes:          modes,
		Features:       []FeatureDefinition{},
		Models: []sdk.CatalogModel{
			{ID: "default", Label: id + " Default", Provider: id, IsDefault: true, IsSelectable: true},
		},
		genericACP: true, acpPreset: base,
	}
}
