package store

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/providercommand"
	"github.com/robfig/cron/v3"

	_ "time/tzdata" // a pinned zone must validate on hosts without a system zone database
)

var validProfileTiers = map[string]int{
	"fast":     1,
	"standard": 2,
	"strong":   3,
}

// The keep-awake levels a daemon configuration may carry. "system" and "display" apply while
// agents work; "always-system" and "always-display" apply continuously; "off" holds nothing.
const (
	KeepAwakeOff           = "off"
	KeepAwakeSystem        = "system"
	KeepAwakeDisplay       = "display"
	KeepAwakeAlwaysSystem  = "always-system"
	KeepAwakeAlwaysDisplay = "always-display"
)

// KeepAwakeLevels lists the levels in the order a picker offers them.
var KeepAwakeLevels = []string{
	KeepAwakeOff,
	KeepAwakeSystem,
	KeepAwakeDisplay,
	KeepAwakeAlwaysSystem,
	KeepAwakeAlwaysDisplay,
}

// ValidateDaemonConfig checks the parts the daemon acts on.
func ValidateDaemonConfig(patch map[string]any) error {
	return ValidateDaemonConfigForProviders(patch, nil)
}

// ValidateDaemonConfigForProviders is ValidateDaemonConfig with the provider ids this daemon serves.
func ValidateDaemonConfigForProviders(patch map[string]any, served map[string]bool) error {
	return validateDaemonConfigMap(patch, served)
}

// ValidateEffectiveDaemonConfig merges patch over existing using daemon config merge semantics
// before running full validation.
func ValidateEffectiveDaemonConfig(existing, patch map[string]any, served map[string]bool) error {
	effective := mergeEffectiveDaemonConfig(existing, patch)
	return validateDaemonConfigMap(effective, served)
}

func validateDaemonConfigMap(cfg map[string]any, served map[string]bool) error {
	if cfg == nil {
		return nil
	}

	if raw, ok := cfg["agentProfiles"]; ok && raw != nil {
		if _, err := validateAgentProfiles(raw); err != nil {
			return err
		}
	}
	if raw, ok := cfg["providers"]; ok && raw != nil {
		if err := validateProviders(raw, served); err != nil {
			return err
		}
	}
	if raw, ok := cfg["metadataGeneration"]; ok && raw != nil {
		meta, isObject := raw.(map[string]any)
		if !isObject {
			return fmt.Errorf("metadataGeneration: must be an object")
		}
		if value, present := meta["instructions"]; present && value != nil {
			if _, isString := value.(string); !isString {
				return fmt.Errorf("metadataGeneration.instructions: must be a string")
			}
		}
		if value, present := meta["providers"]; present && value != nil {
			if _, isArray := value.([]any); !isArray {
				return fmt.Errorf("metadataGeneration.providers: must be an array")
			}
		}
	}
	if raw, ok := cfg["autoArchiveAfterMerge"]; ok && raw != nil {
		if _, isBool := raw.(bool); !isBool {
			return fmt.Errorf("autoArchiveAfterMerge: must be a boolean")
		}
	}
	if raw, ok := cfg["idleRuntimeCleanup"]; ok && raw != nil {
		if _, isBool := raw.(bool); !isBool {
			return fmt.Errorf("idleRuntimeCleanup: must be a boolean")
		}
	}
	if raw, ok := cfg["keepAwake"]; ok && raw != nil {
		if err := validateKeepAwake(raw); err != nil {
			return err
		}
	}
	if raw, ok := cfg["startAtLogin"]; ok && raw != nil {
		if _, isBool := raw.(bool); !isBool {
			return fmt.Errorf("startAtLogin: must be a boolean")
		}
	}
	if raw, ok := cfg["update"]; ok && raw != nil {
		if err := validateUpdatePreferences(raw); err != nil {
			return err
		}
	}
	if raw, ok := cfg["network"]; ok && raw != nil {
		if err := validateNetwork(raw); err != nil {
			return err
		}
	}
	if raw, ok := cfg["relayEndpoints"]; ok && raw != nil {
		if _, err := ParseRelayEndpoints(raw); err != nil {
			return err
		}
	}
	if raw, ok := cfg["app"]; ok && raw != nil {
		app, isObject := raw.(map[string]any)
		if !isObject {
			return fmt.Errorf("app: must be an object")
		}
		if value, present := app["baseUrl"]; present && value != nil {
			if _, isString := value.(string); !isString {
				return fmt.Errorf("app.baseUrl: must be a string")
			}
		}
	}
	if raw, ok := cfg["chief"]; ok && raw != nil {
		if err := validateChiefConfig(raw); err != nil {
			return err
		}
	}
	return nil
}

// EffectiveDaemonConfig returns the merged configuration that ValidateEffectiveDaemonConfig checks.
func EffectiveDaemonConfig(existing, patch map[string]any) map[string]any {
	return mergeEffectiveDaemonConfig(existing, patch)
}

func mergeEffectiveDaemonConfig(existing, patch map[string]any) map[string]any {
	base := cloneConfigMap(existing)
	if base == nil {
		base = map[string]any{}
	}
	if patch != nil {
		base = mergeConfigPatch(base, cloneConfigMap(patch))
	}
	return dropRemovedProviders(base)
}

func cloneConfigMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = cloneConfigValue(v)
	}
	return out
}

func cloneConfigValue(val any) any {
	switch typed := val.(type) {
	case map[string]any:
		return cloneConfigMap(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneConfigValue(item)
		}
		return out
	case []string:
		return append([]string(nil), typed...)
	default:
		return val
	}
}

func validateAgentProfiles(raw any) (map[string]string, error) {
	profiles, isList := raw.([]any)
	if !isList {
		keyed, isObject := raw.(map[string]any)
		if !isObject {
			return nil, fmt.Errorf("agentProfiles: must be a list or an object")
		}
		tiers := make(map[string]string, len(keyed)*2)
		for name, entry := range keyed {
			trimmedName := strings.TrimSpace(name)
			if trimmedName == "" {
				return nil, fmt.Errorf("agentProfiles: profile name cannot be empty")
			}
			profile, isMap := entry.(map[string]any)
			if !isMap {
				return nil, fmt.Errorf("agentProfiles.%s: must be an object", name)
			}
			if rawPrompt, hasPrompt := profile["systemPrompt"]; hasPrompt && rawPrompt != nil {
				if _, isString := rawPrompt.(string); !isString {
					return nil, fmt.Errorf("agentProfiles.%s: systemPrompt must be a string", name)
				}
			}
			tier, err := validateProfileTierField(profile, fmt.Sprintf("agentProfiles.%s", name))
			if err != nil {
				return nil, err
			}
			if idRaw, ok := profile["id"]; ok && idRaw != nil {
				idStr, isString := idRaw.(string)
				if !isString {
					return nil, fmt.Errorf("agentProfiles.%s: id must be a string", name)
				}
				if trimmedID := strings.TrimSpace(idStr); trimmedID != "" {
					tiers[trimmedID] = tier
				}
			}
			if pNameRaw, ok := profile["name"]; ok && pNameRaw != nil {
				pNameStr, isString := pNameRaw.(string)
				if !isString {
					return nil, fmt.Errorf("agentProfiles.%s: name must be a string", name)
				}
				if trimmedPName := strings.TrimSpace(pNameStr); trimmedPName != "" {
					if _, exists := tiers[trimmedPName]; !exists {
						tiers[trimmedPName] = tier
					}
				}
			}
			if _, exists := tiers[trimmedName]; !exists {
				tiers[trimmedName] = tier
			}
		}
		return tiers, nil
	}

	seenNames := make(map[string]bool, len(profiles))
	seenIDs := make(map[string]bool, len(profiles))
	tiers := make(map[string]string, len(profiles)*2)
	for index, entry := range profiles {
		profile, isObject := entry.(map[string]any)
		if !isObject {
			return nil, fmt.Errorf("agentProfiles[%d]: must be an object", index)
		}
		name, _ := profile["name"].(string)
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("agentProfiles[%d]: name is required", index)
		}
		if seenNames[name] {
			return nil, fmt.Errorf("agentProfiles: duplicate profile name %q", name)
		}
		seenNames[name] = true

		var trimmedID string
		if idRaw, ok := profile["id"]; ok && idRaw != nil {
			idStr, isString := idRaw.(string)
			if !isString {
				return nil, fmt.Errorf("agentProfiles[%d] (%s): id must be a string", index, name)
			}
			trimmedID = strings.TrimSpace(idStr)
			if trimmedID != "" {
				if seenIDs[trimmedID] {
					return nil, fmt.Errorf("agentProfiles: duplicate profile id %q", trimmedID)
				}
				seenIDs[trimmedID] = true
			}
		}

		if provider, ok := profile["provider"]; ok {
			providerName, isString := provider.(string)
			if !isString || strings.TrimSpace(providerName) == "" {
				return nil, fmt.Errorf("agentProfiles[%d] (%s): provider must be a non-empty string", index, name)
			}
		}

		if rawPrompt, hasPrompt := profile["systemPrompt"]; hasPrompt && rawPrompt != nil {
			if _, isString := rawPrompt.(string); !isString {
				return nil, fmt.Errorf("agentProfiles[%d] (%s): systemPrompt must be a string", index, name)
			}
		}
		tier, err := validateProfileTierField(profile, fmt.Sprintf("agentProfiles[%d] (%s)", index, name))
		if err != nil {
			return nil, err
		}
		if trimmedID != "" {
			tiers[trimmedID] = tier
		}
		trimmedName := strings.TrimSpace(name)
		if _, exists := tiers[trimmedName]; !exists {
			tiers[trimmedName] = tier
		}
	}
	return tiers, nil
}

func validateProfileTierField(profile map[string]any, prefix string) (string, error) {
	rawTier, ok := profile["tier"]
	if !ok || rawTier == nil {
		return "standard", nil
	}
	tier, isString := rawTier.(string)
	if !isString || validProfileTiers[tier] == 0 {
		return "", fmt.Errorf("%s: tier must be one of fast, standard, strong", prefix)
	}
	return tier, nil
}

// ChiefProviderID distinguishes an omitted selection from a malformed one before
// Chief's config parser supplies a default provider.
func ChiefProviderID(raw any) (string, error) {
	if raw == nil {
		return "", nil
	}
	chief, ok := raw.(map[string]any)
	if !ok {
		return "", fmt.Errorf("chief: must be an object")
	}
	if chief["provider"] == nil {
		return "", nil
	}
	provider, ok := chief["provider"].(string)
	if !ok || strings.TrimSpace(provider) == "" {
		return "", fmt.Errorf("chief.provider: must be a non-empty provider id")
	}
	return provider, nil
}

func validateChiefConfig(raw any) error {
	if _, err := ChiefProviderID(raw); err != nil {
		return err
	}
	chief, _ := raw.(map[string]any)
	if rawOptions, ok := chief["providerOptions"]; ok && rawOptions != nil {
		if _, isObject := rawOptions.(map[string]any); !isObject {
			return fmt.Errorf("chief.providerOptions: must be an object")
		}
	}

	for _, strField := range []string{"workspace", "model", "thinking", "thinkingOptionId", "mode", "modeId"} {
		if val, ok := chief[strField]; ok && val != nil {
			if _, isString := val.(string); !isString {
				return fmt.Errorf("chief.%s: must be a string", strField)
			}
		}
	}

	if rawTimezone, ok := chief["timezone"]; ok && rawTimezone != nil {
		timezone, isString := rawTimezone.(string)
		if !isString {
			return fmt.Errorf("chief.timezone: must be a string")
		}
		name := strings.TrimSpace(timezone)
		// "Local" loads on every host but names no IANA zone, so a pin to it would not be reproducible.
		if name == "Local" {
			return fmt.Errorf("chief.timezone: unknown time zone %q", name)
		}
		if name != "" {
			if _, err := time.LoadLocation(name); err != nil {
				return fmt.Errorf("chief.timezone: unknown time zone %q", name)
			}
		}
	}

	if rawTimezoneMode, ok := chief["timezoneMode"]; ok && rawTimezoneMode != nil {
		mode, isString := rawTimezoneMode.(string)
		if !isString || (mode != "auto" && mode != "manual") {
			return fmt.Errorf("chief.timezoneMode: must be \"auto\" or \"manual\"")
		}
	}

	// The idle archive window. 0 is legal here — it turns idle archiving off — so unlike the
	// heartbeat and dream intervals it only has to be non-negative.
	if val, ok := chief["sessionTtlMinutes"]; ok && val != nil {
		if _, ok := toNonNegativeIntValue(val); !ok {
			return fmt.Errorf("chief.sessionTtlMinutes: must be a non-negative integer")
		}
	}

	if rawTelegram, ok := chief["telegram"]; ok && rawTelegram != nil {
		if err := validateChiefTelegram(rawTelegram); err != nil {
			return err
		}
	}

	if rawHeartbeat, ok := chief["heartbeat"]; ok && rawHeartbeat != nil {
		if err := validateChiefHeartbeat(rawHeartbeat); err != nil {
			return err
		}
	}

	if rawDream, ok := chief["dream"]; ok && rawDream != nil {
		if err := validateChiefDream(rawDream); err != nil {
			return err
		}
	}

	return nil
}

func validateChiefTelegram(raw any) error {
	tg, isObject := raw.(map[string]any)
	if !isObject {
		return fmt.Errorf("chief.telegram: must be an object")
	}
	for _, boolField := range []string{"enabled", "groupReplyAll", "showThinking", "showTools"} {
		if val, ok := tg[boolField]; ok && val != nil {
			if _, isBool := val.(bool); !isBool {
				return fmt.Errorf("chief.telegram.%s: must be a boolean", boolField)
			}
		}
	}
	for _, strField := range []string{"token", "defaultSessionKey"} {
		if val, ok := tg[strField]; ok && val != nil {
			if _, isString := val.(string); !isString {
				return fmt.Errorf("chief.telegram.%s: must be a string", strField)
			}
		}
	}
	if val, ok := tg["defaultChatId"]; ok && val != nil {
		if _, ok := toInt64Value(val); !ok {
			return fmt.Errorf("chief.telegram.defaultChatId: must be an integer")
		}
	}
	if val, ok := tg["allowFrom"]; ok && val != nil {
		switch list := val.(type) {
		case string:
			// comma-separated or single user id string
		case []string:
			for i, item := range list {
				if strings.TrimSpace(item) == "" {
					return fmt.Errorf("chief.telegram.allowFrom[%d]: must be a non-empty string", i)
				}
			}
		case []any:
			for i, item := range list {
				str, isString := item.(string)
				if !isString || strings.TrimSpace(str) == "" {
					return fmt.Errorf("chief.telegram.allowFrom[%d]: must be a non-empty string", i)
				}
			}
		default:
			return fmt.Errorf("chief.telegram.allowFrom: must be a string or list of user ids")
		}
	}
	return nil
}

func validateChiefHeartbeat(raw any) error {
	hb, isObject := raw.(map[string]any)
	if !isObject {
		return fmt.Errorf("chief.heartbeat: must be an object")
	}
	if val, ok := hb["enabled"]; ok && val != nil {
		if _, isBool := val.(bool); !isBool {
			return fmt.Errorf("chief.heartbeat.enabled: must be a boolean")
		}
	}
	if val, ok := hb["intervalMins"]; ok && val != nil {
		if _, ok := toPositiveIntValue(val); !ok {
			return fmt.Errorf("chief.heartbeat.intervalMins: must be a positive integer")
		}
	}
	return nil
}

func validateChiefDream(raw any) error {
	dream, isObject := raw.(map[string]any)
	if !isObject {
		return fmt.Errorf("chief.dream: must be an object")
	}
	if val, ok := dream["enabled"]; ok && val != nil {
		if _, isBool := val.(bool); !isBool {
			return fmt.Errorf("chief.dream.enabled: must be a boolean")
		}
	}
	if val, ok := dream["intervalHours"]; ok && val != nil {
		if _, ok := toPositiveIntValue(val); !ok {
			return fmt.Errorf("chief.dream.intervalHours: must be a positive integer")
		}
	}
	// A "minEntries" key written by an older daemon is ignored: Dream has no minimum-entry
	// threshold any more.
	if val, ok := dream["cron"]; ok && val != nil {
		expr, isString := val.(string)
		if !isString {
			return fmt.Errorf("chief.dream.cron: must be a string")
		}
		if strings.TrimSpace(expr) != "" {
			if _, err := cron.ParseStandard(strings.TrimSpace(expr)); err != nil {
				return fmt.Errorf("chief.dream.cron: %v", err)
			}
		}
	}
	if val, ok := dream["modelOverride"]; ok && val != nil {
		if _, isString := val.(string); !isString {
			return fmt.Errorf("chief.dream.modelOverride: must be a string")
		}
	}
	return nil
}

func toPositiveIntValue(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, v > 0
	case int64:
		return int(v), v > 0
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	default:
		return 0, false
	}
}

func toNonNegativeIntValue(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, v >= 0
	case int64:
		return int(v), v >= 0
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	default:
		return 0, false
	}
}

func toInt64Value(value any) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) {
			return 0, false
		}
		return int64(v), true
	default:
		return 0, false
	}
}

var builtinProviderIDs = map[string]bool{
	"claude": true, "codex": true, "opencode": true, "pi": true,
}

func canLaunchProvider(id string, config map[string]any, served map[string]bool) bool {
	if builtinProviderIDs[id] || served[id] {
		return true
	}
	if commandValue(config["command"]) != "" {
		return true
	}
	extends, _ := config["extends"].(string)
	baseURL, _ := config["baseUrl"].(string)
	return strings.TrimSpace(extends) != "" || strings.TrimSpace(baseURL) != ""
}

// ProviderConfigError keeps the provider ID separate from the diagnostic path.
// A malformed providers block has no individual provider to identify.
type ProviderConfigError struct {
	Provider string
	Reason   string
	field    bool
}

func (e *ProviderConfigError) Error() string {
	path := "providers"
	if e.Provider != "" {
		path += "." + e.Provider
	}
	if e.field {
		return path + "." + e.Reason
	}
	return path + ": " + e.Reason
}

func validateProviders(raw any, served map[string]bool) error {
	providers, isObject := raw.(map[string]any)
	if !isObject {
		return &ProviderConfigError{Reason: "must be an object keyed by provider id"}
	}
	for id, entry := range providers {
		config, isObject := entry.(map[string]any)
		if !isObject {
			return &ProviderConfigError{Provider: id, Reason: "must be an object"}
		}
		if enabled, present := config["enabled"]; present {
			if _, ok := enabled.(bool); !ok {
				return &ProviderConfigError{Provider: id, Reason: "enabled: must be a boolean", field: true}
			}
		}
		if _, err := providercommand.Parse(config["command"]); err != nil {
			return &ProviderConfigError{Provider: id, Reason: err.Error(), field: true}
		}
		if !canLaunchProvider(id, config, served) {
			return &ProviderConfigError{Provider: id, Reason: "needs one of command, extends or baseUrl"}
		}
		if rawShown, ok := config["shownModels"]; ok && rawShown != nil {
			switch list := rawShown.(type) {
			case []string:
				for i, item := range list {
					if strings.TrimSpace(item) == "" {
						return &ProviderConfigError{Provider: id, Reason: fmt.Sprintf("shownModels[%d]: must be a non-empty string", i), field: true}
					}
				}
			case []any:
				for i, item := range list {
					str, isString := item.(string)
					if !isString || strings.TrimSpace(str) == "" {
						return &ProviderConfigError{Provider: id, Reason: fmt.Sprintf("shownModels[%d]: must be a non-empty string", i), field: true}
					}
				}
			default:
				return &ProviderConfigError{Provider: id, Reason: "shownModels: must be an array of model ids", field: true}
			}
		}
	}
	return nil
}

func commandValue(raw any) string {
	switch value := raw.(type) {
	case string:
		return strings.TrimSpace(value)
	case []any:
		if len(value) == 0 {
			return ""
		}
		first, _ := value[0].(string)
		return strings.TrimSpace(first)
	case []string:
		if len(value) == 0 {
			return ""
		}
		return strings.TrimSpace(value[0])
	}
	return ""
}

// validateKeepAwake rejects a level the daemon does not act on, so a typo is reported next to
// the edit that caused it instead of silently falling back to the default.
func validateKeepAwake(raw any) error {
	level, isString := raw.(string)
	if !isString {
		return fmt.Errorf("keepAwake: must be a string")
	}
	if !slices.Contains(KeepAwakeLevels, level) {
		return fmt.Errorf("keepAwake: must be one of %s", strings.Join(KeepAwakeLevels, ", "))
	}
	return nil
}

// validateUpdatePreferences refuses a block the daemon would have to guess at: every preference it
// carries is one it acts on, so a malformed entry is reported next to the edit that caused it
// rather than defaulted silently later.
func validateUpdatePreferences(raw any) error {
	block, isObject := raw.(map[string]any)
	if !isObject {
		return fmt.Errorf("update: must be an object")
	}
	for _, key := range []string{"autoCheck", "autoDownload", "idleAutoRestart"} {
		if value, ok := block[key]; ok && value != nil {
			if _, isBool := value.(bool); !isBool {
				return fmt.Errorf("update.%s: must be a boolean", key)
			}
		}
	}
	if value, ok := block["checkIntervalMinutes"]; ok && value != nil {
		minutes, isNumber := value.(float64)
		if !isNumber || minutes <= 0 {
			return fmt.Errorf("update.checkIntervalMinutes: must be a positive number of minutes")
		}
	}
	return nil
}

func validateNetwork(raw any) error {
	network, isObject := raw.(map[string]any)
	if !isObject {
		return fmt.Errorf("network: must be an object")
	}
	if value, ok := network["tcpPort"]; ok && value != nil {
		port, isNumber := toFloatValue(value)
		if !isNumber || port < 1 || port > 65535 {
			return fmt.Errorf("network.tcpPort: must be a port number")
		}
	}
	if value, ok := network["allowLanAccess"]; ok && value != nil {
		if _, isBool := value.(bool); !isBool {
			return fmt.Errorf("network.allowLanAccess: must be a boolean")
		}
	}
	return nil
}

func toFloatValue(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}
