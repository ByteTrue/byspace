package main_test

import (
	"testing"
	"time"
)

func TestScheduleLifecycle(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	create := record{"type": "schedule/create", "prompt": "  check  ", "name": " Alpha ", "cadence": record{"type": "cron", "expression": "0 9 * * *", "timezone": "Asia/Tokyo"}, "target": record{"type": "new-agent", "config": record{"provider": "codex", "cwd": t.TempDir()}}}
	s := rpc(t, c, create, "schedule/create/response")["schedule"].(record)
	id := s["id"].(string)
	next, e := time.Parse(time.RFC3339, s["nextRunAt"].(string))
	if e != nil || next.UTC().Hour() != 0 || s["name"] != "Alpha" || s["prompt"] != "check" {
		t.Fatal(s)
	}
	paused := rpc(t, c, record{"type": "schedule/pause", "scheduleId": id}, "schedule/pause/response")["schedule"].(record)
	if paused["nextRunAt"] != nil || paused["pausedAt"] == nil {
		t.Fatal(paused)
	}
	addr = f.ok("restart")["listen"].(string)
	c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	s = rpc(t, c, record{"type": "schedule/update", "scheduleId": id, "cadence": record{"type": "cron", "expression": "0 10 * * *"}}, "schedule/update/response")["schedule"].(record)
	if s["status"] != "paused" || s["cadence"].(record)["timezone"] != "Asia/Tokyo" {
		t.Fatal(s)
	}
	s = rpc(t, c, record{"type": "schedule/resume", "scheduleId": id}, "schedule/resume/response")["schedule"].(record)
	next, e = time.Parse(time.RFC3339, s["nextRunAt"].(string))
	if e != nil || next.UTC().Hour() != 1 || s["pausedAt"] != nil {
		t.Fatal(s)
	}
	rpc(t, c, record{"type": "schedule/delete", "scheduleId": id}, "schedule/delete/response")
	if got := rpc(t, c, record{"type": "schedule/list"}, "schedule/list/response"); len(got["schedules"].([]any)) != 0 {
		t.Fatal(got)
	}
}

func TestScheduleDispatch(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	req := record{"type": "schedule/create", "prompt": "complete", "cadence": record{"type": "cron", "expression": "0 9 * * *"}, "target": record{"type": "new-agent", "config": record{"provider": "codex", "cwd": t.TempDir()}}}
	s := rpc(t, c, req, "schedule/create/response")["schedule"].(record)
	id := s["id"]
	rpc(t, c, record{"type": "schedule/pause", "scheduleId": id}, "schedule/pause/response")
	run := func() record {
		got := rpc(t, c, record{"type": "schedule/run-once", "scheduleId": id}, "schedule/run-once/response")["schedule"].(record)
		if got["status"] != "paused" || got["nextRunAt"] != nil {
			t.Fatal(got)
		}
		runs := got["runs"].([]any)
		last := runs[len(runs)-1].(record)
		if last["status"] != "succeeded" || last["agentId"] == nil || last["workspaceId"] == nil {
			t.Fatal(last)
		}
		return last
	}
	first := run()
	if got := f.ok("workspace", "ls"); len(got["entries"].([]any)) != 0 {
		t.Fatal(got)
	}
	rpc(t, c, record{"type": "schedule/update", "scheduleId": id, "newAgentConfig": record{"archiveOnFinish": false}}, "schedule/update/response")
	second := run()
	if second["workspaceId"] == first["workspaceId"] || second["agentId"] == first["agentId"] {
		t.Fatal(second)
	}
	if got := f.ok("workspace", "ls"); len(got["entries"].([]any)) != 1 {
		t.Fatal(got)
	}
	req["maxRuns"], req["runOnCreate"] = 1, true
	s = rpc(t, c, req, "schedule/create/response")["schedule"].(record)
	for n := 0; n < 120; n++ {
		time.Sleep(30 * time.Millisecond)
		got := rpc(t, c, record{"type": "schedule/inspect", "scheduleId": s["id"]}, "schedule/inspect/response")["schedule"].(record)
		if got["status"] == "completed" {
			runs := got["runs"].([]any)
			if len(runs) != 1 || runs[0].(record)["scheduledFor"] != s["nextRunAt"] || runs[0].(record)["status"] != "succeeded" {
				t.Fatal(got)
			}
			return
		}
	}
	t.Fatal("immediate slot not dispatched")
}

func TestScheduleHeartbeat(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	a := rpc(t, c, record{"type": "agent.create.request", "config": record{"provider": "codex", "cwd": t.TempDir()}}, "agent.create.response")["agent"].(record)
	req := record{"type": "schedule/create", "target": record{"type": "self", "agentId": a["id"]}, "prompt": "complete", "cadence": record{"type": "cron", "expression": "0 9 * * *"}}
	s := rpc(t, c, req, "schedule/create/response")["schedule"].(record)
	rpc(t, c, record{"type": "schedule/update", "scheduleId": s["id"], "newAgentConfig": record{"archiveOnFinish": true}}, "rpc_error")
	live := rpc(t, c, record{"type": "heartbeat.live.sync.request", "args": record{}}, "heartbeat.live.sync.response")
	if len(live["snapshot"].(record)["items"].([]any)) != 1 {
		t.Fatal(live)
	}
	got := rpc(t, c, record{"type": "schedule/run-once", "scheduleId": s["id"]}, "schedule/run-once/response")["schedule"].(record)
	run := got["runs"].([]any)[0].(record)
	if run["status"] != "succeeded" || run["agentId"] != a["id"] || run["workspaceId"] != nil || got["nextRunAt"] != s["nextRunAt"] {
		t.Fatal(got)
	}
	entries := f.ok("agent", "logs", a["id"].(string))["entries"].([]any)
	if len(entries) != 1 || entries[0].(record)["item"].(record)["name"] != "heartbeat" {
		t.Fatal(entries)
	}
	if got := f.ok("workspace", "ls"); len(got["entries"].([]any)) != 1 {
		t.Fatal(got)
	}
	rpc(t, c, record{"type": "archive_agent_request", "agentId": a["id"]}, "agent_archived")
	got = rpc(t, c, record{"type": "schedule/inspect", "scheduleId": s["id"]}, "schedule/inspect/response")["schedule"].(record)
	if got["status"] != "completed" {
		t.Fatal(got)
	}
}

func TestScheduleCLI(t *testing.T) {
	f, addr := codexFixture(t)
	s := f.ok("schedule", "create", "complete", "--every", "15m", "--provider", "codex/isolated", "--cwd", t.TempDir(), "--name", "CLI")
	id := s["id"].(string)
	if s["cadence"].(record)["expression"] != "*/15 * * * *" {
		t.Fatal(s)
	}
	f.ok("schedule", "pause", id)
	f.ok("schedule", "update", id, "--cron", "15 8 * * *", "--timezone", "Europe/Berlin", "--no-archive-on-finish")
	f.ok("schedule", "resume", id)
	got := f.ok("schedule", "run-once", id)
	if got["runs"].([]any)[0].(record)["status"] != "succeeded" {
		t.Fatal(got)
	}
	f.ok("schedule", "delete", id)
	if f.cmd("heartbeat", "create", "check", "--cron", "0 2 * * *").Run() == nil {
		t.Fatal("missing caller")
	}
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	ag := rpc(t, c, record{"type": "agent.create.request", "config": record{"provider": "codex", "cwd": t.TempDir()}}, "agent.create.response")["agent"].(record)
	f.env = append(f.env, "BYSPACE_AGENT_ID="+ag["id"].(string))
	hb := f.ok("heartbeat", "create", "check", "--cron", "0 2 * * *")
	if hb["target"].(record)["agentId"] != ag["id"] {
		t.Fatal(hb)
	}
	if f.cmd("heartbeat", "update", hb["id"].(string), "--no-archive-on-finish").Run() == nil {
		t.Fatal("heartbeat inherited archive")
	}
	if len(f.ok("schedule", "ls")["schedules"].([]any)) != 0 {
		t.Fatal("mixed targets")
	}
	f.ok("heartbeat", "delete", hb["id"].(string))
}

func TestScheduleTool(t *testing.T) {
	f, a, b, parent := conversation(t, "complete")
	waitAgentTool(t, b, parent, "idle")
	args := record{"prompt": "complete", "cron": "0 1 * * *", "name": "check"}
	message(t, a, parent, "schedule-tool", toolPrompt("create_heartbeat", args), "queue")
	waitAgentTool(t, b, parent, "permission")
	if got := f.ok("schedule", "ls", "--all"); len(got["schedules"].([]any)) != 0 {
		t.Fatal(got)
	}
	answerTool(t, b, parent, "allow")
	out := settledToolResult(t, a, parent)
	if out["target"].(record)["agentId"] != parent {
		t.Fatal(out)
	}
	message(t, a, parent, "schedule-repeat", toolPrompt("create_heartbeat", args), "queue")
	answerTool(t, b, parent, "allow")
	if repeat := settledToolResult(t, a, parent); repeat["id"] != out["id"] {
		t.Fatal(repeat)
	}
	message(t, a, parent, "schedule-remove", toolPrompt("delete_heartbeat", record{"id": out["id"]}), "queue")
	answerTool(t, b, parent, "allow")
	if deleted := settledToolResult(t, a, parent); deleted["success"] != true {
		t.Fatal(deleted)
	}
}

func TestScheduleWorktree(t *testing.T) {
	f := worktreeWithProvider(t, true)
	f.c.SetReadDeadline(time.Now().Add(30 * time.Second))
	req := record{"type": "schedule/create", "target": record{"type": "new-agent", "config": record{"provider": "codex", "cwd": f.root, "isolation": "worktree"}}, "prompt": "wait for approval", "cadence": record{"type": "cron", "expression": "0 9 * * *"}, "runOnCreate": true, "maxRuns": 1}
	s := rpc(t, f.c, req, "schedule/create/response")["schedule"].(record)
	var run record
	for n := 0; n < 200; n++ {
		got := rpc(t, f.c, record{"type": "schedule/inspect", "scheduleId": s["id"]}, "schedule/inspect/response")["schedule"].(record)
		if runs := got["runs"].([]any); len(runs) != 0 {
			run = runs[0].(record)
			if run["agentId"] != nil || run["status"] == "failed" {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if run["status"] != "running" || run["agentId"] == nil {
		t.Fatal(run)
	}
	agent := waitAgentTool(t, f.c, run["agentId"].(string), "permission")["final"].(record)
	path := agent["cwd"].(string)
	if path == f.root {
		t.Fatal("unisolated")
	}
	other := f.create(record{"kind": "directory", "path": path})
	answerTool(t, f.c, run["agentId"].(string), "deny")
	for n := 0; n < 100; n++ {
		logs := rpc(t, f.c, record{"type": "schedule/logs", "scheduleId": s["id"]}, "schedule/logs/response")
		run = logs["runs"].([]any)[0].(record)
		if run["status"] != "running" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if run["status"] != "succeeded" || run["output"] != "Denied" {
		t.Fatal(run)
	}
	if got := f.ok("workspace", "ls")["entries"].([]any); len(got) != 1 || got[0].(record)["id"] != other["id"] {
		t.Fatal(got)
	}
	if removed := f.archive(other["id"], false); removed["removedDirectory"] != true {
		t.Fatal(removed)
	}
}
func TestScheduleRevocation(t *testing.T) {
	f, addr := codexFixture(t)
	c, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	s := rpc(t, c, record{"type": "schedule/create", "target": record{"type": "new-agent", "config": record{"provider": "codex", "cwd": t.TempDir()}}, "prompt": "complete", "cadence": record{"type": "cron", "expression": "0 9 * * *"}}, "schedule/create/response")["schedule"].(record)
	f.ok("access", "revoke", info["currentCredentialId"].(string))
	if f.cmd("schedule", "run-once", s["id"].(string)).Run() == nil {
		t.Fatal("revoked device executed")
	}
	got := f.ok("schedule", "inspect", s["id"].(string))
	if len(got["runs"].([]any)) != 0 || got["status"] != "completed" {
		t.Fatal(got)
	}
}
func TestScheduleFailedLaunch(t *testing.T) {
	f, _ := startPrivate(t)
	s := f.ok("schedule", "create", "complete", "--provider", "codex", "--cron", "0 9 * * *", "--cwd", t.TempDir(), "--no-archive-on-finish")
	got := f.ok("schedule", "run-once", s["id"].(string))
	run := got["runs"].([]any)[0].(record)
	if run["status"] != "failed" || run["error"] == nil || run["agentId"] != nil || run["workspaceId"] == nil {
		t.Fatal(run)
	}
	if rows := f.ok("workspace", "ls")["entries"].([]any); len(rows) != 0 {
		t.Fatal(rows)
	}
}

func TestScheduleInterrupted(t *testing.T) {
	f, _ := codexFixture(t)
	f.ok("daemon", "config", "set", "agents.resumeOnStartup", "true")
	s := f.ok("schedule", "create", "hold", "--provider", "codex", "--cron", "0 9 * * *", "--cwd", t.TempDir(), "--no-archive-on-finish", "--run-now", "--max-runs", "1")
	id := s["id"].(string)
	var agent string
	for n := 0; n < 80; n++ {
		logs := f.ok("schedule", "logs", id)["runs"].([]any)
		if len(logs) > 0 {
			agent, _ = logs[0].(record)["agentId"].(string)
			if agent != "" && f.ok("agent", "inspect", agent)["agent"].(record)["activeTurn"] != nil {
				break
			}
		}
		time.Sleep(60 * time.Millisecond)
	}
	if agent == "" {
		t.Fatal("did not dispatch")
	}
	f.ok("restart")
	got := f.ok("schedule", "inspect", id)
	runs := got["runs"].([]any)
	if got["status"] != "completed" || len(runs) != 1 || runs[0].(record)["status"] != "failed" {
		t.Fatal(got)
	}
	if logs := f.ok("agent", "logs", agent)["entries"].([]any); len(logs) != 1 {
		t.Fatal(logs)
	}
}
func TestScheduleHeartbeatBusy(t *testing.T) {
	_, a, b, id := conversation(t, "wait for approval")
	waitAgentTool(t, b, id, "permission")
	message(t, a, id, "held", "complete", "queue")
	s := rpc(t, a, record{"type": "schedule/create", "target": record{"type": "agent", "agentId": id}, "prompt": "complete", "cadence": record{"type": "cron", "expression": "0 9 * * *"}}, "schedule/create/response")["schedule"].(record)
	got := rpc(t, b, record{"type": "schedule/run-once", "scheduleId": s["id"]}, "schedule/run-once/response")["schedule"].(record)
	if got["runs"].([]any)[0].(record)["status"] != "failed" || len(queue(t, a, id)["items"].([]any)) != 1 {
		t.Fatal(got)
	}
	waitAgentTool(t, b, id, "permission")
}
