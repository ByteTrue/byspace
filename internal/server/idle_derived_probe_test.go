package server

import (
	"context"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestIdleRuntimeStopProberResolvesDerivedNativeProtocols(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	_, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"work-claude":   map[string]any{"extends": "claude"},
		"team-claude":   map[string]any{"extends": "work-claude"},
		"work-codex":    map[string]any{"extends": "codex"},
		"work-opencode": map[string]any{"extends": "opencode"},
		"work-pi":       map[string]any{"extends": "pi"},
		"team-pi":       map[string]any{"extends": "work-pi"},
		"custom-acp":    map[string]any{"extends": "acp", "command": []any{"x", "acp"}},
		"custom-base":   map[string]any{"extends": "acp", "command": []any{"x", "acp"}},
		"unknown-base":  map[string]any{"extends": "ghost", "command": []any{"x", "acp"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	probe := &idleProviderProbeSession{idleStubSession: &idleStubSession{}, probeFn: func(context.Context) (bool, error) { return true, nil }}
	for _, provider := range []string{"claude", "work-claude", "team-claude", "codex", "work-codex", "opencode", "work-opencode", "pi", "work-pi", "team-pi"} {
		if srv.idleRuntimeStopProber(store.AgentRecord{Provider: provider}, probe) == nil {
			t.Fatalf("derived/native provider %q did not resolve a safe-to-stop prober", provider)
		}
	}
	for _, tc := range []struct {
		provider string
		protocol sdk.Protocol
		want     bool
	}{
		{"work-pi", sdk.ProtocolACP, false},
		{"custom-acp", sdk.ProtocolPiRPC, true},
	} {
		rec := store.AgentRecord{Provider: tc.provider, CapabilitySnapshot: &sdk.CapabilitySnapshot{Protocol: tc.protocol}}
		if got := srv.idleRuntimeStopProber(rec, probe) != nil; got != tc.want {
			t.Errorf("running %s (%s) probe = %v, want %v", tc.provider, tc.protocol, got, tc.want)
		}
	}
	for _, provider := range []string{"custom-acp", "custom-base", "unknown-base", "muse", "missing"} {
		if srv.idleRuntimeStopProber(store.AgentRecord{Provider: provider}, probe) != nil {
			t.Fatalf("unknown/transport provider %q gained a safe-to-stop prober", provider)
		}
	}
}

func TestIdleRuntimeStopProbeDoesNotRunOnOrdinaryReads(t *testing.T) {
	srv, clock := newIdleCleanupTestServer(t)
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"work-pi": map[string]any{"extends": "pi"},
	}}); err != nil {
		t.Fatal(err)
	}
	ws := idleTestWorkspace(t, srv, t.TempDir())
	rec := idleTestAgentRecord(ws, "agent_derived_read", "work-pi", clock.Now().Add(-2*time.Hour))
	rec.Persistence = idleTestPersistence(idleTestWriteSessionFile(t, ws.Cwd))
	sess := newIdleStubPiSession()
	idleTestRegister(t, srv, rec, sess)
	if _, err := srv.historyForRead(rec.ID); err != nil {
		t.Fatal(err)
	}
	if got := sess.probeCount(); got != 0 {
		t.Fatalf("ordinary history read ran %d safety probes", got)
	}
	sink := &recordingSink{}
	srv.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{"requestId": "read", "agentId": rec.ID}))
	if payload := responsePayload(t, sink); payload["error"] != nil {
		t.Fatalf("timeline read error = %v", payload["error"])
	}
	if got := sess.probeCount(); got != 0 {
		t.Fatalf("timeline read ran %d safety probes", got)
	}
}

func TestIdleSweepUsesDerivedNativeProbeAndCollects(t *testing.T) {
	srv, clock := newIdleCleanupTestServer(t)
	config := srv.store.LoadDaemonConfig()
	providersCfg, _ := config["providers"].(map[string]any)
	if providersCfg == nil {
		providersCfg = map[string]any{}
		config["providers"] = providersCfg
	}
	providersCfg["work-claude"] = map[string]any{"extends": "claude"}
	providersCfg["work-pi"] = map[string]any{"extends": "pi"}
	if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"work-claude", "work-pi"} {
		t.Run(provider, func(t *testing.T) {
			ws := idleTestWorkspace(t, srv, t.TempDir())
			rec := idleTestAgentRecord(ws, "agent_"+provider, provider, clock.Now().Add(-2*time.Hour))
			if provider == "work-pi" {
				path := idleTestWriteSessionFile(t, ws.Cwd)
				rec.Persistence = &store.AgentPersistenceHandle{Provider: provider, SessionID: path, NativeHandle: path}
			} else {
				rec.Persistence = &store.AgentPersistenceHandle{Provider: provider, SessionID: "derived-session", NativeHandle: "derived-session"}
			}
			sess := newIdleStubPiSession()
			idleTestRegister(t, srv, rec, sess)
			if srv.idleRuntimeStopProber(rec, sess) == nil {
				t.Fatalf("missing prober before sweep for %s", provider)
			}
			srv.idleCleanup.Sweep()
			idleTestAssertRegistered(t, srv, rec.ID, false)
			if got := sess.probeCount(); got != 1 {
				t.Fatalf("probe calls = %d, want 1", got)
			}
			if got := sess.closeCount(); got != 1 {
				t.Fatalf("close calls = %d, want 1", got)
			}
		})
	}
}
