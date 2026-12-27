package server

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// waitForFinishGateSession parks WaitForFinish until the test releases it, so a wait_for_finish
// request and a turn_completed event can be made to touch the same agent record without depending
// on provider timing.
type waitForFinishGateSession struct {
	providers.ManagedSession
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *waitForFinishGateSession) WaitForFinish(ctx context.Context) error {
	s.once.Do(func() { close(s.entered) })
	select {
	case <-s.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TestWaitForFinishRecordRaceWithTurnCompleted is a regression test for the data race between a
// wait_for_finish request and the turn_completed event it is waiting for: both touch the loaded
// agent's record, and only the race detector can see the unsynchronized access. Run it with
// `go test -race`; without -race it only checks the response.
func TestWaitForFinishRecordRaceWithTurnCompleted(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	cwd := t.TempDir()
	session := &waitForFinishGateSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd}),
		entered:        make(chan struct{}),
		release:        make(chan struct{}),
	}
	rec := store.AgentRecord{
		ID:         "agent-wait-record-race",
		Provider:   "mock",
		Cwd:        cwd,
		CreatedAt:  "2026-01-01T00:00:00Z",
		UpdatedAt:  "2026-01-01T00:00:00Z",
		LastStatus: "running",
		Config:     &store.AgentConfig{},
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp := &managedAgent{record: rec, session: session}
	sink := &recordingSink{}
	srv.mu.Lock()
	srv.agents[rec.ID] = mp
	srv.connections[sink] = true
	srv.timelineViews[sink] = map[string]bool{rec.ID: true}
	srv.mu.Unlock()

	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		raw, err := json.Marshal(map[string]any{"requestId": "req-wait-record-race", "agentId": rec.ID})
		if err != nil {
			t.Error(err)
			return
		}
		srv.handleWaitForFinish(context.Background(), sink, raw)
	}()
	<-session.entered

	// The turn completes on its own goroutine, exactly as the provider event loop would run it. The
	// gate is released without waiting for that goroutine: observing its completion here would order
	// its record writes before the wait's and hide the race.
	completedDone := make(chan struct{})
	go func() {
		defer close(completedDone)
		srv.handleTurnCompleted(mp, rec, turnEnd{id: "turn-wait-record-race", at: "2026-01-01T00:00:01Z"})
	}()
	close(session.release)
	<-waitDone
	<-completedDone

	var response map[string]any
	for _, message := range decodeRecordedMessages(t, sink) {
		inner, _ := message["message"].(map[string]any)
		if inner["type"] != "agent.wait_for_finish.response" {
			continue
		}
		payload, _ := inner["payload"].(map[string]any)
		response = payload
	}
	if response == nil {
		t.Fatal("no agent.wait_for_finish.response was sent")
	}
	if response["status"] != "idle" {
		t.Fatalf("wait status = %v, want idle", response["status"])
	}
	final, _ := response["final"].(map[string]any)
	if final == nil || final["id"] != rec.ID {
		t.Fatalf("final snapshot = %v, want agent %q", response["final"], rec.ID)
	}
}
