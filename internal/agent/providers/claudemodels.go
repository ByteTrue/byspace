package providers

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Claude thinking option ids.
const (
	claudeDefaultThinkingOptionID   = "high"
	claudeDisabledThinkingOptionID  = "off"
	claudeUltraCodeThinkingOptionID = "ultracode"
)

// claudeEffortLabels is the display text for each effort level.
var claudeEffortLabels = map[string]string{
	"low":    "Low",
	"medium": "Medium",
	"high":   "High",
	"xhigh":  "Extra High",
	"max":    "Max",
}

// claudeEffortLevels are the two level sets a model can declare.
//
// `xhigh` exists only on the newer models; a model that does not list it would reject the value, which
// is why the set is per model rather than global.
var (
	claudeEffortStandard = []string{"low", "medium", "high", "max"}
	claudeEffortXHigh    = []string{"low", "medium", "high", "xhigh", "max"}
)

// claudeManifestEntry is one model as the manifest declares it.
type claudeManifestEntry struct {
	ID                       string
	Label                    string
	Description              string
	Aliases                  []string
	MinimumClaudeCodeVersion string
	RequiresDiscovery        bool
	DefaultThinkingOptionID  string
	ContextWindowMaxTokens   int
	EffortLevels             []string
	SupportsThinkingDisabled bool
	SupportsFastMode         bool
	// Legacy marks previous-release models so pickers can fold them behind current flagships.
	Legacy bool
	// DefaultPriority picks the default model: the highest wins. Zero means "not a candidate".
	DefaultPriority int
}

// claudeModelManifest is the model list, in display order.
//
// Ported from claude/model-manifest.ts. Go shipped three models while the node daemon ships sixteen plus
// their aliases, so the Claude model picker was missing most of what the provider offers — including
// every long-context (`[1m]`) variant, which is the whole reason a user picks one.
//
// Ordering is the manifest's own: the picker renders in this order and the default is chosen by
// defaultPriority, not by position.
var claudeModelManifest = []claudeManifestEntry{
	{ID: "claude-opus-5-5", Label: "Opus 5.5", Description: "Opus 5.5 · Latest release", MinimumClaudeCodeVersion: "2.1.280", DefaultThinkingOptionID: "medium", DefaultPriority: 3, ContextWindowMaxTokens: 1_000_000, EffortLevels: claudeEffortXHigh, SupportsFastMode: true},
	{ID: "claude-opus-5", Label: "Opus 5", Description: "Opus 5 · Previous release", MinimumClaudeCodeVersion: "2.1.219", DefaultPriority: 2, ContextWindowMaxTokens: 1_000_000, EffortLevels: claudeEffortXHigh, SupportsThinkingDisabled: true, SupportsFastMode: true, Legacy: true},
	{ID: "claude-mythos-5-2", Label: "Mythos 5.2", Description: "Mythos 5.2 · Requires verified access", MinimumClaudeCodeVersion: "2.1.321", RequiresDiscovery: true, DefaultThinkingOptionID: "medium", ContextWindowMaxTokens: 1_000_000, EffortLevels: claudeEffortXHigh, SupportsFastMode: true},
	{ID: "claude-mythos-5-1", Label: "Mythos 5.1", Description: "Mythos 5.1 · Requires verified access", RequiresDiscovery: true, ContextWindowMaxTokens: 1_000_000, EffortLevels: claudeEffortXHigh, Legacy: true},
	{ID: "claude-fable-5-2", Label: "Fable 5.2", Description: "Fable 5.2 · Most powerful model", MinimumClaudeCodeVersion: "2.1.321", DefaultThinkingOptionID: "medium", ContextWindowMaxTokens: 1_000_000, EffortLevels: claudeEffortXHigh, SupportsFastMode: true},
	{ID: "claude-fable-5-1", Label: "Fable 5.1", Description: "Fable 5.1 · Previous release", ContextWindowMaxTokens: 1_000_000, EffortLevels: claudeEffortXHigh, Legacy: true},
	{ID: "claude-fable-5", Label: "Fable 5", Aliases: []string{"claude-fable-5[1m]"},
		ContextWindowMaxTokens: 1_000_000, EffortLevels: claudeEffortXHigh},
	{ID: "claude-opus-4-8[1m]", Label: "Opus 4.8 1M", Legacy: true, ContextWindowMaxTokens: 1_000_000,
		EffortLevels: claudeEffortXHigh, SupportsThinkingDisabled: true, SupportsFastMode: true},
	{ID: "claude-opus-4-8", Label: "Opus 4.8", Legacy: true, DefaultPriority: 1, ContextWindowMaxTokens: 200_000,
		EffortLevels: claudeEffortXHigh, SupportsThinkingDisabled: true, SupportsFastMode: true},
	{ID: "claude-sonnet-5-5", Label: "Sonnet 5.5", Description: "Sonnet 5.5 · Best for everyday tasks", MinimumClaudeCodeVersion: "2.1.284", DefaultThinkingOptionID: "medium", ContextWindowMaxTokens: 1_000_000, EffortLevels: claudeEffortXHigh},
	{ID: "claude-sonnet-5", Label: "Sonnet 5", Description: "Sonnet 5 · Previous release", ContextWindowMaxTokens: 200_000, EffortLevels: claudeEffortXHigh, SupportsThinkingDisabled: true, Legacy: true},
	{ID: "claude-sonnet-5[1m]", Label: "Sonnet 5 1M", ContextWindowMaxTokens: 1_000_000,
		EffortLevels: claudeEffortXHigh, SupportsThinkingDisabled: true},
	{ID: "claude-opus-4-7[1m]", Label: "Opus 4.7 1M", Legacy: true, ContextWindowMaxTokens: 1_000_000,
		EffortLevels: claudeEffortXHigh, SupportsThinkingDisabled: true, SupportsFastMode: true},
	{ID: "claude-opus-4-7", Label: "Opus 4.7", Legacy: true, ContextWindowMaxTokens: 200_000,
		EffortLevels: claudeEffortXHigh, SupportsThinkingDisabled: true, SupportsFastMode: true},
	{ID: "claude-opus-4-6[1m]", Label: "Opus 4.6 1M", Legacy: true, ContextWindowMaxTokens: 1_000_000,
		EffortLevels: claudeEffortStandard, SupportsThinkingDisabled: true, SupportsFastMode: true},
	{ID: "claude-opus-4-6", Label: "Opus 4.6", Legacy: true, ContextWindowMaxTokens: 200_000,
		EffortLevels: claudeEffortStandard, SupportsThinkingDisabled: true, SupportsFastMode: true},
	{ID: "claude-sonnet-4-6[1m]", Label: "Sonnet 4.6 1M", Legacy: true, ContextWindowMaxTokens: 1_000_000,
		EffortLevels: claudeEffortStandard, SupportsThinkingDisabled: true},
	{ID: "claude-sonnet-4-6", Label: "Sonnet 4.6", Legacy: true, ContextWindowMaxTokens: 200_000,
		EffortLevels: claudeEffortStandard, SupportsThinkingDisabled: true},
	{ID: "claude-haiku-5-5", Label: "Haiku 5.5", Description: "Haiku 5.5 · Fastest for quick answers", MinimumClaudeCodeVersion: "2.1.293", DefaultThinkingOptionID: "medium", ContextWindowMaxTokens: 1_000_000, EffortLevels: claudeEffortXHigh, SupportsThinkingDisabled: true},
	{ID: "claude-haiku-4-5", Label: "Haiku 4.5", Description: "Haiku 4.5 · Previous release", ContextWindowMaxTokens: 200_000, Legacy: true},
}

// ClaudeManifestModels builds the catalog entries for Claude.
//
// An alias becomes its own entry that resolves to the base model: the provider accepts the alias as a
// model id, so the picker has to offer it, but choosing it must not create a second "model" with its own
// thinking configuration.
func ClaudeManifestModels() []sdk.CatalogModel {
	return ClaudeManifestModelsForVersion("", nil)
}

// ClaudeManifestModelsForVersion applies release and verified-access gates from the upstream
// curated Claude manifest. A nil discovery set means no discovery result was requested.
func ClaudeManifestModelsForVersion(version string, discovered map[string]struct{}) []sdk.CatalogModel {
	independentUltracode := version == "" || claudeCodeVersionAtLeast(version, "2.1.284")
	available := make([]claudeManifestEntry, 0, len(claudeModelManifest))
	for _, entry := range claudeModelManifest {
		if entry.MinimumClaudeCodeVersion != "" && version != "" && !claudeCodeVersionAtLeast(version, entry.MinimumClaudeCodeVersion) {
			continue
		}
		if discovered != nil && entry.RequiresDiscovery {
			if _, ok := discovered[entry.ID]; !ok {
				continue
			}
		}
		available = append(available, entry)
	}
	defaultID := ""
	highestPriority := 0
	for _, entry := range available {
		if entry.DefaultPriority > highestPriority {
			highestPriority = entry.DefaultPriority
			defaultID = entry.ID
		}
	}

	out := make([]sdk.CatalogModel, 0, len(available))
	for _, entry := range available {
		thinkingOptions := claudeThinkingOptions(entry, independentUltracode)
		model := sdk.CatalogModel{
			ID: entry.ID, Label: entry.Label, Description: entry.Description, Provider: "claude",
			IsSelectable: true, IsDefault: entry.ID == defaultID,
			Legacy:          entry.ID != defaultID && entry.Legacy,
			ThinkingOptions: thinkingOptions, DefaultThinkingOptionID: entry.DefaultThinkingOptionID,
			ContextWindowMaxTokens: entry.ContextWindowMaxTokens,
			Metadata:               map[string]any{"independentUltracode": independentUltracode},
		}
		if model.DefaultThinkingOptionID == "" && len(thinkingOptions) > 0 {
			model.DefaultThinkingOptionID = claudeDefaultThinkingOptionID
		}
		out = append(out, model)
		for _, alias := range entry.Aliases {
			aliased := model
			aliased.ID = alias
			aliased.IsDefault = false
			aliased.IsSelectable = false
			aliased.Aliases = nil
			out = append(out, aliased)
		}
	}
	return out
}

// ClaudeCatalogSettings returns only model metadata for the cache key. Credentials and
// unrelated settings must not affect the picker or appear in the provider snapshot.
func ClaudeCatalogSettings(cfg map[string]any) ClaudePicker {
	env, _ := cfg["env"].(map[string]any)
	dir := resolveClaudeConfigDir(configStringField(env, "CLAUDE_CONFIG_DIR"))
	models, selected := readClaudeSettingsModels(dir, configStringField(env, "ANTHROPIC_BASE_URL"))
	return ClaudePicker{Models: models, GatewayDefault: selected}
}

// ClaudeModelsWithSettings uses an explicit gateway picker instead of guessing that
// the gateway also serves every first-party model.
//
// Claude Code is an Anthropic-compatible client: third-party gateways (Z.AI, a local router, an
// OpenRouter shim) are selected by writing the model id into settings.json — its own picker reads
// `modelPicker.options`, `model` and the `ANTHROPIC_*_MODEL` env keys. The daemon shipped only the
// Anthropic manifest, so those users saw no model they could actually run.
func ClaudeModelsWithSettings(cfg map[string]any) []sdk.CatalogModel {
	return ClaudeModelsWithSettingsVersion(cfg, ProbeClaudeCodeVersion(context.Background(), cfg), map[string]struct{}{})
}

func ClaudeModelsWithSettingsVersion(cfg map[string]any, version string, discovered map[string]struct{}) []sdk.CatalogModel {
	models := ClaudeManifestModelsForVersion(version, discovered)
	picker := ClaudeCatalogSettings(cfg)
	configured, gatewayDefault := picker.Models, picker.GatewayDefault
	if gatewayDefault != "" {
		byID := make(map[string]sdk.CatalogModel, len(models))
		for _, model := range models {
			byID[model.ID] = model
		}
		models = nil
		for _, entry := range configured {
			model, known := byID[entry.ID]
			if !known {
				model = claudeCustomCatalogModel(entry)
			} else if entry.Label != entry.ID {
				model.Label = entry.Label
			}
			model.IsDefault = model.ID == gatewayDefault
			model.Legacy = false
			models = append(models, model)
		}
		return models
	}
	seen := make(map[string]bool, len(models))
	for _, model := range models {
		seen[model.ID] = true
	}

	for _, entry := range configured {
		if seen[entry.ID] {
			continue
		}
		seen[entry.ID] = true
		models = append(models, claudeCustomCatalogModel(entry))
	}
	return models
}

// ClaudePicker is the subset of Claude settings that affects model discovery.
type ClaudePicker struct {
	Models         []claudeSettingsModel
	GatewayDefault string
}

// claudeSettingsModel is one model named in Claude Code's settings.json.
type claudeSettingsModel struct {
	ID          string
	Label       string
	Description string
}

// Claude settings.json keys that name a model. The small/fast and per-family defaults are how
// Claude Code points a gateway at its own model ids.
var claudeSettingsModelEnvKeys = []string{
	"ANTHROPIC_MODEL",
	"ANTHROPIC_SMALL_FAST_MODEL",
	"ANTHROPIC_DEFAULT_FABLE_MODEL",
	"ANTHROPIC_DEFAULT_OPUS_MODEL",
	"ANTHROPIC_DEFAULT_SONNET_MODEL",
	"ANTHROPIC_DEFAULT_HAIKU_MODEL",
}

// readClaudeSettingsModels reads the model ids a user configured, in the order their picker shows
// them: modelPicker options first, then the single `model`, then the per-family env defaults.
//
// A missing or malformed settings file is not an error: the manifest alone is a working catalog,
// and a user editing the file should not lose every model in the picker.
func readClaudeSettingsModels(dir, baseOverride string) ([]claudeSettingsModel, string) {
	path := filepath.Join(dir, "settings.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, ""
	}
	var settings struct {
		Model       string         `json:"model"`
		Env         map[string]any `json:"env"`
		ModelPicker struct {
			Options []struct {
				Model       string `json:"model"`
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"modelPicker"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, ""
	}

	out := make([]claudeSettingsModel, 0, len(settings.ModelPicker.Options)+len(claudeSettingsModelEnvKeys)+1)
	seen := make(map[string]bool)
	add := func(id, label, description string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		if strings.TrimSpace(label) == "" {
			label = id
		}
		out = append(out, claudeSettingsModel{ID: id, Label: label, Description: description})
	}
	for _, option := range settings.ModelPicker.Options {
		add(option.Model, option.Label, firstNonEmpty(option.Description, "From Claude settings.json modelPicker"))
	}
	hasPicker := len(out) > 0
	add(settings.Model, settings.Model, "From Claude settings.json model")
	for _, key := range claudeSettingsModelEnvKeys {
		value, _ := settings.Env[key].(string)
		add(value, value, "From Claude settings.json env."+key)
	}
	base, _ := settings.Env["ANTHROPIC_BASE_URL"].(string)
	base = firstNonEmpty(baseOverride, base, os.Getenv("ANTHROPIC_BASE_URL"))
	endpoint, err := url.Parse(strings.TrimSpace(base))
	if hasPicker && err == nil && endpoint.Hostname() != "" && !strings.EqualFold(endpoint.Hostname(), "api.anthropic.com") {
		selected, _ := settings.Env["ANTHROPIC_MODEL"].(string)
		return out, firstNonEmpty(strings.TrimSpace(settings.Model), strings.TrimSpace(selected), out[0].ID)
	}
	return out, ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// claudeCustomCatalogModel builds a picker entry for a model the manifest does not know.
//
// The gateway accepts the same effort flag as Anthropic's own models, so the standard levels are
// offered; nothing is claimed about fast mode or a context window the model did not declare.
func claudeCustomCatalogModel(configured claudeSettingsModel) sdk.CatalogModel {
	model := sdk.CatalogModel{
		ID:                      configured.ID,
		Label:                   configured.Label,
		Description:             configured.Description,
		Provider:                "claude",
		IsSelectable:            true,
		ThinkingOptions:         claudeThinkingOptions(claudeManifestEntry{EffortLevels: claudeEffortStandard}, true),
		DefaultThinkingOptionID: claudeDefaultThinkingOptionID,
	}
	if strings.HasSuffix(strings.ToLower(configured.ID), "[1m]") {
		model.ContextWindowMaxTokens = 1_000_000
	}
	return model
}

// claudeThinkingOptions builds a model's thinking menu.
//
// Ported from buildThinkingOptions: `Off` only when the model accepts disabling thinking, the effort
// levels it declares, and `Ultra Code` only when it declares `xhigh` (the option is that level in a
// different posture, so a model without it would reject the value).
func claudeThinkingOptions(entry claudeManifestEntry, independentUltracode bool) []sdk.ThinkingOption {
	if len(entry.EffortLevels) == 0 {
		return nil
	}
	out := make([]sdk.ThinkingOption, 0, len(entry.EffortLevels)+2)
	if entry.SupportsThinkingDisabled {
		out = append(out, sdk.ThinkingOption{ID: claudeDisabledThinkingOptionID, Label: "Off"})
	}
	defaultID := entry.DefaultThinkingOptionID
	if defaultID == "" {
		defaultID = claudeDefaultThinkingOptionID
	}
	for _, level := range entry.EffortLevels {
		label := claudeEffortLabels[level]
		if label == "" {
			label = level
		}
		option := sdk.ThinkingOption{ID: level, Label: label, IsDefault: level == defaultID}
		if level == "xhigh" && independentUltracode {
			option.Metadata = map[string]any{"replacesThinkingOptionId": claudeUltraCodeThinkingOptionID}
		}
		out = append(out, option)
	}
	if !independentUltracode && claudeHasEffortLevel(entry.EffortLevels, "xhigh") {
		out = append(out, sdk.ThinkingOption{ID: claudeUltraCodeThinkingOptionID, Label: "Ultra Code"})
	}
	return out
}

func claudeHasEffortLevel(levels []string, expected string) bool {
	for _, level := range levels {
		if level == expected {
			return true
		}
	}
	return false
}

// Fast mode is a per-model capability: enabling it on a model that does not support it makes the provider
// reject the launch. An unknown model returns false so the toggle is hidden rather than offered and then
// failing.
func ClaudeModelSupportsUltracode(modelID string) bool {
	normalized := normalizeClaudeModelID(modelID)
	for _, entry := range claudeModelManifest {
		if entry.ID == normalized {
			return claudeHasEffortLevel(entry.EffortLevels, "xhigh")
		}
	}
	return false
}

func ClaudeModelSupportsFastMode(modelID string) bool {
	normalized := normalizeClaudeModelID(modelID)
	for _, entry := range claudeModelManifest {
		if entry.ID == normalized {
			return entry.SupportsFastMode
		}
	}
	return false
}

// The provider accepts ids like `claude-opus-4-8-20260101`; matching those to the manifest entry keeps
// fast-mode and thinking options correct for a model the user typed by hand.
func normalizeClaudeModelID(modelID string) string {
	trimmed := strings.TrimSpace(modelID)
	if trimmed == "" {
		return ""
	}
	for _, entry := range claudeModelManifest {
		if entry.ID == trimmed {
			return entry.ID
		}
		for _, alias := range entry.Aliases {
			if alias == trimmed {
				return entry.ID
			}
		}
	}
	// A dated suffix: `-YYYYMMDD` at the end.
	if index := strings.LastIndexByte(trimmed, '-'); index > 0 {
		suffix := trimmed[index+1:]
		if len(suffix) == 8 && isAllDigits(suffix) {
			return normalizeClaudeModelID(trimmed[:index])
		}
	}
	return trimmed
}

// isAllDigits reports whether a string is eight decimal digits.
func isAllDigits(value string) bool {
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(value) > 0
}

// ProviderFeaturesFor returns a provider's features, filtered to what the chosen model supports.
func ProviderFeaturesFor(provider, modelID string) []FeatureDefinition {
	return ProviderFeaturesForSpec(GetProviderSpec(provider), provider, modelID)
}

// ProviderFeaturesForSpec resolves the controls offered by a provider model.
func ProviderFeaturesForSpec(spec ProviderSpec, provider, modelID string) []FeatureDefinition {
	if len(spec.Features) == 0 {
		return spec.Features
	}
	isClaude := provider == "claude" || spec.ID == "claude" || spec.Protocol == "claude-stream"
	isCodex := provider == "codex" || spec.ID == "codex" || spec.Protocol == "codex-rpc"
	if !isClaude && !isCodex {
		return spec.Features
	}
	out := make([]FeatureDefinition, 0, len(spec.Features))
	for _, feature := range spec.Features {
		if isClaude && (feature.ID == "fast" || feature.ID == "fast_mode") && !ClaudeModelSupportsFastMode(modelID) {
			continue
		}
		// Codex Speed is built from the selected model's live serviceTiers. Keep accepting
		// fast_mode at runtime for saved sessions, but stop offering the legacy toggle.
		if isCodex && feature.ID == "fast_mode" {
			continue
		}
		out = append(out, feature)
	}
	return out
}

// ProviderFeaturesForModel adds model-specific controls discovered from a live catalog entry.
func ProviderFeaturesForModel(spec ProviderSpec, provider string, model sdk.CatalogModel) []FeatureDefinition {
	features := ProviderFeaturesForSpec(spec, provider, model.ID)
	if spec.Protocol == "claude-stream" || provider == "claude" || spec.ID == "claude" {
		independent, _ := model.Metadata["independentUltracode"].(bool)
		if independent && ClaudeModelSupportsUltracode(model.ID) {
			features = append(features, FeatureDefinition{
				ID: "ultracode", Label: "Ultracode", Description: "Let Claude plan workflows for substantive tasks",
				Kind: "toggle", DefaultValue: false,
			})
		}
		return features
	}
	if spec.Protocol != "codex-rpc" && provider != "codex" && spec.ID != "codex" {
		return features
	}
	var tiers []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if raw, exists := model.Metadata["serviceTiers"]; exists {
		if encoded, err := json.Marshal(raw); err == nil {
			_ = json.Unmarshal(encoded, &tiers)
		}
	}
	options := []sdk.ThinkingOption{{ID: "default", Label: "Normal", IsDefault: true}}
	seen := map[string]bool{"default": true}
	for _, tier := range tiers {
		if tier.ID == "" || seen[tier.ID] {
			continue
		}
		seen[tier.ID] = true
		label := tier.Name
		if label == "" {
			label = tier.ID
		}
		options = append(options, sdk.ThinkingOption{ID: tier.ID, Label: label, Description: tier.Description})
	}
	if len(options) > 1 {
		feature := FeatureDefinition{
			ID: "service_tier", Label: "Speed", Description: "Choose processing speed. Faster tiers increase usage.",
			Kind: "select", DefaultValue: "default", Options: options,
		}
		insertAt := len(features)
		for i, existing := range features {
			if existing.ID == "plan_mode" {
				insertAt = i
				break
			}
		}
		features = append(features, FeatureDefinition{})
		copy(features[insertAt+1:], features[insertAt:])
		features[insertAt] = feature
	}
	return features
}

// ProviderFeaturesForModelSpec also resolves aliases when the model came from a merged catalog.
func ProviderFeaturesForModelSpec(spec ProviderSpec, provider, modelID string, models []sdk.CatalogModel) []FeatureDefinition {
	for _, model := range models {
		matches := model.ID == modelID
		if !matches {
			for _, alias := range model.Aliases {
				if alias == modelID {
					matches = true
					break
				}
			}
		}
		if matches {
			return ProviderFeaturesForModel(spec, provider, model)
		}
	}
	return ProviderFeaturesForSpec(spec, provider, modelID)
}
