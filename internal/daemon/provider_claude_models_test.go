package daemon

import (
	"slices"
	"testing"
)

func TestClaudeEffortMapping(t *testing.T) {
	for _, tc := range []struct {
		raw   result
		want  string
		count int
	}{
		{result{"value": "claude-opus-5-6"}, "medium", 5},
		{result{"value": "claude-sonnet-4-6[1m]"}, "high", 5},
		{result{"value": "other/model"}, "high", 6},
		{result{"value": "claude-haiku-4-5"}, "", 0},
		{result{"value": "other/model", "supportsEffort": false}, "", 0},
		{result{"value": "custom", "supportedEffortLevels": []any{"low", "unknown", "low"}}, "low", 1},
	} {
		m := claudeModel(tc.raw)
		choices, _ := m["thinkingOptions"].([]result)
		if len(choices) != tc.count || str(m["defaultThinkingOptionId"]) != tc.want {
			t.Fatal(m)
		}
	}
	for choice, want := range map[string]string{"default": "", "off": "--thinking=disabled", "max": "max", "ultracode": "xhigh"} {
		args, err := nativeArgs("claude", "", result{"id": newAgentID(), "thinkingOptionId": choice})
		if err != nil || !slices.Contains(args, "--setting-sources=user,project,local") {
			t.Fatal(args, err)
		}
		i := slices.Index(args, "--effort")
		if choice == "off" || choice == "default" {
			if i >= 0 || (choice == "off" && !slices.Contains(args, want)) {
				t.Fatal(args)
			}
		} else if i < 0 || args[i+1] != want || !slices.Contains(args, "--thinking=adaptive") || !slices.Contains(args, "--thinking-display=summarized") {
			t.Fatal(args)
		}
	}
}
