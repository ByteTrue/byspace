package store

import (
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"

	"github.com/ByteTrue/byspace/internal/home"
)

// ConfigStore owns daemon configuration, validation, daemon password hashes and the persisted
// agent/skills/provider settings lifted into the flat config view.
type ConfigStore struct {
	*storeCore
	store *Store
	// Once a config exists, losing it must not look like first launch.
	configSeen atomic.Bool
}

// daemonPasswordHashKey is the config field that holds the bcrypt hash.
//
// The field is named `password` and not `passwordHash`: existing homes store the hash under that
// name, so renaming it here would silently turn the password off after an update.
const daemonPasswordHashKey = "password"

// LoadDaemonConfig returns the flattened daemon config.
//
// On disk the file is `{"version": 1, "daemon": { ... }}` as described in docs/data-model.md.
// Settings live under `daemon`; reading the root instead silently drops every user setting
// (appendSystemPrompt, cors, terminalAgentHooks, ...). This merges `daemon` over the defaults and
// keeps unknown keys so a round-trip through SaveDaemonConfig does not erase sections this code
// does not model yet.
func (s *ConfigStore) LoadDaemonConfig() map[string]any {
	return publicDaemonConfig(s.loadDaemonConfigRaw())
}

func publicDaemonConfig(cfg map[string]any) map[string]any {
	// Auth is never part of the config view: passwords live in their own RPC and server_info
	// publishes only passwordConfigured/passwordManagedByEnv. Keeping the persisted hash out of
	// this map also guarantees a config response can never leak it.
	delete(cfg, "auth")
	return cfg
}

// LoadDaemonConfigChecked distinguishes a failed reload read from a valid
// configuration with no overrides. Keep authentication material private.
func (s *ConfigStore) LoadDaemonConfigChecked() (map[string]any, error) {
	cfg, _, err := s.LoadDaemonConfigWithPassword()
	return cfg, err
}

// LoadDaemonConfigWithPassword reads one generation for startup and reload.
// The hash must stay separate from every public view.
func (s *ConfigStore) LoadDaemonConfigWithPassword() (map[string]any, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	disk, err := s.readDaemonConfigDisk()
	if err != nil {
		return nil, "", err
	}
	cfg := daemonConfigFromDisk(disk)
	auth, _ := cfg["auth"].(map[string]any)
	hash, _ := auth[daemonPasswordHashKey].(string)
	return publicDaemonConfig(cfg), hash, nil
}

// PersistedListenAddr returns the saved `daemon.listen`, or "" when the home carries none.
//
// This is the only network setting that is stored. The wire's `network` block is derived from it:
// `allowLanAccess` says whether the address is reachable beyond loopback and `tcpPort` says which
// port it binds, so neither is written back.
func (s *ConfigStore) PersistedListenAddr() string {
	value, _ := s.loadDaemonConfigRaw()["listen"].(string)
	return strings.TrimSpace(value)
}

// loadDaemonConfigRaw returns the persisted config with the password hash still in place.
//
// Only the auth path may use it: everything that leaves the process goes through LoadDaemonConfig.
func (s *ConfigStore) loadDaemonConfigRaw() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	disk, err := s.readDaemonConfigDisk()
	if err != nil {
		return daemonConfigDefaults()
	}
	return daemonConfigFromDisk(disk)
}

// ConfigReadError carries a fixed, safe reason for the Settings recovery prompt.
type ConfigReadError string

func (e ConfigReadError) Error() string {
	reason := string(e)
	switch e {
	case "auth":
		reason = "invalid authentication settings"
	case "version":
		reason = "unsupported version"
	}
	return "config.json: " + reason + ". Check file permissions and repair the configuration on the Host before retrying."
}

// Check the same file under the writer lock before merging any edits. Never
// recover authentication from a backup, which may predate a revocation.
func (s *ConfigStore) readDaemonConfigDisk() (map[string]any, error) {
	path := filepath.Join(s.homeDir, home.ConfigFilename)
	var disk map[string]any
	if err := home.ReadJSONFile(path, &disk); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
				return nil, ConfigReadError("unreadable")
			}
			if s.configSeen.Load() {
				return nil, ConfigReadError("missing")
			}
			return map[string]any{}, nil
		}
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			return nil, ConfigReadError("unreadable")
		}
		if info, statErr := os.Stat(path); statErr == nil && info.Size() == 0 {
			return nil, ConfigReadError("empty")
		}
		return nil, ConfigReadError("malformed")
	}
	s.configSeen.Store(true)
	if version, present := disk["version"]; present && version != float64(1) {
		return nil, ConfigReadError("version")
	}
	daemon, ok := disk["daemon"].(map[string]any)
	if _, present := disk["daemon"]; disk == nil || present && !ok {
		return nil, ConfigReadError("malformed")
	}
	if !validDaemonAuth(disk) || !validDaemonAuth(daemon) {
		return nil, ConfigReadError("auth")
	}
	return disk, nil
}

func daemonConfigFromDisk(disk map[string]any) map[string]any {
	cfg := daemonConfigDefaults()
	// `daemon` is where every real setting lives. A root-level key is honoured only when
	// `daemon` does not carry the same one, which keeps hand-written configs working.
	for k, v := range disk {
		if k == "version" || k == "daemon" || k == "providerOwners" || k == "providerRevision" {
			continue
		}
		cfg[k] = v
	}
	if daemon, ok := disk["daemon"].(map[string]any); ok {
		for k, v := range daemon {
			cfg[k] = v
		}
	}
	liftAgentSettings(cfg, disk["agents"])
	if daemon, ok := disk["daemon"].(map[string]any); ok {
		liftAgentSettings(cfg, daemon["agents"])
	}
	// The editor token is read from the same checked disk generation as
	// the provider map. A nested user setting cannot supply the revision.
	delete(cfg, "providerRevision")
	if revision, ok := disk["providerRevision"]; ok {
		cfg["providerRevision"] = revision
	}
	cfg["metadataGeneration"] = normalizeMetadataGenerationEntry(cfg["metadataGeneration"])
	return cfg
}

// normalizeMetadataGenerationEntry trims host metadata instructions and drops a blank one.
//
// The instruction is optional on disk and on the wire; storing an empty string would make the
// settings view distinguish "cleared" from "never set".
func normalizeMetadataGenerationEntry(raw any) any {
	meta, ok := raw.(map[string]any)
	if !ok {
		return raw
	}
	value, present := meta["instructions"]
	if !present {
		return raw
	}
	text, _ := value.(string)
	trimmed := strings.TrimSpace(text)
	next := make(map[string]any, len(meta))
	for k, v := range meta {
		next[k] = v
	}
	if trimmed == "" {
		delete(next, "instructions")
	} else {
		next["instructions"] = trimmed
	}
	return next
}

// nestedAgentSettingKey maps a flat setting onto its path inside the persisted `agents` block.
//
// These are the keys the persisted config schema declares under `agents`
// (web/src/protocol/domains/daemon-config.ts), and the keys the reload diff reports to the user.
// Writing them flat under `daemon` worked only for this daemon, which lifts them back on load;
// the persisted schema and other readers of the home expect the nested block.
func nestedAgentSettingKey(flat string) (string, bool) {
	switch flat {
	case "providers", "metadataGeneration", "idleRuntimeCleanup", "resumeOnStartup", "resumePrompt":
		return flat, true
	case "skillsSelection":
		return "selection", true
	}
	return "", false
}

// liftAgentSettings flattens the `agents` block onto the settings map.
//
// `agents` is where the persisted config schema stores these, while this package works on a flat
// map. The nested block is authoritative: a home can carry a flat copy under `daemon` at the same
// time (written by an older build), and letting the flat one win leaves the nested value invisible.
//
// The two copies are the same setting rather than two settings, so objects merge with the nested
// entry winning per key; a provider switched on in `agents` is not re-disabled by a stale flat
// record of it being off.
//
// `agents.skills` is `{selection, targets}` rather than a flat value, so it maps onto the two flat
// keys this package reads.
func liftAgentSettings(cfg map[string]any, agentsRaw any) {
	agents, ok := agentsRaw.(map[string]any)
	if !ok {
		return
	}
	for _, key := range []string{"providers", "metadataGeneration"} {
		value, present := agents[key]
		if !present {
			continue
		}
		if nested, isObject := value.(map[string]any); isObject {
			if flat, isObject := cfg[key].(map[string]any); isObject {
				cfg[key] = mergeConfigPatch(flat, nested)
				continue
			}
		}
		cfg[key] = value
	}
	for _, key := range []string{"idleRuntimeCleanup", "resumeOnStartup", "resumePrompt"} {
		if value, present := agents[key]; present {
			cfg[key] = value
		}
	}
	if skills, ok := agents["skills"].(map[string]any); ok {
		if selection, present := skills["selection"]; present {
			cfg["skillsSelection"] = selection
		}
		if targets, present := skills["targets"]; present {
			cfg["skillTargets"] = targets
		}
	}
}

func daemonConfigDefaults() map[string]any {
	return map[string]any{
		"relayEndpoints":        RelayEndpointsToAny(DefaultRelayEndpoints()),
		"providers":             map[string]any{},
		"metadataGeneration":    map[string]any{"providers": []any{}},
		"autoArchiveAfterMerge": false,
		"idleRuntimeCleanup":    true,
		"resumeOnStartup":       false,
		"resumePrompt":          "Resume working.",
		"terminalAgentHooks":    map[string]bool{},
		"appendSystemPrompt":    "",
		"agentProfiles":         []any{},
		"cors":                  map[string]any{"allowedOrigins": []any{}},
	}
}

// SaveDaemonConfig applies a patch when the caller needs no merged view.
func (s *ConfigStore) SaveDaemonConfig(patch map[string]any) error {
	_, err := s.SaveDaemonConfigChecked(patch)
	return err
}

// SaveDaemonConfigChecked returns the flattened configuration only after persistence.
func (s *ConfigStore) SaveDaemonConfigChecked(patch map[string]any) (map[string]any, error) {
	return s.saveDaemonConfig(patch, nil, nil, nil)
}

// SaveAgentProfiles compares the roster under the same home lock that commits it.
func (s *ConfigStore) SaveAgentProfiles(previous, next []any) error {
	if previous == nil || next == nil {
		return errors.New("invalid profile list")
	}
	_, err := s.saveDaemonConfig(map[string]any{"agentProfiles": next}, nil, previous, nil)
	return err
}

// LoginChange applies a registration and calls persist once on success. It must
// restore the previous registration on failure. Both config locks are held.
type LoginChange func(enabled bool, persist func() error) error

func (s *ConfigStore) SaveWithLogin(patch map[string]any, login LoginChange) error {
	_, err := s.saveDaemonConfig(patch, nil, nil, login)
	return err
}

func (s *ConfigStore) saveDaemonConfig(patch map[string]any, guard *providerGuard, previousProfiles []any, login LoginChange) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := lockDaemonConfig(s.homeDir)
	if err != nil {
		return nil, fmt.Errorf("lock daemon config: %w", err)
	}
	defer unlock()
	disk, err := s.readDaemonConfigDisk()
	if err != nil {
		return nil, err
	}
	cur := daemonConfigFromDisk(disk)
	if previousProfiles != nil {
		current := cur["agentProfiles"]
		if current == nil {
			current = []any{}
		}
		if !reflect.DeepEqual(current, previousProfiles) {
			return nil, errors.New("agent profiles changed")
		}
	}
	if guard != nil {
		if err := guard.check(disk, cur); err != nil {
			return nil, err
		}
	}
	_, edited := patch["providers"]
	_, removed := patch["removeProviders"]
	var previousProviders map[string]any
	if edited || removed {
		disk["providerRevision"] = rand.Text()
		previous, _ := cur["providers"].(map[string]any)
		previousProviders = maps.Clone(previous)
	}
	// The removed single-relay config and flat appBaseUrl are never read back; drop them here so
	// a save leaves no stale legacy shape behind on disk. Auth is never part of the returned view.
	delete(cur, "relay")
	delete(cur, "appBaseUrl")
	delete(cur, "auth")
	// Deep, not shallow. Config patches deep-merge, and the providers map needs it: the settings
	// switch sends `{providers: {codex: {enabled: false}}}`, and replacing the whole map dropped
	// every other provider entry - a custom provider vanished from the picker after an unrelated
	// toggle, and toggling one provider back on resurrected nothing.
	cur = mergeConfigPatch(cur, patch)
	cur = dropRemovedProviders(cur)
	normalizeProvidersShownModels(cur)
	cur["metadataGeneration"] = normalizeMetadataGenerationEntry(cur["metadataGeneration"])
	var normalizedRelayEndpoints []RelayEndpoint
	if raw, present := cur["relayEndpoints"]; present && raw != nil {
		endpoints, parseErr := ParseRelayEndpoints(raw)
		if parseErr != nil {
			return nil, parseErr
		}
		normalizedRelayEndpoints = endpoints
		cur["relayEndpoints"] = RelayEndpointsToAny(endpoints)
	}
	appBaseURL, hasAppBaseURL, appBaseURLErr := patchAppBaseURL(patch)
	if appBaseURLErr != nil {
		return nil, appBaseURLErr
	}
	if hasAppBaseURL {
		cur["app"] = map[string]any{"baseUrl": appBaseURL}
	}

	if _, ok := disk["version"]; !ok {
		disk["version"] = 1
	}
	daemon, _ := disk["daemon"].(map[string]any)
	if daemon == nil {
		n := map[string]any{}
		daemon = n
	}
	agents, _ := disk["agents"].(map[string]any)
	if agents == nil {
		agents = map[string]any{}
	}
	// The nested `agents` block is where the persisted config schema puts these. Keeping them in
	// `daemon` (the flat shape this package reads back through liftAgentSettings) left the
	// persisted schema and this daemon showing different answers.
	agentsTouched := false
	for k, v := range patch {
		// The password has one writer. A patch carrying an auth block here would either store a
		// plaintext or overwrite the hash, so it is ignored rather than merged -
		// SetDaemonPasswordHash owns that field.
		if k == "auth" {
			continue
		}
		if k == "relayEndpoints" {
			continue
		}
		if k == "app" && hasAppBaseURL {
			continue
		}
		if nestedKey, ok := nestedAgentSettingKey(k); ok {
			// The flat copy is what this daemon reads, so it is cleared rather than left behind to
			// shadow the nested value on the next load.
			delete(daemon, k)
			if k == "skillsSelection" {
				// `agents.skills` is `{selection, targets}`, not a selection on its own.
				skills, _ := agents["skills"].(map[string]any)
				if skills == nil {
					skills = map[string]any{}
				}
				skills[nestedKey] = mergeConfigValue(k, skills[nestedKey], v)
				agents["skills"] = skills
			} else {
				agents[nestedKey] = mergeConfigValue(k, agents[nestedKey], v)
			}
			agentsTouched = true
			continue
		}
		daemon[k] = mergeConfigValue(k, daemon[k], v)
	}
	// The removals produced this providers map; persisting the instruction too would replay it
	// against whatever the user adds back later. The disk map is a separate graph from `cur`, so
	// the edit has to happen here as well: on the nested `agents.providers`, where providers are
	// written, and on a flat copy an older build may have left. Dropping only the flat copy left
	// the provider on disk, so the next load (a catalog rebuild, a restart) brought it back.
	if removals, ok := patch["removeProviders"]; ok {
		if nested, _ := agents["providers"].(map[string]any); nested != nil {
			dropRemovedProviders(map[string]any{"providers": nested, "removeProviders": removals})
			agentsTouched = true
		}
	}
	dropRemovedProviders(daemon)
	if _, touched := patch["relayEndpoints"]; touched {
		daemon["relayEndpoints"] = RelayEndpointsToAny(normalizedRelayEndpoints)
	}
	if hasAppBaseURL {
		app, _ := disk["app"].(map[string]any)
		if app == nil {
			app = map[string]any{}
		}
		app["baseUrl"] = appBaseURL
		disk["app"] = app
	}
	// Removed or relocated keys must not survive a save: old builds stored the relay under
	// `daemon.relay` and the Web base URL as flat `appBaseUrl` (or under `daemon.app`).
	delete(disk, "appBaseUrl")
	delete(daemon, "relay")
	delete(daemon, "appBaseUrl")
	delete(daemon, "app")
	// `network` is a view of `daemon.listen`, not a setting. Older builds persisted it, and a
	// stale `allowLanAccess: true` there disagreed with the actual listener; drop it so the file
	// has one source of truth.
	delete(daemon, "network")
	disk["daemon"] = daemon
	normalizeProvidersShownModels(daemon)
	if agentsTouched {
		normalizeProvidersShownModels(agents)
		if _, present := agents["metadataGeneration"]; present {
			agents["metadataGeneration"] = normalizeMetadataGenerationEntry(agents["metadataGeneration"])
		}
		disk["agents"] = agents
	}

	retired := map[string]map[string]any{}
	owners, _ := disk["providerOwners"].(map[string]any)
	if edited || removed {
		for id, raw := range owners {
			owner, _ := raw.(map[string]any)
			base := instanceBase(cur, id)
			if base == "" || owner["base"] != base {
				delete(owners, id)
				retired[id] = owner
			}
		}
	}
	persist := func() error { return s.writeDaemonConfigDisk(disk) }
	if enabled, ok := patch["startAtLogin"].(bool); ok && login != nil {
		err = login(enabled, persist)
	} else {
		err = persist()
	}
	if err != nil {
		return nil, err
	}
	for id, owner := range retired {
		s.retireDirectory(id, owner, previousProviders, cur["providers"])
	}
	return cur, nil
}

func (s *ConfigStore) writeDaemonConfigDisk(disk map[string]any) error {
	if err := s.writeJSONValue(filepath.Join(s.homeDir, home.ConfigFilename), disk, 0600); err != nil {
		return err
	}
	s.configSeen.Store(true)
	return nil
}

// SaveChiefPreference returns a compensating write for a rejected live change.
// An absent key must remain absent, and a newer preference must win.
func (s *ConfigStore) SaveChiefPreference(key, value string) (undo func() error, err error) {
	var prior any
	var present bool
	err = s.editChiefConfig(func(cfg map[string]any) {
		prior, present = cfg[key]
		cfg[key] = value
	})
	if err != nil {
		return nil, err
	}
	return func() error {
		return s.editChiefConfig(func(cfg map[string]any) {
			if cfg[key] != value {
				return
			}
			if present {
				cfg[key] = prior
			} else {
				delete(cfg, key)
			}
		})
	}, nil
}

func (s *ConfigStore) editChiefConfig(edit func(map[string]any)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := lockDaemonConfig(s.homeDir)
	if err != nil {
		return err
	}
	defer unlock()
	disk, err := s.readDaemonConfigDisk()
	if err != nil {
		return err
	}
	daemon, _ := disk["daemon"].(map[string]any)
	if daemon == nil {
		daemon = map[string]any{}
		disk["daemon"] = daemon
	}
	cfg, _ := daemon["chief"].(map[string]any)
	if cfg == nil {
		cfg = map[string]any{}
		daemon["chief"] = cfg
	}
	edit(cfg)
	if _, ok := disk["version"]; !ok {
		disk["version"] = 1
	}
	return s.writeDaemonConfigDisk(disk)
}

func normalizeAppBaseURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

func patchAppBaseURL(patch map[string]any) (string, bool, error) {
	rawApp, present := patch["app"]
	if !present || rawApp == nil {
		return "", false, nil
	}
	app, ok := rawApp.(map[string]any)
	if !ok {
		return "", false, fmt.Errorf("app: must be an object")
	}
	raw, present := app["baseUrl"]
	if !present {
		return "", false, nil
	}
	text, ok := raw.(string)
	if !ok {
		return "", false, fmt.Errorf("app.baseUrl: must be a string")
	}
	return normalizeAppBaseURL(text), true, nil
}

// mergeConfigPatch deep-merges a patch into a config.
//
// Objects merge key by key; anything else (arrays, scalars, null) replaces. Nested objects are
// copied rather than mutated so the caller's map - `cur` is built fresh by LoadDaemonConfig, but
// the patch comes straight off the wire - never aliases into the stored config.
func mergeConfigPatch(base, patch map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(patch))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range patch {
		out[k] = mergeConfigValue(k, out[k], v)
	}
	return out
}

// mergeConfigValue merges one key of a config patch into its current value.
//
// Two kinds of key need different treatment than a plain deep merge:
//
//   - unionPatchKeys. `skillsSelection` is `{mode:"all"}` or `{mode:"custom", skills:[...]}`, and
//     the wire schema closes the first against `skills`. Merging `{mode:"all"}` over a stored
//     custom selection left `{mode:"all", skills:[...]}`, which no client accepts and every later
//     save inherited. Replace these wholesale.
//   - everything else deep-merges, so a provider toggle keeps its siblings.
func mergeConfigValue(key string, current, incoming any) any {
	if unionPatchKeys[key] {
		return incoming
	}
	existing, currentIsObject := current.(map[string]any)
	next, incomingIsObject := incoming.(map[string]any)
	if currentIsObject && incomingIsObject {
		return mergeConfigPatch(existing, next)
	}
	return incoming
}

// unionPatchKeys are config keys whose value is replaced rather than merged.
var unionPatchKeys = map[string]bool{
	"skillsSelection": true,
	"skillTargets":    true,
	"plugins":         true,
}

// normalizeProvidersShownModels deduplicates each provider's shownModels in first-picked order
// and deletes an empty list so `shownModels: []` resets the provider to showing every model.
func normalizeProvidersShownModels(config map[string]any) {
	providers, ok := config["providers"].(map[string]any)
	if !ok || providers == nil {
		return
	}
	for _, rawEntry := range providers {
		entry, ok := rawEntry.(map[string]any)
		if !ok || entry == nil {
			continue
		}
		rawShown, hasShown := entry["shownModels"]
		if !hasShown {
			continue
		}
		seen := make(map[string]bool)
		unique := make([]string, 0)
		add := func(id string) {
			trimmed := strings.TrimSpace(id)
			if trimmed == "" || seen[trimmed] {
				return
			}
			seen[trimmed] = true
			unique = append(unique, trimmed)
		}
		switch list := rawShown.(type) {
		case []string:
			for _, id := range list {
				add(id)
			}
		case []any:
			for _, item := range list {
				if id, ok := item.(string); ok {
					add(id)
				}
			}
		}
		if len(unique) == 0 {
			delete(entry, "shownModels")
		} else {
			entry["shownModels"] = unique
		}
	}
}

// dropRemovedProviders applies the `removeProviders` instruction to a merged config. It is an
// instruction, not state: it applies to the merged providers map and is never stored, so a
// later `providers` patch does not resurrect an entry the user deleted.
func dropRemovedProviders(config map[string]any) map[string]any {
	raw, ok := config["removeProviders"]
	if !ok {
		return config
	}
	delete(config, "removeProviders")
	providers, _ := config["providers"].(map[string]any)
	if providers == nil {
		return config
	}
	switch ids := raw.(type) {
	case []any:
		for _, id := range ids {
			if name, ok := id.(string); ok {
				delete(providers, name)
			}
		}
	case []string:
		for _, name := range ids {
			delete(providers, name)
		}
	}
	return config
}

// CORSAllowedOrigins resolves the origins the daemon should answer cross-origin for:
// `config.daemon.cors.allowedOrigins` plus the comma-separated BYSPACE_CORS_ORIGINS.
func (s *ConfigStore) CORSAllowedOrigins() []string {
	seen := map[string]bool{}
	out := make([]string, 0)
	add := func(origin string) {
		trimmed := strings.TrimSpace(origin)
		if trimmed == "" || seen[trimmed] {
			return
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}

	if cors, ok := s.LoadDaemonConfig()["cors"].(map[string]any); ok {
		if origins, ok := cors["allowedOrigins"].([]any); ok {
			for _, o := range origins {
				if str, ok := o.(string); ok {
					add(str)
				}
			}
		}
	}
	for _, origin := range strings.Split(os.Getenv("BYSPACE_CORS_ORIGINS"), ",") {
		add(origin)
	}
	return out
}
