package pi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Set the Pi CLI and the pi-extensions-collection subagent extension paths to run the cross-repo
// contract against a live host: a real Pi loads the extension, a turn-limited child run and its
// Continuation Message produce the in-transcript records, and this reader turns them into the
// subagent rows the app shows. The reader never reads the extension's status.json, so the launch
// details and the completion notices are the whole contract.
func TestSubagentExtensionRPC(t *testing.T) {
	cli := os.Getenv("BYSPACE_TEST_PI_CLI")
	ext := os.Getenv("BYSPACE_TEST_SUBAGENT")
	if cli == "" || ext == "" {
		t.Skip("set BYSPACE_TEST_PI_CLI and BYSPACE_TEST_SUBAGENT")
	}
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", "")
	// Configure the turn limit via role frontmatter (ADR 0007 removes per-call maxTurns from the
	// subagent tool schema while remaining backward-compatible with older revisions of the extension).
	agentsDir := filepath.Join(dir, "agents")
	if err := os.MkdirAll(agentsDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "explore.md"), []byte("---\nmaxTurns: 1\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Children are a scripted stand-in for Pi: the launch writes the child transcript the way Pi
	// names it, then one assistant turn followed by a turn_start that the extension must refuse at
	// the explore role's maxTurns: 1. The process then waits to be killed, like a child that never settles on its own.
	child := filepath.Join(dir, "fake-pi.cjs")
	childSource := `
const fs = require("node:fs"), path = require("node:path");
const args = process.argv.slice(2);
const emit = (o) => process.stdout.write(JSON.stringify(o) + "\n");
if (args.includes("--session-id")) {
  const id = args[args.indexOf("--session-id") + 1];
  const folder = path.join(process.env.PI_CODING_AGENT_DIR, "sessions", "--" + process.cwd().replace(/^[/\\]/, "").replace(/[/\\:]/g, "-") + "--");
  fs.mkdirSync(folder, { recursive: true });
  fs.writeFileSync(path.join(folder, "test_" + id + ".jsonl"), "{}\n");
}
emit({ type: "agent_start" });
emit({ type: "message_end", message: { role: "assistant", content: [{ type: "text", text: "partial" }], usage: { input: 1, output: 1, cost: { total: 0 }, totalTokens: 2 } } });
setTimeout(() => emit({ type: "turn_start" }), 100);
process.stdin.resume();
`
	if err := os.WriteFile(child, []byte(childSource), 0600); err != nil {
		t.Fatal(err)
	}
	bridge, cleanup, err := WriteIntegrationExtension(ExtensionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	// The fixture calls the tools the way the model would and publishes each launch's real details
	// as a custom message, so the reader is fed data the extension produced, not hand-written maps.
	fixture := filepath.Join(dir, "fixture.ts")
	source := `
import register from EXTENSION;
export default function (pi) {
  // Load the real extension with its tool registrations captured instead of forwarded, so the
  // tools can be called directly here and then registered once, under this fixture's name.
  const tools = {};
  const proxy = new Proxy(pi, {
    get(target, prop) {
      if (prop === "registerTool") return (tool) => { tools[tool.name] = tool; };
      const value = target[prop];
      return typeof value === "function" ? value.bind(target) : value;
    },
  });
  register(proxy);
  for (const tool of Object.values(tools)) pi.registerTool(tool);
  let first = "";
  const publish = (result) => pi.sendMessage({ customType: "fixture-launch", display: false, content: "", details: result.details });
  pi.registerCommand("launch_fixture", {
    description: "Launch a turn-limited child",
    handler: async (_, ctx) => {
      const result = await tools.subagent.execute("call-1", { agent: "explore", task: "Read", description: "Read fixture", cwd: ctx.cwd }, undefined, undefined, ctx);
      first = result.details.id;
      publish(result);
    },
  });
  pi.registerCommand("continue_fixture", {
    description: "Continue the settled child",
    handler: async (_, ctx) => {
      publish(await tools.subagent_steer.execute("call-2", { id: first, message: "Continue remaining work" }, undefined, undefined, ctx));
    },
  });
}
`
	extPath, _ := json.Marshal(filepath.ToSlash(ext))
	if err := os.WriteFile(fixture, []byte(strings.Replace(source, "EXTENSION", string(extPath), 1)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := StartSession(LaunchOptions{Command: "node", Args: []string{cli, "--no-extensions"}, Cwd: dir, NoSession: true, // Only the bridge and the fixture go on the command line: the fixture loads the extension
		// itself, so its tools are registered once and are callable from the fixture.
		ExtensionPaths: []string{bridge, fixture}, Env: append(os.Environ(), "PI_CLI_JS="+child)})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var mu sync.Mutex
	var launches, notices []map[string]any
	s.proc.OnEvent(func(ev map[string]any) {
		// A custom message arrives as a message_end whose message has role "custom".
		if ev["type"] != "message_end" {
			return
		}
		msg, _ := ev["message"].(map[string]any)
		if msg["role"] != "custom" {
			return
		}
		details, _ := msg["details"].(map[string]any)
		if details == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch msg["customType"] {
		case "fixture-launch":
			launches = append(launches, details)
		case "subagent-notify":
			notices = append(notices, map[string]any{"details": details, "content": msg["content"]})
		}
	})
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				mu.Lock()
				t.Fatalf("timed out waiting for %s (launches=%d notices=%d)", what, len(launches), len(notices))
				mu.Unlock()
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	launchCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(launches)
	}
	noticeFor := func(id string) map[string]any {
		mu.Lock()
		defer mu.Unlock()
		for _, notice := range notices {
			if details, _ := notice["details"].(map[string]any); details["id"] == id {
				return notice
			}
		}
		return nil
	}
	launch := func(i int) map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return launches[i]
	}
	prompt := func(message string) {
		if _, err := s.proc.Request(ctx, map[string]any{"type": "prompt", "message": message}); err != nil {
			t.Fatal(err)
		}
	}
	// Pi reports a call as tool_execution_start (which carries the args) and then
	// tool_execution_end. The fixture ran the tool itself, so replay the real launch details in
	// that envelope; everything after it is the live notice traffic.
	toolResult := func(toolName, callID string, args, details map[string]any) {
		s.handleRawEvent(map[string]any{"type": "tool_execution_start", "toolName": toolName, "toolCallId": callID, "args": args})
		s.handleRawEvent(map[string]any{"type": "tool_execution_end", "toolName": toolName, "toolCallId": callID, "args": args, "result": map[string]any{"details": details}})
	}

	prompt("/launch_fixture")
	waitFor("the launch details", func() bool { return launchCount() >= 1 })
	first := launch(0)
	firstID, _ := first["id"].(string)
	if firstID == "" || first["status"] != "running" || first["asyncDir"] == "" || first["runId"] != firstID {
		t.Fatalf("launch details: %+v", first)
	}
	toolResult("subagent", "call-1", map[string]any{"agent": "explore", "task": "Read", "description": "Read fixture"}, first)
	sub, ok := s.GetSubagent("", firstID)
	if !ok || sub.Status != "running" || sub.SessionID == "" || sub.SessionID != first["sessionId"] || sub.Title == nil || *sub.Title != "explore" || sub.Description == nil || *sub.Description != "Read fixture" {
		t.Fatalf("launch row: %+v, found=%t", sub, ok)
	}

	// A budget limit is a resumable failure: the row must read failed (never canceled), and the
	// notice carries the flags a host uses to offer a continuation.
	waitFor("the limit notice", func() bool { return noticeFor(firstID) != nil })
	notice := noticeFor(firstID)
	details, _ := notice["details"].(map[string]any)
	if details["status"] != "failed" || details["limitReason"] != "max_turns" || details["partial"] != true {
		t.Fatalf("limit notice details: %+v", details)
	}
	if content, _ := notice["content"].(string); !strings.HasPrefix(content, "Background task failed: **"+firstID+"**") {
		t.Fatalf("limit notice header: %q", content)
	}
	sub, ok = s.GetSubagent("", firstID)
	if !ok || sub.Status != "failed" {
		t.Fatalf("row after the limit: %+v, found=%t", sub, ok)
	}
	if _, err := os.Stat(LocateSubagentSessionFile(sub, dir)); err != nil {
		t.Fatalf("child transcript not located from the notice: %v", err)
	}

	// A Continuation Message to the settled task starts a new run of the same child session. The
	// extension allocates a new execution id; the reader keeps one stable child session.
	prompt("/continue_fixture")
	waitFor("the continuation launch", func() bool {
		return launchCount() >= 2 && launch(1)["revivedFrom"] == firstID
	})
	second := launch(1)
	secondID, _ := second["id"].(string)
	if secondID == "" || secondID == firstID || second["sessionId"] != first["sessionId"] || second["runId"] != secondID {
		t.Fatalf("continuation details: %+v", second)
	}
	toolResult("subagent_steer", "call-2", map[string]any{"id": firstID, "message": "Continue remaining work"}, second)
	waitFor("the continuation notice", func() bool { return noticeFor(secondID) != nil })
	if details, _ = noticeFor(secondID)["details"].(map[string]any); details["status"] != "failed" || details["limitReason"] != "max_turns" || details["revivedFrom"] != firstID {
		t.Fatalf("continuation notice details: %+v", details)
	}
	continued, ok := s.GetSubagent("", secondID)
	if !ok || continued.ID != firstID || continued.Status != "failed" || continued.SessionID != sub.SessionID || continued.CreatedAt != sub.CreatedAt {
		t.Fatalf("continuation row: %+v, found=%t", continued, ok)
	}
	if original, ok := s.GetSubagent("", firstID); !ok || original.ID != continued.ID || original.Status != continued.Status {
		t.Fatalf("original and continued ids must open the same child: %+v, found=%t", original, ok)
	}
	if rows := s.ListSubagents(""); len(rows) != 1 || rows[0].ID != firstID {
		t.Fatalf("rows: %+v", rows)
	}
}
