package server

import (
	"os"
	"strings"
	"testing"
)

func TestProviderSwitchWithoutPrivateContextSupportKeepsSource(t *testing.T) {
	f := newSwitchPeerFixture(t)
	if err := os.WriteFile(f.targetGate, []byte("no-context"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.send(t, "switch", "next", map[string]any{"provider": "target"}, ""); ok || !strings.Contains(err, "embedded context is unsupported") {
		t.Fatalf("unsupported handoff=%v %s", ok, err)
	}
	read, err := f.server.historyForRead(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if read.record.Provider != "source" || read.record.ProviderHistory != nil {
		t.Fatal("unsupported handoff changed source")
	}
}

func TestProviderSwitchStartupFailureKeepsOriginalAndRetry(t *testing.T) {
	f := newSwitchPeerFixture(t)
	if ok, err := f.send(t, "first", "original work", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	before, err := f.server.historyForRead(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(f.targetGate, []byte("fail"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.send(t, "switch", "next", map[string]any{"provider": "target"}, ""); ok {
		t.Fatal("startup failure accepted")
	}
	after, err := f.server.historyForRead(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if after.record.Provider != "source" || after.record.Persistence.SessionID != before.record.Persistence.SessionID || len(after.rows) != len(before.rows) {
		t.Fatal("failed preparation changed source session/history")
	}
	if ok, err := f.send(t, "old-still-works", "still source", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	if err = os.Remove(f.targetGate); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.send(t, "switch", "next", map[string]any{"provider": "target"}, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	after, err = f.server.historyForRead(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if after.record.Provider != "target" || len(after.record.ProviderHistory.Previous) != 1 {
		t.Fatal("retry did not commit once")
	}
}

func TestProviderSwitchRejectsSteeringAndExplicitInterruptMoves(t *testing.T) {
	f := newSwitchPeerFixture(t)
	if ok, err := f.send(t, "hold", "/hold", nil, ""); !ok {
		t.Fatal(err)
	}
	if ok, err := f.send(t, "switch", "continue", map[string]any{"provider": "target"}, "steer"); ok || !strings.Contains(err, "idle agent") {
		t.Fatalf("busy switch=%v %s", ok, err)
	}
	read, err := f.server.historyForRead(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if read.record.Provider != "source" || read.record.LastStatus != "running" {
		t.Fatal("rejected switch disturbed active source")
	}
	if ok, err := f.send(t, "switch", "continue", map[string]any{"provider": "target"}, "interrupt"); !ok {
		t.Fatal(err)
	}
	f.finish(t)
}

func TestProviderSwitchTurnFailureStaysOnCommittedTarget(t *testing.T) {
	f := newSwitchPeerFixture(t)
	if ok, err := f.send(t, "first", "source", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	f.send(t, "switch", "/reject", map[string]any{"provider": "target"}, "")
	read, err := f.server.historyForRead(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if read.record.Provider != "target" {
		t.Fatal("post-commit failure restored old provider")
	}
	if ok, err := f.send(t, "retry", "recovered", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	read, err = f.server.historyForRead(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.record.ProviderHistory.Previous) != 1 {
		t.Fatal("retry duplicated switch")
	}
	for _, row := range read.rows {
		if row.Item.Type == "assistant_message" && strings.Contains(row.Item.Text, "recovered") {
			return
		}
	}
	t.Fatal("retry lost response")
}
