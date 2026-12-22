package server

import (
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestProviderSwitchMalformedTargetNeverReachesLaunchSeam(t *testing.T) {
	f := newSwitchPeerFixture(t)
	config := f.server.store.LoadDaemonConfig()
	config["providers"].(map[string]any)["malformed"] = map[string]any{"extends": "acp", "command": []any{"invalid-never-launch", "private-argument", ""}}
	if _, err := f.server.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	launches := 0
	launch := f.server.startProviderSession
	f.server.startProviderSession = func(config providers.LaunchConfig) (providers.ManagedSession, error) {
		launches++
		return launch(config)
	}
	if ok, err := f.send(t, "switch", "no transmission", map[string]any{"provider": "malformed"}, ""); ok || !strings.Contains(err, "command[2]") {
		t.Fatalf("malformed target=%v %s", ok, err)
	}
	if _, _, err := f.server.prepareAgentSession(store.AgentRecord{ID: "malformed-restore", Provider: "malformed", Cwd: f.home}); err == nil || !strings.Contains(err.Error(), "command[2]") {
		t.Fatalf("malformed restore=%v", err)
	}
	if launches != 0 {
		t.Fatalf("malformed launch reached construction %d times", launches)
	}
	rec, err := f.server.store.GetAgent(f.id)
	if err != nil || rec.Provider != "source" || rec.ProviderHistory != nil {
		t.Fatal("malformed switch changed source", err)
	}
}
