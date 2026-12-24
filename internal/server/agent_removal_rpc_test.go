package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestAgentRemovalReportsCorrelatedRPCFailure(t *testing.T) {
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, directHelloGateURL(t, srv), "removal-errors")
	for _, tc := range []struct {
		name, requestType, wantError string
		chief                        bool
	}{
		{"chief-archive", "archive_agent_request", "Chief main session cannot be archived", true},
		{"chief-delete", "delete_agent_request", "Chief main session cannot be deleted", true},
		{"archive-write", "archive_agent_request", "save archived agent", false},
		{"delete-write", "delete_agent_request", "agent-inputs", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := store.AgentRecord{ID: tc.name, Provider: "mock", Cwd: t.TempDir(), LastStatus: "idle"}
			if tc.chief {
				rec.Labels = map[string]string{agentlabels.ChiefMainSessionLabel: "true"}
			}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "archive-write":
				relocateAgentRecordForFailedWrite(t, home, rec.ID, rec.Cwd)
			case "delete-write":
				if err := srv.store.RecordAgentInput(rec.ID, store.AgentInput{Kind: "message", MessageID: "test"}); err != nil {
					t.Fatal(err)
				}
				paths, err := filepath.Glob(filepath.Join(home, "agent-inputs", "*.json"))
				if err != nil || len(paths) != 1 {
					t.Fatalf("input files = %v, err = %v", paths, err)
				}
				if err := os.Remove(paths[0]); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(paths[0], "cannot-remove"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			requestID := "request-" + rec.ID
			sendSessionFrame(t, ctx, ws, map[string]any{"type": tc.requestType, "requestId": requestID, "agentId": rec.ID})
			kind, payload := readSessionResponseForTestRequest(t, ctx, ws, requestID)
			message, _ := payload["error"].(string)
			if kind != "rpc_error" || payload["requestType"] != tc.requestType || !strings.Contains(message, tc.wantError) {
				t.Fatalf("removal response = %s %+v, want correlated rpc_error containing %q", kind, payload, tc.wantError)
			}
			if saved, err := srv.store.GetAgent(rec.ID); err != nil || saved == nil || saved.ArchivedAt != nil {
				t.Fatalf("failed removal changed agent: %+v, err = %v", saved, err)
			}
		})
	}
}
