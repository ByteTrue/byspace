package server

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestFetchAgentTimelineResetsStaleEpochCursor(t *testing.T) {
	for _, direction := range []string{"after", "before"} {
		t.Run(direction, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			forbidProviderLaunch(t, srv)
			rec := storedAgent(t, srv, "agent_epoch", "pi", writePersistedPiSession(t))
			sink := &recordingSink{}
			srv.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{
				"requestId": "resume", "agentId": rec.ID, "direction": direction, "limit": 1, "mergeWindow": true,
				"cursor": map[string]any{"epoch": srv.epoch + "-previous", "seq": 6000},
			}))
			payload := responsePayload(t, sink)
			entries, _ := payload["entries"].([]any)
			if payload["error"] != nil || len(entries) != 1 {
				t.Fatalf("stale epoch must return a bounded latest page, not an empty catch-up: %+v", payload)
			}
			if payload["epoch"] != srv.epoch || payload["reset"] != true || payload["staleCursor"] != true || payload["direction"] != "tail" || payload["mergeWindow"] != false {
				t.Fatalf("stale epoch was not identified as a canonical replacement: %+v", payload)
			}
			if item := entryItem(t, entries[0]); item["type"] != "assistant_message" {
				t.Fatalf("replacement omitted the latest assistant row: %+v", item)
			}
			if payload["hasOlder"] != true || payload["hasNewer"] != false {
				t.Fatalf("replacement page has wrong coverage: %+v", payload)
			}
		})
	}
}

func TestFetchAgentTimelineBoundsImplicitEpochResetPage(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	forbidProviderLaunch(t, srv)
	var body bytes.Buffer
	for seq := 1; seq <= 250; seq++ {
		fmt.Fprintf(&body, `{"type":"message","id":"m%d","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":[{"type":"text","text":"message %d"}]}}`+"\n", seq, seq)
	}
	sessionPath := filepath.Join(t.TempDir(), "pi-session.jsonl")
	if err := os.WriteFile(sessionPath, body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := storedAgent(t, srv, "agent_epoch", "pi", sessionPath)
	sink := &recordingSink{}
	srv.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{
		"requestId": "resume", "agentId": rec.ID, "direction": "after",
		"cursor": map[string]any{"epoch": srv.epoch + "-previous", "seq": 6000},
	}))
	payload := responsePayload(t, sink)
	entries, _ := payload["entries"].([]any)
	if len(entries) != 200 || payload["hasOlder"] != true || payload["hasNewer"] != false {
		t.Fatalf("epoch reset must remain bounded without an explicit limit: count=%d, older=%v, newer=%v", len(entries), payload["hasOlder"], payload["hasNewer"])
	}
}

func TestFetchAgentTimelineKeepsMatchingEpochCursor(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	forbidProviderLaunch(t, srv)
	rec := storedAgent(t, srv, "agent_epoch", "pi", writePersistedPiSession(t))
	sink := &recordingSink{}
	srv.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{
		"requestId": "resume", "agentId": rec.ID, "direction": "after", "limit": 1,
		"cursor": map[string]any{"epoch": srv.epoch, "seq": 1},
	}))
	payload := responsePayload(t, sink)
	entries, _ := payload["entries"].([]any)
	if len(entries) != 1 || payload["reset"] != false || payload["staleCursor"] != false || payload["direction"] != "after" {
		t.Fatalf("matching epoch should retain ordinary forward paging: %+v", payload)
	}
}
