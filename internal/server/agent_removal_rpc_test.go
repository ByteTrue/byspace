package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestRepeatedAgentArchivePreservesWorkspaceUndoStamp(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	stamp := "2026-01-02T03:04:05Z"
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "undo-agent", Cwd: t.TempDir(), WorkspaceID: "ws", ArchivedAt: &stamp})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, directHelloGateURL(t, srv), "repeat-archive")
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "agent.archive.request", "agentId": rec.ID, "requestId": "repeat"})
	response := readUntilSessionType(t, ctx, ws, "agent.archive.response", "")
	if response["requestId"] != "repeat" || response["agentId"] != rec.ID || response["archivedAt"] != stamp || response["error"] != nil {
		t.Errorf("repeat archive response mismatch: %+v", response)
	}
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.ArchivedAt == nil || *saved.ArchivedAt != stamp {
		t.Fatalf("workspace undo can no longer find its archived agent: %+v %v", saved, err)
	}
}

func TestAgentRemovalReportsCorrelatedRPCFailure(t *testing.T) {
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, directHelloGateURL(t, srv), "removal-errors")
	for _, tc := range []struct {
		name, requestType, code, wantError string
	}{
		{"chief-archive", "agent.archive.request", "chief_main_session", "Chief main session cannot be archived"},
		{"chief-delete", "agent.delete.request", "chief_main_session", "Chief main session cannot be deleted"},
		{"archive-write", "agent.archive.request", "agent_archive_storage", "Could not save archived agent"},
		{"delete-write", "agent.delete.request", "agent_delete_storage", "Could not delete agent"},
		{"archive-missing", "agent.archive.request", "agent_not_found", "Agent not found"},
		{"archive-provider", "agent.archive.request", "agent_archive_failed", "Could not archive agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := store.AgentRecord{ID: tc.name, Provider: "mock", Cwd: t.TempDir(), LastStatus: "idle"}
			if tc.code == "chief_main_session" {
				rec.Labels = map[string]string{agentlabels.ChiefMainSessionLabel: "true"}
			}
			if tc.name != "archive-missing" {
				if err := srv.store.UpsertAgent(rec); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.name {
			case "archive-provider":
				peer := newRecordingNativeSession()
				peer.archiveErr = func(bool) error { return errors.New("agent not found: " + rec.Cwd) }
				attachRecordingSession(t, srv, rec, peer)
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
			if kind != "rpc_error" || payload["requestId"] != requestID || payload["requestType"] != tc.requestType || payload["code"] != tc.code || message != tc.wantError {
				t.Errorf("removal response = %s %+v, want correlated rpc_error %s: %q", kind, payload, tc.code, tc.wantError)
			}
			if strings.Contains(message, home) || strings.Contains(message, rec.Cwd) {
				t.Error("removal response exposed a local path")
			}
			saved, err := srv.store.GetAgent(rec.ID)
			if tc.name == "archive-missing" {
				if err != nil || saved != nil {
					t.Fatalf("archive created a missing agent: %+v, err = %v", saved, err)
				}
				return
			}
			if err != nil || saved == nil || saved.ArchivedAt != nil {
				t.Fatalf("failed removal changed agent: %+v, err = %v", saved, err)
			}
		})
	}
}
