package config

// ClientSettings is an allowlist. Never serialize the config document itself:
// it may contain hashes, provider environment variables or unrecognized fields.
func (l *Live) ClientSettings() map[string]any {
	type object = map[string]any
	flag := func(key string, fallback bool) bool {
		value, ok := l.Value(key)
		if v, b := value.(bool); ok && b {
			return v
		}
		return fallback
	}
	live := l.Settings()
	mcp := flag("daemon.mcp.enabled", true)
	tools := flag("daemon.tools.enabled", mcp && flag("daemon.mcp.injectIntoAgents", true))
	if _, set := l.Value("daemon.tools.enabled"); set {
		mcp = true
	}
	groups := object{}
	for _, name := range []string{"orchestration", "schedules", "changeRequests"} {
		groups[name] = flag("daemon.tools.groups."+name, true)
	}
	groups["browser"] = flag("daemon.tools.groups.browser", flag("daemon.browserTools.enabled", false))
	relay := object{"enabled": live["relayEnabled"], "requireProtectedSecurity": true}
	for _, key := range []string{"endpoint", "publicEndpoint"} {
		if v, ok := l.Value("daemon.relay." + key); ok {
			raw, _ := v.(string)
			if addr, _, err := RelayEndpoint(raw); err == nil {
				relay[key] = addr
			}
		}
	}
	for _, key := range []string{"useTls", "publicUseTls"} {
		if v, ok := l.Value("daemon.relay." + key); ok {
			if b, ok := v.(bool); ok {
				relay[key] = b
			}
		}
	}
	out := object{
		"mcp":                      object{"enabled": mcp, "injectIntoAgents": tools},
		"tools":                    object{"enabled": tools, "groups": groups},
		"browserTools":             object{"enabled": groups["browser"]},
		"usage":                    object{"enabled": flag("daemon.usage.enabled", true), "sourcePolicy": "explicit"},
		"autoArchiveAfterMerge":    flag("daemon.autoArchiveAfterMerge", false),
		"idleRuntimeCleanup":       flag("agents.idleRuntimeCleanup", true),
		"resumeOnStartup":          flag("agents.resumeOnStartup", false),
		"defaultSystemPrompt":      flag("daemon.defaultSystemPrompt", false),
		"enableTerminalAgentHooks": false,
		"relay":                    relay,
		"hostnames":                live["hostnames"], "trustedProxies": live["trustedProxies"],
		"cors": object{"allowedOrigins": live["corsAllowedOrigins"]},
	}
	for _, key := range []string{"terminalProfiles", "agentProfiles"} {
		if v, ok := live[key]; ok {
			out[key] = v
		}
	}
	out["resumePrompt"] = "Resume working."
	if v, ok := l.Value("agents.resumePrompt"); ok {
		out["resumePrompt"] = v
	}
	if v, ok := l.Value("daemon.appendSystemPrompt"); ok {
		out["appendSystemPrompt"] = v
	}
	metadata := object{"providers": []any{}}
	for _, field := range []string{"providers", "instructions"} {
		if v, ok := l.Value("agents.metadataGeneration." + field); ok {
			metadata[field] = Redact(field, v)
		}
	}
	out["metadataGeneration"] = metadata
	if v, ok := l.Value("agents.skills.selection"); ok {
		out["skills"] = object{"selection": v}
	}
	return out
}
