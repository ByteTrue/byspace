package main_test

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestScriptDiscovery(t *testing.T) {
	f := newWorktreeFixture(t)
	f.write("paseo.json", `{"scripts":{"legacy":{"command":"echo old"}}}`)
	f.write("byspace.json", `{"scripts":{"web":{"type":"service","command":"echo hello","port":8181},"missing":{},"build":{"command":"echo build"}}}`)
	w := f.create(record{"kind": "directory", "path": f.root})
	got := rpc(t, f.c, record{"type": "workspace.script.list.request", "workspaceId": w["id"]}, "workspace.script.list.response")
	rows := got["scripts"].([]any)
	if len(rows) != 2 || rows[0].(record)["type"] != "script" || rows[1].(record)["port"] != float64(8181) || rows[1].(record)["lifecycle"] != "stopped" {
		t.Fatal(got)
	}
	config := rpc(t, f.c, record{"type": "read_project_config_request", "repoRoot": f.root}, "read_project_config_response")
	if config["ok"] != true || config["revision"] == nil {
		t.Fatal(config)
	}
	if other := rpc(t, f.c, record{"type": "read_project_config_request", "repoRoot": t.TempDir()}, "read_project_config_response"); other["ok"] != false {
		t.Fatal(other)
	}
}

func (f *worktreeFixture) approve(name string) {
	f.Helper()
	review := f.ok("script", "review", name, "--cwd", f.root)
	f.ok("script", "approve", name, review["revision"].(string), "--cwd", f.root)
}
func TestScriptRun(t *testing.T) {
	command := "echo work-$BYSPACE_SCRIPTNAME; exit 7"
	if runtime.GOOS == "windows" {
		command = "echo work-%BYSPACE_SCRIPTNAME% & exit /b 7"
	}
	f := newWorktreeFixture(t)
	f.write("byspace.json", fmt.Sprintf(`{"scripts":{"hello":{"command":%q}}}`, command))
	w := f.create(record{"kind": "directory", "path": f.root})
	req := record{"type": "workspace.script.start.request", "workspaceId": w["id"], "scriptName": "hello"}
	if v := rpc(t, f.c, req, "workspace.script.start.response"); v["error"] == nil {
		t.Fatal(v)
	}
	f.approve("hello")
	started := rpc(t, f.c, req, "workspace.script.start.response")
	if started["error"] != nil {
		t.Fatal(started)
	}
	id := started["script"].(record)["terminalId"].(string)
	for deadline := time.Now().Add(6 * time.Second); ; {
		row := f.ok("script", "ls", "--workspace", w["id"].(string))["scripts"].([]any)[0].(record)
		if row["lifecycle"] == "stopped" && row["exitCode"] == float64(7) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(row)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if v := f.ok("terminal", "capture", id); !strings.Contains(v["lines"].([]any)[0].(string), "work-hello") {
		t.Fatal(v)
	}
	f.write("byspace.json", `{"scripts":{"hello":{"command":"echo changed"}}}`)
	if e := f.cmd("script", "start", "hello", "--cwd", f.root).Run(); e == nil {
		t.Fatal("changed script ran")
	}
	f.addr = f.ok("restart")["listen"].(string)
	if v := f.ok("terminal", "capture", id); !strings.Contains(v["lines"].([]any)[0].(string), "work-hello") {
		t.Fatal(v)
	}
}

func TestScriptService(t *testing.T) {
	command := "echo $HOST/$BYSPACE_PORT/$BYSPACE_SERVICE_WEB_PORT; read input"
	if runtime.GOOS == "windows" {
		command = "echo %HOST%/%BYSPACE_PORT%/%BYSPACE_SERVICE_WEB_PORT%& pause"
	}
	f := newWorktreeFixture(t)
	held, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer held.Close()
	port := held.Addr().(*net.TCPAddr).Port
	f.write("byspace.json", fmt.Sprintf(`{"worktree":{"servicePorts":{"range":"%d-%d"}},"scripts":{"web":{"type":"service","command":%q}}}`, port, port, command))
	w := f.create(record{"kind": "directory", "path": f.root})
	f.approve("web")
	if e := f.cmd("script", "start", "web", "--cwd", f.root).Run(); e == nil {
		t.Fatal("port conflict ignored")
	}
	held.Close()
	r := f.ok("script", "start", "web", "--cwd", f.root)
	if r["lifecycle"] != "running" || r["port"] != float64(port) {
		t.Fatal(r)
	}
	id := r["terminalId"].(string)
	defer f.cmd("terminal", "kill", id).Run()
	if output := f.ok("terminal", "capture", id); output["lines"].([]any)[0] != fmt.Sprintf("127.0.0.1/%d/%d", port, port) {
		t.Fatal(output)
	}
	t.Log(r)
	if v := rpc(t, f.c, record{"type": "workspace.script.stop.request", "workspaceId": w["id"], "scriptName": "web"}, "workspace.script.stop.response"); v["error"] != nil || v["script"].(record)["lifecycle"] != "stopped" {
		t.Fatal(v)
	}
	again := f.ok("script", "start", "web", "--cwd", f.root)
	if again["terminalId"] == id {
		t.Fatal(again)
	}
	f.ok("script", "stop", "web", "--cwd", f.root)
	f.ok("script", "revoke", "web", "--cwd", f.root)
	if e := f.cmd("script", "start", "web", "--cwd", f.root).Run(); e == nil {
		t.Fatal("revoked grant reused")
	}
}

func TestScriptTerminalClosePublishesStop(t *testing.T) {
	command := "read input"
	if runtime.GOOS == "windows" {
		command = "pause"
	}
	f := newWorktreeFixture(t)
	f.write("byspace.json", fmt.Sprintf(`{"scripts":{"web":{"type":"service","command":%q}}}`, command))
	w := f.create(record{"kind": "directory", "path": f.root})
	f.approve("web")
	for _, action := range []string{"kill", "close", "cli"} {
		t.Log(action)
		run := rpc(t, f.c, record{"type": "start_workspace_script_request", "workspaceId": w["id"], "scriptName": "web"}, "start_workspace_script_response")
		id, ok := run["terminalId"].(string)
		if !ok {
			t.Fatal(run)
		}
		defer f.cmd("terminal", "kill", id).Run()
		observer := f.connect()
		sub := rpc(t, observer, record{"type": "session.events.set_subscription.request", "events": []string{"script_status_update"}}, "session.events.set_subscription.response")
		switch action {
		case "kill":
			if got := rpc(t, f.c, record{"type": "kill_terminal_request", "terminalId": id}, "kill_terminal_response"); got["success"] != true {
				t.Fatal(got)
			}
		case "close":
			rpc(t, f.c, record{"type": "close_items_request", "agentIds": []string{}, "terminalIds": []string{id}}, "close_items_response")
		case "cli":
			f.ok("terminal", "kill", id)
		}
		// The desktop schedules a restart only after observing a stopped script.
		observer.SetReadDeadline(time.Now().Add(4 * time.Second))
		for {
			msg := receive(t, observer)["message"].(record)
			payload := msg["payload"].(record)
			if msg["type"] != "script_status_update" || payload["subscriptionId"] != sub["subscriptionId"] || payload["workspaceId"] != w["id"] {
				t.Fatal(msg)
			}
			row := payload["scripts"].([]any)[0].(record)
			if row["lifecycle"] == "stopped" && row["terminalId"] == nil && row["port"] == nil {
				break
			}
		}
		observer.Close()
	}
	f.addr = f.ok("restart")["listen"].(string)
	row := f.ok("script", "ls", "--cwd", f.root)["scripts"].([]any)[0].(record)
	if row["terminalId"] != nil || row["lifecycle"] != "stopped" {
		t.Fatal("closed script returned after restart", row)
	}
}

func TestScriptWorktreeLifecycle(t *testing.T) {
	config := `{"worktree":{"setup":["echo first; echo ready > prepared","read value < prepared && echo $value-$BYSPACE_WORKTREE_PORT"],"teardown":"echo clean; exit 9"}}`
	if runtime.GOOS == "windows" {
		config = `{"worktree":{"setup":["echo first& echo ready>prepared","@echo off& for /f %i in (prepared) do echo %i-%BYSPACE_WORKTREE_PORT%"],"teardown":"echo clean& exit /b 9"}}`
	}
	f := newWorktreeFixture(t)
	f.write("byspace.json", config)
	f.git("add", "byspace.json")
	f.git("commit", "-m", "fixture")
	w := f.create(record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "setup"})
	status := func() record {
		v := rpc(t, f.c, record{"type": "workspace_setup_status_request", "workspaceId": w["id"]}, "workspace_setup_status_response")
		return v["snapshot"].(record)
	}
	if got := status(); got["status"] != "blocked" {
		t.Fatal(got)
	}
	f.approve("@setup")
	f.approve("@teardown")
	req := record{"type": "workspace.setup.run.request", "workspaceId": w["id"]}
	if got := rpc(t, f.c, req, "workspace.setup.run.response"); got["started"] != true {
		t.Fatal(got)
	}
	for deadline := time.Now().Add(4 * time.Second); ; {
		v := status()
		if v["status"] == "completed" {
			t.Log(v)
			detail := v["detail"].(record)
			commands := detail["commands"].([]any)
			port, _ := detail["port"].(float64)
			if len(commands) != 2 || port <= 0 || strings.TrimSpace(commands[1].(record)["log"].(string)) != fmt.Sprintf("ready-%.0f", port) {
				t.Fatal(v)
			}
			break
		}
		if v["status"] != "running" || time.Now().After(deadline) {
			t.Fatal(v)
		}
		time.Sleep(30 * time.Millisecond)
	}
	if got := rpc(t, f.c, req, "workspace.setup.run.response"); got["started"] != false {
		t.Fatal(got)
	}
	f.addr = f.ok("restart")["listen"].(string)
	f.c = f.connect()
	if got := status(); got["status"] != "completed" {
		t.Fatal(got)
	}
	got := f.archive(w["id"], true)
	t.Log(got)
	if got["directoryLeftBehind"] == nil || got["removedDirectory"] == true {
		t.Fatal(got)
	}
	if b, e := os.ReadFile(filepath.Join(w["workspaceDirectory"].(string), "prepared")); e != nil || strings.ReplaceAll(string(b), "\r\n", "\n") != "ready\n" {
		t.Fatal(e)
	}
}

func TestScriptSetupApprovedAtCreation(t *testing.T) {
	config := `{"worktree":{"setup":["echo boot","exit 4","echo skipped"],"teardown":"echo cleaned"}}`
	if runtime.GOOS == "windows" {
		config = `{"worktree":{"setup":["echo boot","exit /b 4","echo skipped"],"teardown":"echo cleaned"}}`
	}
	f := newWorktreeFixture(t)
	f.write("byspace.json", config)
	f.git("add", "byspace.json")
	f.git("commit", "-m", "fixture")
	f.approve("@setup")
	f.approve("@teardown")
	w := f.create(record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "setup"})
	id := w["id"].(string)
	for deadline := time.Now().Add(6 * time.Second); ; {
		state := f.ok("script", "status", "@setup", "--workspace", id)["snapshot"].(record)
		if state["status"] == "failed" {
			commands := state["detail"].(record)["commands"].([]any)
			if len(commands) != 2 || commands[1].(record)["exitCode"] != float64(4) {
				t.Fatal(state)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(state)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if v := f.archive(id, true); v["removedDirectory"] != true {
		t.Fatal(v)
	}
	clean := f.ok("script", "status", "@teardown", "--workspace", id)["snapshot"].(record)
	if clean["status"] != "completed" || strings.ReplaceAll(clean["detail"].(record)["commands"].([]any)[0].(record)["log"].(string), "\r\n", "\n") != "cleaned\n" {
		t.Fatal(clean)
	}
	t.Log(clean)
}

func TestScriptPeerPlan(t *testing.T) {
	apiCommand, uiCommand := "echo $BYSPACE_SERVICE_UI_PORT; read x", "echo $BYSPACE_SERVICE_API_PORT; read x"
	if runtime.GOOS == "windows" {
		apiCommand, uiCommand = "echo %BYSPACE_SERVICE_UI_PORT%& pause", "echo %BYSPACE_SERVICE_API_PORT%& pause"
	}
	f := newWorktreeFixture(t)
	f.write("byspace.json", fmt.Sprintf(`{"scripts":{"api":{"type":"service","command":%q},"ui":{"type":"service","command":%q}}}`, apiCommand, uiCommand))
	f.create(record{"kind": "directory", "path": f.root})
	f.approve("api")
	f.approve("ui")
	start := func(name string) record {
		r := f.ok("script", "start", name, "--cwd", f.root)
		t.Cleanup(func() { f.cmd("terminal", "kill", r["terminalId"].(string)).Run() })
		return r
	}
	api := start("api")
	ui := start("ui")
	for _, pair := range [][2]record{{api, ui}, {ui, api}} {
		got := f.ok("terminal", "capture", pair[0]["terminalId"].(string))
		if got["lines"].([]any)[0] != fmt.Sprint(pair[1]["port"]) {
			t.Fatal(got, pair)
		}
	}
	f.write("byspace.json", "{")
	if r := f.ok("script", "stop", "api", "--cwd", f.root); r["lifecycle"] != "stopped" {
		t.Fatal(r)
	}
}

func TestScriptPortHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	f := newWorktreeFixture(t)
	held, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := held.Addr().(*net.TCPAddr).Port
	held.Close()
	helper := filepath.Join(f.root, "allocate")
	f.write("allocate", fmt.Sprintf("#!/bin/sh\n[ \"$1/$2/$3/$4\" = \"web/$BYSPACE_WORKSPACE_ID/$BYSPACE_BRANCH_NAME/$BYSPACE_WORKTREE_PATH\" ] && echo %d\n", port))
	if e := os.Chmod(helper, 0700); e != nil {
		t.Fatal(e)
	}
	f.write("byspace.json", fmt.Sprintf(`{"worktree":{"servicePorts":{"portScript":%q}},"scripts":{"web":{"type":"service","command":"echo ready; read x"}}}`, helper))
	f.create(record{"kind": "directory", "path": f.root})
	f.approve("web")
	if e := f.cmd("script", "start", "web", "--cwd", f.root).Run(); e == nil {
		t.Fatal("unapproved allocator ran")
	}
	f.approve("@port")
	v := f.ok("script", "start", "web", "--cwd", f.root)
	if v["port"] != float64(port) {
		t.Fatal(v)
	}
	f.ok("script", "stop", "web", "--cwd", f.root)
	f.write("allocate", fmt.Sprintf("#!/bin/sh\necho %d\n", port))
	if e := f.cmd("script", "start", "web", "--cwd", f.root).Run(); e == nil {
		t.Fatal("changed allocator ran")
	}
}

func TestScriptServiceArchive(t *testing.T) {
	f := newWorktreeFixture(t)
	command := "exec ./service.exe"
	if runtime.GOOS == "windows" {
		command = ".\\service.exe"
	}
	if b, err := exec.Command("go", "build", "-o", filepath.Join(f.root, "service.exe"), "./testdata/service").CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	f.write("byspace.json", fmt.Sprintf(`{"scripts":{"demo":{"type":"service","command":%q}}}`, command))
	w := f.create(record{"kind": "directory", "path": f.root})
	f.approve("demo")
	started := f.ok("script", "start", "demo", "--cwd", f.root)
	id := started["terminalId"].(string)
	defer f.cmd("terminal", "kill", id).Run()
	for deadline := time.Now().Add(6 * time.Second); ; {
		v := f.ok("script", "ls", "--cwd", f.root)["scripts"].([]any)[0].(record)
		if v["health"] == "healthy" {
			t.Log(v)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(v)
		}
		time.Sleep(150 * time.Millisecond)
	}
	f.c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if got := f.archive(w["id"], true); got["error"] != nil {
		t.Fatal(got)
	}
	listener, e := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%.0f", started["port"]))
	if e != nil {
		t.Fatal(e)
	}
	listener.Close()
	if v := rpc(t, f.c, record{"type": "workspace.archive.undo.request", "workspaceId": w["id"]}, "workspace.archive.undo.response"); v["error"] != nil {
		t.Fatal(v)
	}
	if v := f.ok("script", "ls", "--cwd", f.root)["scripts"].([]any)[0].(record); v["lifecycle"] != "stopped" || v["terminalId"] != nil {
		t.Fatal(v)
	}
}

func TestScriptApprovedWorktreeTerminal(t *testing.T) {
	config := `{"worktree":{"setup":"echo ready > prepared","terminals":[{"name":"Fixture","command":"read value < prepared && echo $value-$BYSPACE_BRANCH_NAME; read x"}]}}`
	if runtime.GOOS == "windows" {
		config = `{"worktree":{"setup":"echo ready>prepared","terminals":[{"name":"Fixture","command":"@echo off& for /f %i in (prepared) do echo %i-%BYSPACE_BRANCH_NAME%& pause"}]}}`
	}
	f := newWorktreeFixture(t)
	f.write("byspace.json", config)
	f.git("add", "byspace.json")
	f.git("commit", "-m", "fixture")
	f.approve("@setup")
	f.approve("@terminals")
	w := f.create(record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "custom"})
	id := w["id"].(string)
	for deadline := time.Now().Add(16 * time.Second); ; {
		list := f.ok("terminal", "ls", "--workspace", id)["terminals"].([]any)
		if len(list) > 0 {
			if len(list) != 1 || list[0].(record)["name"] != "Fixture" {
				t.Fatal(list)
			}
			term := list[0].(record)["id"].(string)
			defer f.cmd("terminal", "kill", term).Run()
			if got := f.ok("terminal", "capture", term)["lines"].([]any)[0]; got != "ready-custom" {
				t.Fatal(got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(list)
		}
		time.Sleep(80 * time.Millisecond)
	}
	f.c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if result := f.archive(id, true); result["removedDirectory"] != true {
		t.Fatal(result)
	}
}

// A caller can wait longer than the owner socket's read timeout. Two bounded
// peer allocations must still deliver the second allocator's actual error.
func TestScriptSlowPeerFailure(t *testing.T) {
	if runtime.GOOS == "windows" || testing.Short() {
		t.Skip("slow POSIX port allocation fixture")
	}
	f := newWorktreeFixture(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	f.write("allocate", fmt.Sprintf("#!/bin/sh\n/bin/sleep 6\nif [ -f attempted ]; then echo invalid; else : > attempted; echo %d; fi\n", port))
	helper := filepath.Join(f.root, "allocate")
	if err := os.Chmod(helper, 0700); err != nil {
		t.Fatal(err)
	}
	f.write("byspace.json", fmt.Sprintf(`{"worktree":{"servicePorts":{"portScript":%q}},"scripts":{"api":{"type":"service","command":"exit 1"},"ui":{"type":"service","command":"exit 1"}}}`, helper))
	f.create(record{"kind": "directory", "path": f.root})
	f.approve("@port")
	f.approve("api")
	out, err := f.cmd("--timeout", "45", "script", "start", "api", "--cwd", f.root).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "portScript must print one TCP port") {
		t.Fatalf("missing allocator error: %v %s", err, out)
	}
}
