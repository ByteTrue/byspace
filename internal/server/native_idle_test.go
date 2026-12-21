package server

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
			exe, args, env, control := idlenative.Launch(t, protocol)
			providerID := "idle-native-" + protocol
			providerConfig := map[string]any{"extends": protocol, "command": append([]string{exe}, args...)}
			_, command, argv, err := providers.ProviderCommandForLaunch(providers.LaunchConfig{Provider: providerID, ProviderConfig: providerConfig})
			if err != nil || command != exe || !reflect.DeepEqual(argv, append([]string{exe}, args...)) {
				t.Fatalf("unsafe native fixture launcher: %q %v %v", command, argv, err)
			}
			srv, clock := newIdleCleanupTestServer(t)
			config := srv.store.LoadDaemonConfig()
			config["providers"].(map[string]any)[providerID] = providerConfig
			if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
				t.Fatal(err)
			}
			cwd := t.TempDir()
			ws := idleTestWorkspace(t, srv, cwd)
			rec := idleTestAgentRecord(ws, "agent_native_idle", providerID, clock.Now().Add(-2*time.Hour))
			handle, sessionID := "owned-acp-session", "owned-acp-session"
			if protocol == "omp" {
				handle, sessionID = filepath.Join(cwd, "owned-omp.jsonl"), "owned-omp-id"
			}
			env = idlenative.WithConversation(t, env, filepath.Join(cwd, "native-store.json"), handle, sessionID, []idlenative.Message{
				{Role: "user", Text: "remember the violet compass"},
				{Role: "assistant", Text: "the compass points west"},
			})
			rec.Persistence = &store.AgentPersistenceHandle{Provider: providerID, SessionID: sessionID, NativeHandle: handle}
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
			srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
				if cfg.SessionHandle != handle || cfg.SessionHandle == "" {
					t.Fatalf("launch handle = %q, want %q", cfg.SessionHandle, handle)
				}
				return launch(cfg)
			}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			loaded, err := srv.loadAgent(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			sess := loaded.session
			activeSnapshot := srv.buildAgentSnapshotPayload(loaded.recordSnapshot())
			activeCapabilities := activeSnapshot["capabilities"].(map[string]any)
			if activeCapabilities["supportsDynamicModes"] != false {
				t.Fatalf("non-live mode control advertised: %#v", activeCapabilities)
			}
			assertNativeConversation(t, sess, []string{"remember the violet compass", "the compass points west"})
			if protocol == "omp" {
				state["hasPendingAsyncWork"] = true
				idlenative.Write(t, control, idlenative.Control{State: state})
			} else {
				event := map[string]any{"jsonrpc": "2.0", "id": 900, "method": "session/request_permission", "params": map[string]any{"sessionId": sessionID, "toolCall": map[string]any{"toolCallId": "permission-tool", "title": "Continue?", "status": "pending"}, "options": []any{map[string]any{"optionId": "allow", "name": "Allow", "kind": "allow_once"}}}}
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
			assertNativeConversation(t, sess, []string{"remember the violet compass", "the compass points west"})
			if err := srv.syncPiPersistenceChecked(loaded); err != nil {
				t.Fatal(err)
			}
			stored, err := srv.store.GetAgent(rec.ID)
			if err != nil || stored == nil || !reflect.DeepEqual(stored.Persistence, rec.Persistence) {
				t.Fatalf("persisted identity = %+v, %v; want %+v", stored, err, rec.Persistence)
			}
			if stored.CapabilitySnapshot == nil {
				t.Fatal("native persistence discarded the observed capability snapshot")
			}
			clock.Advance(2 * time.Hour)
			srv.idleCleanup.Sweep()
			idleTestAssertRegistered(t, srv, rec.ID, false)
			collected, err := srv.store.GetAgent(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			collectedSnapshot := srv.buildAgentSnapshotPayload(*collected)
			if !reflect.DeepEqual(collectedSnapshot["capabilities"], activeCapabilities) || !reflect.DeepEqual(collectedSnapshot["availableModes"], activeSnapshot["availableModes"]) {
				t.Fatalf("collection changed the observed contract: %#v", collectedSnapshot)
			}
			restored, err := srv.loadAgent(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if restored.session == sess {
				t.Fatal("restoration reused the collected native process")
			}
			assertNativeConversation(t, restored.session, []string{"remember the violet compass", "the compass points west"})
			if err := restored.session.Prompt(t.Context(), "continue fixture conversation", nil); err != nil {
				t.Fatal(err)
			}
			if err := restored.session.WaitForFinish(t.Context()); err != nil {
				t.Fatal(err)
			}
			assertNativeConversation(t, restored.session, []string{"remember the violet compass", "the compass points west", "continue fixture conversation", "retained: remember the violet compass | the compass points west | continue fixture conversation"})
			if err := srv.syncPiPersistenceChecked(restored); err != nil {
				t.Fatal(err)
			}
			stored, err = srv.store.GetAgent(rec.ID)
			if err != nil || stored == nil || !reflect.DeepEqual(stored.Persistence, rec.Persistence) {
				t.Fatalf("post-prompt persistence = %+v, %v", stored, err)
			}
		})
	}
}

// WaitForFinish settles the turn before its final daemon event callbacks have drained.
func waitNativeIdleProof(t *testing.T, sess providers.ManagedSession) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for {
		ok, err := sess.(runtimeStopProber).CanStopRuntime(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("native event delivery did not settle")
		case <-time.After(time.Millisecond):
		}
	}
}

func assertNativeConversation(t *testing.T, sess providers.ManagedSession, want []string) {
	t.Helper()
	texts := []string{}
	for _, entry := range sess.Timeline() {
		if entry.Item.Type == "user_message" || entry.Item.Type == "assistant_message" {
			texts = append(texts, entry.Item.Text)
		}
	}
	if !reflect.DeepEqual(texts, want) {
		t.Fatalf("native conversation = %#v, want %#v", texts, want)
	}
}

func TestIdleNativeFreshSessionPersistsAndResumes(t *testing.T) {
	for _, protocol := range []string{"omp", "acp"} {
		t.Run(protocol, func(t *testing.T) {
			srv, clock := newIdleCleanupTestServer(t)
			exe, args, env, control := idlenative.Launch(t, protocol)
			cwd := t.TempDir()
			env = idlenative.WithConversation(t, env, filepath.Join(cwd, "native-store.json"), "unrelated-session", "unrelated-id", []idlenative.Message{{Role: "user", Text: "must not appear"}})
			providerID := "idle-native-" + protocol
			config := srv.store.LoadDaemonConfig()
			config["providers"].(map[string]any)[providerID] = map[string]any{"extends": protocol, "command": append([]string{exe}, args...)}
			if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
				t.Fatal(err)
			}
			if protocol == "acp" {
				idlenative.Write(t, control, idlenative.Control{State: map[string]any{"loadSession": true}})
			}
			ws := idleTestWorkspace(t, srv, cwd)
			rec := idleTestAgentRecord(ws, "fresh-native", providerID, clock.Now().Add(-2*time.Hour))
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			expectedHandle := ""
			srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
				if cfg.SessionHandle != expectedHandle {
					t.Fatalf("launch handle = %q, want %q", cfg.SessionHandle, expectedHandle)
				}
				cfg.Env, cfg.Cwd = env, cwd
				if protocol == "omp" {
					return providers.StartOMPSession(cfg, exe, args)
				}
				return providers.StartACPSession(cfg, providers.ProviderSpec{ID: providerID, Binary: exe, DefaultArgs: args}, "")
			}
			loaded, err := srv.loadAgent(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			srv.agentPersistence.Wait()
			stored, err := srv.store.GetAgent(rec.ID)
			if err != nil || stored == nil || stored.Persistence == nil {
				t.Fatalf("fresh persistence = %+v, %v", stored, err)
			}
			expectedHandle, _ = stored.Persistence.NativeHandle.(string)
			if expectedHandle == "" || expectedHandle == "unrelated-session" || stored.Persistence.SessionID == "" || stored.Persistence.SessionID == "unrelated-id" {
				t.Fatalf("invalid fresh identity: %+v", stored.Persistence)
			}
			assertNativeConversation(t, loaded.session, []string{})
			if err := loaded.session.Prompt(t.Context(), "fresh conversation", nil); err != nil {
				t.Fatal(err)
			}
			if err := loaded.session.WaitForFinish(t.Context()); err != nil {
				t.Fatal(err)
			}
			srv.agentPersistence.Wait()
			waitNativeIdleProof(t, loaded.session)
			clock.Advance(2 * time.Hour)
			srv.idleCleanup.Sweep()
			idleTestAssertRegistered(t, srv, rec.ID, false)
			restored, err := srv.loadAgent(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			assertNativeConversation(t, restored.session, []string{"fresh conversation", "retained: fresh conversation"})
		})
	}
}

func TestIdleNativeRejectsFreshReplacementOnRestore(t *testing.T) {
	for _, protocol := range []string{"omp", "acp"} {
		t.Run(protocol, func(t *testing.T) {
			srv, clock := newIdleCleanupTestServer(t)
			exe, args, env, control := idlenative.Launch(t, protocol)
			cwd := t.TempDir()
			handle, id := filepath.Join(cwd, "owned.jsonl"), "owned-id"
			if protocol == "acp" {
				handle = id
			}
			env = idlenative.WithConversation(t, env, filepath.Join(cwd, "native-store.json"), handle, id, []idlenative.Message{{Role: "user", Text: "must survive"}})
			providerID := "idle-native-" + protocol
			config := srv.store.LoadDaemonConfig()
			config["providers"].(map[string]any)[providerID] = map[string]any{"extends": protocol, "command": append([]string{exe}, args...)}
			if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
				t.Fatal(err)
			}
			if protocol == "acp" {
				idlenative.Write(t, control, idlenative.Control{State: map[string]any{"loadSession": true}})
			}
			ws := idleTestWorkspace(t, srv, cwd)
			rec := idleTestAgentRecord(ws, "replaced-on-restore", providerID, clock.Now().Add(-2*time.Hour))
			rec.Persistence = &store.AgentPersistenceHandle{Provider: providerID, SessionID: id, NativeHandle: handle}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
				if cfg.SessionHandle != handle {
					t.Fatalf("requested handle = %q", cfg.SessionHandle)
				}
				// A regressed adapter silently starts a new session instead of restoring.
				cfg.SessionHandle, cfg.Env, cfg.Cwd = "", env, cwd
				if protocol == "omp" {
					return providers.StartOMPSession(cfg, exe, args)
				}
				return providers.StartACPSession(cfg, providers.ProviderSpec{ID: providerID, Binary: exe, DefaultArgs: args}, "")
			}
			if _, err := srv.loadAgent(rec.ID); err == nil {
				t.Fatal("restore accepted a fresh conversation")
			}
			idleTestAssertRegistered(t, srv, rec.ID, false)
			stored, err := srv.store.GetAgent(rec.ID)
			if err != nil || stored == nil || !reflect.DeepEqual(stored.Persistence, rec.Persistence) {
				t.Fatalf("restore replaced persistence: %+v, %v", stored, err)
			}
		})
	}
}

func TestIdleNativeRejectsUnownedPersistence(t *testing.T) {
	for _, protocol := range []string{"omp", "acp"} {
		for _, mismatch := range []string{"id", "handle", "missing", "stored", "stored-missing"} {
			t.Run(protocol+"/"+mismatch, func(t *testing.T) {
				srv, clock := newIdleCleanupTestServer(t)
				exe, args, env, control := idlenative.Launch(t, protocol)
				ws := idleTestWorkspace(t, srv, t.TempDir())
				handle := "idle-native-session"
				if protocol == "omp" {
					handle = "idle-native-session.jsonl"
				}
				cfg := providers.LaunchConfig{Provider: protocol, Cwd: ws.Cwd, Env: env, SessionHandle: handle}
				var sess providers.ManagedSession
				var err error
				if protocol == "omp" {
					sess, err = providers.StartOMPSession(cfg, exe, args)
				} else {
					idlenative.Write(t, control, idlenative.Control{State: map[string]any{"loadSession": true}})
					sess, err = providers.StartACPSession(cfg, providers.ProviderSpec{ID: protocol, Binary: exe, DefaultArgs: args}, "")
				}
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = sess.Close() })
				if _, err := sess.GetState(t.Context()); err != nil {
					t.Fatal(err)
				}
				rec := idleTestAgentRecord(ws, "unowned-native", protocol, clock.Now().Add(-2*time.Hour))
				rec.Persistence = &store.AgentPersistenceHandle{Provider: protocol, SessionID: "idle-native-session", NativeHandle: handle}
				switch mismatch {
				case "id":
					rec.Persistence.SessionID = "other-session"
				case "handle":
					rec.Persistence.NativeHandle = "other-handle"
				case "missing":
					rec.Persistence = nil
				}
				mp := idleTestRegister(t, srv, rec, sess)
				if mismatch == "stored" || mismatch == "stored-missing" {
					stored := rec
					stored.Persistence = &store.AgentPersistenceHandle{Provider: protocol, SessionID: "replaced-on-disk", NativeHandle: "replaced-on-disk"}
					if mismatch == "stored-missing" {
						stored.Persistence = nil
					}
					if err := srv.store.UpsertAgent(stored); err != nil {
						t.Fatal(err)
					}
				}
				before, err := srv.store.GetAgent(rec.ID)
				if err != nil {
					t.Fatal(err)
				}
				srv.idleCleanup.Sweep()
				idleTestAssertRegistered(t, srv, rec.ID, true)
				if srv.idleCleanup.Collect(rec.ID) {
					t.Fatal("explicit collection accepted unowned persistence")
				}
				if mismatch != "missing" {
					if err := srv.syncPiPersistenceChecked(mp); err == nil {
						t.Fatal("stale native persistence write was accepted")
					}
					after, err := srv.store.GetAgent(rec.ID)
					if err != nil || !reflect.DeepEqual(after, before) {
						t.Fatalf("stale write changed stored record: %+v, %v", after, err)
					}
				}
			})
		}
	}
}

func TestIdleNativeEventCannotCollectReplacement(t *testing.T) {
	srv, clock := newIdleCleanupTestServer(t)
	ws := idleTestWorkspace(t, srv, t.TempDir())
	rec := idleTestAgentRecord(ws, "agent_replaced_native", "omp", clock.Now().Add(-2*time.Hour))
	rec.Persistence = &store.AgentPersistenceHandle{Provider: "omp", SessionID: "idle-native-session", NativeHandle: "idle-native-session.jsonl"}
	start := func() (*providers.OMPManagedSession, string) {
		exe, args, env, path := idlenative.Launch(t, "omp")
		session, err := providers.StartOMPSession(providers.LaunchConfig{Provider: "omp", Cwd: ws.Cwd, Env: env, SessionHandle: "idle-native-session.jsonl"}, exe, args)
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

func TestIdleNativeFastRejectionCannotRaceCollection(t *testing.T) {
	srv, clock := newIdleCleanupTestServer(t)
	ws := idleTestWorkspace(t, srv, t.TempDir())
	rec := idleTestAgentRecord(ws, "agent_native_fast", "omp", clock.Now().Add(-2*time.Hour))
	rec.Persistence = &store.AgentPersistenceHandle{Provider: "omp", SessionID: "idle-native-session", NativeHandle: "idle-native-session.jsonl"}
	rec.Config = &store.AgentConfig{FeatureValues: map[string]any{"fast_mode": false}}
	exe, args, env, control := idlenative.Launch(t, "omp")
	session, err := providers.StartOMPSession(providers.LaunchConfig{Provider: "omp", Cwd: ws.Cwd, Env: env, SessionHandle: "idle-native-session.jsonl", FeatureValues: rec.Config.FeatureValues}, exe, args)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	mp := idleTestRegister(t, srv, rec, session)
	observer := attachTestBroadcastClient(t, srv)
	started, release := filepath.Join(t.TempDir(), "started"), filepath.Join(t.TempDir(), "release")
	idlenative.Write(t, control, idlenative.Control{State: idlenative.Settled(), FastModeError: "native Fast mode refused", FastModeStarted: started, FastModeRelease: release})
	releaseOnce := sync.OnceFunc(func() {
		if err := os.WriteFile(release, nil, 0600); err != nil {
			t.Error(err)
		}
	})
	defer releaseOnce()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	sink, completed := &recordingSink{}, make(chan struct{})
	req := request(t, map[string]any{"agentId": rec.ID, "featureId": "fast_mode", "value": true})
	go func() {
		srv.handleAgentParityOps(ctx, sink, "set_agent_feature_request", req)
		close(completed)
	}()
	waitForCondition(t, 3*time.Second, func() bool { _, err := os.Stat(started); return err == nil }, "native Fast request")
	select {
	case <-completed:
		t.Fatal("control returned before the native ACK")
	default:
	}
	if ok, err := session.CanStopRuntime(ctx); ok || err != nil {
		t.Fatalf("blocked Fast safe stop = %t, %v", ok, err)
	}
	if srv.idleCleanup.Collect(rec.ID) {
		t.Fatal("explicit collection overtook native control")
	}
	srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, srv, rec.ID, true)
	assertUnchanged := func() {
		t.Helper()
		saved, err := srv.store.GetAgent(rec.ID)
		if err != nil {
			t.Fatal(err)
		}
		if saved.Config.FeatureValues["fast_mode"] != false || mp.recordSnapshot().Config.FeatureValues["fast_mode"] != false {
			t.Fatal("unacknowledged Fast value reached the agent record")
		}
		assertNoNativeControlBroadcasts(t, observer)
		if session.Status() != "idle" {
			t.Fatalf("native control replaced or closed runtime: %s", session.Status())
		}
	}
	assertUnchanged()
	releaseOnce()
	select {
	case <-completed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	response := responsePayload(t, sink)
	if response["accepted"] != false || !strings.Contains(response["error"].(string), "native Fast mode refused") {
		t.Fatalf("rejected native control = %v", response)
	}
	assertUnchanged()
	if ok, err := session.CanStopRuntime(ctx); !ok || err != nil {
		t.Fatalf("settled Fast safe stop = %t, %v", ok, err)
	}
	if !srv.idleCleanup.Collect(rec.ID) {
		t.Fatal("settled native runtime was not collectable")
	}
	idleTestAssertRegistered(t, srv, rec.ID, false)
}

func TestIdleDoesNotInferTransportPluginProbe(t *testing.T) {
	session := &idleProviderProbeSession{idleStubSession: &idleStubSession{}, probeFn: func(_ context.Context) (bool, error) { return true, nil }}
	for _, id := range []string{"transport-only-plugin", "muse", "omp", "acp"} {
		if idleRuntimeStopProber(store.AgentRecord{Provider: id}, session) != nil {
			t.Fatalf("inferred a probe for %s", id)
		}
	}
}
