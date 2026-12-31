package daemon

import (
	"github.com/ByteTrue/byspace/internal/config"
	"testing"
)

func TestDisplayProviderOrder(t *testing.T) {
	a := &access{}
	a.sessions.instances = result{"pi": result{"order": float64(0)}, "codex": result{"order": float64(2)}}
	rows := []result{{"provider": "codex"}, {"provider": "claude"}, {"provider": "pi"}, {"provider": "other", "extends": "codex"}}
	got := a.arrangeProviders(rows, true)
	for i, id := range []string{"pi", "codex", "other", "claude"} {
		if got[i]["provider"] != id {
			t.Fatalf("saved order lost: %v", got)
		}
	}
	if got[2]["docsUrl"] != nil || got[3]["docsUrl"] != "https://paseo.sh/docs/supported-providers/claude-code" {
		t.Fatal(got)
	}
}

func TestUsagePreferenceRestrictions(t *testing.T) {
	cancelled := false
	a := &access{clientSettings: result{"usage": result{"enabled": false}}, usage: map[string]*usageSource{"codex": {cancel: func() { cancelled = true }}}}
	for _, v := range []any{nil, result{"enabled": "true"}, result{"enabled": true, "sources": []any{"codex"}}} {
		if _, err := a.agentPreferences(result{"usage": v}); err == nil {
			t.Fatalf("accepted %v", v)
		}
	}
	a.configureUsage(&config.Live{Current: config.Document{}})
	if !cancelled || len(a.usage) != 0 {
		t.Fatal("disabled usage retained reader")
	}
}
