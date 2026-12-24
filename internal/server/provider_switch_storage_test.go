package server

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

func newPendingHandoff(t *testing.T, home string) (*Server, *managedPi, *idleStubSession, store.AgentRecord) {
	t.Helper()
	srv := newFactoryTestServer(t, home)
	rec := store.AgentRecord{
		ID: "rejected-handoff", Cwd: t.TempDir(), Provider: "mock", LastStatus: "idle",
		Persistence:     &store.AgentPersistenceHandle{Provider: "mock", SessionID: "target", NativeHandle: "target"},
		ProviderHistory: &store.ProviderHistory{ContextPending: true, Context: "private source context"},
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	peer := &idleStubSession{}
	mp, err := srv.registerAgentSession(rec, peer)
	if err != nil {
		t.Fatal(err)
	}
	return srv, mp, peer, rec
}

// Dispatch through the real handoff journal, then make the outcome write fail
// after the target saw the private history. A provider rejection is observable
// even though neither the error state nor a retry may be committed.
func TestHandoffRejectionReportsFailureWithoutConsumingUncertainAttempt(t *testing.T) {
	home := t.TempDir()
	srv, mp, peer, rec := newPendingHandoff(t, home)
	sink := addTestClient(srv)
	session := srv.openInboundSession(t.Context(), sink)
	defer session.cancelSession()
	session.handleTextFrame(subscribeFrame(t, "watch", []string{rec.ID}))
	if err := srv.promptSession(t.Context(), mp, "first", nil, ""); err != nil {
		t.Fatal(err)
	}
	peer.emit(map[string]any{"type": "turn_start", "turnId": "first"})
	before, err := srv.store.GetAgent(rec.ID)
	if err != nil || before == nil || !handoffRecordUncertain(*before) {
		t.Fatalf("missing journal before native rejection: %+v %v", before, err)
	}
	live := mp.recordSnapshot()
	sink.reset()
	restore := relocateAgentRecordForFailedWrite(t, home, rec.ID, rec.Cwd)
	peer.emit(map[string]any{
		"type": "byspace_turn_failed", "turnId": "first", "admissionRejected": true, "error": "controlled turn failure",
	})
	restore()
	if got, err := srv.store.GetAgent(rec.ID); err != nil || !reflect.DeepEqual(got, before) || !reflect.DeepEqual(mp.recordSnapshot(), live) {
		t.Fatalf("failure advanced the journal or live state: %+v %v", got, err)
	}
	if err := srv.promptSession(t.Context(), mp, "duplicate", nil, ""); !errors.Is(err, errHandoffUncertain) || len(peer.promptedTexts()) != 1 {
		t.Fatalf("unresolved rejection allowed retransmission: %v, prompts=%v", err, peer.promptedTexts())
	}
	if got := sessionTypes(sink); len(got) < 2 || got[0] != "agent_stream" || got[1] != "agent_update" {
		t.Fatalf("want rejection followed by recovery snapshot, received %v", got)
	}
	stream := lastSessionPayload[struct {
		Event struct{ Type, Provider, TurnID, Error string }
	}](t, sink, "agent_stream")
	if e := stream.Event; e.Type != "turn_failed" || e.TurnID != "first" || e.Provider != rec.Provider || e.Error != "controlled turn failure" {
		t.Fatalf("wrong rejection event: %+v", e)
	}
	update := lastSessionPayload[struct {
		Agent struct {
			ID                string
			RequiresAttention bool
			HandoffRecovery   struct{ Provider, SessionID, AttemptID string }
		}
	}](t, sink, "agent_update")
	h := update.Agent.HandoffRecovery
	if update.Agent.ID != rec.ID || update.Agent.RequiresAttention || h.Provider != rec.Provider || h.SessionID != "target" || h.AttemptID != before.ProviderHistory.ContextAttemptID {
		t.Fatalf("wrong recovery snapshot: %+v", update.Agent)
	}
}

func TestHandoffRejectionCannotChangeRetiredOwner(t *testing.T) {
	for _, retirement := range []string{"delete", "archive", "replace-session"} {
		t.Run(retirement, func(t *testing.T) {
			srv, mp, peer, rec := newPendingHandoff(t, t.TempDir())
			if err := srv.promptSession(t.Context(), mp, "first", nil, ""); err != nil {
				t.Fatal(err)
			}
			peer.emit(map[string]any{"type": "turn_start", "turnId": "first"})
			owner, err := srv.store.GetAgent(rec.ID)
			if err != nil || owner == nil || !handoffRecordUncertain(*owner) {
				t.Fatalf("no journal before retirement: %+v %v", owner, err)
			}
			switch retirement {
			case "delete":
				err = srv.store.DeleteAgent(rec.ID)
			case "archive":
				err = srv.store.UpsertAgent(store.BuildArchivedAgentRecord(*owner, "2026-01-02T00:00:00Z"))
			case "replace-session":
				owner.Persistence = &store.AgentPersistenceHandle{Provider: rec.Provider, SessionID: "new", NativeHandle: "new"}
				err = srv.store.UpsertAgent(*owner)
			}
			if err != nil {
				t.Fatal(err)
			}
			before, err := srv.store.GetAgent(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			sink := addTestClient(srv)
			peer.emit(map[string]any{"type": "byspace_turn_failed", "turnId": "first", "admissionRejected": true, "error": "late rejection"})
			after, err := srv.store.GetAgent(rec.ID)
			if err != nil || !reflect.DeepEqual(after, before) || sink.count() != 0 {
				t.Fatalf("late rejection changed retired owner or published a snapshot: %v, frames=%v", err, sessionTypes(sink))
			}
		})
	}
}

func TestHandoffAttemptRequiresOriginalNativeSession(t *testing.T) {
	srv, mp, peer, rec := newPendingHandoff(t, t.TempDir())
	rec.Persistence = &store.AgentPersistenceHandle{Provider: rec.Provider, SessionID: "new", NativeHandle: "new"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if err := srv.promptSession(t.Context(), mp, "stale", nil, ""); err == nil || len(peer.promptedTexts()) != 0 {
		t.Fatalf("stale session dispatched a handoff: %v, prompts=%v", err, peer.promptedTexts())
	}
	if got, err := srv.store.GetAgent(rec.ID); err != nil || got == nil || handoffRecordUncertain(*got) || handoffPersistenceID(*got) != "new" {
		t.Fatalf("stale session journaled an attempt against another owner: %+v %v", got, err)
	}
}

func TestProviderSwitchAdmissionWriteFailureReloadDoesNotReinject(t *testing.T) {
	f, log, gate := newNativeSwitchFixture(t)
	if ok, err := f.send(t, "source", "private admitted history", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	if err := os.WriteFile(gate, []byte("wait-admission"), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.send(t, "switch", "controlled admitted request", map[string]any{"provider": "native"}, "")
	}()
	waitForCondition(t, 5*time.Second, func() bool {
		data, _ := os.ReadFile(log)
		return strings.Contains(string(data), `"method":"turn/start"`)
	}, "native dispatch waiting before admission")
	f.server.mu.Lock()
	mp := f.server.agents[f.id]
	f.server.mu.Unlock()
	if mp == nil {
		t.Fatal("committed target runtime is missing")
	}
	rec := mp.recordSnapshot()
	recordPath := filepath.Join(f.home, "agents", store.ProjectDirNameFromCwd(rec.Cwd), f.id+".json")
	savedPath := recordPath + ".saved"
	if err := os.Rename(recordPath, savedPath); err != nil {
		t.Fatal(err)
	}
	var attempted store.AgentRecord
	bytes, err := os.ReadFile(savedPath)
	if err != nil || json.Unmarshal(bytes, &attempted) != nil || attempted.ProviderHistory.ContextAttemptID == "" {
		t.Fatal("native dispatch had no durable handoff attempt", err)
	}
	if err := os.Mkdir(recordPath, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := os.Stat(savedPath); err == nil {
			_ = os.Remove(recordPath)
			_ = os.Rename(savedPath, recordPath)
		}
	})
	if err := os.WriteFile(gate, []byte("hold-after"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("admission handler did not settle")
	}
	if got := mp.recordSnapshot().ProviderHistory; got == nil || !got.ContextPending || got.ContextAttemptID == "" {
		t.Fatalf("failed outcome write advanced the in-runtime handoff, want it left uncertain: %+v", got)
	}
	// Keep the failing Store boundary until the runtime is gone, so no later
	// persistence pass can repair the deliberately failed admission write.
	if err := mp.closeSession(); err != nil {
		t.Fatal(err)
	}
	f.server.mu.Lock()
	delete(f.server.agents, f.id)
	f.server.mu.Unlock()
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(recordPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(savedPath, recordPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	f.server = newAgentCreateTestServerAt(t, f.home)
	before, _ := os.ReadFile(log)
	if _, err := f.server.ensureAgentLoaded(f.id); err == nil || !strings.Contains(err.Error(), "uncertain") {
		t.Fatalf("ambiguous restoration did not fail closed: %v", err)
	}
	if ok, _ := f.send(t, "must-not-reinject", "do not duplicate context", nil, ""); ok {
		t.Fatal("uncertain handoff accepted another dispatch")
	}
	after, _ := os.ReadFile(log)
	if string(after) != string(before) {
		t.Fatal("uncertain restore launched or transmitted to native peer")
	}
}

func TestProviderSwitchAttemptWriteFailureSendsNothingAndRetries(t *testing.T) {
	f, log, gate := newNativeSwitchFixture(t)
	if err := os.WriteFile(gate, []byte("reject"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.send(t, "switch", "first rejected attempt", map[string]any{"provider": "native"}, ""); ok {
		t.Fatal("native rejection accepted")
	}
	mp, err := f.server.ensureAgentLoaded(f.id)
	if err != nil {
		t.Fatal(err)
	}
	rec := mp.recordSnapshot()
	if rec.ProviderHistory.ContextAttemptID != "" {
		t.Fatal("definitive rejection left an uncertain attempt")
	}
	path := filepath.Join(f.home, "agents", store.ProjectDirNameFromCwd(rec.Cwd), f.id+".json")
	backup := path + ".saved"
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := os.Stat(backup); err == nil {
			_ = os.Remove(path)
			_ = os.Rename(backup, path)
		}
	})
	before, _ := os.ReadFile(log)
	if ok, err := f.send(t, "retry", "retry after store repair", nil, ""); ok || !strings.Contains(err, "save message timestamp:") {
		t.Fatalf("timestamp failure=%v %s", ok, err)
	}
	// The RPC now persists its timestamp first. Exercise the journal boundary
	// independently so the earlier failure cannot mask a lost attempt check.
	if err := f.server.promptSession(t.Context(), mp, "must not dispatch", nil, ""); err == nil || !strings.Contains(err.Error(), "save handoff attempt before dispatch") {
		t.Fatalf("journal failure=%v", err)
	}
	after, _ := os.ReadFile(log)
	if string(after) != string(before) {
		t.Fatal("journal failure transmitted a native request")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.send(t, "retry", "retry after store repair", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	after, _ = os.ReadFile(log)
	if strings.Count(string(after), "BySpace private chat history:") != 2 {
		t.Fatal("store repair did not retry exactly one handoff")
	}
}
