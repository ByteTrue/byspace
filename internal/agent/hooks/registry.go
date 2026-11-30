package agenthooks

// Providers lists every agent CLI whose hooks BySpace can install.
//
// The event name to state mapping lives in internal/cli/hooks.go (the shim the command calls), so
// the two halves cannot drift: installing an event that the shim does not understand would run a
// command that reports nothing.
var Providers = []Provider{
	{
		ID:           "claude",
		Kind:         "config-file",
		ConfigDir:    ".claude",
		ConfigFile:   "settings.json",
		ConfigDirEnv: "CLAUDE_CONFIG_DIR",
		Events: []EventDefinition{
			{Name: "UserPromptSubmit", State: StateRunning},
			{Name: "Stop", State: StateIdle},
			{Name: "StopFailure", State: StateIdle},
			{Name: "SessionEnd", State: StateIdle},
			// Notification has no fixed meaning: it fires for idle prompts and for tool
			// approvals, and the shim decides which. Installing it is still right, because an
			// approval prompt is exactly when the user needs the indicator.
			{Name: "Notification"},
		},
	},
	{
		ID:           "codex",
		Kind:         "config-file",
		ConfigDir:    ".codex",
		ConfigFile:   "hooks.json",
		ConfigDirEnv: "CODEX_HOME",
		Events: []EventDefinition{
			{Name: "UserPromptSubmit", State: StateRunning},
			{Name: "PreToolUse", State: StateRunning},
			{Name: "PostToolUse", State: StateRunning},
			{Name: "PermissionRequest", State: StateNeedsInput},
			{Name: "Stop", State: StateIdle},
		},
	},
	{
		ID:              "opencode",
		Kind:            "plugin-file",
		ConfigDir:       "opencode",
		ConfigDirBase:   "xdg-config",
		ConfigFile:      "plugins/byspace-terminal-activity.js",
		ConfigDirEnv:    "OPENCODE_CONFIG_DIR",
		OwnedFileMarker: openCodePluginMarker,
		Source:          openCodePluginSource,
		Events: []EventDefinition{
			{Name: "session.status.busy", State: StateRunning},
			{Name: "session.status.retry", State: StateRunning},
			{Name: "session.status.idle", State: StateIdle},
			{Name: "permission.asked", State: StateNeedsInput},
			{Name: "permission.replied", State: StateRunning},
		},
	},
	{
		ID:              "pi",
		Kind:            "plugin-file",
		ConfigDir:       ".pi/agent",
		ConfigFile:      "extensions/byspace-terminal-activity.ts",
		ConfigDirEnv:    "PI_CODING_AGENT_DIR",
		OwnedFileMarker: piExtensionMarker,
		Source:          piExtensionSource,
		Events: []EventDefinition{
			{Name: "agent_start", State: StateRunning},
			{Name: "ui_prompt_start", State: StateNeedsInput},
			{Name: "ui_prompt_end", State: StateRunning},
			{Name: "agent_settled", State: StateIdle},
			{Name: "session_shutdown", State: StateIdle},
		},
	},
}

// Find returns the provider with the given id.
func Find(id string) (Provider, bool) {
	for _, provider := range Providers {
		if provider.ID == id {
			return provider, true
		}
	}
	return Provider{}, false
}

// providerSwitch reads one provider's switch from daemon.terminalAgentHooks.
//
// The store default is map[string]bool while a value loaded from JSON is map[string]any, so both
// shapes are accepted. The second result reports whether the key is present at all.
func providerSwitch(raw any, id string) (bool, bool) {
	switch values := raw.(type) {
	case map[string]bool:
		enabled, ok := values[id]
		return enabled, ok
	case map[string]any:
		value, ok := values[id]
		if !ok {
			return false, false
		}
		enabled, _ := value.(bool)
		return enabled, true
	}
	return false, false
}

// Sync installs the providers this config turns on and removes the ones it explicitly turns off.
//
// A provider with no switch is left alone: agent config dirs are shared by every BySpace home on
// the machine, so a home that never configured a provider must not delete a hook another home
// installed.
func Sync(config map[string]any) map[string]error {
	results := make(map[string]error)
	for _, provider := range Providers {
		enabled, set := providerSwitch(config["terminalAgentHooks"], provider.ID)
		if !set {
			continue
		}
		results[provider.ID] = applySetting(provider, enabled)
	}
	return results
}

// ApplyChange applies the providers a settings save explicitly switches on or off.
//
// Called after a settings save: reconciling every provider would rewrite unrelated agent config
// files on each save.
func ApplyChange(previous, next map[string]any) map[string]error {
	results := make(map[string]error)
	for _, provider := range Providers {
		before, beforeSet := providerSwitch(previous["terminalAgentHooks"], provider.ID)
		enabled, set := providerSwitch(next["terminalAgentHooks"], provider.ID)
		if !set {
			continue
		}
		// An explicit false must remove the hook even when the saved config had no switch for it:
		// a file can outlive the config that installed it, as the Node daemon's did.
		if beforeSet && before == enabled {
			continue
		}
		results[provider.ID] = applySetting(provider, enabled)
	}
	return results
}

func applySetting(provider Provider, enabled bool) error {
	if enabled {
		return Install(provider)
	}
	return Uninstall(provider)
}

// InstallAll installs every provider's hooks, returning the per-provider outcome.
//
// One failing provider does not stop the others: a user with a broken claude settings file still
// gets working codex hooks, and the error says which one failed.
func InstallAll() map[string]error {
	results := make(map[string]error, len(Providers))
	for _, provider := range Providers {
		results[provider.ID] = Install(provider)
	}
	return results
}

// UninstallAll removes BySpace's hooks from every provider.
func UninstallAll() map[string]error {
	results := make(map[string]error, len(Providers))
	for _, provider := range Providers {
		results[provider.ID] = Uninstall(provider)
	}
	return results
}
