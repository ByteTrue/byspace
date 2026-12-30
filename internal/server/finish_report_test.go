package server

import (
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestFinishDirectReport(t *testing.T) {
	s, ts, _, _ := newMCPToolTestServer(t, t.TempDir())
	ws := idleTestWorkspace(t, s, t.TempDir())
	parent := idleTestAgentRecord(ws, newAgentID(), "mock", time.Now())
	parent.ManualTitleSet = true
	received := &idleStubSession{}
	idleTestRegister(t, s, parent, received)
	rec := idleTestAgentRecord(ws, newAgentID(), "mock", time.Now())
	rec.ParentAgentID = &parent.ID
	sess := &idleStubSession{}
	mp := idleTestRegister(t, s, rec, sess)
	token, err := s.issueAgentMCPToken(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	client, closeClient := connectMCPToolClient(t, ts.URL+agentMCPEndpointPath, token)
	defer closeClient()
	for index, id := range []string{"report", "continued", "error"} {
		if _, ok := s.commitTurnStart(mp, rec.ID, int64(index), id, rec.CreatedAt, false); !ok {
			t.Fatal("start", id)
		}
		if index == 0 {
			status, value := callMCPTool(t, client, "get_agent_status", map[string]any{"agentId": parent.ID})
			if status.IsError || mcpMapStringAny(value["snapshot"])["waitingOn"] != float64(1) {
				t.Fatalf("awaited child: %v, tool error: %v", mcpMapStringAny(value["snapshot"])["waitingOn"], status.IsError)
			}
		}
		result, out := callMCPTool(t, client, "send_agent_prompt", map[string]any{"agentId": parent.ID, "prompt": "report for " + id, "activeTurnBehavior": "steer"})
		if result.IsError || out["success"] != true {
			t.Fatal(out, mcpErrorText(result))
		}
		sess.mu.Lock()
		sess.timeline = append(sess.timeline, sdk.TimelineEntry{TurnID: id, Item: sdk.TimelineItem{Type: "tool_call", Name: "mcp__byspace__send_agent_prompt", Status: "completed"}})
		if id == "continued" {
			sess.timeline = append(sess.timeline, sdk.TimelineEntry{TurnID: id, Item: sdk.TimelineItem{Type: "tool_call", Name: "read_file"}})
		}
		sess.mu.Unlock()
		end := turnEnd{seq: int64(index + 1), id: id, at: rec.CreatedAt, outcome: turnCompleted}
		if id == "error" {
			end.outcome = turnFailed
			end.problem = "failure after report"
		}
		if _, ok, err := s.settleTurn(mp, rec.ID, end); !ok || err != nil {
			t.Fatal(id, ok, err)
		}
		s.deliverAgentReports(t.Context(), parent.ID)
		got := received.promptedTexts()
		if len(got) != []int{1, 3, 5}[index] {
			t.Fatalf("after %s: %q", id, got)
		}
		if id == "error" && !strings.Contains(got[4], "failure after report") {
			t.Fatal(got)
		}
	}
}

func TestFinishRelay(t *testing.T) {
	s := newFactoryTestServer(t, t.TempDir())
	cwd := t.TempDir()
	ctx, desk, phone := queueClients(t, s)
	add := func(id string) (*managedAgent, *idleStubSession) {
		sess := &idleStubSession{}
		mp := idleTestRegister(t, s, store.AgentRecord{ID: id, Cwd: cwd, Provider: "mock", LastStatus: "idle"}, sess)
		return mp, sess
	}
	origin, a := add("origin")
	worker, b := add("worker")
	_, c := add("third")
	for _, edge := range [][2]string{{"worker", "origin"}, {"origin", "worker"}, {"third", "worker"}} {
		out := localRequest(t, ctx, desk, "agent.subscription.update.request", map[string]any{"requestId": "edge", "action": "add", "agentId": edge[0], "targetAgentId": edge[1]})
		if out["subscribed"] != true {
			t.Fatal(out)
		}
	}
	// An immediate provider callback may settle before Prompt returns.
	b.promptHook = func() {
		if _, ok := s.commitTurnStart(worker, "worker", 0, "reply", "", false); !ok {
			t.Fatal("start")
		}
		if _, ok, err := s.settleTurn(worker, "worker", turnEnd{id: "reply", seq: 1, outcome: turnCompleted}); !ok || err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.recordAgentReports(origin.recordSnapshot(), "one", finishReasonFinished); err != nil {
		t.Fatal(err)
	}
	s.deliverAgentReports(ctx, "worker")
	s.deliverAgentReports(ctx, "origin")
	s.deliverAgentReports(ctx, "third")
	if len(a.promptedTexts()) != 0 || len(c.promptedTexts()) != 1 {
		t.Fatalf("echo %q, third party %q", a.promptedTexts(), c.promptedTexts())
	}
	if out := localRequest(t, ctx, phone, "agent.subscription.update.request", map[string]any{"requestId": "edge", "action": "get", "agentId": "origin", "targetAgentId": "worker"}); out["subscribed"] != true {
		t.Fatal(out)
	}
}
