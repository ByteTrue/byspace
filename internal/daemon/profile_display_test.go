package daemon

import (
	"github.com/ByteTrue/byspace/internal/config"
	"testing"
)

func TestManagedProfileDisplay(t *testing.T) {
	a := new(access)
	a.sessions.instances = result{"demo": result{"extends": "codex", "instanceSettings": result{"codexHome": result{"mode": "managed"}}}}
	for id, want := range map[string]string{"codex": "managed-default", "demo": "managed-instance"} {
		if !a.codexInstance(id) || codexProfileLabel(id) != want {
			t.Fatalf("wrong mode for %s", id)
		}
	}
	a.sessions.instances["demo"] = result{"extends": "codex", "instanceSettings": result{"codexHome": result{"mode": "custom"}}}
	if a.codexInstance("demo") {
		t.Fatal("custom profile should still be unavailable")
	}
}

func TestExplicitUsageSourceDisplay(t *testing.T) {
	a := new(access)
	live := &config.Live{Current: config.Document{}, Overrides: map[string]any{}}
	a.clientSettings = live.ClientSettings()
	usage := object(a.clientSettings["usage"])
	if len(usage) != 2 || usage["sourcePolicy"] != "explicit" || usage["enabled"] != true {
		t.Fatal("unexpected usage policy")
	}
	a.configureUsage(live)
	if len(a.usage) != 0 {
		t.Fatal("checking alone must not register sources")
	}
	live.Overrides["daemon.usage.sources"] = []any{"codex", "demo"}
	a.sessions.instances = result{"demo": result{"extends": "codex"}}
	a.configureUsage(live)
	if len(a.usage) != 2 || a.usage["codex"].source != "codex" || a.usage["demo"].instance != "demo" {
		t.Fatal("missing explicit registration")
	}
	if len(object(live.ClientSettings()["usage"])) != 2 {
		t.Fatal("source details exposed")
	}
	a.sessions.instances["demo"] = result{"extends": "codex", "instanceSettings": result{"baseUrl": "https://example.invalid"}}
	a.configureUsage(live)
	if len(a.usage) != 1 || a.usage["demo"] != nil {
		t.Fatal("usage grant followed custom endpoint")
	}
	a.sessions.instances["demo"] = result{"extends": "codex", "enabled": false}
	a.configureUsage(live)
	if len(a.usage) != 1 || a.usage["demo"] != nil {
		t.Fatal("disabled instance retained")
	}
	live.Overrides["daemon.usage.sources"] = []any{}
	a.configureUsage(live)
	if len(a.usage) != 0 {
		t.Fatal("removed source retained")
	}
}
