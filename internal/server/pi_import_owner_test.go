package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func piImportFile(t *testing.T, cwd string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	writeConfiguredSessionFile(t, path, `{"type":"session","version":3,"id":"fixture","cwd":`+string(mustJSONServer(t, cwd))+"}\n"+`{"type":"message","id":"u","message":{"role":"user","content":[{"type":"text","text":"fixture"}]}}`+"\n")
	return path
}

func TestPiImportOwnedFile(t *testing.T) {
	f := newIdleFixture(t)
	configureStubFactoryProvider(t, f.srv.HomeDir(), "other-pi", "pi")
	var launches atomic.Int32
	f.srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		launches.Add(1)
		return &idleStubSession{status: "idle"}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	url := directHelloGateURL(t, f.srv)
	ws := dialOpenSession(t, ctx, url, "owner")
	limited := dialOpenSession(t, ctx, url, "limited")
	scope := sessionScopeFixture{ctx: ctx, ownerWS: ws}
	sid := scope.sessionIDForOtherConnection(t)
	result := localRequest(t, ctx, ws, "access.session.set_scope.request", map[string]any{
		"sessionId": sid, "requestId": "scope", "scope": map[string]any{"workspaceIds": []string{f.ws.WorkspaceID}},
	})
	if result["updated"] != true {
		t.Fatal(result)
	}
	for _, scenario := range []string{"restricted", "pending", "archived", "retired"} {
		t.Run(scenario, func(t *testing.T) {
			path := piImportFile(t, f.cwd)
			rec := idleTestAgentRecord(f.ws, scenario, "pi", time.Now())
			rec.Persistence = &store.AgentPersistenceHandle{Provider: "pi", SessionID: "fixture", NativeHandle: path}
			switch scenario {
			case "restricted":
				rec.Config = &store.AgentConfig{ToolExecution: "none"}
			case "pending":
				rec.Rewind = &store.RewindAttempt{ID: "hold", Conversation: "unknown"}
			case "archived":
				rec.ArchivedAt = &rec.UpdatedAt
			case "retired":
				rec.ProviderHistory = &store.ProviderHistory{Previous: []store.PreviousProviderSession{{Provider: "pi", Persistence: rec.Persistence}}}
				rec.Persistence = nil
			}
			if err := f.srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			if scenario == "pending" {
				p := localRequest(t, ctx, ws, "agent.message.send.request", map[string]any{"agentId": rec.ID, "requestId": "held", "messageId": "held", "text": "fixture"})
				if p["accepted"] != false {
					t.Fatal(p)
				}
			}
			for _, kind := range []string{"import", "resume"} {
				req := map[string]any{"requestId": scenario + kind, "workspaceId": f.ws.WorkspaceID, "cwd": f.cwd}
				if kind == "import" {
					req["providerId"] = "other-pi"
					req["providerHandleId"] = path
				} else {
					req["handle"] = map[string]any{"provider": "other-pi", "sessionId": "fixture", "nativeHandle": path}
				}
				p := localRequest(t, ctx, ws, "agent."+kind+".request", req)
				if p["status"] != "agent_create_failed" {
					t.Errorf("%s returned %v", kind, p["status"])
				}
			}
			sendSessionFrame(t, ctx, limited, map[string]any{
				"type": "agent.import.request", "requestId": scenario, "providerId": "other-pi", "providerHandleId": path,
				"workspaceId": f.ws.WorkspaceID, "cwd": f.cwd,
			})
			kind, p := readSessionResponseForTestRequest(t, ctx, limited, scenario)
			if kind != "rpc_error" || p["code"] != "access_denied" {
				t.Errorf("scoped import: %s %v", kind, p["code"])
			}
			saved, err := f.srv.store.GetAgent(rec.ID)
			if err != nil || saved == nil || (saved.ArchivedAt == nil) != (rec.ArchivedAt == nil) ||
				(saved.Rewind == nil) != (rec.Rewind == nil) || toolExecution(*saved) != toolExecution(rec) {
				t.Fatal("owner changed")
			}
		})
	}
	if rows, err := f.srv.store.ListAgentsStrict(); err != nil || len(rows) != 4 || launches.Load() != 0 {
		t.Fatalf("owners=%d launches=%d err=%v", len(rows), launches.Load(), err)
	}
	// The scoped connection can still import a new file into its own Workspace.
	sendSessionFrame(t, ctx, limited, map[string]any{
		"type": "agent.import.request", "requestId": "fresh", "providerId": "other-pi", "providerHandleId": piImportFile(t, f.cwd),
		"workspaceId": f.ws.WorkspaceID, "cwd": f.cwd,
	})
	_, fresh := readSessionResponseForTestRequest(t, ctx, limited, "fresh")
	if fresh["status"] != "agent_resumed" || launches.Load() != 1 {
		t.Fatalf("scoped sibling: %v", fresh["status"])
	}
}

func TestPiImportConcurrentAliases(t *testing.T) {
	f := newIdleFixture(t)
	configureStubFactoryProvider(t, f.srv.HomeDir(), "other-pi", "pi")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	var launches atomic.Int32
	f.srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		if launches.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &idleStubSession{status: "idle"}, nil
	}
	url := directHelloGateURL(t, f.srv)
	first := dialOpenSession(t, ctx, url, "first")
	second := dialOpenSession(t, ctx, url, "second")
	path := piImportFile(t, f.cwd)
	link := filepath.Join(t.TempDir(), "alias.jsonl")
	if err := os.Link(path, link); err != nil {
		t.Fatal(err)
	}
	req := func(id, provider, file string) map[string]any {
		return map[string]any{"type": "agent.import.request", "requestId": id, "providerId": provider, "providerHandleId": file, "workspaceId": f.ws.WorkspaceID, "cwd": f.cwd}
	}
	sendSessionFrame(t, ctx, first, req("first", "pi", path))
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for i, file := range []string{path, link, piImportFile(t, f.cwd)} {
		id := fmt.Sprintf("second-%d", i)
		sendSessionFrame(t, ctx, second, req(id, "other-pi", file))
		_, p := readSessionResponseForTestRequest(t, ctx, second, id)
		want := "agent_create_failed"
		if i == 2 {
			want = "agent_resumed"
		}
		if p["status"] != want {
			t.Errorf("request %d: %v", i, p["status"])
		}
	}
	close(release)
	_, p := readSessionResponseForTestRequest(t, ctx, first, "first")
	if p["status"] != "agent_resumed" {
		t.Fatal(p)
	}
	sendSessionFrame(t, ctx, second, req("after", "other-pi", link))
	_, p = readSessionResponseForTestRequest(t, ctx, second, "after")
	if p["status"] != "agent_create_failed" || launches.Load() != 2 {
		t.Fatalf("after commit: %v launches=%d", p["status"], launches.Load())
	}
}
