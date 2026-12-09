package pi

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// A Dream run gets read, write and edit and nothing else, and it writes only inside its memory.
// The generated extension narrows the active tool set and blocks every other call, whatever the
// model tries and however it spells the path.
func TestIntegrationExtensionEnforcesTheDreamToolPolicy(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available")
	}
	root := filepath.Join(t.TempDir(), "ws")
	path, cleanup, err := WriteIntegrationExtension(ExtensionOptions{
		ToolPolicy: &ToolPolicy{
			Tools:         []string{"read", "write", "edit"},
			WritableDirs:  []string{".agents/skills", "memory/wiki"},
			WritableFiles: []string{"memory/MEMORY.md", "SOUL.md", "USER.md"},
			Root:          root,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	driver := `import byspaceIntegration from "./byspace-integration.mjs";

const handlers = [];
const active = [];
// pi stubs every action method with a thrower until the runtime is bound, so a guard that
// narrows the tools while the extension is still loading takes the session process down with it.
let loading = true;
const pi = {
  on: (name, handler) => handlers.push({ name, handler }),
  registerCommand: () => {},
  registerMcpServer: () => {},
  setActiveTools: (names) => {
    if (loading) {
      throw new Error("Extension runtime not initialized. Action methods cannot be called during extension loading.");
    }
    active.push(names);
  },
};
try {
  byspaceIntegration(pi);
} catch (error) {
  console.log(JSON.stringify({ error: String(error && error.message ? error.message : error) }));
  process.exit(0);
}
loading = false;
const ctx = { sessionManager: { getEntries: () => [] }, ui: { notify: () => {} } };
for (const entry of handlers.filter((candidate) => candidate.name === "session_start")) {
  await entry.handler({}, ctx);
}
const guard = handlers.filter((entry) => entry.name === "tool_call").pop();
const before = handlers.filter((entry) => entry.name === "before_agent_start").pop();
if (!guard || !before) {
  console.log(JSON.stringify({ error: "the extension registered no policy handlers" }));
  process.exit(0);
}
await before.handler({});

const BS = String.fromCharCode(92);
const rootSlash = process.argv[2].split(BS).join("/");
const rootBack = process.argv[2].split("/").join(BS);

const allowed = [
  { tool: "read", input: { path: "memory/history.jsonl" } },
  { tool: "read", input: { path: rootSlash + "/AGENTS.md" } },
  { tool: "write", input: { path: "memory/MEMORY.md", content: "x" } },
  { tool: "write", input: { path: rootSlash + "/memory/MEMORY.md", content: "x" } },
  { tool: "write", input: { path: rootBack + BS + "memory" + BS + "MEMORY.md", content: "x" } },
  { tool: "write", input: { path: "./memory/wiki/../wiki/page.md", content: "x" } },
  { tool: "write", input: { path: rootSlash + "/memory/wiki/../MEMORY.md", content: "x" } },
  { tool: "write", input: { path: "memory/wiki/nested/page.md", content: "x" } },
  { tool: "write", input: { path: ".agents/skills/my-skill/SKILL.md", content: "x" } },
  { tool: "edit", input: { path: "SOUL.md", edits: [{ oldText: "a", newText: "b" }] } },
  { tool: "edit", input: { path: "USER.md", oldText: "a", newText: "b" } },
  { tool: "edit", input: { path: rootBack + BS + "USER.md", oldText: "a", newText: "b" } },
];
const blocked = [
  { tool: "bash", input: { command: "ls" } },
  { tool: "powershell", input: { command: "Get-ChildItem" } },
  { tool: "grep", input: { pattern: "x" } },
  { tool: "find", input: { pattern: "x" } },
  { tool: "ls", input: {} },
  { tool: "codemode", input: { code: "await tools.bash({ command: 'ls' })" } },
  { tool: "tool_search", input: { query: "shell" } },
  { tool: "mcp__browse__open", input: {} },
  { tool: "BASH", input: { command: "ls" } },
  { tool: "write", input: { path: "memory/history.jsonl", content: "x" } },
  { tool: "write", input: { path: "memory/.cursor", content: "9" } },
  { tool: "write", input: { path: "memory/.dream_cursor", content: "9" } },
  { tool: "write", input: { path: "memory/.archive_position.json", content: "{}" } },
  { tool: "write", input: { path: "memory/scratchpad.md", content: "x" } },
  { tool: "write", input: { path: "AGENTS.md", content: "x" } },
  { tool: "write", input: { path: "HEARTBEAT.md", content: "x" } },
  { tool: "write", input: { path: rootSlash + "/memory/history.jsonl", content: "x" } },
  { tool: "write", input: { path: rootBack + BS + "AGENTS.md", content: "x" } },
  { tool: "write", input: { path: "memory/MEMORY.md.bak", content: "x" } },
  { tool: "write", input: { path: "memory/wiki", content: "x" } },
  { tool: "write", input: { path: "SOUL.md/extra", content: "x" } },
  { tool: "write", input: { path: "../outside.md", content: "x" } },
  { tool: "write", input: { path: rootSlash + "/../outside.md", content: "x" } },
  { tool: "write", input: { path: "/etc/passwd", content: "x" } },
  { tool: "write", input: { path: "", content: "x" } },
  { tool: "write", input: { content: "x" } },
  { tool: "edit", input: { path: 7, oldText: "a", newText: "b" } },
  { tool: "edit", input: { path: "memory/history.jsonl", oldText: "a", newText: "b" } },
];
// Windows paths are case-insensitive, so a differently cased memory path is the same file.
const caseFolded = [
  { tool: "write", input: { path: "memory/wiki/../Memory.md", content: "x" } },
  { tool: "write", input: { path: ".AGENTS/skills/my-skill/SKILL.md", content: "x" } },
];

const run = async (cases) => {
  const results = [];
  for (const testCase of cases) {
    const result = await guard.handler({ toolName: testCase.tool, toolCallId: "call-1", input: testCase.input });
    results.push({
      tool: testCase.tool,
      input: testCase.input,
      blocked: !!(result && result.block),
      terminate: !!(result && result.terminate),
      reason: result && typeof result.reason === "string" ? result.reason : "",
    });
  }
  return results;
};
console.log(
  JSON.stringify({
    active,
    allowed: await run(allowed),
    blocked: await run(blocked),
    caseFolded: process.platform === "win32" ? await run(caseFolded) : null,
  }),
);
`
	driverPath := filepath.Join(filepath.Dir(path), "driver.mjs")
	if err := os.WriteFile(driverPath, []byte(driver), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := exec.Command(node, driverPath, root).CombinedOutput()
	if err != nil {
		t.Fatalf("driver failed: %v\n%s", err, raw)
	}
	var result struct {
		Error      string
		Active     [][]string
		Allowed    []map[string]any
		Blocked    []map[string]any
		CaseFolded []map[string]any
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("driver output: %v\n%s", err, raw)
	}
	if result.Error != "" {
		t.Fatal(result.Error)
	}

	if len(result.Active) != 2 {
		t.Fatalf("setActiveTools calls = %v, want one when the session starts and one before the agent starts", result.Active)
	}
	for _, names := range result.Active {
		if len(names) != 3 || names[0] != "read" || names[1] != "write" || names[2] != "edit" {
			t.Fatalf("active tools = %v, want read, write and edit", names)
		}
	}
	if len(result.Allowed) == 0 || len(result.Blocked) == 0 {
		t.Fatalf("driver produced no cases: %s", raw)
	}
	for _, c := range result.Allowed {
		if blocked, _ := c["blocked"].(bool); blocked {
			t.Errorf("%v %v was blocked: %v", c["tool"], c["input"], c["reason"])
		}
	}
	for _, c := range result.Blocked {
		if blocked, _ := c["blocked"].(bool); !blocked {
			t.Errorf("%v %v was not blocked", c["tool"], c["input"])
		}
		if terminate, _ := c["terminate"].(bool); terminate {
			t.Errorf("%v %v would stop the run instead of letting it carry on", c["tool"], c["input"])
		}
		if reason, _ := c["reason"].(string); reason == "" {
			t.Errorf("%v %v was blocked without telling the model why", c["tool"], c["input"])
		}
	}
	if runtime.GOOS == "windows" {
		if len(result.CaseFolded) == 0 {
			t.Fatalf("driver produced no case-folded cases: %s", raw)
		}
		for _, c := range result.CaseFolded {
			if blocked, _ := c["blocked"].(bool); blocked {
				t.Errorf("%v %v was blocked on a case-insensitive path: %v", c["tool"], c["input"], c["reason"])
			}
		}
	}
}

// A policy the extension cannot enforce must not be accepted: an override carries no guard, and a
// policy without tools or without a root would leave the session with nothing to check against.
func TestWriteIntegrationExtensionRefusesAnUnenforceableToolPolicy(t *testing.T) {
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", filepath.Join(t.TempDir(), "custom.mjs"))
	if _, _, err := WriteIntegrationExtension(ExtensionOptions{ToolPolicy: &ToolPolicy{
		Tools: []string{"read"},
		Root:  "/ws",
	}}); err == nil {
		t.Fatal("an override must not carry a tool policy")
	}
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", "")
	if _, _, err := WriteIntegrationExtension(ExtensionOptions{ToolPolicy: &ToolPolicy{Root: "/ws"}}); err == nil {
		t.Fatal("a policy without tools must be refused")
	}
	if _, _, err := WriteIntegrationExtension(ExtensionOptions{ToolPolicy: &ToolPolicy{Tools: []string{"read"}}}); err == nil {
		t.Fatal("a policy without a root must be refused")
	}
}
