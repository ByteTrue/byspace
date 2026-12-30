package server

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func scopedSubscriber(t *testing.T, s *Server, id string) *mcp.ClientSession {
	t.Helper()
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	token, err := s.issueAgentMCPToken(id)
	if err != nil {
		t.Fatal(err)
	}
	client, closeClient := connectMCPToolClient(t, ts.URL+agentMCPEndpointPath, token)
	t.Cleanup(closeClient)
	return client
}

func subscriberCall(t *testing.T, c *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	res, out := callMCPTool(t, c, name, args)
	if res.IsError {
		t.Fatal(name, mcpErrorText(res))
	}
	return out
}

func TestMCPSubscriptionsCreate(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	s, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	top, done := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer done()
	rec := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), newAgentID(), "mock", time.Now())
	idleTestRegister(t, s, rec, &idleStubSession{})
	c := scopedSubscriber(t, s, rec.ID)
	for _, client := range []*mcp.ClientSession{top, c} {
		catalog, err := client.ListTools(t.Context(), &mcp.ListToolsParams{})
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, tool := range catalog.Tools {
			seen[tool.Name] = tool.InputSchema != nil && tool.OutputSchema != nil
		}
		for _, name := range []string{"subscribe_agent", "unsubscribe_agent", "list_agent_subscriptions", "subscribe_change_request", "unsubscribe_change_request"} {
			if seen[name] != (client == c) {
				t.Errorf("wrong catalog for %s", name)
			}
		}
	}
	want := map[string]bool{}
	for i, args := range []map[string]any{{}, {"subscribe": false}, {"detached": true}, {"detached": true, "subscribe": true}} {
		args["title"] = "Fixture"
		args["provider"] = "mock/ten-second-stream"
		args["initialPrompt"] = "work"
		out := subscriberCall(t, c, "create_agent", args)
		if out["subscribed"] != (i == 0 || i == 3) || out["detached"] != (i >= 2) {
			t.Fatalf("case %d subscribed=%v detached=%v", i, out["subscribed"], out["detached"])
		}
		child, _ := s.store.GetAgent(out["agentId"].(string))
		if i == 0 || i == 3 {
			want[out["agentId"].(string)] = i == 0
		}
		if child == nil || (child.ParentAgentID == nil) != (i >= 2) {
			t.Fatal("wrong parent")
		}
	}
	list := subscriberCall(t, c, "list_agent_subscriptions", nil)["subscriptions"].([]any)
	for _, value := range list {
		row := value.(map[string]any)
		id := row["agentId"].(string)
		if bound, ok := want[id]; !ok || row["boundToParent"] != bound {
			t.Fatal(row)
		}
		delete(want, id)
	}
	if len(want) != 0 || len(list) != 2 {
		t.Fatal(list)
	}
}

func TestMCPSubscriptionsRestart(t *testing.T) {
	f, write := watchFixture(t)
	s := f.srv
	a, b := scopedSubscriber(t, s, "target"), scopedSubscriber(t, s, "peer")
	args := map[string]any{"agentId": "peer"}
	for _, invalid := range []map[string]any{{"agentId": "pee"}, {"agentId": "target"}, {"agentId": "peer", "serverId": "remote"}, {"agentId": "peer", "callerAgentId": "peer"}} {
		res, err := a.CallTool(t.Context(), &mcp.CallToolParams{Name: "subscribe_agent", Arguments: invalid})
		if err == nil && !res.IsError {
			t.Fatal(invalid)
		}
	}
	subscriberCall(t, a, "subscribe_agent", args)
	subscriberCall(t, a, "subscribe_agent", args)
	subscriberCall(t, b, "subscribe_agent", map[string]any{"agentId": "target"})
	const url = "https://github.com/example/fixture/pull/7"
	watch := map[string]any{"url": url}
	if res, _ := callMCPTool(t, a, "subscribe_change_request", map[string]any{"url": "https://github.com/other/repo/pull/7"}); !res.IsError {
		t.Fatal("foreign checkout")
	}
	for i, client := range []*mcp.ClientSession{a, b} {
		if out := subscriberCall(t, client, "subscribe_change_request", watch); out["subscribed"] != true || out["stale"] != (i == 1) {
			t.Fatal(out)
		}
	}
	write("status.json", `{"url":"https://github.com/example/fixture/pull/7","number":7,"title":"example","state":"merged","headRefOid":"abc123"}`)
	now := time.Now()
	if err := s.PollChangeWatches(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if out := subscriberCall(t, b, "unsubscribe_change_request", watch); out["removed"] != true {
		t.Fatal(out)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = newFactoryTestServer(t, s.HomeDir())
	sessions := map[string]*idleStubSession{}
	for _, id := range []string{"target", "peer"} {
		rec, err := s.Store().GetAgent(id)
		if err != nil || rec == nil {
			t.Fatal(err)
		}
		sessions[id] = &idleStubSession{status: "idle"}
		idleTestRegister(t, s, *rec, sessions[id])
	}
	a, b = scopedSubscriber(t, s, "target"), scopedSubscriber(t, s, "peer")
	check := func(c *mcp.ClientSession, want string) {
		t.Helper()
		list := subscriberCall(t, c, "list_agent_subscriptions", nil)["subscriptions"].([]any)
		if want == "" && len(list) == 0 {
			return
		}
		if len(list) != 1 || list[0].(map[string]any)["agentId"] != want {
			t.Fatal(list)
		}
	}
	check(a, "peer")
	peer, _ := s.store.GetAgent("peer")
	if _, err := s.recordAgentReports(*peer, "just-finished", finishReasonFinished); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		if out := subscriberCall(t, a, "unsubscribe_agent", args); out["unsubscribed"] != want {
			t.Fatal(out)
		}
	}
	s.deliverAgentReports(t.Context(), "target")
	if len(sessions["target"].promptedTexts()) != 0 {
		t.Fatal("withdrawn report delivered")
	}
	check(a, "")
	check(b, "target")
	for _, delay := range []time.Duration{31, 65} {
		if err := s.PollChangeWatches(t.Context(), now.Add(delay*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	ctx, ws, _ := queueClients(t, s)
	waitForEmptyQueue(t, ctx, ws)
	if got := sessions["target"].promptedTexts(); len(got) != 1 || strings.Count(got[0], "Change request merged.") != 1 || len(sessions["peer"].promptedTexts()) != 0 {
		t.Fatal(got)
	}

	// A replacement with the same ID must not inherit a durable relationship.
	rec, _ := s.store.GetAgent("target")
	rec.CreatedAt = time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	if err := s.store.UpsertAgent(*rec); err != nil {
		t.Fatal(err)
	}
	check(b, "")
	if res, _ := callMCPTool(t, b, "subscribe_agent", map[string]any{"agentId": "target"}); !res.IsError {
		t.Fatal("reused ID")
	}
	s.revokeAgentMCPTokenQuietly("peer")
	if res, err := b.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_agent_subscriptions", Arguments: map[string]any{}}); err == nil && !res.IsError {
		t.Fatal("revoked caller")
	}
}

func TestMCPSubscriptionsRelease(t *testing.T) {
	f, _ := watchFixture(t)
	s := f.srv
	sessions := map[string]*idleStubSession{}
	for _, id := range []string{"target", "peer"} {
		snap, _ := s.snapshotAgentRuntime(id)
		session := snap.runtime.session.(*idleStubSession)
		session.mu.Lock()
		session.status, session.turnID = "idle", ""
		session.mu.Unlock()
		sessions[id] = session
	}
	caller, observer := scopedSubscriber(t, s, "target"), scopedSubscriber(t, s, "peer")
	subscriberCall(t, observer, "subscribe_agent", map[string]any{"agentId": "target"})
	watch := map[string]any{"url": "https://github.com/example/fixture/pull/7"}
	subscriberCall(t, caller, "subscribe_change_request", watch)
	target, _ := s.store.GetAgent("target")
	if _, err := s.recordAgentReports(*target, "finished", finishReasonFinished); err != nil {
		t.Fatal(err)
	}
	s.deliverAgentReports(t.Context(), "peer")
	if len(sessions["peer"].promptedTexts()) != 0 {
		t.Fatal("released before unwatch")
	}
	subscriberCall(t, caller, "unsubscribe_change_request", watch)
	s.deliverAgentReports(t.Context(), "peer")
	s.deliverAgentReports(t.Context(), "peer")
	if got := sessions["peer"].promptedTexts(); len(got) != 1 || !strings.Contains(got[0], "Agent target") {
		t.Fatal(got)
	}
}
