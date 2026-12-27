package server

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

type switchCloseWithUpdate struct {
	switchDestructiveClose
	update func() error
}

func (s switchCloseWithUpdate) Close() error {
	return errors.Join(s.update(), s.switchDestructiveClose.Close())
}

type switchCapabilitySession struct {
	*providers.MockSession
	caps  sdk.AgentCapabilities
	modes []providers.ModeDefinition
}

func (s *switchCapabilitySession) Capabilities() sdk.AgentCapabilities {
	return s.caps
}

func (s *switchCapabilitySession) AvailableModes() []providers.ModeDefinition {
	return s.modes
}

func capabilitySnapshotJSON(t *testing.T, snapshot *sdk.CapabilitySnapshot) string {
	t.Helper()
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func sourceCapabilityFixture(t *testing.T) (switchPeerFixture, *managedAgent, storeRecordCapability) {
	t.Helper()
	f := newSwitchPeerFixture(t)
	if ok, err := f.send(t, "source", "source capability history", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	old, err := f.server.ensureAgentLoaded(f.id)
	if err != nil {
		t.Fatal(err)
	}
	before, err := f.server.store.GetAgent(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if before.CapabilitySnapshot == nil || !before.CapabilitySnapshot.Capabilities.CanSelectModel || len(before.CapabilitySnapshot.Modes) == 0 {
		t.Fatalf("source fixture lacks an observed contract: %#v", before.CapabilitySnapshot)
	}
	snapshot := *before.CapabilitySnapshot
	snapshot.Modes = append([]sdk.ModeDefinition(nil), before.CapabilitySnapshot.Modes...)
	return f, old, storeRecordCapability{snapshot: &snapshot, json: capabilitySnapshotJSON(t, before.CapabilitySnapshot)}
}

type storeRecordCapability struct {
	snapshot *sdk.CapabilitySnapshot
	json     string
}

func controlledTargetLaunch(f switchPeerFixture, target *switchCapabilitySession, launchErr error, started, release chan struct{}) {
	original := f.server.startProviderSession
	f.server.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		if cfg.Provider != "target" {
			return original(cfg)
		}
		if started != nil {
			close(started)
		}
		if release != nil {
			<-release
		}
		if launchErr != nil {
			return nil, launchErr
		}
		target.MockSession = providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd})
		return target, nil
	}
}

func assertSourceObservationIntact(t *testing.T, f switchPeerFixture, old *managedAgent, before storeRecordCapability) {
	t.Helper()
	stored, err := f.server.store.GetAgent(f.id)
	if err != nil || stored == nil {
		t.Fatal("source record unavailable", err)
	}
	if got := capabilitySnapshotJSON(t, stored.CapabilitySnapshot); got != before.json {
		t.Fatalf("durable source observation changed:\n got %s\nwant %s", got, before.json)
	}
	live := f.server.buildAgentSnapshotPayload(old.recordSnapshot())
	caps := live["capabilities"].(map[string]any)
	if caps["canSelectModel"] != true || caps["canSelectThinking"] != true {
		t.Fatalf("live source lost controls: %#v", caps)
	}
	modes := live["availableModes"].([]providers.ModeDefinition)
	if !reflect.DeepEqual(modes, before.snapshot.Modes) {
		t.Fatalf("live source modes changed: %#v want %#v", modes, before.snapshot.Modes)
	}
}

func TestProviderSwitchCapabilityObservationsAreTargetOnlyAndAtomic(t *testing.T) {
	targetCaps := sdk.AgentCapabilities{SupportsStreaming: true}
	targetModes := []providers.ModeDefinition{{ID: "target-only", Label: "Target"}}

	t.Run("held target keeps source observation until commit", func(t *testing.T) {
		f, old, before := sourceCapabilityFixture(t)
		started, release := make(chan struct{}), make(chan struct{})
		target := &switchCapabilitySession{caps: targetCaps, modes: append([]providers.ModeDefinition(nil), targetModes...)}
		controlledTargetLaunch(f, target, nil, started, release)
		done := make(chan struct {
			mp      *managedAgent
			release func()
			err     error
		}, 1)
		go func() {
			mp, unlock, err := f.server.switchProviderForTurn(context.Background(), f.id, providerSwitchSelection{launchSelection: launchSelection{Provider: new("target")}}, false, "")
			done <- struct {
				mp      *managedAgent
				release func()
				err     error
			}{mp, unlock, err}
		}()
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("target preparation did not start")
		}
		assertSourceObservationIntact(t, f, old, before)
		f.server.mu.Lock()
		sourceOwner := f.server.agents[f.id] == old
		f.server.mu.Unlock()
		if !sourceOwner {
			t.Fatal("held preparation replaced the source owner")
		}
		// A background title update can commit while the new process is starting.
		_, _, updateErr := f.server.store.UpdateAgent(f.id, func(rec *store.AgentRecord) bool {
			rec.Title = new("Latest title")
			rec.ManualTitleSet = true
			return true
		})
		close(release)
		if updateErr != nil {
			t.Fatal(updateErr)
		}
		result := <-done
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.release != nil {
			defer result.release()
		}
		if result.mp != nil {
			defer f.server.releasePromptAdmission(result.mp)
		}
		stored, err := f.server.store.GetAgent(f.id)
		if err != nil || stored == nil || result.mp == nil {
			t.Fatalf("missing target after switch: %v", err)
		}
		if derefOr(stored.Title, "") != "Latest title" || derefOr(result.mp.recordSnapshot().Title, "") != "Latest title" {
			t.Fatal("switch lost the committed title")
		}
		if stored.Provider != "target" || stored.CapabilitySnapshot == nil {
			t.Fatalf("target record = %+v", stored)
		}
		if stored.CapabilitySnapshot.Capabilities != targetCaps {
			t.Fatalf("target capabilities = %#v, want %#v", stored.CapabilitySnapshot.Capabilities, targetCaps)
		}
		if len(stored.CapabilitySnapshot.Modes) != 1 || stored.CapabilitySnapshot.Modes[0].ID != "target-only" {
			t.Fatalf("source modes survived into target durable record: %#v", stored.CapabilitySnapshot.Modes)
		}
		first := f.server.buildAgentSnapshotPayload(result.mp.recordSnapshot())
		firstCaps := first["capabilities"].(map[string]any)
		if firstCaps["canSelectModel"] != false || firstCaps["canSelectThinking"] != false {
			t.Fatalf("first target snapshot inherited source controls: %#v", firstCaps)
		}
		firstModes := first["availableModes"].([]providers.ModeDefinition)
		if len(firstModes) != 1 || firstModes[0].ID != "target-only" {
			t.Fatalf("first target snapshot inherited source modes: %#v", firstModes)
		}
		// Mutating the live target inventory must not rewrite the durable observation.
		target.modes[0].ID = "mutated-live"
		afterMutation, err := f.server.store.GetAgent(f.id)
		if err != nil || afterMutation.CapabilitySnapshot.Modes[0].ID != "target-only" {
			t.Fatalf("stored observation shared live mode storage: %+v err=%v", afterMutation.CapabilitySnapshot, err)
		}
	})

	t.Run("target launch failure keeps source observation", func(t *testing.T) {
		f, old, before := sourceCapabilityFixture(t)
		target := &switchCapabilitySession{caps: targetCaps, modes: targetModes}
		controlledTargetLaunch(f, target, errors.New("controlled target launch failure"), nil, nil)
		_, _, err := f.server.switchProviderForTurn(context.Background(), f.id, providerSwitchSelection{launchSelection: launchSelection{Provider: new("target")}}, false, "")
		if err == nil {
			t.Fatal("launch failure accepted")
		}
		assertSourceObservationIntact(t, f, old, before)
		if old.closing.Load() {
			t.Fatal("launch failure retired the source")
		}
	})

	t.Run("target commit failure keeps source observation", func(t *testing.T) {
		f, old, before := sourceCapabilityFixture(t)
		// A non-serializable source timeline detail rejects only the target snapshot write.
		old.session.AppendTimelineItem(sdk.TimelineItem{Type: "custom_message", Details: make(chan struct{})})
		target := &switchCapabilitySession{caps: targetCaps, modes: targetModes}
		controlledTargetLaunch(f, target, nil, nil, nil)
		_, _, err := f.server.switchProviderForTurn(context.Background(), f.id, providerSwitchSelection{launchSelection: launchSelection{Provider: new("target")}}, false, "")
		if err == nil {
			t.Fatal("commit failure accepted")
		}
		assertSourceObservationIntact(t, f, old, before)
		if old.closing.Load() {
			t.Fatal("commit failure retired the source")
		}
	})

	t.Run("destructive close rollback keeps source observation", func(t *testing.T) {
		f, old, before := sourceCapabilityFixture(t)
		old.session = switchCloseWithUpdate{switchDestructiveClose{old.session}, func() error {
			_, _, err := f.server.store.UpdateAgent(f.id, func(rec *store.AgentRecord) bool {
				rec.Title = new("Updated during close")
				return true
			})
			return err
		}}
		target := &switchCapabilitySession{caps: targetCaps, modes: targetModes}
		controlledTargetLaunch(f, target, nil, nil, nil)
		_, _, err := f.server.switchProviderForTurn(context.Background(), f.id, providerSwitchSelection{launchSelection: launchSelection{Provider: new("target")}}, false, "")
		if err == nil {
			t.Fatal("destructive close failure accepted")
		}
		saved, err := f.server.store.GetAgent(f.id)
		if err != nil || saved == nil {
			t.Fatal(err)
		}
		if derefOr(saved.Title, "") != "Updated during close" {
			t.Fatal("rollback lost an update committed while closing the old session")
		}
		if saved.Provider != "source" || saved.LastStatus != "closed" {
			t.Fatalf("rollback record = %+v", saved)
		}
		if got := capabilitySnapshotJSON(t, saved.CapabilitySnapshot); got != before.json {
			t.Fatalf("rollback saved target observation:\n got %s\nwant %s", got, before.json)
		}
		if !old.closing.Load() {
			t.Fatal("destroyed source was revived")
		}
	})
}
