package server

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/testutil/idlenative"
)

func TestIdleNativePeer(t *testing.T) { idlenative.Run() }

func TestIdleNativeCollectionAndRestore(t *testing.T) {
	for _, protocol := range []string{"omp", "acp"} {
		t.Run(protocol, func(t *testing.T) {
			srv, clock := newIdleCleanupTestServer(t)
			exe, args, env, control := idlenative.Launch(t, protocol)
			providerID := "idle-native-" + protocol
			config := srv.store.LoadDaemonConfig()
			config["providers"].(map[string]any)[providerID] = map[string]any{"extends": protocol, "command": append([]string{exe}, args...)}
			if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
				t.Fatal(err)
			}
			cwd := t.TempDir()
			ws := idleTestWorkspace(t, srv, cwd)
			rec := idleTestAgentRecord(ws, "agent_native_idle", providerID, clock.Now().Add(-2*time.Hour))
			rec.Persistence = &store.AgentPersistenceHandle{Provider: providerID, SessionID: "idle-native-session", NativeHandle: "idle-native-session"}
			state := idlenative.Settled()
			if protocol == "acp" {
				state = map[string]any{"loadSession": true}
			}
			idlenative.Write(t, control, idlenative.Control{State: state})
			launch := func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
				cfg.Env, cfg.Cwd = env, cwd
				if protocol == "omp" {
					return providers.StartOMPSession(cfg, exe, args)
				}
				return providers.StartACPSession(cfg, providers.ProviderSpec{ID: providerID, Binary: exe, DefaultArgs: args}, "")
			}
			sess, err := launch(providers.LaunchConfig{Provider: providerID})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sess.Close() })
			idleTestRegister(t, srv, rec, sess)
			if protocol == "omp" {
				state["hasPendingAsyncWork"] = true
				idlenative.Write(t, control, idlenative.Control{State: state})
			} else {
				event := map[string]any{"jsonrpc": "2.0", "id": 900, "method": "session/request_permission", "params": map[string]any{"sessionId": "idle-native-session", "toolCall": map[string]any{"toolCallId": "permission-tool", "title": "Continue?", "status": "pending"}, "options": []any{map[string]any{"optionId": "allow", "name": "Allow", "kind": "allow_once"}}}}
				idlenative.Write(t, control, idlenative.Control{State: state, Events: []map[string]any{event}})
				if _, err := sess.SetModel(t.Context(), providerID, "fixture"); err != nil {
					t.Fatal(err)
				}
			}
			srv.idleCleanup.Sweep()
			idleTestAssertRegistered(t, srv, rec.ID, true)
			if protocol == "omp" {
				state["hasPendingAsyncWork"] = false
			} else {
				pending := sess.PendingPermissions()
				if len(pending) != 1 {
					t.Fatalf("pending permissions = %v", pending)
				}
				if err := sess.RespondToPermission(pending[0]["id"].(string), map[string]any{"behavior": "allow"}); err != nil {
					t.Fatal(err)
				}
			}
			idlenative.Write(t, control, idlenative.Control{State: state})
			srv.idleCleanup.Sweep()
			idleTestAssertRegistered(t, srv, rec.ID, true)
			clock.Advance(2 * time.Hour)
			srv.idleCleanup.Sweep()
			idleTestAssertRegistered(t, srv, rec.ID, false)
			srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
				if cfg.SessionHandle != "idle-native-session" {
					t.Fatalf("restore handle = %q", cfg.SessionHandle)
				}
				return launch(cfg)
			}
			restored, err := srv.loadAgent(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if restored.session == sess {
				t.Fatal("restoration reused the collected native process")
			}
			if err := restored.session.Prompt(t.Context(), "continue fixture conversation", nil); err != nil {
				t.Fatal(err)
			}
			if err := restored.session.WaitForFinish(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestIdleNativeEventCannotCollectReplacement(t *testing.T) {
	srv, clock := newIdleCleanupTestServer(t)
	ws := idleTestWorkspace(t, srv, t.TempDir())
	rec := idleTestAgentRecord(ws, "agent_replaced_native", "omp", clock.Now().Add(-2*time.Hour))
	rec.Persistence = &store.AgentPersistenceHandle{Provider: "omp", SessionID: "idle-native-session", NativeHandle: "idle-native-session"}
	start := func() (*providers.OMPManagedSession, string) {
		exe, args, env, path := idlenative.Launch(t, "omp")
		session, err := providers.StartOMPSession(providers.LaunchConfig{Provider: "omp", Cwd: ws.Cwd, Env: env}, exe, args)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return session, path
	}
	old, path := start()
	replacement, _ := start()
	idleTestRegister(t, srv, rec, old)
	started, release := make(chan struct{}), make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	defer releaseOnce()
	old.OnEvent(func(event map[string]any) {
		if event["type"] == "model_changed" {
			close(started)
			<-release
		}
	})
	idlenative.Write(t, path, idlenative.Control{State: idlenative.Settled(), Events: []map[string]any{{"type": "model_changed", "modelId": "fixture/changed"}}})
	finished := make(chan struct{})
	go func() { srv.idleCleanup.Sweep(); close(finished) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("native probe did not receive event")
	}
	idleTestRegister(t, srv, rec, replacement)
	releaseOnce()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("native sweep did not finish")
	}
	srv.mu.Lock()
	current := srv.agents[rec.ID]
	srv.mu.Unlock()
	if current == nil || current.session != replacement || replacement.Status() != "idle" || old.Status() != "idle" {
		t.Fatal("stale native probe collected an owned runtime")
	}
}

func TestIdleDoesNotInferTransportPluginProbe(t *testing.T) {
	session := &idleProviderProbeSession{idleStubSession: &idleStubSession{}, probeFn: func(_ context.Context) (bool, error) { return true, nil }}
	for _, id := range []string{"transport-only-plugin", "muse", "omp", "acp"} {
		if idleRuntimeStopProber(store.AgentRecord{Provider: id}, session) != nil {
			t.Fatalf("inferred a probe for %s", id)
		}
	}
}
