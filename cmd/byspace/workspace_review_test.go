package main_test

import (
	"reflect"
	"testing"
)

func TestWorkspaceAttentionRoundTrip(t *testing.T) {
	f, c, other, id := conversation(t, "complete")
	s := waitAgentTool(t, other, id, "idle")["final"].(record)
	wid := s["workspaceId"]
	clear := func(target any) record {
		return rpc(t, c, record{"type": "workspace.clear_attention.request", "workspaceId": target}, "workspace.clear_attention.response")
	}
	if got := clear([]any{wid, "missing"}); got["success"] != false || !reflect.DeepEqual(got["clearedAgentIds"], []any{id}) {
		t.Fatal(got)
	}
	mark := rpc(t, c, record{"type": "workspace.mark_unread.request", "workspaceId": wid}, "workspace.mark_unread.response")
	if mark["markedAgentId"] != id || mark["success"] != true {
		t.Fatal(mark)
	}
	if got := rpc(t, other, record{"type": "fetch_agent_request", "agentId": id}, "fetch_agent_response"); got["agent"].(record)["requiresAttention"] != true {
		t.Fatal("reader stale")
	}
	if got := clear(wid); got["success"] != true || !reflect.DeepEqual(got["clearedAgentIds"], []any{id}) {
		t.Fatal(got)
	}
	if state := f.ok("workspace", "ls")["entries"].([]any)[0].(record)["status"]; state != "done" {
		t.Fatal(state)
	}
}

func TestWorkspaceBaseSelection(t *testing.T) {
	f := newWorktreeFixture(t)
	f.git("branch", "stable")
	w := f.create(record{"kind": "worktree", "cwd": f.root, "action": "branch-off", "branchName": "topic", "worktreeSlug": "base"})
	dir := w["workspaceDirectory"].(string)
	set := func(ref string) record {
		return rpc(t, f.c, record{"type": "workspace.base_branch.set.request", "workspaceId": w["id"], "baseRef": ref}, "workspace.base_branch.set.response")
	}
	if got := set("refs/heads/stable"); got["accepted"] != true || got["baseRef"] != "refs/heads/stable" {
		t.Fatal(got)
	}
	if got := set("refs/heads/absent"); got["accepted"] != false || got["error"] == nil {
		t.Fatal(got)
	}
	if got := f.checkout("checkout_status_request", dir, nil); got["comparisonBaseRef"] != "refs/heads/stable" {
		t.Fatal(got)
	}
	if got := f.git("-C", dir, "branch", "--show-current"); got != "topic" {
		t.Fatal(got)
	}
}
