package providers

import (
	"fmt"
	"strings"
)

// ResolveMetadataModel leaves unqualified Pi model IDs to the user's CLI settings.
func (spec ProviderSpec) ResolveMetadataModel(model string) (string, string, error) {
	if spec.Protocol == "mock-native" && model == "" {
		model = "e2e-fast-stream"
	}
	provider, id, err := spec.ResolveModelIdentity(model, nil)
	if spec.Protocol == "pi-rpc" && !strings.Contains(model, "/") {
		provider = ""
	}
	return provider, id, err
}

// ResolveModelIdentity only splits provider/model for protocols with a separate provider field.
// Claude and ACP accept native IDs such as deepseek/deepseek-flash[1m] verbatim.
func (spec ProviderSpec) ResolveModelIdentity(combined string, options map[string]any) (string, string, error) {
	combined = strings.TrimSpace(combined)
	provider := firstOptionString(options, "modelProvider", "model_provider", "providerID")
	model := combined
	if before, after, ok := strings.Cut(combined, "/"); ok {
		if strings.TrimSpace(before) == "" || strings.TrimSpace(after) == "" {
			return "", "", fmt.Errorf("invalid model %q: expected provider/model", combined)
		}
		// Native Codex model IDs may contain several slashes. Only split the wire prefixes
		// BySpace itself emits; other prefixes belong to the native model ID.
		if spec.Protocol == "pi-rpc" || spec.Protocol == "omp-rpc" || spec.Protocol == "opencode-http" || spec.Protocol == "msp" ||
			(spec.Protocol == "codex-rpc" && (before == "openai" || before == "magpie")) {
			provider, model = strings.TrimSpace(before), strings.TrimSpace(after)
		}
	}
	if provider == "" {
		switch spec.Protocol {
		case "pi-rpc", "claude-stream":
			provider = "anthropic"
		case "codex-rpc":
			// Codex owns its default provider in config.toml. A bare native model id must not
			// override a custom model_provider with openai.
			provider = ""
		default:
			provider = spec.ID
		}
	}
	if strings.ContainsRune(model, 0) || strings.ContainsRune(provider, 0) {
		return "", "", fmt.Errorf("invalid model identity")
	}
	return provider, model, nil
}

func firstOptionString(options map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := options[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
