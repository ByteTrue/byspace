package server

import (
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

type switchLockProbe struct {
	providers.ManagedSession
	server *Server
	locked atomic.Bool
}

func (s *switchLockProbe) probe() {
	if s.server.mu.TryLock() {
		s.server.mu.Unlock()
	} else {
		s.locked.Store(true)
	}
}
func (s *switchLockProbe) Status() string { s.probe(); return s.ManagedSession.Status() }
func (s *switchLockProbe) PendingPermissions() []map[string]any {
	s.probe()
	return s.ManagedSession.PendingPermissions()
}

func TestProviderSwitchDoesNotHoldServerLockDuringSessionProbes(t *testing.T) {
	f := newSwitchPeerFixture(t)
	old, err := f.server.ensureAgentLoaded(f.id)
	if err != nil {
		t.Fatal(err)
	}
	probe := &switchLockProbe{ManagedSession: old.session, server: f.server}
	old.session = probe
	next, release, err := f.server.switchProviderForTurn(t.Context(), f.id, providerSwitchSelection{launchSelection: launchSelection{Provider: new("target")}}, false, "")
	if release != nil {
		defer release()
	}
	if next != nil {
		defer f.server.releasePromptAdmission(next)
	}
	if err != nil {
		t.Fatal(err)
	}
	if probe.locked.Load() {
		t.Fatal("session Status/PendingPermissions called with Server.mu held")
	}
}

type switchDestructiveClose struct{ providers.ManagedSession }

func (s switchDestructiveClose) Close() error {
	return errors.Join(s.ManagedSession.Close(), errors.New("controlled error after native teardown"))
}

func TestProviderSwitchCloseFailureLeavesResumableSourceWithoutDeadOwner(t *testing.T) {
	f, log, _ := newNativeSwitchFixture(t)
	if ok, err := f.send(t, "source", "original source", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	old, err := f.server.ensureAgentLoaded(f.id)
	if err != nil {
		t.Fatal(err)
	}
	before := old.recordSnapshot()
	old.session = switchDestructiveClose{old.session}
	if ok, err := f.send(t, "switch", "do not dispatch", map[string]any{"provider": "native"}, ""); ok || !strings.Contains(err, "controlled error after native teardown") {
		t.Fatalf("switch=%v %s", ok, err)
	}
	f.server.mu.Lock()
	current := f.server.agents[f.id]
	f.server.mu.Unlock()
	if current == old || !old.closing.Load() {
		t.Fatal("failed close revived a destroyed runtime as the healthy owner")
	}
	saved, err := f.server.store.GetAgent(f.id)
	if err != nil || saved.Provider != before.Provider || saved.Persistence.SessionID != before.Persistence.SessionID || saved.LastStatus != "closed" || saved.ProviderHistory != nil {
		t.Fatalf("source is not durably resumable: %+v err=%v", saved, err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "turn/start") {
		t.Fatal("failed close dispatched target prompt")
	}
	if ok, err := f.send(t, "resume", "resume source after close failure", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	resumed, err := f.server.ensureAgentLoaded(f.id)
	if err != nil || resumed == old || resumed.recordSnapshot().Provider != "source" {
		t.Fatal("source did not resume in a fresh runtime", err)
	}
}
