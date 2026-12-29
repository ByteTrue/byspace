package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/store"
)

// relocateAgentRecordForFailedWrite keeps the record readable wherever ListAgents scans
// but turns its canonical project directory into a regular file, so the next atomic
// write to that record fails deterministically on every platform.
func relocateAgentRecordForFailedWrite(t *testing.T, home, agentID, cwd string) func() {
	t.Helper()
	recordPath := filepath.Join(home, "agents", store.ProjectDirNameFromCwd(cwd), agentID+".json")
	relocated := filepath.Join(home, "agents", agentID+".json")
	if err := os.Rename(recordPath, relocated); err != nil {
		t.Fatalf("relocate agent record: %v", err)
	}
	projectDir := filepath.Dir(recordPath)
	if err := os.Remove(projectDir); err != nil {
		t.Fatalf("remove empty project dir: %v", err)
	}
	if err := os.WriteFile(projectDir, []byte("blocked"), 0o600); err != nil {
		t.Fatalf("block project dir: %v", err)
	}
	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		_ = os.Remove(projectDir)
		if err := os.MkdirAll(projectDir, 0o700); err != nil {
			t.Fatalf("restore project dir: %v", err)
		}
		if err := os.Rename(relocated, recordPath); err != nil {
			t.Fatalf("restore agent record: %v", err)
		}
	}
	t.Cleanup(restore)
	return restore
}

func attachRecordingSink(srv *Server) *recordingSink {
	sink := &recordingSink{}
	srv.mu.Lock()
	srv.connections[sink] = true
	srv.mu.Unlock()
	srv.markDirectorySubscribed(sink, true, true)
	return sink
}

// A provider can deliver a question before acknowledging a control request.
// The control cannot release its lifecycle reservation until that callback returns.
func TestAgentControlCanReceiveInlinePermissionEvents(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	rec := store.AgentRecord{
		ID: "inline-permission", Provider: "mock", Cwd: t.TempDir(), LastStatus: "idle",
		Persistence: &store.AgentPersistenceHandle{Provider: "mock", SessionID: "inline", NativeHandle: "inline"},
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	wire := &switchEventSession{ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd})}
	if _, err := srv.registerAgentSession(rec, wire); err != nil {
		t.Fatal(err)
	}
	_, release, err := srv.beginAgentControl(rec.ID, rec.Provider)
	defer release()
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []map[string]any{
		{"type": "permission_requested", "request": map[string]any{"id": "question", "kind": "question"}},
		{"type": "permission_resolved", "requestId": "question"},
	} {
		done := make(chan struct{})
		go func() {
			wire.deliver(event)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			release()
			<-done
			t.Fatalf("%s callback blocked on the control that invoked it", event["type"])
		}
		saved, err := srv.store.GetAgent(rec.ID)
		if err != nil || saved == nil || saved.RequiresAttention != (event["type"] == "permission_requested") {
			t.Fatalf("attention after %s: %+v, err=%v", event["type"], saved, err)
		}
	}
}

func newAttentionTestServer(t *testing.T, home string) *Server {
	t.Helper()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test", SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func TestAgentAttentionWriteFailureDoesNotAdvanceStateOrBroadcast(t *testing.T) {
	for _, live := range []bool{false, true} {
		mode := "stored"
		if live {
			mode = "live"
		}
		t.Run(mode+"/set", func(t *testing.T) {
			home := t.TempDir()
			srv := newAttentionTestServer(t, home)
			cwd := t.TempDir()
			id := "attention-fail-set-" + mode
			rec := store.AgentRecord{
				ID: id, Cwd: cwd, WorkspaceID: "w1", Provider: "pi", LastStatus: "idle",
				CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
			}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			var mp *managedAgent
			if live {
				copyRec := rec
				mp = &managedAgent{record: copyRec}
				srv.mu.Lock()
				srv.agents[id] = mp
				srv.mu.Unlock()
			}
			sink := attachRecordingSink(srv)
			restore := relocateAgentRecordForFailedWrite(t, home, id, cwd)

			if srv.markAgentAttention(id, AttentionReasonFinished, "2026-01-02T00:00:00Z") {
				t.Fatal("attention write failure reported success")
			}
			if mp != nil {
				if got := mp.recordSnapshot(); got.RequiresAttention || got.AttentionReason != nil || got.AttentionTimestamp != nil {
					t.Fatalf("live record advanced on failed write: %+v", got)
				}
			}
			stored, err := srv.store.GetAgent(id)
			if err != nil || stored == nil {
				t.Fatalf("read stored record: %v %+v", err, stored)
			}
			if stored.RequiresAttention || stored.AttentionReason != nil || stored.AttentionTimestamp != nil {
				t.Fatalf("stored record advanced on failed write: %+v", stored)
			}
			if frames := decodeRecordedMessages(t, sink); len(frames) != 0 {
				t.Fatalf("failed attention write broadcast %d frames: %+v", len(frames), frames)
			}

			restore()
			if !srv.markAgentAttention(id, AttentionReasonFinished, "2026-01-03T00:00:00Z") {
				t.Fatal("attention write did not succeed after storage repair")
			}
			stored, err = srv.store.GetAgent(id)
			if err != nil || stored == nil || !stored.RequiresAttention || stored.AttentionReason == nil || *stored.AttentionReason != AttentionReasonFinished {
				t.Fatalf("repaired attention write was not durable: %+v %v", stored, err)
			}
		})

		t.Run(mode+"/clear", func(t *testing.T) {
			home := t.TempDir()
			srv := newAttentionTestServer(t, home)
			cwd := t.TempDir()
			id := "attention-fail-clear-" + mode
			reason := AttentionReasonPermission
			ts := "2026-01-01T00:00:00Z"
			rec := store.AgentRecord{
				ID: id, Cwd: cwd, WorkspaceID: "w1", Provider: "pi", LastStatus: "idle",
				CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
				RequiresAttention: true, AttentionReason: &reason, AttentionTimestamp: &ts,
			}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			var mp *managedAgent
			if live {
				copyRec := rec
				mp = &managedAgent{record: copyRec}
				srv.mu.Lock()
				srv.agents[id] = mp
				srv.mu.Unlock()
			}
			sink := attachRecordingSink(srv)
			registerPermissionOwner(srv, sink)
			restore := relocateAgentRecordForFailedWrite(t, home, id, cwd)

			if changed, err := srv.clearAttentionIf(id, ""); err == nil || changed {
				t.Fatal("attention clear failure reported success")
			}
			if mp != nil {
				got := mp.recordSnapshot()
				if !got.RequiresAttention || got.AttentionReason == nil || *got.AttentionReason != reason || got.AttentionTimestamp == nil || *got.AttentionTimestamp != ts {
					t.Fatalf("live record cleared on failed write: %+v", got)
				}
			}
			stored, err := srv.store.GetAgent(id)
			if err != nil || stored == nil || !stored.RequiresAttention || stored.AttentionReason == nil || *stored.AttentionReason != reason || stored.AttentionTimestamp == nil || *stored.AttentionTimestamp != ts {
				t.Fatalf("stored record cleared on failed write: %+v %v", stored, err)
			}
			if frames := decodeRecordedMessages(t, sink); len(frames) != 0 {
				t.Fatalf("failed attention clear broadcast %d frames: %+v", len(frames), frames)
			}

			srv.handleWorkspaceAttention(t.Context(), sink, "workspace.clear_attention.request", []byte(`{"requestId":"partial","workspaceId":["w1","w2"]}`))
			frames := decodeRecordedMessages(t, sink)
			if len(frames) != 1 {
				t.Fatalf("expected one workspace response, got %v", frames)
			}
			payload := frames[0]["message"].(map[string]any)["payload"].(map[string]any)
			results := payload["results"].([]any)
			if payload["success"] != false || payload["error"] == nil || len(results) != 2 || results[0].(map[string]any)["success"] != false || results[1].(map[string]any)["success"] != true {
				t.Fatalf("wrong partial failure: %v", payload)
			}
			restore()
			if changed, err := srv.clearAttentionIf(id, ""); err != nil || !changed {
				t.Fatal("attention clear did not succeed after storage repair")
			}
			stored, err = srv.store.GetAgent(id)
			if err != nil || stored == nil || stored.RequiresAttention || stored.AttentionReason != nil || stored.AttentionTimestamp != nil {
				t.Fatalf("repaired attention clear was not durable: %+v %v", stored, err)
			}
		})
	}
}

type syncStateSession struct {
	providers.ManagedSession
	state *sdk.SessionState
}

func (s *syncStateSession) GetState(context.Context) (*sdk.SessionState, error) {
	if s.state == nil {
		return &sdk.SessionState{}, nil
	}
	copyState := *s.state
	return &copyState, nil
}

// A store transition can commit before the server unregisters the old session.
// Its late callbacks must not turn a refused update into a fresh upsert.
func TestRetiredAgentCannotOverwriteDurableTransition(t *testing.T) {
	for _, retirement := range []string{"delete", "archive", "switch"} {
		for _, event := range []string{"sync", "byspace_turn_completed", "byspace_turn_canceled"} {
			t.Run(retirement+"/"+event, func(t *testing.T) {
				// Keep the zero-frame assertion independent of provider catalog warmup broadcasts.
				srv := newFactoryTestServer(t, t.TempDir())
				rec := store.AgentRecord{
					ID: "retiring", Provider: "mock", Cwd: t.TempDir(), LastStatus: "running",
					Persistence: &store.AgentPersistenceHandle{Provider: "mock", SessionID: "before", NativeHandle: "before"},
				}
				if err := srv.store.UpsertAgent(rec); err != nil {
					t.Fatal(err)
				}
				wire := &switchEventSession{ManagedSession: &syncStateSession{
					ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd}),
					state:          &sdk.SessionState{SessionID: "before"},
				}}
				mp, err := srv.registerAgentSession(rec, wire)
				if err != nil {
					t.Fatal(err)
				}
				switch retirement {
				case "delete":
					err = srv.store.DeleteAgent(rec.ID)
				case "archive":
					err = srv.store.UpsertAgent(store.BuildArchivedAgentRecord(rec, "2026-01-01T00:00:00Z"))
				case "switch":
					target := rec.Clone()
					target.Provider, target.Persistence = "target", nil
					err = srv.store.UpsertAgent(target)
				}
				if err != nil {
					t.Fatal(err)
				}
				want, err := srv.store.GetAgent(rec.ID)
				if err != nil {
					t.Fatal(err)
				}
				sink := attachRecordingSink(srv)
				var syncErr error
				if event == "sync" {
					syncErr = srv.syncPiPersistenceChecked(mp)
				} else {
					wire.deliver(map[string]any{"type": event, "turnId": "retired"})
				}
				got, err := srv.store.GetAgent(rec.ID)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("retired callback overwrote %s: got %+v, want %+v, err=%v", retirement, got, want, err)
				}
				if event == "sync" && syncErr == nil {
					t.Fatal("sync reported success after losing the durable record")
				}
				if frames := decodeRecordedMessages(t, sink); len(frames) != 0 {
					t.Fatalf("retired callback published stale state: %+v", frames)
				}
			})
		}
	}
}

func TestSyncPiPersistenceCheckedWriteFailureDoesNotAdvanceLiveRecord(t *testing.T) {
	home := t.TempDir()
	srv := newTestServer(t, home)
	cwd := t.TempDir()
	id := "sync-persistence-failure"
	session := &syncStateSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd}),
		state:          &sdk.SessionState{SessionID: "sync-session-id"},
	}
	rec := store.AgentRecord{
		ID: id, Cwd: cwd, WorkspaceID: "w1", Provider: "pi", LastStatus: "idle",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp := &managedAgent{record: rec, session: session}
	srv.mu.Lock()
	srv.agents[id] = mp
	srv.mu.Unlock()
	restore := relocateAgentRecordForFailedWrite(t, home, id, cwd)

	if err := srv.syncPiPersistenceChecked(mp); err == nil {
		t.Fatal("persistence sync reported success while writes failed")
	}
	if got := mp.recordSnapshot(); got.Persistence != nil || got.CapabilitySnapshot != nil {
		t.Fatalf("live record advanced on failed sync: %+v", got)
	}
	stored, err := srv.store.GetAgent(id)
	if err != nil || stored == nil || stored.Persistence != nil || stored.CapabilitySnapshot != nil {
		t.Fatalf("stored record changed on failed sync: %+v %v", stored, err)
	}

	restore()
	if err := srv.syncPiPersistenceChecked(mp); err != nil {
		t.Fatalf("persistence sync failed after storage repair: %v", err)
	}
	got := mp.recordSnapshot()
	if got.Persistence == nil || got.Persistence.SessionID != "sync-session-id" || got.CapabilitySnapshot == nil {
		t.Fatalf("repaired sync did not update live record: %+v", got)
	}
	stored, err = srv.store.GetAgent(id)
	if err != nil || stored == nil || stored.Persistence == nil || stored.Persistence.SessionID != "sync-session-id" || stored.CapabilitySnapshot == nil {
		t.Fatalf("repaired sync was not durable: %+v %v", stored, err)
	}
}

func TestPersistProviderSwitchTimelineFailureDoesNotAdvanceLiveRecord(t *testing.T) {
	home := t.TempDir()
	srv := newTestServer(t, home)
	cwd := t.TempDir()
	id := "switch-timeline-failure"
	session := providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd})
	original := []sdk.TimelineEntry{{Seq: 1, Item: sdk.TimelineItem{Type: "user_message", Text: "old"}}}
	rec := store.AgentRecord{
		ID: id, Cwd: cwd, WorkspaceID: "w1", Provider: "pi", LastStatus: "idle",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
		ProviderHistory: &store.ProviderHistory{Snapshot: original},
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp := &managedAgent{record: rec, session: session}
	srv.mu.Lock()
	srv.agents[id] = mp
	srv.mu.Unlock()
	session.AppendTimelineItem(sdk.TimelineItem{Type: "user_message", Text: "new"})
	restore := relocateAgentRecordForFailedWrite(t, home, id, cwd)

	srv.persistProviderSwitchTimeline(mp)
	if got := mp.recordSnapshot(); got.ProviderHistory == nil || len(got.ProviderHistory.Snapshot) != 1 || got.ProviderHistory.Snapshot[0].Item.Text != "old" {
		t.Fatalf("live provider timeline advanced on failed write: %+v", got.ProviderHistory)
	}
	stored, err := srv.store.GetAgent(id)
	if err != nil || stored == nil || stored.ProviderHistory == nil || len(stored.ProviderHistory.Snapshot) != 1 || stored.ProviderHistory.Snapshot[0].Item.Text != "old" {
		t.Fatalf("stored provider timeline changed on failed write: %+v %v", stored, err)
	}

	restore()
	srv.persistProviderSwitchTimeline(mp)
	got := mp.recordSnapshot()
	if got.ProviderHistory == nil || len(got.ProviderHistory.Snapshot) != 1 || got.ProviderHistory.Snapshot[0].Item.Text != "new" {
		t.Fatalf("repaired provider timeline write did not advance live record: %+v", got.ProviderHistory)
	}
	stored, err = srv.store.GetAgent(id)
	if err != nil || stored == nil || stored.ProviderHistory == nil || len(stored.ProviderHistory.Snapshot) != 1 || stored.ProviderHistory.Snapshot[0].Item.Text != "new" {
		t.Fatalf("repaired provider timeline write was not durable: %+v %v", stored, err)
	}
}

func TestHandoffOutcomeWriteFailureKeepsAttemptPending(t *testing.T) {
	home := t.TempDir()
	srv := newTestServer(t, home)
	cwd := t.TempDir()
	id := "handoff-outcome-failure"
	session := providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd})
	rec := store.AgentRecord{
		ID: id, Cwd: cwd, WorkspaceID: "w1", Provider: "pi", LastStatus: "idle",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
		ProviderHistory: &store.ProviderHistory{ContextPending: true, ContextAttemptID: "attempt-1"},
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	pending := &chiefTurnConfirmation{token: "attempt-1"}
	mp := &managedAgent{record: rec, session: session, handoffPending: pending}
	srv.mu.Lock()
	srv.agents[id] = mp
	srv.mu.Unlock()
	restore := relocateAgentRecordForFailedWrite(t, home, id, cwd)

	srv.observeHandoffAdmission(mp, session, "byspace_turn_started", map[string]any{"type": "byspace_turn_started", "turnId": "turn-1"})
	got := mp.recordSnapshot()
	if got.ProviderHistory == nil || !got.ProviderHistory.ContextPending || got.ProviderHistory.ContextAttemptID != "attempt-1" {
		t.Fatalf("failed handoff outcome write advanced live record: %+v", got.ProviderHistory)
	}
	srv.mu.Lock()
	pendingStillHeld := mp.handoffPending == pending
	srv.mu.Unlock()
	if !pendingStillHeld {
		t.Fatal("failed handoff outcome write dropped pending attempt")
	}
	stored, err := srv.store.GetAgent(id)
	if err != nil || stored == nil || stored.ProviderHistory == nil || !stored.ProviderHistory.ContextPending || stored.ProviderHistory.ContextAttemptID != "attempt-1" {
		t.Fatalf("failed handoff outcome write changed stored record: %+v %v", stored, err)
	}

	restore()
	srv.observeHandoffAdmission(mp, session, "byspace_turn_started", map[string]any{"type": "byspace_turn_started", "turnId": "turn-1"})
	got = mp.recordSnapshot()
	if got.ProviderHistory == nil || got.ProviderHistory.ContextPending || got.ProviderHistory.ContextAttemptID != "" {
		t.Fatalf("repaired handoff outcome write did not consume live context: %+v", got.ProviderHistory)
	}
	srv.mu.Lock()
	pendingCleared := mp.handoffPending == nil
	srv.mu.Unlock()
	if !pendingCleared {
		t.Fatal("repaired handoff outcome write kept pending attempt")
	}
}

func TestResolveHandoffPreservesNewerDurableFields(t *testing.T) {
	home := t.TempDir()
	srv := newTestServer(t, home)
	cwd := t.TempDir()
	id := "handoff-resolution-fields"
	session := providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd})
	diskTitle := "durable title"
	liveTitle := "live title"
	rec := store.AgentRecord{
		ID: id, Cwd: cwd, WorkspaceID: "w1", Provider: "pi", LastStatus: "idle",
		Title: &diskTitle, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
		Persistence:     &store.AgentPersistenceHandle{Provider: "pi", SessionID: "sess-1", NativeHandle: "sess-1"},
		ProviderHistory: &store.ProviderHistory{ContextPending: true, ContextAttemptID: "attempt-1"},
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	live := rec.Clone()
	live.Title = &liveTitle
	mp := &managedAgent{record: live, session: session, handoffPending: &chiefTurnConfirmation{token: "attempt-1"}}
	srv.mu.Lock()
	srv.agents[id] = mp
	srv.mu.Unlock()

	req := handoffResolutionRequest{
		RequestID: "r", AgentID: id, ExpectedProvider: "pi", ExpectedSessionID: "sess-1",
		ExpectedAttemptID: "attempt-1", Resolution: handoffResolutionContinueWithoutResendingContext,
	}
	if err := srv.resolveHandoff(req); err != nil {
		t.Fatalf("resolveHandoff: %v", err)
	}
	stored, err := srv.store.GetAgent(id)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	if stored.Title == nil || *stored.Title != diskTitle {
		t.Fatalf("resolution overwrote a newer durable title with stale live snapshot: %v", stored.Title)
	}
	if stored.ProviderHistory == nil || stored.ProviderHistory.ContextPending || stored.ProviderHistory.ContextAttemptID != "" {
		t.Fatalf("resolution did not clear durable handoff markers: %+v", stored.ProviderHistory)
	}
	got := mp.recordSnapshot()
	if got.Title == nil || *got.Title != liveTitle || got.ProviderHistory == nil || got.ProviderHistory.ContextPending || got.ProviderHistory.ContextAttemptID != "" {
		t.Fatalf("resolution did not preserve live fields while clearing markers: %+v", got)
	}
}

func TestAssignChiefSessionKeyWriteFailureDoesNotAdvanceState(t *testing.T) {
	for _, live := range []bool{false, true} {
		mode := "stored"
		if live {
			mode = "live"
		}
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			srv := newTestServer(t, home)
			cwd := t.TempDir()
			id := "chief-session-key-" + mode
			rec := store.AgentRecord{
				ID: id, Cwd: cwd, WorkspaceID: "w-chief", Provider: "pi", LastStatus: "idle",
				CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
				Labels: map[string]string{"byspace.chief-session-key": "old-key"},
			}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			before := rec.Clone()
			var mp *managedAgent
			if live {
				copyRec := rec.Clone()
				mp = &managedAgent{record: copyRec}
				srv.mu.Lock()
				srv.agents[id] = mp
				srv.mu.Unlock()
			}
			restore := relocateAgentRecordForFailedWrite(t, home, id, cwd)

			candidate := before.Clone()
			err := srv.chief.assignChiefSessionKey(&candidate, "new-key")
			if err == nil {
				t.Fatal("chief session key write failure reported success")
			}
			if candidate.Labels["byspace.chief-session-key"] != "old-key" {
				t.Fatalf("caller record advanced on failed write: %+v", candidate.Labels)
			}
			if mp != nil {
				if got := mp.recordSnapshot(); got.Labels["byspace.chief-session-key"] != "old-key" {
					t.Fatalf("live record advanced on failed write: %+v", got.Labels)
				}
			}
			stored, readErr := srv.store.GetAgent(id)
			if readErr != nil || stored == nil || stored.Labels["byspace.chief-session-key"] != "old-key" {
				t.Fatalf("stored record advanced on failed write: %+v %v", stored, readErr)
			}

			restore()
			if err := srv.chief.assignChiefSessionKey(&candidate, "new-key"); err != nil {
				t.Fatalf("repaired chief session key write failed: %v", err)
			}
			if candidate.Labels["byspace.chief-session-key"] != "new-key" {
				t.Fatalf("caller record not updated after repair: %+v", candidate.Labels)
			}
			if mp != nil {
				if got := mp.recordSnapshot(); got.Labels["byspace.chief-session-key"] != "new-key" {
					t.Fatalf("live record not updated after repair: %+v", got.Labels)
				}
			}
			stored, readErr = srv.store.GetAgent(id)
			if readErr != nil || stored == nil || stored.Labels["byspace.chief-session-key"] != "new-key" {
				t.Fatalf("stored record not updated after repair: %+v %v", stored, readErr)
			}
		})
	}
}

func TestArchiveWriteFailureKeepsRuntimeAndEmitsNothing(t *testing.T) {
	home := t.TempDir()
	srv := newAttentionTestServer(t, home)
	cwd := t.TempDir()
	id := "archive-failure"
	rec := store.AgentRecord{
		ID: id, Cwd: cwd, WorkspaceID: "w1", Provider: "pi", LastStatus: "idle",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	session := &syncStateSession{ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd})}
	mp := &managedAgent{record: rec, session: session}
	srv.mu.Lock()
	srv.agents[id] = mp
	srv.mu.Unlock()
	sink := attachRecordingSink(srv)
	restore := relocateAgentRecordForFailedWrite(t, home, id, cwd)

	if err := srv.archiveAgentByID(context.Background(), id, "archive-failure"); err == nil {
		t.Fatal("archive write failure reported success")
	}
	srv.mu.Lock()
	stillLive := srv.agents[id] == mp
	srv.mu.Unlock()
	if !stillLive {
		t.Fatal("archive write failure unregistered the runtime")
	}
	stored, err := srv.store.GetAgent(id)
	if err != nil || stored == nil || stored.ArchivedAt != nil {
		t.Fatalf("archive write failure changed stored record: %+v %v", stored, err)
	}
	if frames := decodeRecordedMessages(t, sink); len(frames) != 0 {
		t.Fatalf("archive write failure broadcast %d frames: %+v", len(frames), frames)
	}

	restore()
	if err := srv.archiveAgentByID(context.Background(), id, "archive-repaired"); err != nil {
		t.Fatalf("archive failed after storage repair: %v", err)
	}
	stored, err = srv.store.GetAgent(id)
	if err != nil || stored == nil || stored.ArchivedAt == nil {
		t.Fatalf("repaired archive was not persisted: %+v %v", stored, err)
	}
}

func TestScheduledAgentWriteFailureClosesUnpublishedProvider(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	cwd := t.TempDir()
	blocker := filepath.Join(srv.homeDir, "agents", store.ProjectDirNameFromCwd(cwd))
	if err := os.MkdirAll(filepath.Dir(blocker), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blocker, []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	var session *shutdownBlockingSession
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		session = newShutdownBlockingSession()
		session.ManagedSession = providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd})
		session.unblock()
		return session, nil
	}
	sink := attachRecordingSink(srv)
	_, err := srv.startScheduledAgent(schedule.StoredSchedule{ID: "schedule"}, "run", schedule.TargetConfig{Provider: "mock", Cwd: cwd}, store.WorkspaceRecord{Cwd: cwd})
	if err == nil || session == nil {
		t.Fatalf("expected a record write failure after provider launch, got %v", err)
	}
	select {
	case <-session.closed:
	default:
		t.Fatal("failed schedule write left its provider running")
	}
	if messages := decodeRecordedMessages(t, sink); len(messages) != 0 {
		t.Fatalf("uncommitted scheduled agent was announced: %+v", messages)
	}
}

func TestSendAgentMessageTimestampWriteFailureDoesNotPrompt(t *testing.T) {
	home := t.TempDir()
	srv := newTestServer(t, home)
	cwd := t.TempDir()
	id := "send-timestamp-failure"
	rec := store.AgentRecord{
		ID: id, Cwd: cwd, WorkspaceID: "w1", Provider: "mock", LastStatus: "idle",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	session := providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd})
	mp := &managedAgent{record: rec, session: session}
	srv.mu.Lock()
	srv.agents[id] = mp
	srv.mu.Unlock()
	restore := relocateAgentRecordForFailedWrite(t, home, id, cwd)

	sink := &recordingSink{}
	raw, _ := json.Marshal(map[string]any{"requestId": "send-fail", "agentId": id, "text": "must not dispatch", "messageId": "msg-fail"})
	srv.handleSendAgentMessage(context.Background(), sink, raw)
	response := lastSessionPayload[struct {
		Accepted bool   `json:"accepted"`
		Error    string `json:"error"`
	}](t, sink, "agent.message.send.response")
	if response.Accepted || response.Error == "" {
		t.Fatalf("send accepted after timestamp persistence failure: %+v", response)
	}
	got := mp.recordSnapshot()
	if got.LastUserMessageAt != nil || got.UpdatedAt != rec.UpdatedAt {
		t.Fatalf("send failure advanced live record: %+v", got)
	}
	if len(session.Timeline()) != 0 {
		t.Fatalf("send failure dispatched to provider: %+v", session.Timeline())
	}
	stored, err := srv.store.GetAgent(id)
	if err != nil || stored == nil || stored.LastUserMessageAt != nil || stored.UpdatedAt != rec.UpdatedAt {
		t.Fatalf("send failure changed stored record: %+v %v", stored, err)
	}

	restore()
	raw, _ = json.Marshal(map[string]any{"requestId": "send-ok", "agentId": id, "text": "dispatch after repair", "messageId": "msg-ok"})
	srv.handleSendAgentMessage(context.Background(), sink, raw)
	response = lastSessionPayload[struct {
		Accepted bool   `json:"accepted"`
		Error    string `json:"error"`
	}](t, sink, "agent.message.send.response")
	if !response.Accepted {
		t.Fatalf("send failed after storage repair: %+v", response)
	}
	_ = time.Now()
}

func TestTurnCompletionWriteFailureDoesNotAdvanceOrBroadcast(t *testing.T) {
	home := t.TempDir()
	srv := newAttentionTestServer(t, home)
	cwd := t.TempDir()
	id := "turn-completion-failure"
	session := providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd})
	rec := store.AgentRecord{
		ID: id, Cwd: cwd, WorkspaceID: "w1", Provider: "mock", LastStatus: "running",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp := &managedAgent{record: rec, session: session}
	sink := &recordingSink{}
	srv.mu.Lock()
	srv.agents[id] = mp
	srv.connections[sink] = true
	srv.timelineViews[sink] = map[string]bool{id: true}
	srv.mu.Unlock()
	restore := relocateAgentRecordForFailedWrite(t, home, id, cwd)

	srv.handleTurnCompleted(mp, rec, turnEnd{id: "turn-fail", at: "2026-01-01T00:00:01Z"})
	got := mp.recordSnapshot()
	if got.LastStatus != "running" || got.RequiresAttention {
		t.Fatalf("completion write failure advanced live record: %+v", got)
	}
	stored, err := srv.store.GetAgent(id)
	if err != nil || stored == nil || stored.LastStatus != "running" || stored.RequiresAttention {
		t.Fatalf("completion write failure changed stored record: %+v %v", stored, err)
	}
	if frames := decodeRecordedMessages(t, sink); len(frames) != 0 {
		t.Fatalf("completion write failure broadcast %d frames: %+v", len(frames), frames)
	}

	restore()
	srv.handleTurnCompleted(mp, rec, turnEnd{id: "turn-fail", at: "2026-01-01T00:00:02Z"})
	got = mp.recordSnapshot()
	if got.LastStatus != "idle" || !got.RequiresAttention {
		t.Fatalf("repaired completion did not advance live record: %+v", got)
	}
	stored, err = srv.store.GetAgent(id)
	if err != nil || stored == nil || stored.LastStatus != "idle" || !stored.RequiresAttention {
		t.Fatalf("repaired completion was not durable: %+v %v", stored, err)
	}
}
