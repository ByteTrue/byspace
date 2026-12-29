package server

import (
	"context"
	"errors"
	"github.com/ByteTrue/byspace/internal/authz"
	"testing"
)

const questionResponseAgentID = "question-agent"
const questionResponseWorkspaceID = "question-workspace"

// Pi accepts the native response without emitting another permission_resolved event.
type questionResponseSession struct {
	*idleStubSession
	replyErr error
}

func (s *questionResponseSession) PendingPermissions() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any{}, s.perms...)
}

func (s *questionResponseSession) RespondToPermission(id string, _ map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.replyErr != nil {
		return s.replyErr
	}
	next := make([]map[string]any, 0, len(s.perms))
	for _, pending := range s.perms {
		if pending["id"] != id {
			next = append(next, pending)
		}
	}
	s.perms = next
	return nil
}

func newQuestionResponseFixture(t *testing.T, status string, ids ...string) (*Server, *questionResponseSession, *recordingSink) {
	t.Helper()
	srv := newTestServer(t, t.TempDir())
	putAgent(t, srv, questionResponseAgentID, questionResponseWorkspaceID, status, nil)
	rec, err := srv.store.GetAgent(questionResponseAgentID)
	if err != nil || rec == nil {
		t.Fatalf("agent record missing: %v", err)
	}
	sess := &questionResponseSession{idleStubSession: &idleStubSession{status: status}}
	for _, id := range ids {
		sess.perms = append(sess.perms, map[string]any{"id": id, "kind": "question", "title": "Choose release"})
	}
	sink := &recordingSink{}
	srv.mu.Lock()
	srv.agents[questionResponseAgentID] = &managedAgent{record: *rec, session: sess}
	srv.connections[sink] = true
	srv.mu.Unlock()
	registerPermissionOwner(srv, sink)
	srv.markDirectorySubscribed(sink, true, true)
	return srv, sess, sink
}

func registerPermissionOwner(srv *Server, sink frameSink) {
	srv.connectionRegistry.register(sink, newAdmittedSessionContext(newPrincipal("owner", "owner", "", "", "owner_ipc", authz.OwnerPermissions(), nil)))
}

func permissionTestHandle(srv *Server, id, raw string) string {
	mp := srv.runtimeForRead(id)
	for _, p := range mp.session.PendingPermissions() {
		if p["id"] == raw {
			return mp.permissions.project(p, false)["id"].(string)
		}
	}
	return raw
}

func respondToAttentionQuestion(t *testing.T, srv *Server, sink *recordingSink, id, behavior string) {
	t.Helper()
	id = permissionTestHandle(srv, questionResponseAgentID, id)
	srv.handleAgentPermissionResponse(context.Background(), sink, request(t, map[string]any{
		"agentId": questionResponseAgentID, "requestId": id,
		"response": map[string]any{"behavior": behavior, "updatedInput": map[string]any{"answers": map[string]any{"Release": "confirmed"}}},
	}))
}

func TestAnsweredQuestionClearsWorkspaceNeedsInput(t *testing.T) {
	for _, status := range []string{"running", "idle"} {
		for _, behavior := range []string{"allow", "deny"} {
			t.Run(status+"/"+behavior, func(t *testing.T) {
				srv, sess, sink := newQuestionResponseFixture(t, status, "question-1")
				srv.markAgentAttention(questionResponseAgentID, AttentionReasonPermission, "2026-12-13T04:00:00Z")
				before, _, _ := srv.computeWorkspaceStatusState()
				if before[questionResponseWorkspaceID] != bucketNeedsInput {
					t.Fatalf("question must first need input: %q", before[questionResponseWorkspaceID])
				}
				respondToAttentionQuestion(t, srv, sink, "question-1", behavior)
				if pending := sess.PendingPermissions(); len(pending) != 0 {
					t.Fatalf("answer was not accepted: %+v", pending)
				}
				want := bucketDone
				if status == "running" {
					want = bucketRunning
				}
				after, _, _ := srv.computeWorkspaceStatusState()
				if after[questionResponseWorkspaceID] != want {
					t.Fatalf("answered question left workspace in %q, want %q", after[questionResponseWorkspaceID], want)
				}
				rec, _ := srv.store.GetAgent(questionResponseAgentID)
				if rec.RequiresAttention || rec.AttentionReason != nil || rec.LastStatus != status {
					t.Fatalf("answer must clear permission attention without changing runtime status: %+v", rec)
				}
				published := false
				for _, frame := range decodeRecordedMessages(t, sink) {
					message, _ := frame["message"].(map[string]any)
					payload, _ := message["payload"].(map[string]any)
					agent, _ := payload["agent"].(map[string]any)
					if message["type"] == "agent_update" && agent["id"] == questionResponseAgentID && agent["requiresAttention"] == false && agent["attentionReason"] == nil {
						pending, ok := agent["pendingPermissions"].([]any)
						if !ok || len(pending) != 0 {
							t.Fatalf("published snapshot retained pending questions: %+v", agent["pendingPermissions"])
						}
						published = true
					}
				}
				if !published {
					t.Fatal("cleared attention was not published to connected clients")
				}
			})
		}
	}
}

func TestQuestionResponseKeepsOtherPendingQuestions(t *testing.T) {
	srv, sess, sink := newQuestionResponseFixture(t, "running", "question-1", "question-2")
	srv.markAgentAttention(questionResponseAgentID, AttentionReasonPermission, "2026-12-13T04:00:00Z")
	respondToAttentionQuestion(t, srv, sink, "question-1", "allow")
	buckets, _, _ := srv.computeWorkspaceStatusState()
	if len(sess.PendingPermissions()) != 1 || buckets[questionResponseWorkspaceID] != bucketNeedsInput {
		t.Fatal("answering one question cleared another pending question")
	}
	respondToAttentionQuestion(t, srv, sink, "question-2", "allow")
	buckets, _, _ = srv.computeWorkspaceStatusState()
	if buckets[questionResponseWorkspaceID] != bucketRunning {
		t.Fatalf("last answer did not resume running state: %q", buckets[questionResponseWorkspaceID])
	}
}

func TestFailedQuestionResponseKeepsNeedsInput(t *testing.T) {
	srv, sess, sink := newQuestionResponseFixture(t, "running", "question-1")
	sess.replyErr = errors.New("response write failed")
	srv.markAgentAttention(questionResponseAgentID, AttentionReasonPermission, "2026-12-13T04:00:00Z")
	respondToAttentionQuestion(t, srv, sink, "question-1", "allow")
	rec, _ := srv.store.GetAgent(questionResponseAgentID)
	buckets, _, _ := srv.computeWorkspaceStatusState()
	if len(sess.PendingPermissions()) != 1 || !rec.RequiresAttention || buckets[questionResponseWorkspaceID] != bucketNeedsInput {
		t.Fatal("a failed answer cleared a question that still needs input")
	}
}

func TestStaleAnswerRejectedWithoutOverwritingUserInput(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, _, sink := newQuestionResponseFixture(t, "running", "answered")
	handle := permissionTestHandle(srv, questionResponseAgentID, "answered")
	respondToAttentionQuestion(t, srv, sink, "answered", "allow")
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
		"type": "agent.permission.respond.request", "agentId": questionResponseAgentID,
		"requestId": handle, "response": map[string]any{"behavior": "deny"},
	}))
	got := decodeLastSessionPayload(t, sink, "rpc_error")
	if got["requestId"] != handle || got["error"] == nil {
		t.Fatalf("stale response: %v", got)
	}
}

func TestDuplicateQuestionResponsePreservesOtherAttention(t *testing.T) {
	for _, reason := range []string{AttentionReasonFinished, AttentionReasonError} {
		t.Run(reason, func(t *testing.T) {
			srv, _, sink := newQuestionResponseFixture(t, "idle")
			srv.markAgentAttention(questionResponseAgentID, reason, "2026-12-13T04:00:00Z")
			respondToAttentionQuestion(t, srv, sink, "already-answered", "allow")
			rec, _ := srv.store.GetAgent(questionResponseAgentID)
			if !rec.RequiresAttention || rec.AttentionReason == nil || *rec.AttentionReason != reason {
				t.Fatalf("duplicate answer erased %s attention: %+v", reason, rec)
			}
		})
	}
}

// Muse keeps the current request until its native stream settles it.
type admittedQuestionSession struct{ *questionResponseSession }

func (*admittedQuestionSession) PermissionResponsesAreAdmissions() bool           { return true }
func (*admittedQuestionSession) RespondToPermission(string, map[string]any) error { return nil }

func TestPermissionAdmissionDoesNotPublishResolution(t *testing.T) {
	srv, sess, sink := newQuestionResponseFixture(t, "running", "stage-1")
	srv.agents[questionResponseAgentID].session = &admittedQuestionSession{sess}
	srv.markAgentAttention(questionResponseAgentID, AttentionReasonPermission, "2026-12-13T04:00:00Z")
	srv.handleAgentPermissionResponse(t.Context(), sink, request(t, map[string]any{"agentId": questionResponseAgentID, "requestId": permissionTestHandle(srv, questionResponseAgentID, "stage-1"), "response": map[string]any{"behavior": "allow"}}))
	acknowledged := false
	for _, frame := range decodeRecordedMessages(t, sink) {
		message, _ := frame["message"].(map[string]any)
		if message["type"] == "agent.permission.respond.response" {
			acknowledged = true
		}
		if message["type"] == "agent_permission_resolved" {
			t.Fatal("admission published terminal resolution")
		}
		if message["type"] == "agent_stream" {
			payload, _ := message["payload"].(map[string]any)
			event, _ := payload["event"].(map[string]any)
			if event["type"] == "permission_resolved" {
				t.Fatal("admission settled inline card")
			}
		}
	}
	if !acknowledged || len(sess.PendingPermissions()) != 1 {
		t.Fatal("admission acknowledgement lost pending request")
	}
	rec, _ := srv.store.GetAgent(questionResponseAgentID)
	if !rec.RequiresAttention {
		t.Fatal("admission cleared pending attention")
	}
}
