package server

import (
	"bufio"
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestInstalledAgentConsumer(t *testing.T) {
	consumer := os.Getenv("BYSPACE_SDK_CONSUMER")
	if consumer == "" {
		t.Skip("run npm --prefix sdk run test:agent")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", "")
	f := newIdleFixture(t)
	sess := setupSDKAgentSession(t, f)
	host := httptest.NewServer(f.srv)
	defer host.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(host.URL, "http") + "/ws"
	cmd := exec.CommandContext(ctx, "node", consumer, url, f.srv.serverID, f.ws.WorkspaceID, f.cwd)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// The child signals exact boundaries over stdio. Drive scope changes from a
	// separate owner session so the SDK exercises the actual authorization filter.
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		switch lines.Text() {
		case "revoke":
			owner := dialOpenSession(t, ctx, url, "fixture-owner")
			scope := sessionScopeFixture{ctx: ctx, ownerWS: owner}
			sid := scope.sessionIDForOtherConnection(t)
			result := localRequest(t, ctx, owner, "access.session.set_scope.request", map[string]any{
				"sessionId": sid, "requestId": "narrow",
				"scope": map[string]any{"workspaceIds": []string{"different"}},
			})
			if result["updated"] != true {
				t.Fatal(result)
			}
		case "emit":
			emitSDKTimeline(f.srv, sess)
		default:
			t.Log(lines.Text())
			continue
		}
		if _, err := fmt.Fprintln(in, "done"); err != nil {
			t.Fatal(err)
		}
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	rows, err := f.srv.store.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	for _, execution := range []string{"none", "read-only"} {
		if !slices.ContainsFunc(rows, func(rec store.AgentRecord) bool {
			return rec.Title != nil && *rec.Title == execution && toolExecution(rec) == execution && rec.WorkspaceID == f.ws.WorkspaceID
		}) {
			t.Fatalf("missing scoped %s policy", execution)
		}
	}
	if got := sess.promptedTexts(); !slices.Equal(got, []string{"guide"}) {
		t.Fatalf("provider prompts %v", got)
	}
}

func setupSDKAgentSession(t *testing.T, f idleFixture) *interruptSession {
	t.Helper()
	configureStubFactoryProvider(t, f.srv.HomeDir(), "codex", "")
	sessions := t.TempDir()
	writeConfiguredSessionFile(t, filepath.Join(sessions, "sdk.jsonl"), `{"type":"session","version":3,"id":"sdk","cwd":`+string(mustJSONServer(t, f.cwd))+`}`+"\n"+`{"type":"message","id":"u1","message":{"role":"user","content":[{"type":"text","text":"fixture"}]}}`+"\n")
	if _, err := f.srv.store.SaveDaemonConfigChecked(map[string]any{
		"providers": map[string]any{"pi": map[string]any{
			"enabled": true, "command": []any{os.Args[0], "-test.run=^TestStubFactoryPeer$"},
			"options": map[string]any{"sessionDir": sessions},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	f.srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		if cfg.Provider != "codex" {
			return &idleStubSession{status: "idle"}, nil
		}
		return &sdkOutputSession{idleStubSession: &idleStubSession{status: "idle"}}, nil
	}
	rec := idleTestAgentRecord(f.ws, "target", "pi", f.clock.Now())
	rec.ManualTitleSet = true
	rec.LastStatus = "running"
	rec.CapabilitySnapshot = &sdk.CapabilitySnapshot{AdapterKey: "observed", Protocol: sdk.ProtocolPiRPC}
	sess := &interruptSession{
		idleStubSession: idleStubSession{turnID: "A", status: "running"},
		wait:            func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
	}
	sess.abort = func(context.Context) error { sess.end(); return nil }
	stamp := rec.CreatedAt
	sess.subagents = []sdk.SubagentDescriptor{{
		ID: "child", ParentAgentID: "target", Provider: "pi",
		SessionFile: writePersistedPiSession(t), Status: "completed", CreatedAt: stamp, UpdatedAt: stamp,
	}}
	for i, text := range []string{"one", "two", "three"} {
		sess.timeline = append(sess.timeline, sdk.TimelineEntry{Seq: i + 1, Timestamp: stamp, Item: sdk.TimelineItem{Type: "user_message", Text: text}})
	}
	idleTestRegister(t, f.srv, rec, sess)
	question := idleTestAgentRecord(f.ws, "question", "pi", f.clock.Now())
	idleTestRegister(t, f.srv, question, &questionResponseSession{idleStubSession: &idleStubSession{
		status: "idle",
		perms:  []map[string]any{{"id": "q", "kind": "question", "name": "choose", "provider": "pi", "title": "Choose release"}},
	}})
	f.srv.markAgentAttention("question", AttentionReasonPermission, stamp)
	return sess
}

func emitSDKTimeline(srv *Server, sess *interruptSession) {
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	sess.mu.Lock()
	seq := len(sess.timeline) + 1
	item := sdk.TimelineItem{Type: "assistant_message", Text: "live"}
	sess.timeline = append(sess.timeline, sdk.TimelineEntry{Seq: seq, Timestamp: stamp, Item: item})
	sess.mu.Unlock()
	// Duplicate notification for one committed entry, followed by two owners sharing a child ID.
	for range 2 {
		srv.broadcastSessionMsg("agent_stream", map[string]any{
			"agentId": "target", "timestamp": stamp, "seq": seq, "epoch": srv.epoch,
			"event": map[string]any{"provider": "pi", "type": "timeline", "item": item},
		})
	}
	for _, parent := range []string{"question", "target"} {
		srv.broadcastSessionMsg("agent.provider_subagents.update", map[string]any{
			"kind": "timeline", "parentAgentId": parent, "subagentId": "child",
			"timestamp": stamp, "seq": seq, "epoch": srv.epoch, "provider": "pi", "item": item,
		})
	}
}

type sdkOutputSession struct {
	*idleStubSession
	schema any
}

func (s *sdkOutputSession) SetNextOutputSchema(schema any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !reflect.DeepEqual(schema, map[string]any{"type": "object", "properties": map[string]any{"ok": map[string]any{"type": "boolean"}}}) {
		return fmt.Errorf("unexpected Codex output schema")
	}
	s.schema = schema
	return nil
}

func (s *sdkOutputSession) LastAssistantText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.schema != nil && len(s.prompts) > 0 {
		return `{"ok":true}`
	}
	return ""
}
