package providers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type claudeExtraArg struct {
	name     string
	value    string
	hasValue bool
}

// Claude CLI flags whose meaning is owned by the host launch contract. Keys are compared after
// normalizing case and separators so camelCase, snake_case, --flag aliases and inline forms cannot
// smuggle a host-owned option past validation.
var claudeHostOwnedExtraFlags = map[string]string{
	"permissionmode":                  "permission-mode",
	"dangerouslyskippermissions":      "dangerously-skip-permissions",
	"allowdangerouslyskippermissions": "allow-dangerously-skip-permissions",
	"permissionprompttool":            "permission-prompt-tool",
	"systemprompt":                    "system-prompt",
	"appendsystemprompt":              "append-system-prompt",
	"systempromptfile":                "system-prompt-file",
	"appendsystempromptfile":          "append-system-prompt-file",
	"resume":                          "resume",
	"sessionid":                       "session-id",
	"continue":                        "continue",
	"forksession":                     "fork-session",
	"inputformat":                     "input-format",
	"outputformat":                    "output-format",
	"mcpconfig":                       "mcp-config",
	"mcpconfigfile":                   "mcp-config-file",
	"strictmcpconfig":                 "strict-mcp-config",
	"settingsources":                  "setting-sources",
	"allowedtools":                    "allowedTools",
	"disallowedtools":                 "disallowedTools",
	"adddir":                          "add-dir",
	"adddirs":                         "add-dir",
	"tools":                           "tools",
	"hooks":                           "hooks",
	"hook":                            "hooks",
	"mcp":                             "mcp-config",
}

var (
	claudeConditionalModelFlag  = "model"
	claudeConditionalEffortFlag = "effort"
)

func normalizeClaudeExtraFlag(key string) string {
	replacer := strings.NewReplacer("-", "", "_", "")
	return strings.ToLower(replacer.Replace(strings.TrimSpace(key)))
}

func validClaudeExtraArgName(key string) bool {
	if key == "" || strings.ContainsAny(key, " \t\r\n=\x00") || strings.HasPrefix(key, "-") {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

func parseClaudeExtraArgs(provider string, raw any) ([]claudeExtraArg, string, bool, error) {
	if raw == nil {
		return nil, "", false, nil
	}
	values := map[string]any{}
	switch typed := raw.(type) {
	case map[string]any:
		values = typed
	case map[string]string:
		for key, value := range typed {
			values[key] = value
		}
	default:
		return nil, "", false, invalidProviderOption(provider, "extraArgs", "an object of string or null CLI flags")
	}
	args := make([]claudeExtraArg, 0, len(values))
	settings := ""
	hasSettings := false
	for rawKey, rawValue := range values {
		key := strings.TrimSpace(rawKey)
		if keys := strings.SplitN(rawKey, "=", 2); len(keys) > 1 {
			return nil, "", false, fmt.Errorf("provider %q option extraArgs key %q cannot embed an inline value; pass the value separately", provider, rawKey)
		}
		if !validClaudeExtraArgName(rawKey) {
			return nil, "", false, fmt.Errorf("provider %q option extraArgs key %q must be a bare CLI flag name without leading dashes or whitespace", provider, rawKey)
		}
		if key != rawKey {
			return nil, "", false, fmt.Errorf("provider %q option extraArgs key %q must not contain surrounding whitespace", provider, rawKey)
		}
		normalized := normalizeClaudeExtraFlag(key)
		if canonical, owned := claudeHostOwnedExtraFlags[normalized]; owned {
			return nil, "", false, fmt.Errorf("provider %q option extraArgs.%s is owned by the host (%s)", provider, key, canonical)
		}
		if normalized == claudeConditionalModelFlag || normalized == claudeConditionalEffortFlag {
			// These may be legitimate user overrides when the host did not select the value; the
			// adapter checks them against LaunchConfig before emitting argv.
			if key != normalized {
				return nil, "", false, fmt.Errorf("provider %q option extraArgs.%s must use the native flag name %q", provider, key, normalized)
			}
		}
		if normalized == "settings" {
			text, ok := rawValue.(string)
			if !ok || strings.TrimSpace(text) == "" || strings.ContainsRune(text, 0) {
				return nil, "", false, invalidProviderOption(provider, "extraArgs.settings", "a nonblank JSON string or file path")
			}
			settings = strings.TrimSpace(text)
			hasSettings = true
			continue
		}
		switch value := rawValue.(type) {
		case nil:
			args = append(args, claudeExtraArg{name: key})
		case string:
			if strings.ContainsRune(value, 0) {
				return nil, "", false, fmt.Errorf("provider %q option extraArgs.%s contains a NUL byte", provider, key)
			}
			args = append(args, claudeExtraArg{name: key, value: value, hasValue: true})
		default:
			return nil, "", false, invalidProviderOption(provider, "extraArgs."+key, "a string or null")
		}
	}
	sort.Slice(args, func(i, j int) bool { return args[i].name < args[j].name })
	return args, settings, hasSettings, nil
}

func validateClaudeExtraArgs(provider string, options map[string]any) error {
	_, _, _, err := parseClaudeExtraArgs(provider, options["extraArgs"])
	return err
}

func validateClaudeExtraSettings(provider string, settings map[string]any) error {
	for _, key := range []string{"hooks", "mcpServers", "mcp_servers", "model", "permissionMode", "permission_mode", "defaultMode"} {
		if _, exists := settings[key]; exists {
			return fmt.Errorf("provider %q option extraArgs.settings.%s is owned by the host", provider, key)
		}
	}
	permissions, _ := settings["permissions"].(map[string]any)
	for _, key := range []string{"defaultMode", "disableBypassPermissionsMode"} {
		if _, exists := permissions[key]; exists {
			return fmt.Errorf("provider %q option extraArgs.settings.permissions.%s is owned by the host", provider, key)
		}
	}
	return nil
}

// readClaudeExtraSettings mirrors Claude's --settings resolution: inline JSON, or a JSON file path
// expanded against the user home and resolved against the session cwd.
func readClaudeExtraSettings(provider, value, cwd string) (map[string]any, error) {
	trimmed := strings.TrimSpace(value)
	inline := strings.HasPrefix(trimmed, "{")
	source := "--settings JSON"
	raw := trimmed
	if !inline {
		source = trimmed
		if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
			if home, err := os.UserHomeDir(); err == nil {
				trimmed = filepath.Join(home, trimmed[2:])
			}
		} else if trimmed == "~" {
			if home, err := os.UserHomeDir(); err == nil {
				trimmed = home
			}
		}
		if !filepath.IsAbs(trimmed) {
			trimmed = filepath.Join(cwd, trimmed)
		}
		source = trimmed
		content, err := os.ReadFile(trimmed)
		if err != nil {
			return nil, fmt.Errorf("read Claude settings file %s: %w", trimmed, err)
		}
		raw = string(content)
	}
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, fmt.Errorf("Claude %s is not valid JSON: %w", source, err)
	}
	settings, ok := parsed.(map[string]any)
	if !ok || settings == nil {
		return nil, fmt.Errorf("Claude %s must contain a JSON object", source)
	}
	if err := validateClaudeExtraSettings(provider, settings); err != nil {
		return nil, err
	}
	return settings, nil
}

func claudeExtraArgv(args []claudeExtraArg) []string {
	out := make([]string, 0, len(args)*2)
	for _, arg := range args {
		out = append(out, "--"+arg.name)
		if arg.hasValue {
			out = append(out, arg.value)
		}
	}
	return out
}

func validateClaudeProviderOptions(spec ProviderSpec, options map[string]any) error {
	if err := validateClaudeExtraArgs(spec.ID, options); err != nil {
		return err
	}
	for _, key := range []string{"fast_mode", "ultracode", "independentUltracode"} {
		if value := options[key]; value != nil {
			if _, ok := value.(bool); !ok {
				return invalidProviderOption(spec.ID, key, "a boolean")
			}
		}
	}
	for _, key := range []string{"allowedTools", "disallowedTools", "additionalDirectories"} {
		if err := validateStringArray(spec.ID, key, options[key]); err != nil {
			return err
		}
	}
	for _, key := range []string{"settings", "sandbox"} {
		if value := options[key]; value != nil {
			if _, ok := value.(map[string]any); !ok {
				return invalidProviderOption(spec.ID, key, "an object")
			}
		}
	}
	settings, _ := options["settings"].(map[string]any)
	for _, key := range []string{"env", "hooks", "mcpServers", "model", "permissions.defaultMode", "permissionMode", "defaultMode"} {
		if _, exists := settings[key]; exists {
			return fmt.Errorf("provider %q option settings.%s is owned by the host", spec.ID, key)
		}
	}
	permissions, _ := settings["permissions"].(map[string]any)
	for _, key := range []string{"defaultMode", "disableBypassPermissionsMode"} {
		if _, exists := permissions[key]; exists {
			return fmt.Errorf("provider %q option settings.permissions.%s is owned by the host", spec.ID, key)
		}
	}
	return nil
}
