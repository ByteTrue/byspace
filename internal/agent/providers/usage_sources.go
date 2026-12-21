package providers

// UsageSource describes quota origins, not agent providers. Unsupported sources remain
// visible so installing an agent never implies that its account quota can be read.
type UsageSource struct {
	ID, Label, Refresh string
}

var UsageSources = []UsageSource{
	{"claude", "Claude", "unsupported"},
	{"codex", "Codex", "observed"},
	{"copilot", "GitHub Copilot", "unsupported"},
	{"cursor", "Cursor", "unsupported"},
	{"grok", "Grok", "unsupported"},
	{"kimi", "Kimi", "unsupported"},
	{"minimax", "MiniMax", "unsupported"},
	{"omp", "Oh My Pi", "manual"},
	{"opencode-go", "OpenCode Go", "unsupported"},
	{"openrouter-host", "OpenRouter host", "unsupported"},
	{"zai", "Z.ai", "unsupported"},
	{"antigravity", "Antigravity", "manual"},
	{"muse", "Muse Code", "manual"},
}
