package daemon

import (
	"slices"
	"testing"
)

func TestPiAndOMPReasoningChoices(t *testing.T) {
	for _, tc := range []struct {
		provider string
		raw      result
		choices  []string
		selected string
	}{
		{"pi", result{"reasoning": false}, nil, ""},
		{"pi", result{"reasoning": true}, []string{"off", "minimal", "low", "medium", "high"}, "medium"},
		{"pi", result{"reasoning": true, "thinkingLevelMap": result{"medium": nil, "high": nil, "xhigh": nil}}, []string{"off", "minimal", "low"}, "low"},
		{"pi", result{"reasoning": true, "thinkingLevelMap": result{"off": nil, "medium": nil, "xhigh": "xhigh"}}, []string{"minimal", "low", "high", "xhigh"}, "high"},
		{"omp", result{"reasoning": true}, []string{"auto", "off", "minimal", "low", "medium", "high", "xhigh", "max"}, "medium"},
		{"omp", result{"reasoning": true, "thinking": result{"efforts": []any{"high", "low", "persistent", "low"}, "defaultLevel": "medium"}}, []string{"auto", "low", "high", "persistent"}, "low"},
	} {
		m := piModel(tc.provider, tc.raw)
		var ids []string
		choices, _ := m["thinkingOptions"].([]result)
		for _, opt := range choices {
			ids = append(ids, str(opt["id"]))
			if opt["isDefault"] != (opt["id"] == tc.selected) {
				t.Fatal(opt)
			}
		}
		if !slices.Equal(ids, tc.choices) || str(m["defaultThinkingOptionId"]) != tc.selected {
			t.Fatal(tc, m)
		}
	}
	for name, want := range map[string]string{"OpenAI: GPT QA": "GPT QA", "models/example__v2": "example v2", "V4 (ctx: 128k)": "V4 (ctx: 128k)", "Qwen [CI: 68.1]": "Qwen [CI: 68.1]"} {
		if got := piModelLabel(result{"name": name}); got != want {
			t.Error(name, got)
		}
	}
}
