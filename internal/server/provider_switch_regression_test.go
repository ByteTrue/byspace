package server

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestProviderSwitchNativeRejectionRetainsContextAcrossReload(t *testing.T) {
	f, log, gate := newNativeSwitchFixture(t)
	if ok, err := f.send(t, "source", "private retry context", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	if err := os.WriteFile(gate, []byte("reject"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.send(t, "switch", "continue", map[string]any{"provider": "native"}, ""); ok {
		t.Fatal("accepted rejected native prompt")
	}
	rec, err := f.server.store.GetAgent(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Provider != "native" || !rec.ProviderHistory.ContextPending {
		t.Fatal("rejected native admission consumed handoff or rolled back committed provider")
	}
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	f.server = newAgentCreateTestServerAt(t, f.home)
	if _, err := f.server.ensureAgentLoaded(f.id); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "BySpace private chat history:") != 1 {
		t.Fatal("resume transmitted context before explicit retry")
	}
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.send(t, "switch", "continue", map[string]any{"provider": "native"}, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	if ok, err := f.send(t, "queued-next", "following queued turn", map[string]any{"provider": "native"}, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	data, err = os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "BySpace private chat history:") != 2 {
		t.Fatal("context did not retry exactly once or leaked into following turn")
	}
	rec, err = f.server.store.GetAgent(f.id)
	if err != nil || rec.ProviderHistory.ContextPending {
		t.Fatal("accepted native retry did not consume handoff", err)
	}
}

func TestProviderSwitchFailedCommitKeepsSourceAndDoesNotTransmit(t *testing.T) {
	f, log, _ := newNativeSwitchFixture(t)
	if ok, err := f.send(t, "source", "private commit context", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	old, err := f.server.ensureAgentLoaded(f.id)
	if err != nil {
		t.Fatal(err)
	}
	// A non-serializable native detail deterministically rejects only the target
	// snapshot write. The source record has no provider history to serialize.
	old.session.AppendTimelineItem(sdk.TimelineItem{Type: "custom_message", Details: make(chan struct{})})
	if ok, err := f.send(t, "switch", "continue", map[string]any{"provider": "native"}, ""); ok || !strings.Contains(err, "save provider switch") {
		t.Fatalf("commit=%v %s", ok, err)
	}
	current, err := f.server.ensureAgentLoaded(f.id)
	if err != nil || current != old || old.closing.Load() {
		t.Fatal("failed commit retired source", err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "turn/start") || strings.Contains(string(data), "private commit context") {
		t.Fatal("failed commit transmitted handoff")
	}
	if ok, err := f.send(t, "source-still-works", "still on source", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
}

type switchEventSession struct {
	providers.ManagedSession
	deliver func(map[string]any)
}

func (s *switchEventSession) OnEvent(fn func(map[string]any)) func() {
	s.deliver = fn
	return s.ManagedSession.OnEvent(fn)
}

func TestProviderSwitchRetiredCallbackCannotCrossOwnershipCheck(t *testing.T) {
	f := newSwitchPeerFixture(t)
	old, err := f.server.ensureAgentLoaded(f.id)
	if err != nil {
		t.Fatal(err)
	}
	wire := &switchEventSession{ManagedSession: old.session}
	old, err = f.server.registerAgentSession(old.recordSnapshot(), wire)
	if err != nil {
		t.Fatal(err)
	}
	old.turns.mu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		wire.deliver(map[string]any{"type": "turn_start", "turnId": "delayed-retired"})
	}()
	waitForCondition(t, 5*time.Second, func() bool {
		f.server.mu.Lock()
		defer f.server.mu.Unlock()
		return old.settlingTurns > 0
	}, "callback passed ownership check")
	// The callback is already past its initial ownership check and blocked in
	// turn handling. The existing settlement reservation must block retirement.
	_, release, switchErr := f.server.switchProviderForTurn(t.Context(), f.id, providerSwitchSelection{launchSelection: launchSelection{Provider: new("target")}}, false, "")
	if release != nil {
		release()
	}
	old.turns.mu.Unlock()
	<-done
	if switchErr == nil {
		t.Fatal("retired runtime underneath admitted callback")
	}
	if ok, err := f.send(t, "switch", "continue", map[string]any{"provider": "target"}, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	before, err := f.server.store.GetAgent(f.id)
	if err != nil {
		t.Fatal(err)
	}
	wire.deliver(map[string]any{"type": "byspace_turn_completed", "turnId": "delayed-retired"})
	f.server.publishAgentUsage(t.Context(), old, &sdk.AgentUsage{})
	after, err := f.server.store.GetAgent(f.id)
	if err != nil || after.Provider != before.Provider || after.UpdatedAt != before.UpdatedAt {
		t.Fatal("retired callback overwrote target", err)
	}
}
