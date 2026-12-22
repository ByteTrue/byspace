package server

import (
	"context"
	"errors"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

type queuedThinkingFailure struct{ providers.ManagedSession }

func (s queuedThinkingFailure) SetThinkingLevel(context.Context, string) error {
	return errors.New("controlled thinking rejection")
}

func TestProviderSwitchQueuedPartialFailureKeepsAcknowledgedModel(t *testing.T) {
	f := newSwitchPeerFixture(t)
	mp, err := f.server.ensureAgentLoaded(f.id)
	if err != nil {
		t.Fatal(err)
	}
	mp.session = queuedThinkingFailure{mp.session}
	if ok, err := f.send(t, "queued", "do not dispatch", map[string]any{"provider": "source", "model": "alt", "thinkingOptionId": "high"}, ""); ok || err != "controlled thinking rejection" {
		t.Fatalf("queued=%v %s", ok, err)
	}
	rec, err := f.server.store.GetAgent(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Config.Model == nil || *rec.Config.Model != "alt" {
		t.Fatalf("acknowledged model lost after later failure: %+v", rec.Config)
	}
	if rec.Config.ThinkingOptionID != nil && *rec.Config.ThinkingOptionID == "high" {
		t.Fatal("rejected thinking was persisted")
	}
}
