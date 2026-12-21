package providers

import (
	"context"
	"fmt"
	"maps"
)

// Claude's live flags must be acknowledged without replacing its query: a
// replacement would destroy background work owned by that process.
func (s *ClaudeSession) ApplyFeatureValues(ctx context.Context, values map[string]any) error {
	s.mu.Lock()
	model := s.model
	current := maps.Clone(s.launchConfig.FeatureValues)
	independent, _ := s.launchConfig.ProviderOptions["independentUltracode"].(bool)
	s.mu.Unlock()
	settings := map[string]any{}
	for key, value := range values {
		enabled, ok := value.(bool)
		if !ok {
			return fmt.Errorf("Claude feature %q requires a boolean", key)
		}
		switch key {
		case "fast_mode":
			if enabled && !ClaudeModelSupportsFastMode(model) {
				return fmt.Errorf("Claude fast mode is not available for model %q", model)
			}
			settings["fastMode"] = enabled
		case "ultracode":
			if !independent {
				return fmt.Errorf("%w: this Claude version does not support independent Ultracode", ErrSettingNeedsRestart)
			}
			if enabled && !ClaudeModelSupportsUltracode(model) {
				return fmt.Errorf("Claude Ultracode is not available for model %q", model)
			}
			settings["ultracode"] = enabled
		default:
			return fmt.Errorf("%w: Claude feature %q is not a live flag", ErrSettingNeedsRestart, key)
		}
	}
	if len(settings) == 0 {
		return nil
	}
	if _, err := s.control(ctx, "apply_flag_settings", map[string]any{"settings": settings}); err != nil {
		return err
	}
	if current == nil {
		current = map[string]any{}
	}
	maps.Copy(current, values)
	s.mu.Lock()
	s.launchConfig.FeatureValues = current
	// Explicit runtime values supersede provider launch defaults too.
	options := maps.Clone(s.launchConfig.ProviderOptions)
	if options == nil {
		options = map[string]any{}
	}
	if value, ok := values["ultracode"]; ok {
		options["ultracode"] = value
	}
	s.launchConfig.ProviderOptions = options
	s.mu.Unlock()
	return nil
}
