package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestAgentToolPolicyRefusesBeforeCreation(t *testing.T) {
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", "")
	f := newIdleFixture(t)
	configureStubFactoryProvider(t, f.srv.HomeDir(), "other", "codex")
	configureStubFactoryProvider(t, f.srv.HomeDir(), "open", "opencode")
	f.srv.store.SaveDaemonConfig(map[string]any{"agentProfiles": map[string]any{"Other": map[string]any{"provider": "other"}}})
	var launched atomic.Int32
	f.srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		launched.Add(1)
		return nil, fmt.Errorf("unexpected launch")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, directHelloGateURL(t, f.srv), "policy")
	const valid = `{"execution":"none"}`
	for _, tc := range []struct{ id, raw string }{
		{"null", "null"}, {"empty", "{}"}, {"wrong", `{"execution":42}`}, {"unknown", `{"execution":"secret-marker"}`},
		{"extra", `{"execution":"none","extra":true}`}, {"duplicate", `{"execution":"none","execution":"read-only"}`},
		{"deny", `{"preapproved":[],"unmatched":"deny"}`}, {"invalid", `{"preapproved":"bad","unmatched":"bogus"}`},
		{"native", `{"preapproved":[{"kind":"native","tool":"read"}]}`},
		{"mcp", `{"preapproved":[{"kind":"mcp","server":"synthetic","tool":"permitted"}]}`},
		{"mixed", `{"execution":"none","preapproved":[]}`},
		{"env", valid}, {"mcp-config", valid}, {"selection", valid}, {"open", valid}, {"alias", valid}, {"profile", valid}, {"joint", valid}, {"misplaced", valid}, {"override", valid},
	} {
		cfg := map[string]any{"provider": "pi", "cwd": f.cwd, "title": "Counter", "toolPolicy": json.RawMessage(tc.raw)}
		req := map[string]any{"requestId": tc.id, "workspaceId": f.ws.WorkspaceID, "initialPrompt": "count", "config": cfg}
		switch tc.id {
		case "env":
			req["env"] = map[string]string{"FIXTURE": "true"}
		case "mcp-config":
			cfg["mcpServers"] = map[string]any{"sample": map[string]any{"command": "synthetic"}}
		case "selection":
			delete(cfg, "toolPolicy")
			delete(cfg, "provider")
			req["launchSelection"] = map[string]any{"provider": "pi", "toolPolicy": json.RawMessage(tc.raw)}
		case "open":
			cfg["provider"] = "open"
		case "alias":
			cfg["provider"] = "other"
		case "profile":
			delete(cfg, "provider")
			req["agentProfile"] = "Other"
		case "joint":
			req["outputSchema"] = map[string]any{"type": "object"}
		case "override":
			t.Setenv("BYSPACE_PI_EXTENSION_PATH", "missing")
		case "misplaced":
			delete(cfg, "toolPolicy")
			req["toolPolicy"] = json.RawMessage(tc.raw)
		}
		p := localRequest(t, ctx, ws, "agent.create.request", req)
		problem, _ := p["error"].(string)
		if p["status"] != "agent_create_failed" || !strings.Contains(problem, "tool policy") || strings.Contains(problem, "secret-marker") {
			t.Errorf("%s: %v", tc.id, p)
		}
	}
	resume := localRequest(t, ctx, ws, "agent.resume.request", map[string]any{
		"requestId": "override-resume", "handle": map[string]any{"provider": "pi", "sessionId": "fixture"},
		"overrides": map[string]any{"toolPolicy": json.RawMessage(valid)},
	})
	if !strings.Contains(fmt.Sprint(resume["error"]), "tool policy") {
		t.Fatal(resume)
	}
	rows, err := f.srv.store.ListAgents()
	if err != nil || len(rows) != 0 || launched.Load() != 0 {
		t.Fatalf("agents=%d launches=%d err=%v", len(rows), launched.Load(), err)
	}
}

// This JSONL peer loads the actual per-session extension. The only effects are
// in-memory counters. Try every tool_call even when hidden from the active set.
const counterPiPeer = `
import {createInterface} from "node:readline";
import {appendFileSync} from "node:fs";
import {pathToFileURL} from "node:url";
const [log] = process.argv.slice(2);
const ext = process.argv.indexOf("--extension");
if(ext < 0) process.exit(0);
const handlers = [], commands = [];
let active = ["read","write","fixture_counter","READ"];
const ctx = {sessionManager:{getEntries:()=>[]},ui:{notify(){}}};
async function dispatch(event, input) {
  for(const [name,handler] of handlers) if(name===event && (await handler(input,ctx))?.block) return true;
  return false;
}
if(!process.argv.includes("--skip-guard")) {
  const activate = (await import(pathToFileURL(process.argv[ext+1]))).default;
  activate({
    on:(name,f)=>handlers.push([name,f]),
    registerCommand:(name,{description})=>commands.push({name,description,source:"extension"}),
    registerMcpServer(){}, getActiveTools:()=>active, setActiveTools:names=>{active=names}
  });
  await dispatch("session_start",{});
}
for await(const line of createInterface({input:process.stdin})) {
  const {id,type,message} = JSON.parse(line);
  if(type==="prompt") {
    if(message==="inactive") active = [];
    await dispatch("before_agent_start",{});
    if (message==="resume" && !process.argv.includes("--session")) throw new Error("missing native session");
    const calls = [];
    const tools = new Map(["read", "write", "fixture_counter", "READ"].map(name =>
      [name, () => calls.push(name)]
    ));
    for(const [toolName, execute] of tools) {
      if(!await dispatch("tool_call",{toolName,input:{path:"fixture"}})) execute();
    }
    appendFileSync(log, message+" "+active.join(",")+" / "+calls.join(",")+"\n");
  }
  console.log(JSON.stringify({type:"response",id,command:type,success:true,data:{commands}}));
}
`

func TestAgentToolPolicyPiRestart(t *testing.T) {
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", "")
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	script, log := filepath.Join(home, "counter.mjs"), filepath.Join(home, "effects")
	if err := os.WriteFile(script, []byte(counterPiPeer), 0600); err != nil {
		t.Fatal(err)
	}
	command := []any{node, script, log}
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{
		"providers":     map[string]any{"restricted": map[string]any{"enabled": true, "extends": "pi", "command": command}},
		"agentProfiles": map[string]any{"Reader": map[string]any{"provider": "restricted"}},
	}); err != nil {
		t.Fatal(err)
	}
	srv := newFactoryTestServer(t, home)
	workspace := idleTestWorkspace(t, srv, cwd)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, directHelloGateURL(t, srv), "counter")
	expect := func(want string) {
		t.Helper()
		waitForCondition(t, 3*time.Second, func() bool {
			data, _ := os.ReadFile(log)
			return strings.Count(string(data), "\n") >= strings.Count(want, "\n")
		}, "Pi counters")
		data, _ := os.ReadFile(log)
		if string(data) != want {
			t.Fatalf("effects %q want %q", data, want)
		}
	}
	create := func(id, execution string) map[string]any {
		t.Helper()
		cfg := map[string]any{"cwd": cwd, "title": "Counter"}
		if execution != "" {
			cfg["toolPolicy"] = map[string]any{"execution": execution}
		}
		return localRequest(t, ctx, ws, "agent.create.request", map[string]any{"workspaceId": workspace.WorkspaceID, "requestId": id, "agentProfile": "Reader", "config": cfg, "initialPrompt": id})
	}
	reader := create("first", "read-only")
	if reader["status"] != "agent_created" {
		t.Fatal(reader)
	}
	want := "first read / read\n"
	expect(want)
	if p := create("inactive", "read-only"); p["status"] != "agent_created" {
		t.Fatal(p)
	}
	want += "inactive  / \n"
	expect(want)
	if p := create("deny", "none"); p["status"] != "agent_created" {
		t.Fatal(p)
	}
	want += "deny  / \n"
	expect(want)
	if p := create("sibling", ""); p["status"] != "agent_created" {
		t.Fatal(p)
	}
	want += "sibling read,write,fixture_counter,READ / read,write,fixture_counter,READ\n"
	expect(want)
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	handle := idleTestWriteSessionFile(t, cwd)
	if _, saved, err := store.New(home).UpdateAgent(reader["agentId"].(string), func(rec *store.AgentRecord) bool {
		rec.Persistence = &store.AgentPersistenceHandle{Provider: rec.Provider, SessionID: "reader", NativeHandle: handle}
		return true
	}); err != nil || !saved {
		t.Fatalf("save fixture native session: %v", err)
	}
	srv = newFactoryTestServer(t, home)
	ws = dialOpenSession(t, ctx, directHelloGateURL(t, srv), "resume")
	p := localRequest(t, ctx, ws, "agent.message.send.request", map[string]any{"agentId": reader["agentId"], "requestId": "after", "messageId": "after", "text": "resume"})
	if p["accepted"] != true {
		t.Fatal(p)
	}
	want += "resume read / read\n"
	expect(want)
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"restricted": map[string]any{"command": append(command, "--skip-guard")}}}); err != nil {
		t.Fatal(err)
	}
	if p := create("missing", "none"); p["status"] != "agent_create_failed" || !strings.Contains(fmt.Sprint(p["error"]), "guard unavailable") {
		t.Fatal(p)
	}
	expect(want)
	rows, err := srv.store.ListAgents()
	if err != nil || len(rows) != 4 {
		t.Fatalf("expected four durable Agents after missing guard, got %d: %v", len(rows), err)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	configureStubFactoryProvider(t, home, "restricted", "codex")
	srv = newFactoryTestServer(t, home)
	var launches atomic.Int32
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		launches.Add(1)
		return nil, fmt.Errorf("unexpected launch")
	}
	ws = dialOpenSession(t, ctx, directHelloGateURL(t, srv), "drift")
	p = localRequest(t, ctx, ws, "agent.message.send.request", map[string]any{"agentId": reader["agentId"], "requestId": "drift", "messageId": "drift", "text": "drift"})
	if p["accepted"] == true || !strings.Contains(fmt.Sprint(p["error"]), "tool policy") || launches.Load() != 0 {
		t.Fatalf("changed alias: %v launches=%d", p, launches.Load())
	}
	expect(want)
}
