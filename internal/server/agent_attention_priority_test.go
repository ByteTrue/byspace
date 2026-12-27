package server

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

func waitForCondition(t *testing.T, timeout time.Duration, check func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func decodeRecordedMessages(t *testing.T, sink *recordingSink) []map[string]any {
	t.Helper()
	sink.mu.Lock()
	texts := append([]string(nil), sink.texts...)
	sink.mu.Unlock()
	out := make([]map[string]any, 0, len(texts))
	for _, raw := range texts {
		var msg map[string]any
		if err := json.Unmarshal([]byte(raw), &msg); err != nil {
			t.Fatalf("invalid wire json %q: %v", raw, err)
		}
		out = append(out, msg)
	}
	return out
}

func TestAgentAttentionPermissionPriority(t *testing.T) {
	for _, live := range []bool{false, true} {
		location := "stored"
		if live {
			location = "live"
		}
		for _, initial := range []string{AttentionReasonFinished, AttentionReasonError} {
			t.Run(location+"/"+initial, func(t *testing.T) {
				srv := newTestServer(t, t.TempDir())
				id := location + "-" + initial
				putAgent(t, srv, id, "w1", "idle", nil)
				if live {
					rec, err := srv.store.GetAgent(id)
					if err != nil || rec == nil {
						t.Fatalf("missing agent: %v", err)
					}
					srv.mu.Lock()
					srv.agents[id] = &managedAgent{record: *rec}
					srv.mu.Unlock()
				}
				if !srv.markAgentAttention(id, initial, "2026-01-02T00:00:00Z") {
					t.Fatal("initial attention was not recorded")
				}
				if !srv.markAgentAttention(id, AttentionReasonPermission, "2026-01-03T00:00:00Z") {
					t.Fatal("permission did not replace " + initial)
				}
				requireAgentAttention(t, srv, id, AttentionReasonPermission, "2026-01-03T00:00:00Z")
				if srv.markAgentAttention(id, initial, "2026-01-04T00:00:00Z") {
					t.Fatal(initial + " replaced permission")
				}
				if srv.markAgentAttention(id, AttentionReasonPermission, "2026-01-05T00:00:00Z") {
					t.Fatal("duplicate permission was not a no-op")
				}
				requireAgentAttention(t, srv, id, AttentionReasonPermission, "2026-01-03T00:00:00Z")
			})
		}
	}
}

func requireAgentAttention(t *testing.T, srv *Server, id, reason, timestamp string) {
	t.Helper()
	rec, err := srv.store.GetAgent(id)
	if err != nil || rec == nil {
		t.Fatalf("missing agent: %v", err)
	}
	requireAttentionRecord(t, *rec, reason, timestamp)
	srv.mu.Lock()
	mp := srv.agents[id]
	var live store.AgentRecord
	if mp != nil {
		live = mp.recordSnapshot()
	}
	srv.mu.Unlock()
	if mp != nil {
		requireAttentionRecord(t, live, reason, timestamp)
	}
}

func requireAttentionRecord(t *testing.T, rec store.AgentRecord, reason, timestamp string) {
	t.Helper()
	if !rec.RequiresAttention || rec.AttentionReason == nil || *rec.AttentionReason != reason || rec.AttentionTimestamp == nil || *rec.AttentionTimestamp != timestamp {
		t.Fatalf("attention = %+v, want %q at %q", rec, reason, timestamp)
	}
}
