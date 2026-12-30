package config

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// Live keeps the starting snapshot separate from the last successful reload.
// A second reload must still report a pending restart.
type Live struct {
	hosts, origins   []string
	allHosts         bool
	webDefault       bool
	Home             string
	Startup, Current Document
	Overrides        map[string]any
}

func (l *Live) Value(key string) (any, bool) {
	if v, ok := l.Overrides[key]; ok {
		return v, true
	}
	return l.Current.Get(key)
}

func (l *Live) Settings() map[string]any {
	enabled, wasSet := l.Value("daemon.relay.enabled")
	_, wasSetAtStart := l.Startup.Get("daemon.relay.enabled")
	if !wasSet {
		enabled = !wasSetAtStart
	}
	p := l.Policy()
	out := map[string]any{"relayEnabled": enabled, "webUiEnabled": l.WebEnabled(), "hostnames": p.Hosts, "trustedProxies": p.Proxies, "corsAllowedOrigins": p.Origins}
	if p.AllHosts {
		out["hostnames"] = true
	}
	if p.AllProxies {
		out["trustedProxies"] = true
	}
	for _, key := range []string{"terminalProfiles", "agentProfiles"} {
		if v, ok := l.Value("daemon." + key); ok {
			out[key] = Redact(key, v)
		}
	}
	return out
}

func changed(a, b Document) []string {
	var paths []string
	var compare func(string, any, any)
	compare = func(prefix string, before, after any) {
		if reflect.DeepEqual(before, after) {
			return
		}
		left, ok1 := before.(map[string]any)
		right, ok2 := after.(map[string]any)
		if (ok1 || before == nil) && (ok2 || after == nil) && (ok1 || ok2) {
			for k, v := range left {
				compare(prefix+"."+k, v, right[k])
			}
			for k, v := range right {
				if _, ok := left[k]; !ok {
					compare(prefix+"."+k, nil, v)
				}
			}
			return
		}
		paths = append(paths, strings.TrimPrefix(prefix, "."))
	}
	compare("", map[string]any(a), map[string]any(b))
	slices.Sort(paths)
	return paths
}

func reloadable(key string) bool {
	if key == "providers.local.sttSha256" || key == "providers.local.ttsSha256" || strings.HasPrefix(key, "features.dictation.") || strings.HasPrefix(key, "features.voiceMode.") {
		return true
	}
	if strings.HasPrefix(key, "daemon.mcpServer.") || key == "daemon.mcpServer" {
		return true
	}
	if strings.HasPrefix(key, "agents.providers.") && strings.Contains(key, ".byspaceTools.") || strings.HasPrefix(key, "agents.skills.") {
		return true
	}
	switch key {
	case "daemon.appendSystemPrompt", "agents.metadataGeneration.providers", "agents.metadataGeneration.instructions", "daemon.mcp.enabled", "daemon.mcp.injectIntoAgents", "daemon.tools.enabled",
		"daemon.tools.groups.orchestration", "daemon.tools.groups.schedules", "daemon.tools.groups.changeRequests",
		"daemon.tools.groups.browser", "daemon.usage.enabled", "daemon.usage.sources", "daemon.browserTools.enabled",
		"daemon.autoArchiveAfterMerge", "daemon.defaultSystemPrompt", "agents.idleRuntimeCleanup",
		"agents.resumeOnStartup", "daemon.auth.password", "daemon.terminalProfiles",
		"daemon.agentProfiles", "daemon.hostnames", "daemon.trustedProxies",
		"daemon.cors.allowedOrigins", "daemon.relay.enabled", "daemon.relay.endpoint",
		"daemon.relay.publicEndpoint", "daemon.relay.useTls", "daemon.relay.publicUseTls",
		"daemon.relay.requireProtectedSecurity":
		return true
	}
	return false
}

func (l *Live) Reload() (map[string]any, error) {
	next, err := Read(l.Home)
	if err != nil {
		return nil, err
	}
	if err := next.runnable(); err != nil {
		return nil, err
	}
	startup, _ := listeners(l.Startup.Listen())
	current, _ := listeners(l.Current.Listen())
	desired, _ := listeners(next.Listen())
	applied, restart, ignored := []string{}, []string{}, []string{}
	for _, key := range changed(l.Current, next) {
		if _, ok := l.Overrides[key]; ok {
			ignored = append(ignored, key)
		} else if reloadable(key) || key == "daemon.listen" && !slices.Equal(current[1:], desired[1:]) {
			applied = append(applied, key)
		}
	}
	for _, key := range changed(l.Startup, next) {
		if key == "daemon.listen" && startup[0] == desired[0] {
			continue
		}
		if _, ok := l.Overrides[key]; !ok && !reloadable(key) && key != "version" && key != "$schema" {
			restart = append(restart, key)
		}
	}
	l.Current = next
	return map[string]any{"appliedPaths": applied, "restartRequiredPaths": restart, "overrideControlledPaths": ignored, "restartCommand": fmt.Sprintf("byspace daemon restart --home %q", l.Home)}, nil
}
