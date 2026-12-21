package providers

import "sort"

// UsageSource describes quota origins, not agent providers. Unsupported sources remain
// visible so installing an agent never implies that its account quota can be read.
type UsageSource struct {
	ID, Label, Refresh string
	ProviderID         string
	Integration        *UsageIntegration
	ConfigurationError string
}

var UsageSources = []UsageSource{
	{ID: "claude", Label: "Claude", Refresh: "observed"},
	{ID: "codex", Label: "Codex", Refresh: "observed"},
	{ID: "copilot", Label: "GitHub Copilot", Refresh: "unsupported"},
	{ID: "cursor", Label: "Cursor", Refresh: "unsupported"},
	{ID: "grok", Label: "Grok", Refresh: "unsupported"},
	{ID: "kimi", Label: "Kimi", Refresh: "unsupported"},
	{ID: "minimax", Label: "MiniMax", Refresh: "manual"},
	{ID: "omp", Label: "Oh My Pi", Refresh: "manual"},
	{ID: "opencode-go", Label: "OpenCode Go", Refresh: "unsupported"},
	{ID: "openrouter-host", Label: "OpenRouter host", Refresh: "manual"},
	{ID: "zai", Label: "Z.ai", Refresh: "unsupported"},
	{ID: "antigravity", Label: "Antigravity", Refresh: "manual"},
	{ID: "muse", Label: "Muse Code", Refresh: "manual"},
}

// AccountUsageFamily selects a supported native reader, including configured aliases.
func AccountUsageFamily(providerID string, cfg map[string]any) string {
	base := configStringField(cfg, "extends")
	// The catalog saves Antigravity's native CLI as an ACP provider. ACP alone
	// does not identify a quota reader; only these two product IDs do.
	if base == "" || base == "acp" && (providerID == "agy" || providerID == "antigravity") {
		base = providerID
	}
	switch base {
	case "agy", "antigravity":
		return "antigravity"
	case "omp", "muse", "claude", "codex":
		return base
	default:
		return ""
	}
}

// UsageSourcesForConfig maps the Antigravity product name to the installed agy key
// and gives each additional configured native launch its own refresh/cache scope.
func UsageSourcesForConfig(configured map[string]any) []UsageSource {
	sources := append([]UsageSource(nil), UsageSources...)
	seen := make(map[string]bool)
	for i := range sources {
		source := &sources[i]
		source.ProviderID = source.ID
		if source.ID == "antigravity" && configured[source.ID] == nil && configured["agy"] != nil {
			source.ProviderID = "agy"
		}
		seen[source.ProviderID] = true
	}
	var aliases []string
	for id, raw := range configured {
		cfg, _ := raw.(map[string]any)
		if !seen[id] && AccountUsageFamily(id, cfg) != "" {
			aliases = append(aliases, id)
		}
	}
	sort.Strings(aliases)
	for _, id := range aliases {
		cfg, _ := configured[id].(map[string]any)
		label := configStringField(cfg, "label")
		if label == "" {
			label = id
		}
		refresh := "manual"
		if family := AccountUsageFamily(id, cfg); family == "claude" || family == "codex" {
			refresh = "observed"
		}
		sources = append(sources, UsageSource{ID: id, ProviderID: id, Label: label, Refresh: refresh})
	}
	return sources
}
