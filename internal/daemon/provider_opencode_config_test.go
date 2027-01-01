package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenCodeConfigOverlay(t *testing.T) {
	nested, err := openCodeConfig(result{openCodeInline: `{"permission":{"bash":{"git *":"deny","ls":"allow"},"edit":"deny"}}`})
	var settings result
	if err != nil || json.Unmarshal([]byte(nested), &settings) != nil {
		t.Fatal("invalid permission config")
	}
	rules := object(settings["permission"])
	bash := object(rules["bash"])
	if rules["*"] != "ask" || rules["edit"] != "deny" || bash["git *"] != "deny" || bash["ls"] != "ask" {
		t.Fatal("lost scoped policy")
	}
	t.Setenv("OPENCODE_CONFIG_CONTENT", `{"model":"qa/default","providers":{"qa":{"name":"Demo"}},"permission":"deny"}`)
	for _, tc := range []struct {
		name              string
		env               result
		model, permission string
	}{
		{"host", nil, "qa/default", "deny"},
		{"instance", result{"OPENCODE_CONFIG_CONTENT": `{"model":"qa/instance","permission":"allow"}`}, "qa/instance", "ask"},
		{"clear", result{"OPENCODE_CONFIG_CONTENT": ""}, "", "ask"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := openCodeConfig(tc.env)
			var v result
			if err != nil || json.Unmarshal([]byte(s), &v) != nil || str(v["model"]) != tc.model || v["permission"] != tc.permission {
				t.Fatal("configuration overlay mismatch", err)
			}
			if (v["providers"] != nil) != (tc.name == "host") {
				t.Fatal("wrong account")
			}
		})
	}
	for _, raw := range []string{"null", "[", `{"plugin":["unavailable"]}`, `{"plugins":["unavailable"]}`} {
		if _, err := openCodeConfig(result{"OPENCODE_CONFIG_CONTENT": raw}); err == nil || strings.Contains(err.Error(), "unavailable") {
			t.Fatal("unsafe settings handling")
		}
	}
}
