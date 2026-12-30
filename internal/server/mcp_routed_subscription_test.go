package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func routedSubscription(t *testing.T, c *mcp.ClientSession, server string) map[string]any {
	t.Helper()
	out := subscriberCall(t, c, "subscribe_agent", map[string]any{"serverId": server, "agentId": "worker"})
	item := out["subscription"].(map[string]any)
	if item["serverId"] != server || item["agentId"] != "worker" || item["boundToParent"] != false || item["createdAt"] == "" {
		t.Fatal(item)
	}
	return item
}

// The loopback MCP catalog can take several seconds per request under
// the race detector. Keep the per-route and per-receipt deadlines intact.
func routedMCPFixture(t *testing.T, drops int32, gate <-chan struct{}) *remoteFixture {
	t.Helper()
	f := newRemoteFixture(t, drops, gate)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	f.ctx = ctx
	f.recipient.ctx = ctx
	return f
}

func TestMCPRoutedRecovery(t *testing.T) {
	f := routedMCPFixture(t, 2, nil)
	c := scopedSubscriber(t, f.local, "reader")
	server := f.remote.ServerID()
	local := map[string]any{"agentId": "worker"}
	subscriberCall(t, c, "subscribe_agent", local)
	first := routedSubscription(t, c, server)
	if again := routedSubscription(t, c, server); again["createdAt"] != first["createdAt"] {
		t.Fatal("duplicate admission")
	}
	f.finish(t, f.worker, "remote result")
	var turn string
	for range 2 {
		select {
		case key := <-f.cuts:
			if key == "" || turn != "" && key != turn {
				t.Fatal("lost cursor", turn, key)
			}
			turn = key
		case <-time.After(5 * time.Second):
			t.Fatal("no dropped reply")
		}
	}
	receipt := f.receipt(t)
	if receipt == "" {
		t.Fatal("missing acceptance receipt")
	}
	list := subscriberCall(t, c, "list_agent_subscriptions", nil)["subscriptions"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["serverId"] != nil || list[1].(map[string]any)["serverId"] != server {
		t.Fatal(list)
	}
	args := map[string]any{"agentId": "worker", "serverId": server}
	if out := subscriberCall(t, c, "unsubscribe_agent", args); out["unsubscribed"] != true || out["serverId"] != server {
		t.Fatal(out)
	}
	f.finish(t, f.owner, "local result")
	if f.receipt(t) == receipt {
		t.Fatal("reused receipt")
	}
	got := f.recipient.promptedTexts()
	if len(got) != 2 || strings.Count(got[0], "result from "+server) != 1 || !strings.Contains(got[1], "result from "+f.local.ServerID()) {
		t.Fatal(got)
	}
}

func TestMCPRoutedFence(t *testing.T) {
	gate := make(chan struct{})
	f := routedMCPFixture(t, 0, gate)
	server := f.remote.ServerID()
	c := scopedSubscriber(t, f.local, "reader")
	duplicate := *f.remote.subscriptionAgent("worker")
	duplicate.ID = "worker-two"
	idleTestRegister(t, f.remote, duplicate, &idleStubSession{})
	for _, args := range []map[string]any{{"agentId": "work", "serverId": server}, {"agentId": "worker", "serverId": ""}, {"agentId": "worker", "serverId": "unknown"}, {"agentId": "worker", "serverId": f.local.ServerID()}} {
		res, err := c.CallTool(f.ctx, &mcp.CallToolParams{Name: "subscribe_agent", Arguments: args})
		if err == nil && !res.IsError {
			t.Fatal(args)
		}
	}
	// Two registrations claiming one Host must not select the first.
	registry := f.local.connectedHosts
	registry.mu.Lock()
	original := registry.rows
	registry.rows = append(registry.rows, &storedConnectedHost{RegistrationID: "duplicate", ServerID: &server})
	registry.mu.Unlock()
	res, _ := callMCPTool(t, c, "subscribe_agent", map[string]any{"serverId": server, "agentId": "worker"})
	registry.mu.Lock()
	registry.rows = original
	registry.mu.Unlock()
	if !res.IsError {
		t.Fatal("ambiguous Host accepted")
	}
	routedSubscription(t, c, server)
	rec := *f.local.subscriptionAgent("reader")
	rec.ID = "other"
	other := &idleStubSession{}
	idleTestRegister(t, f.local, rec, other)
	control := scopedSubscriber(t, f.local, rec.ID)
	routedSubscription(t, control, server)
	f.finish(t, f.worker, "only for current grants")
	select {
	case <-f.recipient.ids:
	case <-time.After(6 * time.Second):
		t.Fatal("missing reservation")
	}
	f.local.revokeAgentMCPTokenQuietly("reader")
	replacement := scopedSubscriber(t, f.local, "reader")
	close(gate)
	select {
	case <-f.recipient.cleared:
	case <-time.After(3 * time.Second):
		t.Fatal("stale grant retained")
	}
	if got := subscriberCall(t, replacement, "list_agent_subscriptions", nil)["subscriptions"].([]any); len(got) != 0 {
		t.Fatal(got)
	}
	until := time.Now().Add(3 * time.Second)
	for len(other.promptedTexts()) == 0 && time.Now().Before(until) {
		time.Sleep(20 * time.Millisecond)
	}
	if len(other.promptedTexts()) != 1 || len(f.recipient.promptedTexts()) != 0 {
		t.Fatal("wrong recipient")
	}
	localRequest(t, f.ctx, f.owner, "hosts.remove.request", map[string]any{"registrationId": f.registration, "requestId": "remove"})
	if res, _ := callMCPTool(t, control, "subscribe_agent", map[string]any{"agentId": "worker", "serverId": server}); !res.IsError {
		t.Fatal("removed Host accepted")
	}
}

// Drop the MCP HTTP response after the real handler commits. A new
// transport must discover that admission without resubmitting the task.
func TestMCPRoutedAdmission(t *testing.T) {
	f := routedMCPFixture(t, 0, nil)
	server := f.remote.ServerID()
	token, err := f.local.issueAgentMCPToken("reader")
	if err != nil {
		t.Fatal(err)
	}
	var cut atomic.Bool
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cut.CompareAndSwap(true, false) {
			f.local.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
		f.local.ServeHTTP(w, r)
	}))
	defer endpoint.Close()
	c, closeClient := connectMCPToolClient(t, endpoint.URL+agentMCPEndpointPath, token)
	cut.Store(true)
	_, err = c.CallTool(f.ctx, &mcp.CallToolParams{Name: "subscribe_agent", Arguments: map[string]any{"agentId": "worker", "serverId": server}})
	closeClient()
	if err == nil || cut.Load() {
		t.Fatal("reply not lost")
	}
	recovered := scopedSubscriber(t, f.local, "reader")
	list := subscriberCall(t, recovered, "list_agent_subscriptions", nil)["subscriptions"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["serverId"] != server {
		t.Fatal(list)
	}
	f.finish(t, f.worker, "admitted once")
	id := f.receipt(t)
	f.local.recoverAgentReports()
	f.local.deliverAgentReports(f.ctx, "reader")
	if state, err := f.local.store.MessageDelivery("reader", id); err != nil || state != "accepted" || len(f.recipient.promptedTexts()) != 1 {
		t.Fatal("unexpected delivery after reconciliation", state, err)
	}
}
