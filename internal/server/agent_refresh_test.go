package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/coder/websocket"
)

func requestAgentRefresh(t *testing.T, srv *Server, id string) map[string]any {
	t.Helper()
	sink := &recordingSink{}
	srv.handleAgentParityOps(t.Context(), sink, "agent.refresh.request", request(t, map[string]any{"agentId": id, "requestId": "refresh"}))
	return responsePayload(t, sink)
}

type delayedInitialState struct {
	overlappingPromptTimeline
	initialRead chan struct{}
	resumeRead  chan struct{}
}

func (p *delayedInitialState) GetState(ctx context.Context) (*sdk.SessionState, error) {
	select {
	case <-p.initialRead:
	default:
		close(p.initialRead)
		select {
		case <-p.resumeRead:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &sdk.SessionState{SessionID: "first-session"}, nil
}

// A refresh can read the native ID before the initial background sync
// commits it. Let that sync finish as refresh copies the old timeline.
func TestRefreshResumesFirstHandleCommittedDuringTimelineRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newStubFactoryTestServer(t, "claude", "")
		rec := coldAgent(t, srv, "refresh-first", "claude")
		peer := &delayedInitialState{initialRead: make(chan struct{}), resumeRead: make(chan struct{})}
		if _, err := srv.registerAgentSession(rec, peer); err != nil {
			t.Fatal(err)
		}
		<-peer.initialRead
		peer.afterRead = func() {
			close(peer.resumeRead)
			synctest.Wait()
		}
		var resumed string
		srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
			resumed = cfg.SessionHandle
			return &idleStubSession{}, nil
		}
		if got := requestAgentRefresh(t, srv, rec.ID); got["status"] != "agent_refreshed" || resumed != "first-session" {
			t.Errorf("refresh did not resume the first handle: handle=%q response=%v", resumed, got)
		}
		saved, err := srv.store.GetAgent(rec.ID)
		if err != nil || saved == nil || nativeSessionHandle(*saved) != "first-session" {
			t.Fatalf("lost the initial sync: %+v %v", saved, err)
		}
	})
}

func TestRefreshKeepsRuntimeWhenFirstHandleCannotBeSaved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newStubFactoryTestServer(t, "claude", "")
		rec := coldAgent(t, srv, "refresh-blocked", "claude")
		peer := &gatewayFailureSession{idleStubSession: &idleStubSession{}}
		if _, err := srv.registerAgentSession(rec, peer); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		peer.state = sdk.SessionState{SessionID: "first-session"}
		var launches int
		var resumed string
		srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
			launches++
			resumed = cfg.SessionHandle
			return &idleStubSession{}, nil
		}
		restore := relocateAgentRecordForFailedWrite(t, srv.homeDir, rec.ID, rec.Cwd)
		got := requestAgentRefresh(t, srv, rec.ID)
		restore()
		if got["code"] != "agent_refresh_failed" || got["requestId"] != "refresh" || launches != 0 || peer.closeCount() != 0 {
			t.Fatalf("failed sync retired the session: response=%v launches=%d closes=%d", got, launches, peer.closeCount())
		}
		if got["error"] != "Could not save the provider session before restart" {
			t.Errorf("unexpected session write diagnostic: %v", got["error"])
		}
		if got := requestAgentRefresh(t, srv, rec.ID); got["status"] != "agent_refreshed" || resumed != "first-session" || launches != 1 || peer.closeCount() != 1 {
			t.Fatalf("retry lost the session: response=%v handle=%q launches=%d closes=%d", got, resumed, launches, peer.closeCount())
		}
	})
}

func TestRefreshRefusesToCloseRuntimeWithUnreadableState(t *testing.T) {
	srv := newStubFactoryTestServer(t, "claude", "")
	rec := storedAgent(t, srv, "refresh-unreadable", "claude", "original")
	peer := &unreadableArchiveSession{newRecordingNativeSession()}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	var launches int
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		launches++
		return &idleStubSession{}, nil
	}
	got := requestAgentRefresh(t, srv, rec.ID)
	if got["code"] != "agent_refresh_failed" || got["requestId"] != "refresh" || launches != 0 || peer.closes() != 0 {
		t.Fatalf("unreadable state allowed restart: response=%v launches=%d closes=%d", got, launches, peer.closes())
	}
	if got["error"] != "Could not read the provider session before restart" {
		t.Errorf("unexpected provider read diagnostic: %v", got["error"])
	}
}

func TestRefreshAgentRestartsLoadedProviderAndPreservesTimeline(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	tmp := t.TempDir()
	fakePi := writeFakePiScript(t, tmp)
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: fakePi}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","clientId":"refresh-test","clientType":"browser","protocolVersion":1}`)); err != nil {
		t.Fatal(err)
	}
	_ = readUntilSessionType(t, ctx, ws, "status", "server_info")

	writeRequest := func(message map[string]any) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"type": "session", "message": message})
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
			t.Fatal(err)
		}
	}
	writeRequest(map[string]any{
		"type": "agent.create.request", "requestId": "create",
		"initialPrompt": "remember this",
		"config":        map[string]any{"provider": "pi", "cwd": tmp},
	})
	created := readUntilSessionType(t, ctx, ws, "agent.create.response", "agent_created")
	agentID := created["agentId"].(string)
	writeRequest(map[string]any{
		"type": "agent.wait_for_finish.request", "requestId": "wait", "agentId": agentID, "timeoutMs": 3000,
	})
	_ = readUntilSessionType(t, ctx, ws, "agent.wait_for_finish.response", "")

	srv.mu.Lock()
	before := srv.agents[agentID].session
	srv.mu.Unlock()
	// The fake Pi reports a session path but does not write JSONL itself. Provide the transcript
	// an explicit refresh now reads from disk.
	sessionPath := fakePi + ".jsonl"
	sessionRows := strings.Join([]string{
		`{"type":"session","version":3,"id":"sess_fake_1","cwd":` + string(mustJSONServer(t, tmp)) + `,"timestamp":"2026-12-19T00:00:00Z"}`,
		`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-12-19T00:00:01Z","message":{"role":"user","content":[{"type":"text","text":"remember this"}]}}`,
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-19T00:00:02Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Thinking in Pi..."},{"type":"text","text":"Pi reply from Go daemon!"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(sessionPath, []byte(sessionRows), 0o600); err != nil {
		t.Fatal(err)
	}
	writeRequest(map[string]any{"type": "agent.refresh.request", "requestId": "refresh", "agentId": agentID})
	response := readUntilSessionType(t, ctx, ws, "agent.refresh.response", "agent_refreshed")
	if response["agentId"] != agentID || response["timelineSize"] != float64(3) {
		t.Fatalf("refresh response = %+v", response)
	}

	srv.mu.Lock()
	after := srv.agents[agentID].session
	srv.mu.Unlock()
	if before == after {
		t.Fatal("refresh retained the old provider session instead of restarting it")
	}
	if got := len(after.Timeline()); got != 3 {
		t.Fatalf("timeline entries after refresh = %d, want 3", got)
	}
}
