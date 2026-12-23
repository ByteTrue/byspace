package server

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestProviderSwitchNativeAdmissionConsumesContextEvenWhenTurnFails(t *testing.T) {
	f, log, gate := newNativeSwitchFixture(t)
	if ok, err := f.send(t, "source", "source context", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	if err := os.WriteFile(gate, []byte("fail-after"), 0600); err != nil {
		t.Fatal(err)
	}
	f.send(t, "failed-turn", "first native request", map[string]any{"provider": "native"}, "")
	waitForCondition(t, 5*time.Second, func() bool {
		rec, err := f.server.store.GetAgent(f.id)
		return err == nil && rec.Provider == "native" && rec.LastError != nil && !rec.ProviderHistory.ContextPending
	}, "failed native turn consumed admitted handoff")
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.send(t, "next-turn", "new request after failure", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "BySpace private chat history:") != 1 {
		t.Fatal("successful admission replayed private context after failed completion")
	}
}
