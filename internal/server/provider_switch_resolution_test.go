package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func uncertainHandoffFixture(t *testing.T) (switchPeerFixture, store.AgentRecord) {
	t.Helper()
	f, _, gate := newNativeSwitchFixture(t)
	if ok, err := f.send(t, "source", "source history", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	if err := os.WriteFile(gate, []byte("reject"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.send(t, "switch", "uncertain request", map[string]any{"provider": "native"}, "")
	mp, err := f.server.ensureAgentLoaded(f.id)
	if err != nil {
		t.Fatal(err)
	}
	rec := mp.recordSnapshot()
	if err := mp.closeSession(); err != nil {
		t.Fatal(err)
	}
	f.server.mu.Lock()
	delete(f.server.agents, f.id)
	f.server.mu.Unlock()
	rec.ProviderHistory.ContextPending = true
	rec.ProviderHistory.ContextAttemptID = "uncertain-attempt"
	rec.LastStatus = "closed"
	if err := f.server.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	loaded, err := f.server.store.GetAgent(f.id)
	if err != nil || loaded == nil {
		t.Fatal("reload uncertain fixture", err)
	}
	return f, *loaded
}

// loadedUncertainHandoffFixture leaves the target runtime alive with an
// unresolved attempt and its pending admission event, the state produced when
// the process survives a failed outcome write or receives a late event.
func loadedUncertainHandoffFixture(t *testing.T) (switchPeerFixture, *managedPi, *chiefTurnConfirmation, store.AgentRecord) {
	t.Helper()
	f, _, gate := newNativeSwitchFixture(t)
	if ok, err := f.send(t, "source", "source history", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	if err := os.WriteFile(gate, []byte("reject"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.send(t, "switch", "uncertain request", map[string]any{"provider": "native"}, "")
	mp, err := f.server.ensureAgentLoaded(f.id)
	if err != nil {
		t.Fatal(err)
	}
	rec := mp.mutateRecord(func(rec *store.AgentRecord) {
		rec.ProviderHistory.ContextPending = true
		rec.ProviderHistory.ContextAttemptID = "uncertain-attempt"
	})
	if err := f.server.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	pending := &chiefTurnConfirmation{token: "uncertain-attempt"}
	f.server.mu.Lock()
	mp.handoffPending = pending
	f.server.mu.Unlock()
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	loaded, err := f.server.store.GetAgent(f.id)
	if err != nil || loaded == nil {
		t.Fatal("reload uncertain fixture", err)
	}
	return f, mp, pending, *loaded
}

func handoffResolutionMessage(rec store.AgentRecord) map[string]any {
	return map[string]any{"type": "agent.handoff.resolve.request", "requestId": "resolve", "agentId": rec.ID,
		"expectedProvider": rec.Provider, "expectedSessionId": handoffPersistenceID(rec),
		"expectedAttemptId": rec.ProviderHistory.ContextAttemptID, "resolution": handoffResolutionContinueWithoutResendingContext}
}

func resolveHandoffMessage(t *testing.T, srv *Server, sink *recordingSink, msg map[string]any) (bool, string) {
	t.Helper()
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	srv.handleSessionMessage(t.Context(), sink, raw)
	response := lastSessionPayload[struct {
		Accepted bool   `json:"accepted"`
		Error    string `json:"error"`
	}](t, sink, "agent.handoff.resolve.response")
	return response.Accepted, response.Error
}

func assertStillUncertain(t *testing.T, srv *Server, id, attempt string) {
	t.Helper()
	rec, err := srv.store.GetAgent(id)
	if err != nil {
		t.Fatal(err)
	}
	if rec == nil || rec.ProviderHistory == nil || !rec.ProviderHistory.ContextPending || rec.ProviderHistory.ContextAttemptID != attempt {
		t.Fatalf("handoff is no longer uncertain: %+v", rec)
	}
}

func TestHandoffResolutionExplicitlyContinuesWithoutResendingContext(t *testing.T) {
	f, before := uncertainHandoffFixture(t)

	// Listing and reading expose the actionable identity without resolving it.
	for _, tc := range []struct {
		name string
		req  map[string]any
		resp string
	}{
		{"detail read", map[string]any{"type": "fetch_agent_request", "agentId": f.id, "requestId": "read"}, "fetch_agent_response"},
		{"list", map[string]any{"type": "fetch_agents_request", "requestId": "list"}, "fetch_agents_response"},
		{"timeline read", map[string]any{"type": "fetch_agent_timeline_request", "agentId": f.id, "requestId": "timeline"}, "fetch_agent_timeline_response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			f.server.handleSessionMessage(t.Context(), sink, request(t, tc.req))
			if sink.count() == 0 {
				t.Fatalf("%s sent no response", tc.name)
			}
			assertStillUncertain(t, f.server, f.id, "uncertain-attempt")
		})
	}

	sink := &recordingSink{}
	f.server.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "fetch_agent_request", "agentId": f.id, "requestId": "read"}))
	read := lastSessionPayload[struct {
		Agent map[string]any `json:"agent"`
	}](t, sink, "fetch_agent_response")
	recovery, ok := read.Agent["handoffRecovery"].(map[string]any)
	if !ok || recovery["attemptId"] != "uncertain-attempt" || recovery["provider"] != before.Provider || recovery["sessionId"] != handoffPersistenceID(before) {
		t.Fatalf("read did not expose actionable uncertainty: %v", read.Agent)
	}
	assertStillUncertain(t, f.server, f.id, "uncertain-attempt")

	sink = &recordingSink{}
	if accepted, err := resolveHandoffMessage(t, f.server, sink, handoffResolutionMessage(before)); !accepted {
		t.Fatalf("explicit resolution rejected: %s", err)
	}
	after, err := f.server.store.GetAgent(f.id)
	if err != nil || after == nil {
		t.Fatal(err)
	}
	if after.ProviderHistory.ContextPending || after.ProviderHistory.ContextAttemptID != "" {
		t.Fatal("resolution was not durable")
	}
	if !reflect.DeepEqual(before.Persistence, after.Persistence) || !reflect.DeepEqual(before.ProviderHistory.Prefix, after.ProviderHistory.Prefix) ||
		!reflect.DeepEqual(before.ProviderHistory.Previous, after.ProviderHistory.Previous) || !reflect.DeepEqual(before.ProviderHistory.Snapshot, after.ProviderHistory.Snapshot) ||
		before.ProviderHistory.Context != after.ProviderHistory.Context {
		t.Fatal("resolution changed native identity or visible history")
	}
	readAfter, err := f.server.historyForRead(f.id)
	if err != nil || !reflect.DeepEqual(visibleTimelineEntries(readAfter.rows), visibleTimelineEntries(before.ProviderHistory.Snapshot)) {
		t.Fatal("resolution changed the visible history", err)
	}

	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	f.server = newAgentCreateTestServerAt(t, f.home)
	reloaded, err := f.server.store.GetAgent(f.id)
	if err != nil || reloaded == nil || reloaded.ProviderHistory.ContextPending || reloaded.ProviderHistory.ContextAttemptID != "" {
		t.Fatal("resolution did not survive reload", err)
	}
	if ok, err := f.send(t, "next", "new request after explicit recovery", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	log, err := os.ReadFile(filepath.Join(f.home, "native.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(log), "BySpace private chat history:") != 1 {
		t.Fatal("explicit recovery resent private context")
	}
	rec, err := f.server.store.GetAgent(f.id)
	if err != nil || rec.Provider != "native" || len(rec.ProviderHistory.Previous) != 1 ||
		!reflect.DeepEqual(rec.Persistence, before.Persistence) {
		t.Fatal("explicit recovery changed ownership or native persistence", err)
	}
}

func TestHandoffResolutionRejectsStaleAndIncompleteConfirmations(t *testing.T) {
	f, before := uncertainHandoffFixture(t)
	base := handoffResolutionMessage(before)
	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"missing confirmation", func(m map[string]any) { m["resolution"] = "" }},
		{"guessed resend", func(m map[string]any) { m["resolution"] = "resend_context" }},
		{"missing attempt", func(m map[string]any) { m["expectedAttemptId"] = "" }},
		{"wrong attempt", func(m map[string]any) { m["expectedAttemptId"] = "other-attempt" }},
		{"wrong provider", func(m map[string]any) { m["expectedProvider"] = "source" }},
		{"wrong session", func(m map[string]any) { m["expectedSessionId"] = "another-session" }},
		{"missing agent", func(m map[string]any) { m["agentId"] = "" }},
		{"wrong agent", func(m map[string]any) { m["agentId"] = "absent-agent" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := make(map[string]any, len(base))
			for k, v := range base {
				msg[k] = v
			}
			tc.mutate(msg)
			sink := &recordingSink{}
			if accepted, _ := resolveHandoffMessage(t, f.server, sink, msg); accepted {
				t.Fatal("stale or incomplete resolution was accepted")
			}
			assertStillUncertain(t, f.server, f.id, "uncertain-attempt")
		})
	}

	sink := &recordingSink{}
	if accepted, err := resolveHandoffMessage(t, f.server, sink, base); !accepted {
		t.Fatalf("current resolution rejected: %s", err)
	}
	// Replaying the same acknowledgement is now stale, never a second transition.
	sink = &recordingSink{}
	if accepted, _ := resolveHandoffMessage(t, f.server, sink, base); accepted {
		t.Fatal("already resolved handoff was accepted again")
	}
}

func TestHandoffResolutionRequiresOperatorAndWorkspaceWrite(t *testing.T) {
	f, before := uncertainHandoffFixture(t)

	restricted := &recordingSink{}
	f.server.SetSinkPermissions(restricted, []string{"workspace.read"})
	f.server.handleSessionMessage(t.Context(), restricted, request(t, handoffResolutionMessage(before)))
	status := lastSessionPayload[struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}](t, restricted, "status")
	if status.Status != "error" || !strings.Contains(status.Error, "Permission denied") {
		t.Fatalf("restricted principal was not denied: %+v", status)
	}
	assertStillUncertain(t, f.server, f.id, "uncertain-attempt")

	agentSink := &recordingSink{}
	f.server.bindSinkAgentIdentity(agentSink, "worker-agent")
	if accepted, err := resolveHandoffMessage(t, f.server, agentSink, handoffResolutionMessage(before)); accepted || !strings.Contains(err, "operator") {
		t.Fatalf("agent credential resolved operator handoff: accepted=%v error=%s", accepted, err)
	}
	assertStillUncertain(t, f.server, f.id, "uncertain-attempt")
}

func TestHandoffResolutionGuardsBusyReplacementAndLateEvents(t *testing.T) {
	f, mp, latePending, before := loadedUncertainHandoffFixture(t)

	// A runtime with admitted work cannot be acknowledged underneath its active event.
	f.server.mu.Lock()
	mp.admittedPrompts = 1
	f.server.mu.Unlock()
	sink := &recordingSink{}
	if accepted, _ := resolveHandoffMessage(t, f.server, sink, handoffResolutionMessage(before)); accepted {
		t.Fatal("busy runtime accepted handoff resolution")
	}
	f.server.mu.Lock()
	mp.admittedPrompts = 0
	f.server.mu.Unlock()
	assertStillUncertain(t, f.server, f.id, "uncertain-attempt")

	if accepted, err := resolveHandoffMessage(t, f.server, sink, handoffResolutionMessage(before)); !accepted {
		t.Fatalf("idle loaded runtime rejected explicit resolution: %s", err)
	}
	after, err := f.server.store.GetAgent(f.id)
	if err != nil || after.ProviderHistory.ContextPending || after.ProviderHistory.ContextAttemptID != "" {
		t.Fatal("loaded runtime resolution was not durable", err)
	}
	f.server.mu.Lock()
	if mp.handoffPending != nil || mp.recordSnapshot().ProviderHistory.ContextPending || mp.recordSnapshot().ProviderHistory.ContextAttemptID != "" {
		f.server.mu.Unlock()
		t.Fatal("loaded runtime kept unresolved handoff state")
	}
	f.server.mu.Unlock()

	// Late native events for the acknowledged attempt cannot clear or re-arm it.
	lateAdmission := map[string]any{"type": "byspace_turn_started", "turnId": "late-turn"}
	lateRejection := map[string]any{"type": "byspace_turn_failed", "turnId": "late-turn", "admissionRejected": true}
	f.server.observeHandoffAdmission(mp, mp.session, "byspace_turn_started", lateAdmission)
	f.server.observeHandoffAdmission(mp, mp.session, "byspace_turn_failed", lateRejection)
	f.server.mu.Lock()
	f.server.finishHandoffAttemptLocked(mp, latePending, false)
	f.server.finishHandoffAttemptLocked(mp, latePending, true)
	f.server.mu.Unlock()
	afterLate, err := f.server.store.GetAgent(f.id)
	if err != nil || afterLate.ProviderHistory.ContextPending || afterLate.ProviderHistory.ContextAttemptID != "" {
		t.Fatal("late event resurrected the resolved handoff", err)
	}
	f.server.mu.Lock()
	if mp.handoffPending != nil || mp.recordSnapshot().ProviderHistory.ContextPending || mp.recordSnapshot().ProviderHistory.ContextAttemptID != "" {
		f.server.mu.Unlock()
		t.Fatal("late event re-armed the loaded runtime handoff")
	}
	f.server.mu.Unlock()

	// Reload still does not re-inject the private context on the next turn.
	if err := mp.closeSession(); err != nil {
		t.Fatal(err)
	}
	f.server.mu.Lock()
	delete(f.server.agents, f.id)
	f.server.mu.Unlock()
	if ok, err := f.send(t, "next", "new request after late events", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	log, err := os.ReadFile(filepath.Join(f.home, "native.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(log), "BySpace private chat history:") != 1 {
		t.Fatal("late event caused private context reinjection")
	}
}

func TestHandoffResolutionStorageFailureRetainsUncertain(t *testing.T) {
	f, mp, _, before := loadedUncertainHandoffFixture(t)
	recordPath := filepath.Join(f.home, "agents", store.ProjectDirNameFromCwd(before.Cwd), f.id+".json")
	// Keep the record readable from the agent root while making its canonical
	// project directory path a regular file, so Store.UpdateAgent's atomic
	// write fails instead of silently reporting "not found".
	relocated := filepath.Join(f.home, "agents", f.id+".json")
	if err := os.Rename(recordPath, relocated); err != nil {
		t.Fatal(err)
	}
	projectDir := filepath.Dir(recordPath)
	if err := os.Remove(projectDir); err != nil {
		t.Fatal(err)
	}
	blocker := projectDir
	if err := os.WriteFile(blocker, []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Remove(blocker)
		if _, err := os.Stat(relocated); err == nil {
			_ = os.MkdirAll(projectDir, 0o700)
			_ = os.Rename(relocated, recordPath)
		}
	})

	sink := &recordingSink{}
	if accepted, err := resolveHandoffMessage(t, f.server, sink, handoffResolutionMessage(before)); accepted || err == "" {
		t.Fatalf("storage failure accepted resolution: %v %s", accepted, err)
	}
	stored, err := f.server.store.GetAgent(f.id)
	if err != nil || stored == nil || stored.ProviderHistory == nil || !stored.ProviderHistory.ContextPending || stored.ProviderHistory.ContextAttemptID != "uncertain-attempt" {
		t.Fatalf("storage failure changed durable uncertainty: %+v %v", stored, err)
	}
	f.server.mu.Lock()
	mpRecord := mp.recordSnapshot()
	mpPending := mp.handoffPending
	f.server.mu.Unlock()
	if mpRecord.ProviderHistory == nil || !mpRecord.ProviderHistory.ContextPending || mpRecord.ProviderHistory.ContextAttemptID != "uncertain-attempt" {
		t.Fatal("storage failure changed runtime uncertainty")
	}
	if mpPending == nil || mpPending.token != "uncertain-attempt" {
		t.Fatal("storage failure dropped the pending attempt guard")
	}
	if accepted, _ := resolveHandoffMessage(t, f.server, sink, handoffResolutionMessage(before)); accepted {
		t.Fatal("storage still failing but resolution reported success")
	}

	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(relocated, recordPath); err != nil {
		t.Fatal(err)
	}
	if accepted, err := resolveHandoffMessage(t, f.server, sink, handoffResolutionMessage(before)); !accepted {
		t.Fatalf("resolution did not succeed after storage repair: %s", err)
	}
	assertResolved := func() {
		t.Helper()
		rec, err := f.server.store.GetAgent(f.id)
		if err != nil || rec.ProviderHistory.ContextPending || rec.ProviderHistory.ContextAttemptID != "" {
			t.Fatal("repaired storage did not persist resolution", err)
		}
	}
	assertResolved()
}
