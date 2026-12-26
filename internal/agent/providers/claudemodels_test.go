package providers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Three models on one side and sixteen plus aliases on the other meant the picker offered a fraction of
// what the provider has, missing every long-context variant.
func TestClaudeManifestModelsCoverage(t *testing.T) {
	models := ClaudeManifestModels()
	if len(models) != 21 {
		t.Fatalf("models = %d, want 20 manifest entries plus alias", len(models))
	}

	ids := make(map[string]bool, len(models))
	for _, model := range models {
		ids[model.ID] = true
		if model.Provider != "claude" {
			t.Fatalf("%s has provider %q", model.ID, model.Provider)
		}
	}
	// Every long-context variant is present: that is the whole reason a user picks one.
	for _, want := range []string{
		"claude-opus-4-8[1m]", "claude-sonnet-5[1m]", "claude-opus-4-7[1m]",
		"claude-opus-4-6[1m]", "claude-sonnet-4-6[1m]",
		// An alias resolves to its base model but is offered under its own id.
		"claude-fable-5[1m]",
	} {
		if !ids[want] {
			t.Fatalf("missing %q", want)
		}
	}
}

func TestClaudeDiscoveryGatesVerifiedModels(t *testing.T) {
	for _, model := range ClaudeManifestModelsForVersion("2.1.321", map[string]struct{}{}) {
		if strings.HasPrefix(model.ID, "claude-mythos-") {
			t.Fatalf("verified model %q appeared without discovery", model.ID)
		}
	}
	discovered := map[string]struct{}{"claude-mythos-5-2": {}}
	models := ClaudeManifestModelsForVersion("2.1.321", discovered)
	found := false
	for _, model := range models {
		if model.ID == "claude-mythos-5-2" {
			found = true
		}
	}
	if !found {
		t.Fatal("discovered Mythos model missing from catalog")
	}
}

func TestClaudeManifestDefaultModel(t *testing.T) {
	var defaults []string
	for _, model := range ClaudeManifestModels() {
		if model.IsDefault {
			defaults = append(defaults, model.ID)
		}
	}
	if len(defaults) != 1 {
		t.Fatalf("defaults = %v", defaults)
	}
	if defaults[0] != "claude-opus-5-5" {
		t.Fatalf("default = %q, want the latest manifest model", defaults[0])
	}
}

// `Off` only when the model accepts disabling thinking; `Ultra Code` only when it declares xhigh.
func TestClaudeThinkingOptions(t *testing.T) {
	byID := make(map[string][]string, 16)
	for _, model := range ClaudeManifestModels() {
		ids := make([]string, 0, len(model.ThinkingOptions))
		for _, option := range model.ThinkingOptions {
			ids = append(ids, option.ID)
			if model.DefaultThinkingOptionID != "" {
				foundDefault := false
				for _, candidate := range model.ThinkingOptions {
					if candidate.ID == model.DefaultThinkingOptionID && candidate.IsDefault {
						foundDefault = true
					}
				}
				if !foundDefault {
					t.Fatalf("%s: default %q is not marked", model.ID, model.DefaultThinkingOptionID)
				}
			}
		}
		byID[model.ID] = ids
	}

	// Independent Ultracode folds onto xhigh on supported versions.
	var opus5Options []string
	for _, option := range byID["claude-opus-5"] {
		opus5Options = append(opus5Options, option)
	}
	if strings.Contains(strings.Join(opus5Options, ","), "ultracode") {
		t.Fatalf("independent Ultracode still offered on current version: %v", opus5Options)
	}

	// A standard-effort model has no xhigh and therefore no Ultra Code.
	sonnet46 := byID["claude-sonnet-4-6"]
	for _, id := range sonnet46 {
		if id == "xhigh" || id == "ultracode" {
			t.Fatalf("sonnet-4-6 offers %q but declares standard effort: %v", id, sonnet46)
		}
	}

	// Haiku declares no effort levels: no thinking menu at all rather than a menu of one.
	if got := byID["claude-haiku-4-5"]; len(got) != 0 {
		t.Fatalf("haiku options = %v", got)
	}
}

// Fast mode is per model: enabling it on a model that does not support it makes the provider reject the
// launch, so the toggle has to know.
func TestClaudeModelSupportsFastMode(t *testing.T) {
	for _, supported := range []string{"claude-opus-5", "claude-opus-4-8[1m]", "claude-opus-4-7"} {
		if !ClaudeModelSupportsFastMode(supported) {
			t.Fatalf("%s should support fast mode", supported)
		}
	}
	for _, unsupported := range []string{"claude-sonnet-5", "claude-sonnet-4-6", "claude-haiku-4-5", "unknown-model"} {
		if ClaudeModelSupportsFastMode(unsupported) {
			t.Fatalf("%s should not support fast mode", unsupported)
		}
	}
}

// A dated id resolves to its manifest entry so fast mode and thinking options stay correct.
func TestNormalizeClaudeModelID(t *testing.T) {
	if got := normalizeClaudeModelID("claude-opus-4-8-20260101"); got != "claude-opus-4-8" {
		t.Fatalf("dated id = %q", got)
	}
	if got := normalizeClaudeModelID("claude-fable-5[1m]"); got != "claude-fable-5" {
		t.Fatalf("alias = %q", got)
	}
	if got := normalizeClaudeModelID("  claude-opus-5  "); got != "claude-opus-5" {
		t.Fatalf("whitespace = %q", got)
	}
	// An unknown id is returned as-is rather than dropped: the provider may know a model we do not.
	if got := normalizeClaudeModelID("claude-something-new"); got != "claude-something-new" {
		t.Fatalf("unknown = %q", got)
	}
}

func TestProviderFeaturesFollowResolvedAdapterNotSelectionName(t *testing.T) {
	for _, id := range []string{"claude", "codex"} {
		spec := requireProviderSpec(t, id, map[string]any{"extends": "acp", "command": []any{"fixture"}})
		model := sdk.CatalogModel{ID: "claude-opus-5-5", Metadata: map[string]any{
			"independentUltracode": true,
			"serviceTiers":         []map[string]any{{"id": "priority"}},
		}}
		if controls := ProviderFeaturesForModel(spec, model); len(controls) != 0 {
			t.Errorf("%s ACP override received native controls: %+v", id, controls)
		}
	}
}

// Offering the toggle on a model that does not support it lets the user turn on something the provider
// then rejects at launch, which reads as the provider being broken.
func TestProviderFeaturesForFiltersFastMode(t *testing.T) {
	// A model that supports it keeps the toggle.
	withFast := ProviderFeaturesFor("claude", "claude-opus-5")
	found := false
	for _, feature := range withFast {
		if feature.ID == "fast_mode" {
			found = true
		}
	}
	if !found {
		t.Fatalf("fast mode missing for a supporting model: %+v", withFast)
	}

	// A model that does not support it loses it.
	for _, feature := range ProviderFeaturesFor("claude", "claude-haiku-4-5") {
		if feature.ID == "fast_mode" {
			t.Fatal("fast mode offered on a model that rejects it")
		}
	}

	// No model chosen yet: hide it, then show it once a supporting model is picked.
	for _, feature := range ProviderFeaturesFor("claude", "") {
		if feature.ID == "fast_mode" {
			t.Fatal("fast mode offered before a model is chosen")
		}
	}

	claudeSpec := GetProviderSpec("claude")
	claudeModel := sdk.CatalogModel{
		ID: "claude-opus-5-5", Provider: "claude",
		Metadata: map[string]any{"independentUltracode": true},
	}
	claudeFeatures := ProviderFeaturesForModel(claudeSpec, claudeModel)
	foundUltracode := false
	for _, feature := range claudeFeatures {
		if feature.ID == "ultracode" && feature.Kind == "toggle" {
			foundUltracode = true
		}
	}
	if !foundUltracode {
		t.Fatalf("Claude Ultracode control missing: %+v", claudeFeatures)
	}

	// Codex exposes its speed selector from per-model service tiers instead of a fixed fast toggle.
	codexSpec := GetProviderSpec("codex")
	codexModel := sdk.CatalogModel{
		ID: "gpt-5.4", Provider: "codex",
		Metadata: map[string]any{"serviceTiers": []map[string]any{{"id": "priority", "name": "Fast", "description": "Faster processing"}}},
	}
	codexFeatures := ProviderFeaturesForModel(codexSpec, codexModel)
	var speed *FeatureDefinition
	for i := range codexFeatures {
		if codexFeatures[i].ID == "service_tier" {
			speed = &codexFeatures[i]
		}
		if codexFeatures[i].ID == "fast_mode" {
			t.Fatal("legacy Codex fast toggle should not be offered")
		}
	}
	if speed == nil || len(speed.Options) != 2 || speed.Options[1].ID != "priority" {
		t.Fatalf("Codex service tier options: %+v", codexFeatures)
	}
	planIndex, speedIndex := -1, -1
	for i, feature := range codexFeatures {
		if feature.ID == "plan_mode" {
			planIndex = i
		}
		if feature.ID == "service_tier" {
			speedIndex = i
		}
	}
	if speedIndex < 0 || planIndex < 0 || speedIndex > planIndex {
		t.Fatalf("Codex Speed should precede Plan: %+v", codexFeatures)
	}
	if len(ProviderFeaturesForModel(codexSpec, sdk.CatalogModel{ID: "plain", Provider: "codex"})) > 1 {
		t.Fatal("Codex speed selector offered without model service tiers")
	}
}

// Claude Code is an Anthropic-compatible client: a gateway's models live in the user's own
// settings.json. The picker has to offer the same ids the CLI would accept.
func TestClaudeModelsIncludeSettingsModels(t *testing.T) {
	t.Setenv("ANTHROPIC_BASE_URL", "")
	dir := t.TempDir()
	settings := `{
		"model": "opus",
		"env": {
			"ANTHROPIC_DEFAULT_SONNET_MODEL": "my-gateway/sonnet",
			"ANTHROPIC_DEFAULT_OPUS_MODEL": "claude-opus-4-7"
		},
		"modelPicker": {
			"options": [
				{"model": "gsmagpie/glm-5.3[1m]", "label": "GLM-5.3", "description": "via magpie"},
				{"model": "claude-opus-4-7", "label": "Route to Opus"}
			]
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", dir)

	models := ClaudeModelsWithSettings(nil)
	byID := make(map[string]int, len(models))
	for index, model := range models {
		byID[model.ID] = index
	}

	custom, ok := byID["gsmagpie/glm-5.3[1m]"]
	if !ok {
		t.Fatal("third-party modelPicker model is missing")
	}
	if models[custom].Label != "GLM-5.3" || models[custom].Description != "via magpie" {
		t.Fatalf("modelPicker label/description = %q/%q", models[custom].Label, models[custom].Description)
	}
	if models[custom].DefaultThinkingOptionID != "high" {
		t.Fatalf("custom model default thinking = %q, want high", models[custom].DefaultThinkingOptionID)
	}
	if models[custom].ContextWindowMaxTokens != 1_000_000 {
		t.Fatalf("custom [1m] context window = %d", models[custom].ContextWindowMaxTokens)
	}

	if _, ok := byID["my-gateway/sonnet"]; !ok {
		t.Fatal("env.ANTHROPIC_DEFAULT_SONNET_MODEL model is missing")
	}
	if _, ok := byID["opus"]; !ok {
		t.Fatal("settings.model alias is missing")
	}

	manifestCount := len(ClaudeManifestModelsForVersion("", map[string]struct{}{}))
	seen := make(map[string]bool, len(models))
	for _, model := range models {
		if seen[model.ID] {
			t.Fatalf("duplicate catalog entry %q", model.ID)
		}
		seen[model.ID] = true
	}
	// One manifest id also appeared in modelPicker options and env: the settings sources must not
	// duplicate it, and the two genuinely new ids must be appended.
	if got := len(models) - manifestCount; got != 3 {
		t.Fatalf("settings additions = %d, want 3 (glm, sonnet, opus)", got)
	}
}

func TestClaudeSettingsCatalogHidesVerifiedModelsUntilDiscovery(t *testing.T) {
	for _, model := range ClaudeModelsWithSettings(nil) {
		if strings.HasPrefix(model.ID, "claude-mythos-") {
			t.Fatalf("verified model appeared before discovery: %s", model.ID)
		}
	}
}

// A corrupt settings file must leave the manifest catalog intact rather than empty the picker.
func TestClaudeSettingsMalformedFallsBackToManifest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	if got := len(ClaudeModelsWithSettings(nil)); got != len(ClaudeManifestModelsForVersion("", map[string]struct{}{})) {
		t.Fatalf("models = %d, want manifest only", got)
	}
}
