package server

import (
	"context"
	"encoding/json"
	"testing"
)

func TestCreateBySpaceWorktreeDecodesGeneratedRequestBoundary(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	repo := t.TempDir()
	gitInit(t, repo)
	quotedRepo, err := json.Marshal(repo)
	if err != nil {
		t.Fatal(err)
	}
	// 1.0 is accepted by the first-agent policy, and the extra variant field is filtered by
	// it; the generated flattened union DTO decodes the normalized request afterward.
	raw := json.RawMessage(`{"type":"workspace.worktree.create.request","requestId":"req_generated_boundary","cwd":` +
		string(quotedRepo) +
		`,"worktreeSlug":"generated-boundary","action":"branch-off","firstAgentContext":{"prompt":"Inspect","attachments":[{"type":"forge_change_request","mimeType":"application/byspace-forge-change-request","number":1.0,"title":"Fix checkout","url":"https://example.test/pr/1","text":7}]}}`)
	sink := &recordingSink{}
	srv.handleCreateBySpaceWorktree(context.Background(), sink, raw)

	sink.mu.Lock()
	texts := append([]string(nil), sink.texts...)
	sink.mu.Unlock()
	if len(texts) != 1 {
		t.Fatalf("responses = %d, want 1", len(texts))
	}
	var envelope struct {
		Message struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(texts[0]), &envelope); err != nil {
		t.Fatal(err)
	}
	payload := envelope.Message.Payload
	if envelope.Message.Type != "workspace.worktree.create.response" ||
		payload["requestId"] != "req_generated_boundary" ||
		payload["error"] != nil ||
		payload["workspace"] == nil {
		t.Fatalf("unexpected response payload: %+v", payload)
	}
}

func TestCreateBySpaceWorktreeRejectsInvalidNameContextWithCorrelatedRequestID(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	raw := json.RawMessage(`{"type":"workspace.worktree.create.request","requestId":"req_generated_bad_name","cwd":"/repo","nameContext":42}`)
	sink := &recordingSink{}
	srv.handleCreateBySpaceWorktree(context.Background(), sink, raw)

	sink.mu.Lock()
	texts := append([]string(nil), sink.texts...)
	sink.mu.Unlock()
	if len(texts) != 1 {
		t.Fatalf("responses = %d, want 1", len(texts))
	}
	var envelope struct {
		Message struct {
			Payload map[string]any `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(texts[0]), &envelope); err != nil {
		t.Fatal(err)
	}
	payload := envelope.Message.Payload
	if payload["requestId"] != "req_generated_bad_name" ||
		payload["errorCode"] != "invalid_request" ||
		payload["error"] != "nameContext must be a string" ||
		payload["workspace"] != nil {
		t.Fatalf("unexpected failure payload: %+v", payload)
	}
}
