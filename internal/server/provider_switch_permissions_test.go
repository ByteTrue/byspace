package server

import (
	"context"
	"os"
	"strings"
	"testing"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

type switchPermissionSession struct{ providers.ManagedSession }

func (s switchPermissionSession) PendingPermissions() []map[string]any {
	return []map[string]any{{"id": "unresolved"}}
}

func TestProviderSwitchRetainsPermissionAndChiefBoundaries(t *testing.T) {
	for _, restriction := range []string{"pending permission", "Chief", "invalid mode"} {
		t.Run(restriction, func(t *testing.T) {
			f, log, _ := newNativeSwitchFixture(t)
			old, err := f.server.ensureAgentLoaded(f.id)
			if err != nil {
				t.Fatal(err)
			}
			choice := map[string]any{"provider": "native"}
			switch restriction {
			case "pending permission":
				old.session = switchPermissionSession{old.session}
			case "Chief":
				old.mutateRecord(func(rec *store.AgentRecord) { rec.Labels[agentlabels.ChiefMainSessionLabel] = "true" })
			case "invalid mode":
				choice["modeId"] = "not-a-permission-mode"
			}
			if ok, err := f.send(t, "switch", "continue", choice, ""); ok || err == "" {
				t.Fatalf("restriction accepted: %v %s", ok, err)
			}
			if _, err := os.Stat(log); !os.IsNotExist(err) {
				t.Fatalf("restricted switch launched target: %v", err)
			}
			if old.recordSnapshot().Provider != "source" || old.closing.Load() {
				t.Fatal("restricted switch changed source")
			}
		})
	}
}

func TestProviderSwitchLaunchSelectionKeepsExplicitConfigBoundary(t *testing.T) {
	s := newAgentCreateTestServer(t)
	cfg := createAgentConfig{ProviderOptions: map[string]any{"sandbox_mode": "read-only"}}
	err := s.prepareAgentLaunch(context.Background(), &cfg, "", &launchSelection{Provider: new("mock")}, t.TempDir(), "", "")
	if err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("mixed caller boundaries accepted: %v", err)
	}
}
