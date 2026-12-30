package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/coder/websocket"
)

type remoteFixture struct {
	ctx                   context.Context
	local, remote         *Server
	owner, reader, worker *websocket.Conn
	recipient             *remoteRecipient
	workspace             string
	registration, home    string
	cuts                  chan string
}

func newRemoteFixture(t *testing.T, drops int32, gate <-chan struct{}) *remoteFixture {
	t.Helper()
	t.Setenv("BYSPACE_NODE_ENV", "development")
	b := newFactoryTestServer(t, t.TempDir())
	ts := httptest.NewServer(b)
	t.Cleanup(ts.Close)
	addr := ts.Listener.Addr().String()
	home := t.TempDir()
	a := newFactoryTestServer(t, home)
	ctx, owner, reader := queueClients(t, a)
	worker := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "worker")
	recipient := &remoteRecipient{reportRecipient: reportRecipient{idleStubSession: idleStubSession{status: "idle"}, ids: make(chan string, 16)}, ctx: ctx, gate: gate, cleared: make(chan struct{}, 4)}
	ws := idleTestWorkspace(t, a, t.TempDir())
	idleTestRegister(t, a, store.AgentRecord{ID: "reader", Provider: "mock", Cwd: ws.Cwd, WorkspaceID: ws.WorkspaceID, LastStatus: "idle", CreatedAt: "2026-01-01T00:00:00Z"}, recipient)
	for _, srv := range []*Server{a, b} {
		rec := store.AgentRecord{ID: "worker", Provider: "mock", Cwd: t.TempDir(), LastStatus: "idle", ManualTitleSet: true, CreatedAt: "2026-01-01T00:00:00Z"}
		if srv == a {
			rec.WorkspaceID = ws.WorkspaceID
			rec.Cwd = ws.Cwd
		}
		if _, err := srv.commitNewAgent(rec, providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd, Model: "e2e-fast-stream", FeatureValues: map[string]any{"mockAssistantResponse": "result from " + srv.ServerID()}})); err != nil {
			t.Fatal(err)
		}
	}
	cuts := make(chan string, 3)
	if drops > 0 {
		addr = dropReportReplies(t, addr, drops, cuts)
	}
	created := localRequest(t, ctx, owner, "hosts.add.request", map[string]any{"requestId": "add", "input": map[string]any{"connection": "tcp://" + addr}})
	f := &remoteFixture{
		ctx: ctx, local: a, remote: b, owner: owner, reader: reader, worker: worker,
		recipient: recipient, workspace: ws.WorkspaceID, home: home, cuts: cuts,
		registration: created["host"].(map[string]any)["registrationId"].(string),
	}
	f.online(t)
	return f
}

func (f *remoteFixture) online(t *testing.T) {
	t.Helper()
	waitForHost(t, f.ctx, f.owner, 0, func(h map[string]any) bool { return h["status"] == "online" && h["serverId"] == f.remote.ServerID() })
}

func (f *remoteFixture) edge(t *testing.T, server, action string, want bool) {
	t.Helper()
	req := map[string]any{"type": "agent.subscription.update.request", "requestId": "edge", "agentId": "reader", "targetAgentId": "worker", "action": action}
	if server != "" {
		req["targetServerId"] = server
	}
	sendSessionFrame(t, f.ctx, f.reader, req)
	for {
		_, data, err := f.reader.Read(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if out, ok := matchSessionFrame(data, "rpc_error", ""); ok {
			t.Fatal(action, server, out)
		}
		if out, ok := matchSessionFrame(data, "agent.subscription.update.response", ""); ok {
			if out["error"] != nil || out["subscribed"] != want || out["targetServerId"] != req["targetServerId"] {
				t.Fatal(action, server, out)
			}
			return
		}
	}
}

func TestRemoteSubscriptionIdentity(t *testing.T) {
	f := newRemoteFixture(t, 0, nil)
	id := f.remote.ServerID()
	for _, wrong := range []string{"unknown", f.local.ServerID()} {
		out := localRequest(t, f.ctx, f.reader, "agent.subscription.update.request", map[string]any{"requestId": "unknown", "agentId": "reader", "targetAgentId": "worker", "targetServerId": wrong, "action": "add"})
		if out["error"] == nil || out["subscribed"] != false {
			t.Fatal("wrong Host accepted", out)
		}
	}
	f.edge(t, id, "add", true)
	f.edge(t, "", "get", false)
	f.edge(t, "", "add", true)
	f.edge(t, id, "remove", false)
	f.edge(t, "", "get", true)
	f.edge(t, id, "get", false)
}

// Forward the actual Host protocol unchanged until the downstream daemon
// has produced a result. Lose that frame and the entire physical link.
func dropReportReplies(t *testing.T, addr string, n int32, cuts chan string) string {
	t.Helper()
	var remaining atomic.Int32
	remaining.Store(n)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		client, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		defer client.CloseNow()
		ctx, cancel := context.WithCancel(req.Context())
		upstream, _, err := websocket.Dial(ctx, "ws://"+addr+"/ws", nil)
		if err != nil {
			cancel()
			return
		}
		defer upstream.CloseNow()
		upstream.SetReadLimit(1 << 20)
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer cancel()
			for {
				kind, data, err := client.Read(ctx)
				if err != nil || upstream.Write(ctx, kind, data) != nil {
					return
				}
			}
		}()
		defer func() { cancel(); <-done }()
		for {
			kind, data, err := upstream.Read(ctx)
			if err != nil {
				return
			}
			if envelope, ok := matchSessionFrame(data, "hosts.route.frame", ""); ok {
				raw, _ := envelope["data"].(string)
				if result, ok := matchSessionFrame([]byte(raw), "agent.subscription.read.response", ""); ok && result["body"] != "" && remaining.Add(-1) >= 0 {
					cuts <- result["turn"].(string)
					return
				}
			}
			if client.Write(ctx, kind, data) != nil {
				return
			}
		}
	}))
	t.Cleanup(proxy.Close)
	return proxy.Listener.Addr().String()
}

func (f *remoteFixture) finish(t *testing.T, ws *websocket.Conn, text string) {
	t.Helper()
	out := localRequest(t, f.ctx, ws, "agent.message.send.request", map[string]any{"agentId": "worker", "requestId": "send", "text": text})
	if out["accepted"] != true {
		t.Fatal(out)
	}
	out = localRequest(t, f.ctx, ws, "agent.wait_for_finish.request", map[string]any{"agentId": "worker", "requestId": "finish", "timeoutMs": 3000})
	if out["status"] != "idle" {
		t.Fatal(out)
	}
}

func (f *remoteFixture) receipt(t *testing.T) string {
	t.Helper()
	select {
	case id := <-f.recipient.ids:
		for {
			out := localRequest(t, f.ctx, f.owner, "agent.message.get_delivery.request", map[string]any{"agentId": "reader", "messageId": id, "requestId": "receipt"})
			if out["status"] == "accepted" {
				return id
			}
			if out["status"] != "pending" {
				t.Fatal(out)
			}
		}
	case <-time.After(7 * time.Second):
		t.Fatal("no prompt to authorized recipient")
	}
	return ""
}

func TestRemoteSubscriptionLostReplies(t *testing.T) {
	f := newRemoteFixture(t, 2, nil)
	server := f.remote.ServerID()
	other := &idleStubSession{status: "idle"}
	idleTestRegister(t, f.remote, store.AgentRecord{ID: "reader", Provider: "mock", Cwd: t.TempDir(), LastStatus: "idle", CreatedAt: "2026-01-01T00:00:00Z"}, other)
	f.edge(t, "", "add", true)
	f.edge(t, server, "add", true)
	f.finish(t, f.worker, "remote result")
	var turn string
	for i := 0; i < 2; i++ {
		select {
		case key := <-f.cuts:
			if key == "" || i > 0 && key != turn {
				t.Fatal("different remote turn", key, turn)
			}
			turn = key
		case <-time.After(5 * time.Second):
			t.Fatal("missing settled remote response", i)
		}
	}
	f.receipt(t)
	f.edge(t, server, "get", true)
	f.finish(t, f.owner, "local result")
	f.receipt(t)
	got := f.recipient.promptedTexts()
	if prompts := other.promptedTexts(); len(prompts) > 0 {
		t.Fatal("wrong requester", prompts)
	}
	if len(got) != 2 || strings.Count(got[0], "result from "+server) != 1 || !strings.Contains(got[0], "Agent worker") || strings.Contains(got[1], server) {
		t.Fatalf("wanted remote once then local, got %q", got)
	}
}

type remoteRecipient struct {
	loseAck atomic.Bool
	reportRecipient
	ctx     context.Context
	gate    <-chan struct{}
	cleared chan struct{}
}

func (r *remoteRecipient) SetNextOptimisticMessageID(id string) {
	if id == "" {
		r.cleared <- struct{}{}
		return
	}
	r.ids <- id
	if r.gate != nil {
		select {
		case <-r.ctx.Done():
		case <-r.gate:
		}
	}
}

func TestRemoteSubscriptionWithdraw(t *testing.T) {
	for _, mode := range []string{"scope", "bridge", "remove", "offline"} {
		t.Run(mode, func(t *testing.T) {
			gate := make(chan struct{})
			f := newRemoteFixture(t, 0, gate)
			server := f.remote.ServerID()
			f.edge(t, "", "add", true)
			f.edge(t, server, "add", true)
			f.finish(t, f.worker, "remote result")
			select {
			case <-f.recipient.ids:
			case <-time.After(6 * time.Second):
				t.Fatal("no remote delivery reservation")
			}
			switch mode {
			case "scope":
				session := (&sessionScopeFixture{ctx: f.ctx, ownerWS: f.owner, scopedWS: f.reader}).sessionIDForOtherConnection(t)
				// Still allowed both local IDs. Reopening the scope must not revive
				// a remote edge that lost route access during provider preparation.
				for _, scope := range []any{map[string]any{"workspaceIds": []string{f.workspace}}, nil} {
					out := localRequest(t, f.ctx, f.owner, "access.session.set_scope.request", map[string]any{"requestId": "scope", "sessionId": session, "scope": scope})
					if out["updated"] != true {
						t.Fatal(out)
					}
				}
			case "bridge":
				out := localRequest(t, f.ctx, f.worker, "daemon.clients.list.request", map[string]any{"requestId": "list"})
				var link string
				for _, entry := range out["sessions"].([]any) {
					session := entry.(map[string]any)
					if session["servesHostLink"] == true {
						link = session["sessionId"].(string)
					}
				}
				if link == "" {
					t.Fatal("no Host link")
				}
				out = localRequest(t, f.ctx, f.worker, "access.session.set_scope.request", map[string]any{"requestId": "scope", "sessionId": link, "scope": map[string]any{"workspaceIds": []string{"other"}}})
				if out["updated"] != true {
					t.Fatal(out)
				}
			case "remove":
				localRequest(t, f.ctx, f.owner, "hosts.remove.request", map[string]any{"registrationId": f.registration, "requestId": "remove"})
			case "offline":
				f.enable(t, false)
				f.edge(t, server, "remove", false)
				f.enable(t, true)
				f.online(t)
			}
			close(gate)
			select {
			case <-f.recipient.cleared:
			case <-time.After(3 * time.Second):
				t.Fatal("stale batch retained", f.recipient.promptedTexts())
			}
			f.edge(t, server, "get", false)
			f.edge(t, "", "get", true)
			f.finish(t, f.worker, "later remote")
			f.finish(t, f.owner, "healthy local")
			f.receipt(t)
			got := f.recipient.promptedTexts()
			if len(got) != 1 || !strings.Contains(got[0], "result from "+f.local.ServerID()) || strings.Contains(got[0], server) {
				t.Fatal(got)
			}
		})
	}
}

func (f *remoteFixture) enable(t *testing.T, enabled bool) {
	t.Helper()
	localRequest(t, f.ctx, f.owner, "hosts.update.request", map[string]any{"registrationId": f.registration, "requestId": "update", "patch": map[string]any{"enabled": enabled}})
	waitForHost(t, f.ctx, f.owner, 0, func(h map[string]any) bool { return h["enabled"] == enabled })
}

func (r *remoteRecipient) Prompt(ctx context.Context, text string, images []sdk.ImageContent) error {
	if err := r.idleStubSession.Prompt(ctx, text, images); err != nil {
		return err
	}
	if r.loseAck.Swap(false) {
		return context.DeadlineExceeded
	}
	return nil
}

func TestRemoteSubscriptionUnknownPrompt(t *testing.T) {
	f := newRemoteFixture(t, 0, nil)
	f.recipient.loseAck.Store(true)
	f.edge(t, f.remote.ServerID(), "add", true)
	f.finish(t, f.worker, "first turn")
	var id string
	select {
	case id = <-f.recipient.ids:
	case <-time.After(6 * time.Second):
		t.Fatal("missing prompt")
	}
	deadline := time.After(2 * time.Second)
	for len(f.recipient.promptedTexts()) == 0 {
		select {
		case <-deadline:
			t.Fatal("provider never saw prompt")
		case <-time.After(10 * time.Millisecond):
		}
	}
	caller, err := f.local.Store().GetAgent("reader")
	if err != nil || caller == nil {
		t.Fatal(err)
	}
	_ = f.reader.CloseNow()
	_ = f.owner.CloseNow()
	if err := f.local.Close(); err != nil {
		t.Fatal(err)
	}
	f.local = newFactoryTestServer(t, f.home)
	f.ctx, f.owner, f.reader = queueClients(t, f.local)
	f.recipient = &remoteRecipient{reportRecipient: reportRecipient{idleStubSession: idleStubSession{status: "idle"}, ids: make(chan string, 8)}, ctx: f.ctx, cleared: make(chan struct{}, 4)}
	idleTestRegister(t, f.local, *caller, f.recipient)
	f.local.StartAgentQueues()
	f.online(t)
	f.edge(t, f.remote.ServerID(), "get", true)
	f.finish(t, f.worker, "second turn")
	next := f.receipt(t)
	out := localRequest(t, f.ctx, f.owner, "agent.message.get_delivery.request", map[string]any{"agentId": "reader", "messageId": id, "requestId": "old"})
	got := f.recipient.promptedTexts()
	if next == id || out["status"] != "pending" || len(got) != 1 || strings.Count(got[0], "result from "+f.remote.ServerID()) != 1 {
		t.Fatal("uncertain prompt replayed or lost", out, got)
	}
}

func TestRemoteSubscriptionLateBlocker(t *testing.T) {
	gate := make(chan struct{})
	f := newRemoteFixture(t, 0, gate)
	f.edge(t, f.remote.ServerID(), "add", true)
	f.finish(t, f.worker, "remote result")
	select {
	case <-f.recipient.ids:
	case <-time.After(6 * time.Second):
		t.Fatal("no remote delivery reservation")
	}
	parent := "worker"
	idleTestRegister(t, f.remote, store.AgentRecord{ID: "late", Provider: "mock", ParentAgentID: &parent, Cwd: t.TempDir(), LastStatus: "running"}, &idleStubSession{status: "running", turnID: "busy"})
	close(gate)
	select {
	case <-f.recipient.cleared:
	case <-time.After(3 * time.Second):
		t.Fatal("delivered before remote child settled", f.recipient.promptedTexts())
	}
	if out := localRequest(t, f.ctx, f.worker, "agent.detach.request", map[string]any{"requestId": "detach", "agentId": "late"}); out["accepted"] != true {
		t.Fatal(out)
	}
	f.receipt(t)
	if got := f.recipient.promptedTexts(); len(got) != 1 || !strings.Contains(got[0], "result from "+f.remote.ServerID()) {
		t.Fatal(got)
	}
}

func TestRemoteSubscriptionLocalMCP(t *testing.T) {
	f := newRemoteFixture(t, 0, nil)
	c := scopedSubscriber(t, f.local, "reader")
	args := map[string]any{"agentId": "worker"}
	added := subscriberCall(t, c, "subscribe_agent", args)["subscription"].(map[string]any)
	server := f.remote.ServerID()
	f.edge(t, server, "add", true)
	list := subscriberCall(t, c, "list_agent_subscriptions", nil)["subscriptions"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["createdAt"] != added["createdAt"] {
		t.Errorf("remote registration changed local subscription: %v, want %v", list, added)
	}
	if !subscriberCall(t, c, "unsubscribe_agent", args)["unsubscribed"].(bool) {
		t.Fatal("local unsubscribe failed")
	}
	f.edge(t, server, "get", true)
	if err := f.local.discardCreationSubscription("reader", *f.local.subscriptionAgent("worker")); err != nil {
		t.Fatal(err)
	}
	f.edge(t, server, "get", true)
	if got := subscriberCall(t, c, "list_agent_subscriptions", nil)["subscriptions"].([]any); len(got) != 0 {
		t.Fatal(got)
	}
}
