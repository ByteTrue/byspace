package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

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
	if err := f.server.promptSession(t.Context(), mp, "must not dispatch", nil); err == nil || !strings.Contains(err.Error(), "save handoff attempt before dispatch") {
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
