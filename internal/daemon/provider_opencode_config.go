package daemon

import (
	"encoding/json"
	"errors"
	"os"
)

const openCodeInline = "OPENCODE_CONFIG_CONTENT"

// Instance content replaces the environment value, including an explicit
// empty string. Keep model definitions private to the helper process.
func openCodeConfig(env result) (string, error) {
	raw := os.Getenv(openCodeInline)
	if value, ok := env[openCodeInline]; ok {
		raw = str(value)
	}
	cfg := map[string]json.RawMessage{}
	if raw != "" && (json.Unmarshal([]byte(raw), &cfg) != nil || cfg == nil) {
		return "", errors.New("Invalid OpenCode inline configuration")
	}
	for _, key := range []string{"plugins", "plugin"} {
		if v, ok := cfg[key]; ok {
			var list []json.RawMessage
			if json.Unmarshal(v, &list) != nil || len(list) > 0 {
				return "", errors.New("OpenCode inline plugins are not supported")
			}
			delete(cfg, key)
		}
	}
	cfg["plugin"] = json.RawMessage("[]")
	var policy any
	if v := cfg["permission"]; v != nil {
		_ = json.Unmarshal(v, &policy)
	}
	cfg["permission"], _ = json.Marshal(promptPolicy(policy))
	out, err := json.Marshal(cfg)
	return string(out), err
}

// Preserve explicit denials. A configured allow cannot bypass the user's
// approval prompt, including per-tool and per-path overrides.
func promptPolicy(v any) any {
	if v == "deny" {
		return v
	}
	if rules := object(v); rules != nil {
		if _, ok := rules["*"]; !ok {
			rules["*"] = "ask"
		}
		for k, rule := range rules {
			rules[k] = promptPolicy(rule)
		}
		return rules
	}
	return "ask"
}
