package server

import (
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/store"
)

const daemonAuthPatchKey = "password"

// Config reload accounting, ported from daemon-config-store.ts.
//
// The client needs to tell the user which settings took effect and which need a restart. The
// daemon used to answer with three empty lists, so every change looked equally "not applied" —
// the settings page had nothing to report.

// reloadablePaths are the settings the daemon can pick up without restarting, keyed by their
// persisted path.
var reloadablePaths = []string{
	"daemon.relayEndpoints",
	"daemon.hostnames",
	"daemon.cors.allowedOrigins",
	"daemon.trustedProxies",
	"daemon.git.maxProcessesPerSecond",
	"daemon.git.maxProcessConcurrency",
	"daemon.autoArchiveAfterMerge",
	"daemon.terminalAgentHooks",
	"daemon.appendSystemPrompt",
	"daemon.agentProfiles",
	"daemon.providerOrder",
	"daemon.chief",
	"daemon.update",
	// Read from the configuration on every use: keep-awake is read by the executor each time it
	// wakes, and start-at-login is applied whenever the configuration states it. Scheduling a
	// restart for either would interrupt work for nothing.
	"daemon.keepAwake",
	"daemon.startAtLogin",
	// Both are read from the store on every use, so a change takes effect without a restart and
	// scheduling one would interrupt work for nothing.
	"daemon.terminalDefaultShell",
	"daemon.auth.password",
	"app.baseUrl",
	"agents.providers",
	"agents.metadataGeneration",
	"agents.idleRuntimeCleanup",
	"agents.resumeOnStartup",
	"agents.resumePrompt",
	"agents.skills.selection",
	"agents.skills.targets",
	"pluginsEnabled",
}

// environmentOwnedPaths are settings an environment variable owns; editing config.json has no
// effect on them, and the UI must say so instead of silently ignoring the change.
//
// The variable has to be set for the claim to be true. Reporting "the environment owns this" on a
// daemon started without it told the user their edit was ignored when in fact it applied — and the
// node daemon gates each of these on the variable being present (config.ts:735-745).
var environmentOwnedPaths = map[string]string{
	"daemon.listen":                    "BYSPACE_LISTEN",
	"daemon.auth.password":             "BYSPACE_PASSWORD",
	"daemon.relayEndpoints":            "BYSPACE_RELAY_ENDPOINT",
	"daemon.cors.allowedOrigins":       "BYSPACE_CORS_ORIGINS",
	"daemon.hostnames":                 "BYSPACE_HOSTNAMES",
	"daemon.trustedProxies":            "BYSPACE_TRUSTED_PROXIES",
	"app.baseUrl":                      "BYSPACE_APP_BASE_URL",
	"daemon.git.maxProcessesPerSecond": "BYSPACE_GIT_MAX_PROCESSES_PER_SECOND",
	"daemon.git.maxProcessConcurrency": "BYSPACE_GIT_MAX_PROCESS_CONCURRENCY",
}

// envOwnsSetting reports whether the environment variable that owns this setting is set.
//
// The two kinds of variable are tested differently because they mean different things. A listen
// target or an endpoint is owned as soon as the variable exists, even an empty string — that is
// node's `!== undefined` check. Password and trusted proxy overrides ignore blank values because
// BYSPACE_PASSWORD="" is how a shell clears a variable and claiming an override nobody set sends
// the user looking for an env var that is not there (node trims this one: config.ts:742).
func envOwnsSetting(ownedPath, envName string) bool {
	value, present := os.LookupEnv(envName)
	if !present {
		return false
	}
	blankClearsOverride := ownedPath == "daemon.auth.password" || ownedPath == "daemon.trustedProxies"
	if blankClearsOverride {
		return strings.TrimSpace(value) != ""
	}
	return true
}

// pathBelongsTo reports whether a setting path is the owner path or sits underneath it.
func pathBelongsTo(path, owner string) bool {
	return path == owner || strings.HasPrefix(path, owner+".")
}

// A rejected block must not advance the diff baseline: fixing one field can
// make the rest of that block take effect on the next reload.
func (s *Server) reloadConfigReport() (map[string]any, daemonPasswordReload, error) {
	// Serialize the checked read and policy change with password RPCs so a
	// completed rotation cannot be undone by an older reload.
	if s.passwords != nil {
		s.passwords.mutationMu.Lock()
		defer s.passwords.mutationMu.Unlock()
	}
	var change daemonPasswordReload
	config, hash, err := s.store.LoadDaemonConfigWithPassword()
	if err != nil {
		return nil, change, err
	}
	proxies, err := parsePasswordProxies(configuredPasswordProxies(config))
	if err != nil {
		return nil, change, err
	}
	next := s.daemonConfigSnapshotFor(config, hash)

	var providerErr, chiefErr *ProviderValidationFailure
	if err := validateDaemonSettings(map[string]any{"providers": config["providers"]}); err != nil {
		providerErr = providerValidationDetails(err)
	}
	if s.chief != nil {
		chiefErr = s.chief.validateConfig(config)
		if providerErr == nil && chiefErr == nil {
			s.chief.applyConfig(config)
		}
	}

	s.mu.Lock()
	previous := s.lastConfigSnapshot
	if providerErr != nil {
		retainConfigBlock(previous, next, "agents", "providers")
	}
	if providerErr != nil || chiefErr != nil {
		retainConfigBlock(previous, next, "daemon", "chief")
	}
	s.lastConfigSnapshot = next
	policyChanged := !slices.Equal(s.passwordProxies, proxies)
	s.passwordProxies = proxies
	s.mu.Unlock()

	changed := diffConfigPaths(previous, next)
	// An environment-only change can replace the active policy without a disk diff.
	const proxyPath = "daemon.trustedProxies"
	addPolicy := policyChanged && !slices.Contains(changed, proxyPath)
	if addPolicy {
		changed = append(changed, proxyPath)
	}
	report := configReloadReport(previous, next, changed)
	if providerErr != nil {
		report["providerConfigError"] = providerErr
	}
	if chiefErr != nil {
		report["chiefProviderError"] = chiefErr
	}
	if s.passwords != nil {
		change = s.passwords.reloadFromPersistedLocked(hash)
	}
	return report, change, nil
}

func retainConfigBlock(previous, next map[string]any, section, key string) {
	old, _ := previous[section].(map[string]any)
	current := next[section].(map[string]any)
	if value, ok := old[key]; ok {
		current[key] = value
	} else {
		delete(current, key)
	}
}

// configReloadReport splits the settings that differ between two config snapshots into
// "applied now", "needs restart", and "owned by the environment".
func configReloadReport(previous, next map[string]any, changedPaths []string) map[string]any {
	applied := make([]string, 0, len(changedPaths))
	restart := make([]string, 0, len(changedPaths))
	overridden := make([]string, 0, 4)

	for _, path := range changedPaths {
		owner := ""
		for ownedPath, env := range environmentOwnedPaths {
			if pathBelongsTo(path, ownedPath) && envOwnsSetting(ownedPath, env) {
				owner = env
				break
			}
		}
		if owner != "" {
			overridden = append(overridden, path)
			continue
		}
		reloadable := false
		for _, candidate := range reloadablePaths {
			if pathBelongsTo(path, candidate) {
				reloadable = true
				break
			}
		}
		if reloadable {
			applied = append(applied, path)
		} else {
			restart = append(restart, path)
		}
	}

	sort.Strings(applied)
	sort.Strings(restart)
	sort.Strings(overridden)
	return map[string]any{
		"appliedPaths":            applied,
		"restartRequiredPaths":    restart,
		"overrideControlledPaths": overridden,
	}
}

// flattenedConfigPaths lists every leaf path in a config map, e.g. `daemon.relayEndpoints`.
func flattenedConfigPaths(cfg map[string]any, prefix string) map[string]any {
	out := make(map[string]any)
	var walk func(map[string]any, string)
	walk = func(node map[string]any, path string) {
		for key, value := range node {
			full := key
			if path != "" {
				full = path + "." + key
			}
			// A masked, malformed proxy value must not contribute arbitrary report paths.
			if full == "daemon.trustedProxies" {
				out[full] = value
				continue
			}
			if child, ok := value.(map[string]any); ok {
				walk(child, full)
				continue
			}
			out[full] = value
		}
	}
	walk(cfg, prefix)
	return out
}

// diffConfigPaths returns the leaf paths whose values differ between two snapshots.
func diffConfigPaths(previous, next map[string]any) []string {
	prevFlat := flattenedConfigPaths(previous, "")
	nextFlat := flattenedConfigPaths(next, "")
	seen := make(map[string]bool, len(prevFlat)+len(nextFlat))
	changed := make([]string, 0, 8)
	for path, value := range nextFlat {
		seen[path] = true
		if !valuesEqual(prevFlat[path], value) {
			changed = append(changed, path)
		}
	}
	for path := range prevFlat {
		if !seen[path] {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}

// valuesEqual compares two config leaves by their JSON form: config values are decoded into
// `any`, so ints, floats and strings can differ in Go type while being the same setting.
func valuesEqual(a, b any) bool {
	ab, aErr := json.Marshal(a)
	bb, bErr := json.Marshal(b)
	if aErr != nil || bErr != nil {
		return false
	}
	return string(ab) == string(bb)
}

// daemonConfigSnapshot is the persisted view used for diffing.
//
// The daemon stores settings flat (`relayEndpoints`, `mcp`, `providers`…), while the wire and the node
// daemon speak dotted paths (`daemon.relayEndpoints`, `agents.providers`). Mapping happens here
// so the diff compares user-facing paths.
func (s *Server) daemonConfigSnapshot() map[string]any {
	cfg, hash, err := s.store.LoadDaemonConfigWithPassword()
	if err != nil {
		return nil
	}
	return s.daemonConfigSnapshotFor(cfg, hash)
}

func (s *Server) daemonConfigSnapshotFor(cfg map[string]any, hash string) map[string]any {
	snapshot := map[string]any{"daemon": map[string]any{}, "agents": map[string]any{}}
	daemon := snapshot["daemon"].(map[string]any)
	agents := snapshot["agents"].(map[string]any)

	for key, value := range cfg {
		switch key {
		case "providerRevision":
			// An editor precondition is not a setting or a reason to restart.
			continue
		case "agents":
			// The store also exposes these settings flat. Don't report the disk
			// copy again as restart-only daemon.agents.* paths.
			nested, _ := value.(map[string]any)
			for name, setting := range nested {
				if _, lifted := agents[name]; !lifted {
					agents[name] = setting
				}
			}
		case "providers", "metadataGeneration", "skills", "skillTargets", "idleRuntimeCleanup", "resumeOnStartup", "resumePrompt":
			agents[key] = value
		case "pluginsEnabled":
			snapshot[key] = value
		case "app":
			if app, ok := value.(map[string]any); ok {
				snapshot["app"] = app
			}
		case "corsOrigins":
			daemon["cors"] = map[string]any{"allowedOrigins": value}
		default:
			daemon[key] = value
		}
	}
	// Auth is reported under its persisted path using a digest of the stored hash; the mutable
	// config view omits it entirely, and the settings page expects the persisted path name.
	daemon["auth"] = map[string]any{daemonAuthPatchKey: store.DaemonAuthFingerprint(hash)}
	return snapshot
}
