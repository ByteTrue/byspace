package providers

import (
	"fmt"
	"strings"
)

// ResolveMetadataModel leaves unqualified Pi model IDs to the user's CLI settings.
func (spec ProviderSpec) ResolveMetadataModel(model string) (string, string, error) {
	return resolveDriverMetadataModel(spec, model)
}

// ResolveModelIdentity only splits provider/model for protocols with a separate provider field.
// Claude and ACP accept native IDs such as deepseek/deepseek-flash[1m] verbatim.
func (spec ProviderSpec) ResolveModelIdentity(combined string, options map[string]any) (string, string, error) {
	return resolveDriverModelIdentity(spec, combined, options)
}

// resolveModelIdentityWith keeps the shared identity grammar while each protocol supplies
// its own split prefixes and default model provider.
func resolveModelIdentityWith(spec ProviderSpec, combined string, options map[string]any, splits func(string) bool, defaultProvider func(ProviderSpec) string) (string, string, error) {
	combined = strings.TrimSpace(combined)
	provider := firstOptionString(options, "modelProvider", "model_provider", "providerID")
	model := combined
	if before, after, ok := strings.Cut(combined, "/"); ok {
		if strings.TrimSpace(before) == "" || strings.TrimSpace(after) == "" {
			return "", "", fmt.Errorf("invalid model %q: expected provider/model", combined)
		}
		if splits != nil && splits(before) {
			provider, model = strings.TrimSpace(before), strings.TrimSpace(after)
		}
	}
	if provider == "" {
		provider = defaultProvider(spec)
	}
	if strings.ContainsRune(model, 0) || strings.ContainsRune(provider, 0) {
		return "", "", fmt.Errorf("invalid model identity")
	}
	return provider, model, nil
}

func splitAnyModelPrefix(string) bool { return true }

func codexModelPrefix(before string) bool {
	return before == "openai" || before == "magpie"
}

func anthropicDefaultModelProvider(ProviderSpec) string { return "anthropic" }

func codexDefaultModelProvider(ProviderSpec) string { return "" }

func selectionDefaultModelProvider(spec ProviderSpec) string { return spec.ID }

func newModelIdentityHook(splits func(string) bool, defaultProvider func(ProviderSpec) string) func(ProviderSpec, string, map[string]any) (string, string, error) {
	return func(spec ProviderSpec, combined string, options map[string]any) (string, string, error) {
		return resolveModelIdentityWith(spec, combined, options, splits, defaultProvider)
	}
}

func piMetadataModel(spec ProviderSpec, model string) (string, string, error) {
	provider, id, err := resolveModelIdentityWith(spec, model, nil, splitAnyModelPrefix, anthropicDefaultModelProvider)
	if !strings.Contains(model, "/") {
		provider = ""
	}
	return provider, id, err
}

func mockMetadataModel(spec ProviderSpec, model string) (string, string, error) {
	if model == "" {
		model = "e2e-fast-stream"
	}
	return resolveModelIdentityWith(spec, model, nil, nil, selectionDefaultModelProvider)
}

func firstOptionString(options map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := options[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
