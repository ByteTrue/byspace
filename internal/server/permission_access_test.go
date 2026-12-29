package server

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func seedPermission(t *testing.T, s *Server, id string) (string, *blockedPermission) {
	t.Helper()
	cwd := t.TempDir()
	_, w, err := s.store.EnsureWorkspaceForCwd(cwd)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	rec := store.AgentRecord{ID: id, Provider: "codex", Cwd: cwd, WorkspaceID: w.WorkspaceID, CreatedAt: now, UpdatedAt: now, LastStatus: "idle"}
	if err := s.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	session := &blockedPermission{questionResponseSession: &questionResponseSession{idleStubSession: &idleStubSession{status: "idle"}}, entered: make(chan struct{}), release: make(chan struct{})}
	if _, err := s.registerAgentSession(rec, session); err != nil {
		t.Fatal(err)
	}
	emitTestApproval(session.questionResponseSession)
	return w.WorkspaceID, session
}
func emitTestApproval(p *questionResponseSession) {
	request := map[string]any{"id": "reused", "kind": "tool", "provider": "codex", "name": "example", "title": "fixture-only"}
	p.mu.Lock()
	p.perms = []map[string]any{request}
	p.mu.Unlock()
	p.emit(map[string]any{"type": "permission_requested", "request": request})
}
func visiblePermission(t *testing.T, ctx context.Context, ws *websocket.Conn, id string) string {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "agent.get.request", "requestId": "inspect", "agentId": id})
	payload := readSessionResponseForRequest(t, ctx, ws, "agent.get.response", "inspect")
	rows := payload["agent"].(map[string]any)["pendingPermissions"].([]any)
	if len(rows) != 1 {
		t.Fatal("expected one visible pending permission")
	}
	return rows[0].(map[string]any)["id"].(string)
}
func answerTestPermission(id, handle string) map[string]any {
	return map[string]any{"type": "agent.permission.respond.request", "requestId": handle, "agentId": id, "response": map[string]any{"behavior": "allow"}}
}
func TestPermissionReplacementBeforeAnnouncement(t *testing.T) {
	s, ctx, url := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, url, "owner")
	_, p := seedPermission(t, s, "worker")
	first := visiblePermission(t, ctx, owner, "worker")
	p.mu.Lock()
	p.perms = []map[string]any{{"id": "reused", "kind": "tool", "provider": "codex", "name": "example", "title": "fixture-only"}}
	p.mu.Unlock()
	sendSessionFrame(t, ctx, owner, answerTestPermission("worker", first))
	readSessionResponseForRequest(t, ctx, owner, "rpc_error", first)
	second := visiblePermission(t, ctx, owner, "worker")
	p.emit(map[string]any{"type": "permission_resolved", "requestId": "reused"})
	if second == first || visiblePermission(t, ctx, owner, "worker") != second {
		t.Fatal("late settlement superseded a new occurrence")
	}
}

func TestPermissionAgentCredentialRevokedBeforeSocketEviction(t *testing.T) {
	s, _, sink := newQuestionResponseFixture(t, "running", "ask")
	actor := "parent"
	putAgent(t, s, actor, questionResponseWorkspaceID, "running", nil)
	token, err := s.ensureAgentCredential(actor)
	if err != nil || !s.bindAgentCredential(sink, token) {
		t.Fatal("could not bind synthetic parent")
	}
	caller := s.wsPermissionCaller(t.Context(), sink)
	target := s.runtimeForRead(questionResponseAgentID).recordSnapshot()
	if !caller.current(target) {
		t.Fatal("expected live credential before revocation")
	}
	// Exercise the interval between publishing revocation and evicting sockets.
	if err := s.credentialStore().revoke(actor); err != nil {
		t.Fatal(err)
	}
	if caller.current(target) || s.accessCurrent(s.sessionContextForSink(sink)) {
		t.Fatal("revoked actor retained access to a protected prompt")
	}
}

func TestPermissionStaleSubagentTimeline(t *testing.T) {
	for kind, field := range map[string]string{
		"agent.provider_subagents.timeline.get.response": "rows",
		"agent.provider_subagents.list.response":         "subagents",
	} {
		t.Run(kind, func(t *testing.T) {
			s, _, sink := newQuestionResponseFixture(t, "running", "ask")
			ctx := withRequestSessionContext(t.Context(), s.sessionContextForSink(sink))
			s.connectionRegistry.update(sink, newAdmittedSessionContext(newPrincipal("device", "", "", "", "device", []string{"workspace.write"}, nil)))
			payload := map[string]any{"requestId": "child", "parentAgentId": questionResponseAgentID, field: []string{"private-input"}}
			if err := s.sendSessionMsg(ctx, sink, kind, payload); err != nil {
				t.Fatal(err)
			}
			sink.mu.Lock()
			defer sink.mu.Unlock()
			denied := false
			for _, frame := range sink.texts {
				if strings.Contains(frame, "private-input") {
					t.Fatal("stale child timeline delivered after read loss")
				}
				if result, ok := matchSessionFrame([]byte(frame), "rpc_error", ""); ok && result["requestId"] == "child" && result["code"] == "access_denied" {
					denied = true
				}
			}
			if !denied {
				t.Fatal("expected access denial for stale child timeline")
			}
		})
	}
}

func TestPermissionRoutedActorCannotApproveTool(t *testing.T) {
	s, _, sink := newQuestionResponseFixture(t, "running", "ask")
	principal := newPrincipal("agent:other", "", "", "", "agent_credential", agentCredentialPermissions, nil).withPermissionCeiling(agentCredentialPermissions)
	s.connectionRegistry.update(sink, newAdmittedSessionContext(principal))
	handle := permissionTestHandle(s, questionResponseAgentID, "ask")
	s.handleAgentPermissionResponse(t.Context(), sink, request(t, answerTestPermission(questionResponseAgentID, handle)))
	if len(s.runtimeForRead(questionResponseAgentID).session.PendingPermissions()) != 1 {
		t.Fatal("routed principal became owner")
	}
}

func TestPermissionBadgeRedactedFromWriteSnapshots(t *testing.T) {
	reason := AttentionReasonPermission
	snapshot := map[string]any{"attentionReason": &reason, "requiresAttention": true, "attentionTimestamp": "now", "pendingPermissions": []any{"private"}}
	for _, kind := range []string{"agent.resume.response", "agent.import.response", "agent.create.response", "agent.cancel.response"} {
		if !authz.New([]string{"workspace.write"}).AllowsOutbound(kind) {
			t.Fatalf("missing write acknowledgement %s", kind)
		}
		result := withoutPendingPermissions(kind, map[string]any{"agent": snapshot}).(map[string]any)["agent"].(map[string]any)
		if result["requiresAttention"] != false || result["attentionReason"] != nil || result["attentionTimestamp"] != nil || len(result["pendingPermissions"].([]any)) != 0 {
			t.Fatal(kind)
		}
	}
}

func TestPermissionOccurrenceCannotBeReplayed(t *testing.T) {
	s, ctx, url := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, url, "owner")
	_, p := seedPermission(t, s, "worker")
	first := visiblePermission(t, ctx, owner, "worker")
	if first == "" || first == "reused" {
		t.Fatal("provider ID escaped as the public handle")
	}
	sendSessionFrame(t, ctx, owner, answerTestPermission("worker", first))
	readSessionResponseForRequest(t, ctx, owner, "agent.permission.respond.response", first)
	emitTestApproval(p.questionResponseSession)
	next := visiblePermission(t, ctx, owner, "worker")
	if next == first {
		t.Fatal("reused a completed permission handle")
	}
	sendSessionFrame(t, ctx, owner, answerTestPermission("worker", first))
	readSessionResponseForRequest(t, ctx, owner, "rpc_error", first)
	if len(p.PendingPermissions()) != 1 {
		t.Fatal("late response reached replacement")
	}
}

type blockedPermission struct {
	*questionResponseSession
	armed            atomic.Bool
	timelineArmed    atomic.Bool
	entered, release chan struct{}
}

func (p *blockedPermission) Timeline() []sdk.TimelineEntry {
	if p.timelineArmed.CompareAndSwap(true, false) {
		close(p.entered)
		<-p.release
	}
	return p.questionResponseSession.Timeline()
}

func (p *blockedPermission) PendingPermissions() []map[string]any {
	if p.armed.CompareAndSwap(true, false) {
		close(p.entered)
		<-p.release
	}
	return p.questionResponseSession.PendingPermissions()
}

func TestPermissionRevocationBeforeAdmission(t *testing.T) {
	for _, drop := range []string{"read", "write", "scope", "committed"} {
		t.Run(drop, func(t *testing.T) {
			s, ctx, url := openAuthorizationTestServer(t)
			owner := dialOpenSession(t, ctx, url, "owner")
			wa, p := seedPermission(t, s, "worker")
			wb, other := seedPermission(t, s, "other")
			account, _, _, device := createAccessTestAccountAndDevice(t, ctx, owner, url, "device", []string{"daemon.read", "workspace.read", "workspace.write"})
			f := &sessionScopeFixture{ctx: ctx, ownerWS: owner, scopedWS: device}
			sid := f.sessionIDForOtherConnection(t)
			setScope := func(id string) {
				sendSessionFrame(t, ctx, owner, map[string]any{"type": "access.session.set_scope.request", "requestId": "scope", "sessionId": sid, "scope": map[string]any{"workspaceIds": []string{id}}})
				if readSessionResponseForRequest(t, ctx, owner, "access.session.set_scope.response", "scope")["updated"] != true {
					t.Fatal("scope not applied")
				}
			}
			setScope(wa)
			handle := visiblePermission(t, ctx, device, "worker")
			foreign := visiblePermission(t, ctx, owner, "other")
			expectScopedAccessDenied(t, f, answerTestPermission("other", foreign))
			gate := p
			release := sync.OnceFunc(func() { close(gate.release) })
			defer release()
			committed, apply := make(chan struct{}), make(chan struct{})
			finish := sync.OnceFunc(func() { close(apply) })
			defer finish()
			if drop == "committed" {
				s.accessControl.beforeApply = func(change *accessChange) {
					if effect, ok := change.effect.(accountUpdateEffect); ok && effect.permissionsChanged {
						close(committed)
						<-apply
					}
				}
			}
			gate.armed.Store(true)
			sendSessionFrame(t, ctx, device, answerTestPermission("worker", handle))
			awaitSignal(t, gate.entered, "permission check")
			if drop == "scope" {
				setScope(wb)
			} else {
				keep := "workspace.write"
				if drop == "write" {
					keep = "workspace.read"
				}
				sendSessionFrame(t, ctx, owner, map[string]any{"type": "access.account.update.request", "requestId": "edit", "accountId": account, "permissions": []string{"daemon.read", keep}})
				if drop == "committed" {
					awaitSignal(t, committed, "committed revocation")
				} else {
					readSessionResponseForRequest(t, ctx, owner, "access.account.update.response", "edit")
				}
			}
			release()
			for {
				_, data, err := device.Read(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if result, ok := matchSessionFrame(data, "agent.permission.respond.response", ""); ok && result["requestId"] == handle {
					t.Fatal("stale admission")
				}
				if result, ok := matchSessionFrame(data, "rpc_error", ""); ok && result["requestId"] == handle {
					break
				}
			}
			if drop == "committed" {
				finish()
				readSessionResponseForRequest(t, ctx, owner, "access.account.update.response", "edit")
			}
			if len(p.PendingPermissions()) != 1 || len(other.PendingPermissions()) != 1 {
				t.Fatal("stale client affected a pending request")
			}
			sendSessionFrame(t, ctx, owner, answerTestPermission("worker", handle))
			readSessionResponseForRequest(t, ctx, owner, "agent.permission.respond.response", handle)
			if len(p.PendingPermissions()) != 0 || len(other.PendingPermissions()) != 1 {
				t.Fatal("owner response was not isolated")
			}
		})
	}
}

func TestAgentMCPCannotApproveOwnTool(t *testing.T) {
	s, ctx, url := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, url, "owner")
	_, p := seedPermission(t, s, "worker")
	handle := visiblePermission(t, ctx, owner, "worker")
	token, err := s.issueAgentMCPToken("worker")
	if err != nil {
		t.Fatal(err)
	}
	client, done := connectMCPToolClient(t, "http"+strings.TrimSuffix(strings.TrimPrefix(url, "ws"), "/ws")+agentMCPEndpointPath, token)
	defer done()
	result, _ := callMCPTool(t, client, "respond_to_permission", map[string]any{"agentId": "worker", "requestId": handle, "response": map[string]any{"behavior": "allow"}})
	if !result.IsError || len(p.PendingPermissions()) != 1 {
		t.Fatal("agent approved its own tool")
	}
}

func TestPermissionMCPCredentialRevoked(t *testing.T) {
	for _, name := range []string{"respond_to_permission", "list_pending_permissions", "get_agent_status", "get_agent_activity"} {
		t.Run(name, func(t *testing.T) {
			s, ts, _, grants := newMCPToolTestServer(t, t.TempDir())
			credential, token, err := s.mcpServer.createToken("Answer", []string{"workspace.read", "workspace.write"}, nil, grants)
			if err != nil {
				t.Fatal(err)
			}
			client, done := connectMCPToolClient(t, ts.URL+"/mcp", token)
			defer done()
			_, gate := seedPermission(t, s, "worker")
			handle := permissionTestHandle(s, "worker", "reused")
			release := sync.OnceFunc(func() { close(gate.release) })
			defer release()
			if name == "get_agent_activity" {
				gate.SeedTimeline([]sdk.TimelineEntry{{Seq: 1, Item: sdk.TimelineItem{
					Type: "tool_call", Name: "Bash", CallID: "pending", Status: "running",
					Detail: map[string]any{"type": "shell", "command": "echo pending-approval"},
				}}})
				_, visible := callMCPTool(t, client, name, map[string]any{"agentId": "worker"})
				content, _ := visible["content"].(string)
				if !strings.Contains(content, "pending-approval") {
					t.Fatal("fixture must expose the pending command to an authorized reader")
				}
				gate.timelineArmed.Store(true)
			} else {
				gate.armed.Store(true)
			}
			args := map[string]any{}
			if name != "list_pending_permissions" {
				args["agentId"] = "worker"
			}
			if name == "respond_to_permission" {
				args["requestId"] = handle
				args["response"] = map[string]any{"behavior": "allow"}
			}
			result := make(chan bool, 1)
			go func() {
				res, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
				result <- err == nil && res.IsError
			}()
			awaitSignal(t, gate.entered, "MCP admission")
			if !s.mcpServer.credentials.revoke(credential["id"].(string)) {
				t.Fatal("failed to revoke synthetic token")
			}
			release()
			if !<-result || len(gate.PendingPermissions()) != 1 {
				t.Fatal("revoked credential retained access to pending permission")
			}
		})
	}
}

func TestPermissionAdapterDetailsStayPrivate(t *testing.T) {
	s, p, sink := newQuestionResponseFixture(t, "running", "private-native-id")
	p.replyErr = errors.New("invalid choice private-native-id")
	respondToAttentionQuestion(t, s, sink, "private-native-id", "deny")
	if got := decodeLastSessionPayload(t, sink, "rpc_error"); got["error"] != "Permission response failed" {
		t.Fatal("native failure reached client")
	}
	result := permissionResolution(map[string]any{"behavior": "allow", "metadata": map[string]any{"requirementId": "secret"}})
	if len(result) != 1 || result["behavior"] != "allow" {
		t.Fatal("private adapter fields escaped settlement")
	}
}

func TestPermissionLateSnapshotRevoked(t *testing.T) {
	for _, stage := range []string{"committed", "applied"} {
		t.Run(stage, func(t *testing.T) {
			s, ctx, url := openAuthorizationTestServer(t)
			owner := dialOpenSession(t, ctx, url, "owner")
			_, gate := seedPermission(t, s, "worker")
			account, _, _, device := createAccessTestAccountAndDevice(t, ctx, owner, url, "reader", []string{"workspace.read", "workspace.write"})
			release := sync.OnceFunc(func() { close(gate.release) })
			defer release()
			gate.armed.Store(true)
			sendSessionFrame(t, ctx, device, map[string]any{"type": "agent.get.request", "agentId": "worker", "requestId": "late"})
			awaitSignal(t, gate.entered, "snapshot read")
			committed, apply := make(chan struct{}), make(chan struct{})
			finish := sync.OnceFunc(func() { close(apply) })
			defer finish()
			if stage == "committed" {
				s.accessControl.beforeApply = func(change *accessChange) {
					if effect, ok := change.effect.(accountUpdateEffect); ok && effect.permissionsChanged {
						close(committed)
						<-apply
					}
				}
			}
			sendSessionFrame(t, ctx, owner, map[string]any{"type": "access.account.update.request", "requestId": "drop", "accountId": account, "permissions": []string{"workspace.write"}})
			if stage == "committed" {
				awaitSignal(t, committed, "read revocation before apply")
			} else {
				readSessionResponseForRequest(t, ctx, owner, "access.account.update.response", "drop")
			}
			release()
			for {
				_, data, err := device.Read(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if _, ok := matchSessionFrame(data, "agent.get.response", ""); ok {
					t.Fatal("delivered a stale protected snapshot")
				}
				if payload, ok := matchSessionFrame(data, "rpc_error", ""); ok && payload["requestId"] == "late" {
					if payload["code"] != "access_denied" || strings.Contains(string(data), "fixture-only") {
						t.Fatal("expected redacted denial")
					}
					break
				}
			}
			finish()
			if stage == "committed" {
				readSessionResponseForRequest(t, ctx, owner, "access.account.update.response", "drop")
			}
		})
	}
}

func TestWriteOnlyCannotClearOrReceivePermissionAttention(t *testing.T) {
	s, ctx, url := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, url, "owner")
	wa, _ := seedPermission(t, s, "worker")
	_, _, _, device := createAccessTestAccountAndDevice(t, ctx, owner, url, "writer", []string{"workspace.write"})
	for _, target := range []any{"worker", []string{"worker"}} {
		sendSessionFrame(t, ctx, device, map[string]any{"type": "agent.clear_attention.request", "requestId": "clear", "agentId": target})
		response := readSessionResponseForRequest(t, ctx, device, "agent.clear_attention.response", "clear")
		if agents, ok := response["agents"].([]any); !ok || len(agents) != 0 {
			t.Fatal("write returned a private snapshot")
		}
	}
	sendSessionFrame(t, ctx, device, map[string]any{"type": "workspace.clear_attention.request", "requestId": "clearWorkspace", "workspaceId": wa})
	readSessionResponseForRequest(t, ctx, device, "workspace.clear_attention.response", "clearWorkspace")
	sendSessionFrame(t, ctx, owner, map[string]any{"type": "agent.get.request", "requestId": "attention", "agentId": "worker"})
	rec := readSessionResponseForRequest(t, ctx, owner, "agent.get.response", "attention")["agent"].(map[string]any)
	if rec["attentionReason"] != "permission" || rec["requiresAttention"] != true {
		t.Fatal("write-only client dismissed protected permission attention")
	}
}
