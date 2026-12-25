package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

type subagentTimelineStubSession struct {
	*idleStubSession
	nativeText string
}

func (s *subagentTimelineStubSession) SubagentTimeline(string, string) ([]sdk.TimelineEntry, error) {
	return []sdk.TimelineEntry{{Item: sdk.TimelineItem{Type: "assistant_message", Text: s.nativeText}}}, nil
}

func TestPersistedProtocolControlsCollectedHistoryAfterAliasEdit(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	forbidProviderLaunch(t, srv)
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"work-pi":  map[string]any{"extends": "pi"},
		"work-acp": map[string]any{"extends": "acp", "command": []any{"agent", "acp"}},
	}}); err != nil {
		t.Fatal(err)
	}
	file := writePersistedPiSession(t)
	for _, tc := range []struct {
		name     string
		provider string
		protocol sdk.Protocol
		wantRows int
	}{
		{"Pi alias now points to ACP", "work-acp", sdk.ProtocolPiRPC, 2},
		{"ACP alias now points to Pi", "work-pi", sdk.ProtocolACP, 0},
		{"snapshot without a protocol", "work-pi", "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := storedAgent(t, srv, "agent_"+tc.provider+"_"+string(tc.protocol), tc.provider, file)
			rec.CapabilitySnapshot = &sdk.CapabilitySnapshot{AdapterKey: "observed", Protocol: tc.protocol}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			read, err := srv.historyForRead(rec.ID)
			if err != nil || read.readable != (tc.wantRows > 0) || len(read.rows) != tc.wantRows {
				t.Fatalf("readable=%t rows=%d err=%v, want %d rows", read.readable, len(read.rows), err, tc.wantRows)
			}
		})
	}
}

func TestProviderSubagentTimelineKeepsRunningPiProtocolAfterAliasEdit(t *testing.T) {
	piFile := filepath.Join(t.TempDir(), "pi-child.jsonl")
	row := `{"type":"message","id":"m1","timestamp":"2026-01-01T00:00:00Z","message":{"role":"assistant","content":[{"type":"text","text":"from running pi"}]}}` + "\n"
	if err := os.WriteFile(piFile, []byte(row), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"work-pi": map[string]any{"extends": "pi", "label": "Work Pi"},
	}}); err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{
		ID: "agent_running_pi_alias", Provider: "work-pi", Cwd: t.TempDir(),
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
		LastActivityAt: "2026-01-01T00:00:00Z", LastStatus: "idle", Labels: map[string]string{},
	}
	sess := &idleStubSession{}
	sess.subagents = []sdk.SubagentDescriptor{{
		ID: "sub_1", Provider: "work-pi", SessionFile: piFile,
		Status: "completed", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}}
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return sess, nil }
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := srv.startOrGetPiAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	if mp.recordSnapshot().CapabilitySnapshot == nil || mp.recordSnapshot().CapabilitySnapshot.Protocol != "pi-rpc" {
		t.Fatalf("launched protocol snapshot = %+v, want pi-rpc", mp.recordSnapshot().CapabilitySnapshot)
	}

	// Editing the alias affects the next launch, not the protocol of this running Pi session.
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"work-pi": map[string]any{"extends": "acp", "label": "Work Pi ACP", "command": []any{"x", "acp"}},
	}}); err != nil {
		t.Fatal(err)
	}

	sink := &recordingSink{}
	srv.handleProviderSubagentTimeline(context.Background(), sink, request(t, map[string]any{
		"requestId": "read-running-pi", "parentAgentId": rec.ID, "subagentId": "sub_1",
	}))
	payload := responsePayload(t, sink)
	if payload["error"] != nil {
		t.Fatalf("error = %v", payload["error"])
	}
	encoded := strings.TrimSpace(string(mustJSON(t, payload["rows"])))
	if !strings.Contains(encoded, "from running pi") {
		t.Fatalf("rows = %s, want the running Pi session transcript after alias edit", encoded)
	}
}

func TestProviderSubagentTimelineUsesResolvedParentProtocol(t *testing.T) {
	piFile := filepath.Join(t.TempDir(), "pi-child.jsonl")
	row := `{"type":"message","id":"m1","timestamp":"2026-01-01T00:00:00Z","message":{"role":"assistant","content":[{"type":"text","text":"from pi file"}]}}` + "\n"
	if err := os.WriteFile(piFile, []byte(row), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name         string
		provider     string
		subProvider  string
		wantText     string
		providersCfg map[string]any
	}{
		{
			name:         "derived pi alias",
			provider:     "work-pi",
			subProvider:  "work-pi",
			wantText:     "from pi file",
			providersCfg: map[string]any{"work-pi": map[string]any{"extends": "pi", "label": "Work Pi"}},
		},
		{
			name:         "acp parent overrides descriptor provider",
			provider:     "acp-pi",
			subProvider:  "pi",
			wantText:     "from native",
			providersCfg: map[string]any{"acp-pi": map[string]any{"extends": "acp", "label": "ACP Pi", "command": []any{"x", "acp"}}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": tc.providersCfg}); err != nil {
				t.Fatal(err)
			}
			rec := store.AgentRecord{
				ID: "agent_subagent_source", Provider: tc.provider, Cwd: t.TempDir(),
				CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
				LastActivityAt: "2026-01-01T00:00:00Z", LastStatus: "idle", Labels: map[string]string{},
			}
			sess := &subagentTimelineStubSession{idleStubSession: &idleStubSession{}, nativeText: "from native"}
			sess.subagents = []sdk.SubagentDescriptor{{
				ID: "sub_1", Provider: tc.subProvider, SessionFile: piFile,
				Status: "completed", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
			}}
			idleTestRegister(t, srv, rec, sess)

			sink := &recordingSink{}
			srv.handleProviderSubagentTimeline(context.Background(), sink, request(t, map[string]any{
				"requestId": "read", "parentAgentId": rec.ID, "subagentId": "sub_1",
			}))
			payload := responsePayload(t, sink)
			if payload["error"] != nil {
				t.Fatalf("error = %v", payload["error"])
			}
			encoded := strings.TrimSpace(string(mustJSON(t, payload["rows"])))
			if !strings.Contains(encoded, tc.wantText) {
				t.Fatalf("rows = %s, want %q", encoded, tc.wantText)
			}
		})
	}
}
