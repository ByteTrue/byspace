package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ByteTrue/byspace/internal/execres"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// ManagedSession is the unified runtime interface implemented by every agent provider host
// (Pi, Claude Code, Codex app-server, OpenCode, and any ACP agent).
type ManagedSession interface {
	Status() string
	Timeline() []sdk.TimelineEntry
	SeedTimeline(entries []sdk.TimelineEntry)
	StreamSeq() int
	Usage(ctx context.Context) *sdk.AgentUsage
	// TurnToken identifies the turn that currently owns the session, so a late completion
	// event from a previous turn can be discarded instead of ending the new one.
	TurnToken() string
	LastError() string
	ActiveTurn() (string, string)
	LastAssistantText() string
	SetNextOptimisticMessageID(id string)
	Prompt(ctx context.Context, message string, images []sdk.ImageContent) error
	Steer(ctx context.Context, message string, images []sdk.ImageContent) error
	Abort(ctx context.Context) error
	WaitForFinish(ctx context.Context) error
	GetState(ctx context.Context) (*sdk.SessionState, error)
	SetModel(ctx context.Context, provider, modelID string) (*sdk.Model, error)
	SetThinkingLevel(ctx context.Context, level string) error
	GetCommands(ctx context.Context) ([]sdk.SlashCommand, error)
	PendingPermissions() []map[string]any
	RespondToPermission(requestID string, resp map[string]any) error
	ListSubagents(parentAgentID string) []sdk.SubagentDescriptor
	GetSubagent(parentAgentID, subagentID string) (sdk.SubagentDescriptor, bool)
	OnEvent(fn func(map[string]any)) func()
	// AppendTimelineItem stores one item in the session's own timeline and returns the entry, without
	// broadcasting it. The daemon emits the timeline event itself, so this cannot re-enter the event
	// loop. The entry carries no turn id: the daemon uses it for rows that belong to no turn, such as
	// the system-error row a failed turn leaves behind.
	AppendTimelineItem(item sdk.TimelineItem) sdk.TimelineEntry
	Close() error
}

// ModeDefinition describes a selectable provider mode (e.g. plan, default, auto, build).
type ModeDefinition = sdk.ModeDefinition

// HasDynamicModes reports whether selectable modes come from a workspace session.
func HasDynamicModes(spec ProviderSpec) bool {
	return spec.Protocol == "acp" || spec.Protocol == "opencode-http"
}

// DecorateModes preserves the runtime inventory and inherits metadata only for matching IDs.
func DecorateModes(modes, definitions []ModeDefinition) []ModeDefinition {
	decorated := append([]ModeDefinition{}, modes...)
	for i := range decorated {
		mode := &decorated[i]
		for _, definition := range definitions {
			if mode.ID != definition.ID {
				continue
			}
			if mode.Icon == "" {
				mode.Icon = definition.Icon
			}
			if mode.ColorTier == "" {
				mode.ColorTier = definition.ColorTier
			}
			if mode.PermissionTier == "" {
				mode.PermissionTier = definition.PermissionTier
			}
			if !mode.UnattendedExplicit && !mode.IsUnattended {
				mode.IsUnattended = definition.IsUnattended
			}
			break
		}
	}
	return decorated
}

// FeatureDefinition describes a provider toggle/select feature.
type FeatureDefinition struct {
	ID           string               `json:"id"`
	Label        string               `json:"label"`
	Description  string               `json:"description,omitempty"`
	Kind         string               `json:"type"` // "toggle" | "select"
	DefaultValue any                  `json:"value"`
	Options      []sdk.ThinkingOption `json:"options,omitempty"`
}

type CatalogRefreshMode string

const (
	CatalogRefreshBackground CatalogRefreshMode = "background"
	CatalogRefreshOnDemand   CatalogRefreshMode = "on_demand"
)

// ProviderSpec defines a built-in or custom agent provider.
type ProviderSpec struct {
	ID             string
	Label          string
	Description    string
	Binary         string
	DefaultArgs    []string
	Protocol       string             // "pi-rpc" | "claude-stream" | "codex-rpc" | "acp" | "opencode-http"
	CatalogRefresh CatalogRefreshMode // Empty means background.
	DefaultModeID  any
	Modes          []ModeDefinition
	Features       []FeatureDefinition
	Models         []sdk.CatalogModel
	// genericACP marks the placeholder spec used until a real ACP adapter is resolved.
	genericACP bool
}

// SupportsChief reports whether this provider speaks a protocol Chief can drive.
func (spec ProviderSpec) SupportsChief() bool {
	return spec.Protocol == "pi-rpc" || spec.Protocol == "opencode-http"
}

// CatalogIsGlobal reports whether discovery is independent of the workspace.
// ACP mode inventories are negotiated per workspace, even for the same configured adapter.
func (spec ProviderSpec) CatalogIsGlobal() bool {
	switch spec.Protocol {
	case "claude-stream", "codex-rpc", "msp":
		return true
	default:
		return false
	}
}

func (spec ProviderSpec) CatalogRefreshPolicy() CatalogRefreshMode {
	if spec.CatalogRefresh == "" {
		return CatalogRefreshBackground
	}
	return spec.CatalogRefresh
}

var builtinThinkingOptions = []sdk.ThinkingOption{
	{ID: "off", Label: "Off"},
	{ID: "low", Label: "Low"},
	{ID: "medium", Label: "Medium"},
	{ID: "high", Label: "High"},
}

// BuiltinProviders lists the 4 core built-in agent providers matching AGENT_PROVIDER_DEFINITIONS
// in @bytetrue/protocol/provider-manifest (Claude, Codex, OpenCode, Pi). Every other agent —
// Copilot, Oh My Pi, Cursor, Kimi, Kiro, Trae, Z.AI, Qwen, etc. — is opt-in via "+ Add provider"
// in config.json (extends: "acp" | <builtin>), speaking ACP through the generic host.
var BuiltinProviders = []ProviderSpec{
	{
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
	},
	{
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
	},
	{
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
	},
	{
		ID:          "pi",
		Label:       "Pi",
		Description: "Minimal terminal-based coding agent with multi-provider LLM support",
		Binary:      "pi",
		DefaultArgs: []string{"--mode", "rpc", "--approve"},
		Protocol:    "pi-rpc",
		Modes:       []ModeDefinition{},
		Features:    []FeatureDefinition{},
		Models:      pi.DefaultFallbackModels(),
	},
}

// GetProviderSpec returns the ProviderSpec for a given provider ID (built-in or generic ACP fallback).
func GetProviderSpec(providerID string) ProviderSpec {
	id := strings.TrimSpace(providerID)
	if id == "" {
		id = "pi"
	}
	for _, p := range BuiltinProviders {
		if p.ID == id {
			return p
		}
	}
	// The scripted providers are addressable by id but are not part of the product's built-in list.
	for _, spec := range registeredTestProviders() {
		if spec.ID == id {
			return spec
		}
	}
	if id == "omp" {
		return OMPProviderSpec()
	}
	if id == "muse" {
		return MuseProviderSpec()
	}
	if isAntigravity(id) {
		return agyProviderSpec(id)
	}
	return genericACPProviderSpec(id)
}

func genericACPProviderSpec(id string) ProviderSpec {
	// These integrations negotiate their modes with the native process. The generic
	// placeholder must not reject a mode already offered by their runtime catalog.
	modes := []ModeDefinition{{ID: "agent", Label: "Agent"}}
	switch id {
	case "fx", "hermes", "hoplite", "mistral-vibe":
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
		genericACP: true,
	}
}

// isProviderLaunchAvailable checks presence without executing a launcher before discovery.
func isProviderLaunchAvailable(cfg LaunchConfig) bool {
	spec, command, _, err := ProviderCommandForLaunch(cfg)
	if err != nil {
		return false
	}
	if spec.Protocol == "opencode-http" {
		if strings.HasPrefix(command, "http://") || strings.HasPrefix(command, "https://") {
			return true
		}
		command = strings.TrimSuffix(command, " acp")
	}
	resolved := execres.LookupEnv(command, launchEnvironment(cfg))
	if resolved == "" {
		return false
	}
	info, err := os.Stat(resolved)
	return err == nil && !info.IsDir()
}

// ResolveProviderCommand gives process launches the same executable as availability checks.
// An explicit path remains literal; a bare command also searches the standard install locations
// that a desktop app's OS-provided PATH omits.
func ResolveProviderCommand(ctx context.Context, command string) string {
	if resolved := execres.Lookup(command); resolved != "" {
		return resolved
	}
	// Preserve the launch error for a missing command instead of turning it into "empty command".
	return command
}

// ServedProviderIDs returns the provider ids this daemon answers for, including the scripted ones
// a development build registers.
//
// The config validator needs this: it has to accept a plain `{enabled: false}` patch for a provider
// the daemon already serves, scripted ones included, and still require a launch command for any
// other id the user invents.
func ServedProviderIDs() map[string]bool {
	out := make(map[string]bool, len(BuiltinProviders)+1)
	for _, spec := range BuiltinProviders {
		out[spec.ID] = true
	}
	for _, spec := range registeredTestProviders() {
		out[spec.ID] = true
	}
	return out
}

// BuildSnapshotEntries builds the `entries` array for `get_providers_snapshot_response`,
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
		spec := ResolveProviderSpecWithConfig(id, config)
		if !HasDynamicModes(spec) {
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

func isCoreBuiltinProvider(id string) bool {
	for _, spec := range BuiltinProviders {
		if spec.ID == id {
			return true
		}
	}
	return false
}

func buildSnapshotEntries(discoverCatalog func(providerID string) ProviderCatalog, piCommandOverride string, customProviders map[string]any, only []string, available func(LaunchConfig) bool, claudeModels func(map[string]any) []sdk.CatalogModel) []map[string]any {
	customProviders = EffectiveProviderConfigs(customProviders)
	selected := func(id string) bool { return len(only) == 0 || slices.Contains(only, id) }
	now := time.Now().UTC().Format(time.RFC3339Nano)
	entries := make([]map[string]any, 0, len(BuiltinProviders)+len(customProviders))
	builtinSet := make(map[string]bool, len(BuiltinProviders))

	for _, spec := range BuiltinProviders {
		builtinSet[spec.ID] = true
		if !selected(spec.ID) {
			continue
		}
		override, _ := customProviders[spec.ID].(map[string]any)
		spec = ResolveProviderSpecWithConfig(spec.ID, override)
		// `enabled` is the user's switch, not a verdict on the CLI: the app filters its provider
		// lists by it, so deriving it from availability hid every provider whose binary was not on
		// PATH — the import sheet asked only the survivors and read the silence as "no history".
		// Availability belongs in `status`, which is what the UI renders as "not installed".
		enabled := true
		if override, ok := customProviders[spec.ID].(map[string]any); ok {
			if en, hasEn := override["enabled"].(bool); hasEn {
				enabled = en
			}
		}
		status := "unavailable"
		providerErr := ""
		models := spec.Models
		modes := spec.Modes
		placeholderModes := spec.genericACP && len(spec.Modes) > 0
		modesKnown := !placeholderModes || discoverCatalog == nil
		defaultModeID := spec.DefaultModeID
		launch := LaunchConfig{Provider: spec.ID, ProviderConfig: override}
		if spec.Protocol == "pi-rpc" && spec.ID == "pi" {
			launch.CommandOverride = piCommandOverride
		}
		configuredCatalog := hasConfiguredCatalog(spec, override)
		_, _, _, commandErr := ProviderCommandForLaunch(launch)
		if commandErr != nil {
			status = "error"
			providerErr = commandErr.Error()
		} else if enabled && available(launch) {
			status = "ready"
			if !configuredCatalog && spec.Protocol == "claude-stream" {
				// Local settings are available before runtime discovery. Once probing is requested,
				// keep its curated fallback catalog and expose probe errors through the normal contract.
				override, _ := customProviders[spec.ID].(map[string]any)
				if discoverCatalog != nil {
					discovered := discoverCatalog(spec.ID)
					providerErr = discovered.Error
					if discovered.ModelsProvided || len(discovered.Models) > 0 {
						models = discovered.Models
					}
					if providerErr != "" {
						status = "error"
					}
				} else {
					models = claudeModels(override)
				}
			} else if !configuredCatalog && discoverCatalog != nil {
				discovered := discoverCatalog(spec.ID)
				providerErr = discovered.Error
				if discovered.ModelsProvided || len(discovered.Models) > 0 {
					models = discovered.Models
				}
				if discovered.DefaultModeID != "" {
					defaultModeID = discovered.DefaultModeID
				}
				if discovered.ModesProvided || len(discovered.Modes) > 0 {
					modes = discovered.Modes
					modesKnown = true
				}
				if providerErr != "" {
					status = "error"
				}
			}
		}
		entry := map[string]any{
			"provider":      spec.ID,
			"label":         spec.Label,
			"status":        status,
			"enabled":       enabled,
			"source":        "builtin",
			"fetchedAt":     now,
			"defaultModeId": defaultModeID,
			"description":   spec.Description,
			"supportsChief": spec.SupportsChief(),
		}
		if providerErr != "" {
			entry["error"] = providerErr
		}
		entry = withShownModels(withCatalog(entry, MergeProviderModels(spec.ID, override, models), DecorateModes(modes, spec.Modes)), override)
		if !modesKnown {
			delete(entry, "modes")
		}
		entries = append(entries, entry)
	}

	// The scripted providers follow the built-ins, matching node's registry which lists every registered
	// provider. Their models have to be in the catalog for the model picker to offer them.
	//
	// They are gated exactly like the built-ins: a scripted provider the user switched off in settings
	// has to disappear from the picker. Hardcoding enabled=true here made the settings switch a no-op
	// for `mock` — the toggle wrote the config, the entry ignored it, and the switch snapped back.
	for _, spec := range registeredTestProviders() {
		builtinSet[spec.ID] = true
		if !selected(spec.ID) {
			continue
		}
		enabled := true
		if override, ok := customProviders[spec.ID].(map[string]any); ok {
			if en, hasEn := override["enabled"].(bool); hasEn {
				enabled = en
			}
		}
		status := "unavailable"
		if enabled {
			status = "ready"
		}
		override, _ := customProviders[spec.ID].(map[string]any)
		entry := map[string]any{
			"provider":      spec.ID,
			"label":         spec.Label,
			"status":        status,
			"enabled":       enabled,
			"source":        "builtin",
			"fetchedAt":     now,
			"description":   spec.Description,
			"supportsChief": spec.SupportsChief(),
		}
		if _, _, _, err := ProviderCommandForLaunch(LaunchConfig{Provider: spec.ID, ProviderConfig: override}); err != nil {
			entry["status"] = "error"
			entry["error"] = err.Error()
		}
		entries = append(entries, withShownModels(withCatalog(entry, spec.Models, spec.Modes), override))
	}

	// Append user-added custom/plugin providers (e.g. Cursor, Kimi, Kiro, Trae, Z.AI, etc.)
	for id, rawCfg := range customProviders {
		if builtinSet[id] || !selected(id) {
			continue
		}
		cfgMap, ok := rawCfg.(map[string]any)
		if !ok {
			continue
		}
		spec := ResolveProviderSpecWithConfig(id, cfgMap)
		// The config's own model list wins: `models` replaces the catalog and `additionalModels` is merged on top.
		// Ignoring them offered only the generic "<id> Default" row, so the picker could not select the model the
		// config named. A pi-derived provider merges onto pi's probed catalog rather than the placeholder spec.
		runtimeModels := spec.Models
		runtimeModes := spec.Modes
		placeholderModes := spec.genericACP && len(spec.Modes) > 0
		runtimeModesKnown := !placeholderModes || discoverCatalog == nil
		label, _ := cfgMap["label"].(string)
		if label == "" {
			label = spec.Label
		}
		desc, _ := cfgMap["description"].(string)
		if desc == "" {
			desc = spec.Description
		}
		enabled := true
		if en, hasEn := cfgMap["enabled"].(bool); hasEn {
			enabled = en
		}
		// Both conditions matter: a configured provider whose binary is gone is unavailable, not ready. Reporting
		// only `enabled` made a provider whose CLI had been removed look usable until the first message failed —
		// and the picker offered it as a choice.
		status := "ready"
		providerErr := ""
		_, _, _, commandErr := ProviderCommandForLaunch(LaunchConfig{Provider: id, ProviderConfig: cfgMap})
		if commandErr != nil {
			status = "error"
			providerErr = commandErr.Error()
		} else if !enabled {
			status = "unavailable"
		} else if !available(LaunchConfig{Provider: id, ProviderConfig: cfgMap}) {
			status = "unavailable"
		}
		configuredCatalog := hasConfiguredCatalog(spec, cfgMap)
		if status == "ready" && !configuredCatalog && spec.Protocol == "claude-stream" {
			runtimeModels = claudeModels(cfgMap)
		}
		if status == "ready" && !configuredCatalog && discoverCatalog != nil {
			discovered := discoverCatalog(id)
			providerErr = discovered.Error
			if discovered.ModelsProvided || len(discovered.Models) > 0 {
				runtimeModels = discovered.Models
			}
			if discovered.ModesProvided || len(discovered.Modes) > 0 {
				runtimeModes = discovered.Modes
				runtimeModesKnown = true
			}
			if providerErr != "" {
				status = "error"
			}
		}
		entry := map[string]any{
			"provider":      id,
			"label":         label,
			"status":        status,
			"enabled":       enabled,
			"source":        "custom",
			"fetchedAt":     now,
			"description":   desc,
			"supportsChief": spec.SupportsChief(),
		}
		if providerErr != "" {
			entry["error"] = providerErr
		}
		entry = withShownModels(withCatalog(entry, MergeProviderModels(id, cfgMap, runtimeModels), DecorateModes(runtimeModes, spec.Modes)), cfgMap)
		if !runtimeModesKnown {
			delete(entry, "modes")
		}
		entries = append(entries, entry)
	}
	return entries
}

// Only native runtimes with static modes can supply a complete configured catalog.
// OpenCode agents and explicit ACP overrides still negotiate their modes at runtime.
func hasConfiguredCatalog(spec ProviderSpec, cfg map[string]any) bool {
	if HasDynamicModes(spec) || configStringField(cfg, "extends") == "acp" {
		return false
	}
	return len(spec.Modes) > 0 && len(catalogModelsFromConfig(cfg["models"], spec.ID)) > 0
}

// withCatalog adds models and modes for providers whose CLI is ready. A provider with a catalog
// error keeps its fallback catalog while reporting the failure; disabled and unavailable providers
// still publish no catalog because the app cannot launch them.
func withCatalog(entry map[string]any, models []sdk.CatalogModel, modes []ModeDefinition) map[string]any {
	if entry["status"] == "ready" || (entry["status"] == "error" && entry["provider"] == "claude") {
		entry["models"] = models
		entry["modes"] = modes
	}
	return entry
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

// LaunchConfig holds the parameters needed to start any provider session.
type LaunchConfig struct {
	// NoSession starts a provider session without writing or resuming native conversation history.
	NoSession        bool
	Provider         string
	CommandOverride  string
	Cwd              string
	Model            string
	ModelProvider    string
	ModeID           string
	ThinkingOptionID string
	SessionHandle    string
	// ApplyResumeOverrides marks selections as explicitly requested for this
	// resume, rather than saved observations. ACP otherwise preserves native state.
	ApplyResumeOverrides bool
	// Env is authoritative when non-nil, including an empty slice. Nil resolves provider inheritance.
	Env []string
	// ProviderOptions is structured provider configuration the user set in the provider sheet
	// (codex's sandbox_mode / approval_policy, opencode's model provider). Passed through to the
	// adapter; it is not environment variables.
	ProviderOptions map[string]any
	// FeatureValues are the provider's own feature toggles, set by the client at create time. They
	// are a separate protocol field from ProviderOptions, not a key inside it.
	FeatureValues map[string]any
	// HandoffContext is a pending private attachment, used only to validate
	// transport support at launch. Its text is sent through the first explicit
	// Prompt context, never through system/developer instructions or startup.
	HandoffContext string
	// SystemPrompt is the daemon-side prompt appended to the provider's own.
	SystemPrompt string
	MCPServers   map[string]sdk.MCPServerConfig
	// HomeDir is where materialised provider images land. Empty disables image output rather
	// than writing somewhere arbitrary.
	HomeDir string
	// ProviderConfig is this provider's entry from the daemon config, if any. It decides `extends`
	// (which runtime the provider inherits: protocol, binary, modes) and the launch argv, which a
	// profile may set to `[interpreter, script]`.
	ProviderConfig map[string]any
	// DisableTools asks for a session with no tools at all. Only pi can enforce it (the
	// generated extension empties the active tool set and blocks every tool call), so any other
	// protocol is refused instead of being asked in words.
	DisableTools bool
	// ProtectedPaths are runtime-owned files the session may read but never write. The pi
	// integration extension blocks a tool call that would write one of them.
	ProtectedPaths []string
	// ToolPolicy narrows the session to a fixed set of tools and writable paths. Only pi can
	// enforce it (the generated extension narrows the active tool set and blocks every other
	// call), so any other protocol is refused instead of being asked in words. It takes
	// precedence over DisableTools and ProtectedPaths, which it subsumes: a policy states the
	// tools and paths the session may use, and DisableTools is the policy that allows none.
	ToolPolicy *pi.ToolPolicy
}

// piExtensionOptionsFor maps a launch onto the per-agent pieces of the pi integration extension.
func piExtensionOptionsFor(cfg LaunchConfig) pi.ExtensionOptions {
	return pi.ExtensionOptions{
		SystemPrompt:   cfg.SystemPrompt,
		MCPServers:     cfg.MCPServers,
		DisableTools:   cfg.DisableTools,
		ProtectedPaths: cfg.ProtectedPaths,
		ToolPolicy:     cfg.ToolPolicy,
	}
}

// ProviderCommandForLaunch selects the configured command without starting a process.
// Cache identity uses this too, including while holding the catalog lock.
func ProviderCommandForLaunch(cfg LaunchConfig) (ProviderSpec, string, []string, error) {
	spec, argv, err := ProviderSpecForLaunch(cfg.Provider, cfg.ProviderConfig)
	if err == nil {
		_, err = EffectiveProviderOptions(cfg.Provider, cfg.ProviderConfig, cfg.ProviderOptions)
	}
	if err != nil {
		return spec, "", nil, err
	}
	cmd := strings.TrimSpace(cfg.CommandOverride)
	if cmd == "" {
		envKey := strings.ToUpper(strings.ReplaceAll(spec.ID, "-", "_")) + "_COMMAND"
		cmd = strings.TrimSpace(providerEnvironmentValue(launchEnvironment(cfg), envKey))
	}
	if cmd == "" && len(argv) > 0 {
		cmd = argv[0]
	}
	if cmd == "" && spec.Protocol == "pi-rpc" {
		cmd = strings.TrimSpace(providerEnvironmentValue(launchEnvironment(cfg), "PI_COMMAND"))
		if cmd == "" {
			cmd = strings.TrimSpace(providerEnvironmentValue(launchEnvironment(cfg), "PI_ACP_PI_COMMAND"))
		}
	}
	if cmd == "" {
		cmd = spec.Binary
	}
	return spec, cmd, argv, nil
}

// ResolveProviderLaunch applies the same executable resolution as session launch.
func ResolveProviderLaunch(cfg LaunchConfig) (ProviderSpec, string, []string, error) {
	return resolveProviderLaunch(cfg)
}

func resolveProviderLaunch(cfg LaunchConfig) (ProviderSpec, string, []string, error) {
	spec, cmd, argv, err := ProviderCommandForLaunch(cfg)
	if err != nil {
		return spec, "", nil, err
	}
	if cmd != "" {
		resolveCommand := cmd
		if spec.Protocol == "opencode-http" && strings.HasSuffix(cmd, " acp") {
			resolveCommand = strings.TrimSuffix(cmd, " acp")
		}
		if !strings.HasPrefix(resolveCommand, "http://") && !strings.HasPrefix(resolveCommand, "https://") {
			resolved := execres.LookupEnv(resolveCommand, launchEnvironment(cfg))
			if resolved == "" {
				resolved = resolveCommand
			}
			if resolveCommand != cmd {
				resolved += " acp"
			}
			cmd = resolved
		}
	}
	return spec, cmd, argv, nil
}

// PiCatalogLaunch uses the same interpreter, script and flags as a normal Pi session.
func PiCatalogLaunch(cfg LaunchConfig) (pi.LaunchOptions, error) {
	_, command, argv, err := resolveProviderLaunch(cfg)
	if err != nil {
		return pi.LaunchOptions{}, err
	}
	options, err := EffectiveProviderOptions(cfg.Provider, cfg.ProviderConfig, cfg.ProviderOptions)
	if err != nil {
		return pi.LaunchOptions{}, err
	}
	runtimeOptions, err := resolvePiRuntimeOptions(cfg.Provider, options)
	if err != nil {
		return pi.LaunchOptions{}, err
	}
	return pi.LaunchOptions{
		Command: command, Args: argv[min(1, len(argv)):], Cwd: cfg.Cwd, Env: cfg.Env,
		RPCTimeout: runtimeOptions.rpcTimeout, ExtensionTimeout: runtimeOptions.extensionTimeout,
	}, nil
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

// StartProviderSession launches the appropriate host session for any built-in or custom provider.
func StartProviderSession(cfg LaunchConfig) (ManagedSession, error) {
	cfg, err := effectiveLaunchConfig(cfg)
	if err != nil {
		return nil, err
	}
	cfg.Env = launchEnvironment(cfg)
	spec, cmd, argv, err := ProviderCommandForLaunch(cfg)
	if err != nil {
		return nil, err
	}
	// Fail closed before anything is resolved or spawned: a session that must not touch the
	// workspace cannot run on a protocol with no way to enforce that.
	if cfg.DisableTools {
		if spec.Protocol != "pi-rpc" {
			return nil, fmt.Errorf("provider %q cannot start a session with every tool disabled: only pi can enforce it", spec.ID)
		}
	}
	if cfg.ToolPolicy != nil {
		if spec.Protocol != "pi-rpc" {
			return nil, fmt.Errorf("provider %q cannot start a session under a tool policy: only pi can enforce it", spec.ID)
		}
	}
	spec, cmd, argv, err = resolveProviderLaunch(cfg)
	if err != nil {
		return nil, err
	}
	// A profile's command may name an interpreter plus the script to run. Dropping the tail started
	// the interpreter with the provider's flags instead of the program the user configured.
	var providerArgs []string
	if len(argv) > 1 {
		providerArgs = argv[1:]
	}
	// Keep the inherited daemon environment intact, but let a resolved JS CLI find its
	// interpreter through /usr/bin/env as well. Nil means "inherit the daemon environment".
	if cfg.Env != nil {
		cfg.Env = execres.AppendStandardDirs(cfg.Env)
	}

	switch spec.Protocol {
	case "pi-rpc":
		// The integration extension is what makes rewind possible: pi exposes entry capture and
		// tree navigation only through extensions, so without it `agent.rewind` has no way to
		// reach the provider.
		extPath, extCleanup, extErr := pi.WriteIntegrationExtension(piExtensionOptionsFor(cfg))
		if extErr != nil {
			return nil, extErr
		}
		launchModel := cfg.Model
		if cfg.ModelProvider != "" && cfg.Model != "" {
			launchModel = cfg.ModelProvider + "/" + cfg.Model
		}
		runtimeOptions, optionsErr := resolvePiRuntimeOptions(cfg.Provider, cfg.ProviderOptions)
		if optionsErr != nil {
			extCleanup()
			return nil, optionsErr
		}
		sess, err := pi.StartSession(pi.LaunchOptions{
			Command:          cmd,
			Args:             providerArgs,
			Cwd:              cfg.Cwd,
			Env:              cfg.Env,
			Model:            launchModel,
			ThinkingOptionID: cfg.ThinkingOptionID,
			Session:          cfg.SessionHandle,
			ExtensionPaths:   []string{extPath},
			HomeDir:          cfg.HomeDir,
			NoSession:        cfg.NoSession,
			RequireStop:      cfg.NoSession,
			RPCTimeout:       runtimeOptions.rpcTimeout,
			ExtensionTimeout: runtimeOptions.extensionTimeout,
		})
		if err != nil {
			extCleanup()
			return nil, err
		}
		sess.SetCleanup(extCleanup)
		return sess, nil
	case "opencode-http":
		return startOpenCodeSessionWithArgs(cfg, cmd, providerArgs)
	case "claude-stream":
		return StartClaudeSession(cfg, cmd)
	case "codex-rpc":
		return startCodexSessionWithArgs(cfg, cmd, providerArgs)
	case "mock-native":
		// Scripted provider: no subprocess, no binary. It exists so the end-to-end specs have something that
		// streams deterministically without a model.
		return StartMockSession(MockLaunchOptions{
			Cwd:           cfg.Cwd,
			Model:         cfg.Model,
			ModeID:        cfg.ModeID,
			ThinkingID:    cfg.ThinkingOptionID,
			SessionID:     cfg.SessionHandle,
			FeatureValues: cfg.FeatureValues,
		}), nil
	case "omp-rpc":
		return StartOMPSession(cfg, cmd, providerArgs)
	case "msp":
		return StartMuseSession(cfg, cmd, providerArgs)
	default:
		return StartACPSession(cfg, spec, cmd)
	}
}

// imageBlocksForClaude renders composer images as Anthropic stream-json base64 image blocks.
func imageBlocksForClaude(images []sdk.ImageContent) []map[string]any {
	blocks := make([]map[string]any, 0, len(images))
	for _, img := range images {
		if img.Data == "" {
			continue
		}
		mimeType := img.MimeType
		if mimeType == "" {
			mimeType = "image/png"
		}
		blocks = append(blocks, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mimeType,
				"data":       img.Data,
			},
		})
	}
	return blocks
}

// imageBlocksForCodex renders composer images as codex app-server data-URL image inputs.
func imageBlocksForCodex(images []sdk.ImageContent) []map[string]any {
	blocks := make([]map[string]any, 0, len(images))
	for _, img := range images {
		if img.Data == "" {
			continue
		}
		mimeType := img.MimeType
		if mimeType == "" {
			mimeType = "image/png"
		}
		blocks = append(blocks, map[string]any{
			"type": "image",
			"url":  "data:" + mimeType + ";base64," + img.Data,
		})
	}
	return blocks
}

// imageBlocksForACP renders composer images as ACP prompt image blocks.
func imageBlocksForACP(images []sdk.ImageContent) []map[string]any {
	blocks := make([]map[string]any, 0, len(images))
	for _, img := range images {
		if img.Data == "" {
			continue
		}
		mimeType := img.MimeType
		if mimeType == "" {
			mimeType = "image/png"
		}
		blocks = append(blocks, map[string]any{
			"type":     "image",
			"data":     img.Data,
			"mimeType": mimeType,
		})
	}
	return blocks
}

// imageBlocksForOpenCode renders composer images as OpenCode file parts (data URLs).
func imageBlocksForOpenCode(images []sdk.ImageContent) []map[string]any {
	blocks := make([]map[string]any, 0, len(images))
	for _, img := range images {
		if img.Data == "" {
			continue
		}
		mimeType := img.MimeType
		if mimeType == "" {
			mimeType = "image/png"
		}
		blocks = append(blocks, map[string]any{
			"type": "file",
			"mime": mimeType,
			"url":  "data:" + mimeType + ";base64," + img.Data,
		})
	}
	return blocks
}

// BuildCompactSnapshot dedupes thinking option sets so the catalog can be sent without
// repeating the same 7-entry option list on every model of a provider.
//
// Mirrors CompactProviderSnapshotSchema: models drop `provider` (inherited from the entry) and
// `thinkingOptions` (replaced by an index into `thinkingSets`). The app's provider cache reads
// compactSnapshot and rehydrates it; without it every snapshot re-downloads full option lists.
func BuildCompactSnapshot(entries []map[string]any) map[string]any {
	thinkingSets := make([]map[string]any, 0)
	index := make(map[string]int)

	compactEntries := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		out := make(map[string]any, len(entry))
		for k, v := range entry {
			if k == "models" {
				continue
			}
			out[k] = v
		}
		models, _ := entry["models"].([]pi.CatalogModel)
		if len(models) > 0 {
			compact := make([]map[string]any, 0, len(models))
			for _, model := range models {
				m := map[string]any{
					"id":           model.ID,
					"label":        model.Label,
					"isSelectable": model.IsSelectable,
					"isDefault":    model.IsDefault,
				}
				// Aliases are how the client resolves a remembered model id (findModelByReference), so
				// dropping them here lost the mapping for every client that read the compact snapshot.
				if len(model.Aliases) > 0 {
					m["aliases"] = model.Aliases
				}
				if model.Legacy {
					m["legacy"] = true
				}
				if model.Description != "" {
					m["description"] = model.Description
				}
				if model.ContextWindowMaxTokens > 0 {
					m["contextWindowMaxTokens"] = model.ContextWindowMaxTokens
				}
				if len(model.Metadata) > 0 {
					m["metadata"] = model.Metadata
				}
				if len(model.ThinkingOptions) > 0 {
					key := thinkingSetKey(model.ThinkingOptions, model.DefaultThinkingOptionID)
					idx, ok := index[key]
					if !ok {
						idx = len(thinkingSets)
						index[key] = idx
						thinkingSets = append(thinkingSets, map[string]any{
							"options":         model.ThinkingOptions,
							"defaultOptionId": model.DefaultThinkingOptionID,
						})
					}
					m["thinkingSet"] = idx
				}
				compact = append(compact, m)
			}
			out["models"] = compact
		}
		compactEntries = append(compactEntries, out)
	}

	return map[string]any{
		"entries":      compactEntries,
		"thinkingSets": thinkingSets,
	}
}

func thinkingSetKey(options []pi.ThinkingOption, defaultID string) string {
	b, err := json.Marshal(options)
	if err != nil {
		return defaultID
	}
	return defaultID + "|" + string(b)
}

// IsKnownProvider reports whether id matches a built-in provider.
//
// Resuming a record whose provider this build does not register cannot work: the command it
// names may not exist, and the resulting failure is an opaque exec error instead of a clear
// "this agent uses a provider you do not have".
func IsKnownProvider(id string) bool {
	if strings.TrimSpace(id) == "" {
		// An empty provider means "pi" for records written before providers were explicit.
		return true
	}
	for _, spec := range BuiltinProviders {
		if spec.ID == id {
			return true
		}
	}
	// A development build serves `mock`; its agents must resume after a restart like any other.
	for _, spec := range registeredTestProviders() {
		if spec.ID == id {
			return true
		}
	}
	return false
}
