package pi

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A tool-less session must be enforced by the extension, never by prompt wording: the active
// tool set is emptied and every tool call is blocked, including calls made from inside a script.
func TestWriteIntegrationExtensionDisablesEveryTool(t *testing.T) {
	path, cleanup, err := WriteIntegrationExtension(ExtensionOptions{DisableTools: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	source := string(body)
	for _, want := range []string{
		"setActiveTools([])",
		`pi.on("tool_call"`,
		"block: true",
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("tool-less extension is missing %q", want)
		}
	}
}

// An operator override replaces the generated extension, so it would replace the guard too:
// a tool-less session must refuse it rather than run unguarded.
func TestWriteIntegrationExtensionRefusesOverrideWhenToolsAreDisabled(t *testing.T) {
	override := t.TempDir() + "/custom.mjs"
	if err := os.WriteFile(override, []byte("export default () => {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", override)

	if _, _, err := WriteIntegrationExtension(ExtensionOptions{DisableTools: true}); err == nil {
		t.Fatal("a tool-less session accepted an extension override that carries no guard")
	}
}

// pi's loader stubs every action method with a thrower while an extension is still loading, so a
// guard that narrows the tools at load time takes the session process down before its first turn
// — the Chief archiver exited 1 that way. The tool-less guard must narrow the tools only once the
// session has started, and must still block every call.
func TestIntegrationExtensionDisablesEveryToolWithoutTouchingActionsWhileLoading(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available")
	}
	path, cleanup, err := WriteIntegrationExtension(ExtensionOptions{DisableTools: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	driver := `import byspaceIntegration from "./byspace-integration.mjs";

const handlers = [];
const active = [];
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
const before = handlers.filter((entry) => entry.name === "before_agent_start").pop();
const guard = handlers.filter((entry) => entry.name === "tool_call").pop();
if (!before || !guard) {
  console.log(JSON.stringify({ error: "the extension registered no tool-less handlers" }));
  process.exit(0);
}
await before.handler({});
const blocked = await guard.handler({ toolName: "bash", toolCallId: "call-1", input: { command: "ls" } });
console.log(JSON.stringify({ active, blocked }));
`
	driverPath := filepath.Join(filepath.Dir(path), "driver.mjs")
	if err := os.WriteFile(driverPath, []byte(driver), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := exec.Command(node, driverPath).CombinedOutput()
	if err != nil {
		t.Fatalf("driver failed: %v\n%s", err, raw)
	}
	var result struct {
		Error   string
		Active  [][]string
		Blocked map[string]any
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
		if len(names) != 0 {
			t.Fatalf("active tools = %v, want none", names)
		}
	}
	if blocked, _ := result.Blocked["block"].(bool); !blocked {
		t.Fatalf("tool call was not blocked: %+v", result.Blocked)
	}
	if terminate, _ := result.Blocked["terminate"].(bool); !terminate {
		t.Fatalf("tool call did not terminate the run: %+v", result.Blocked)
	}
}

// Ordinary sessions keep every tool.
func TestWriteIntegrationExtensionKeepsToolsByDefault(t *testing.T) {
	path, cleanup, err := WriteIntegrationExtension(ExtensionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	body, _ := os.ReadFile(path)
	if strings.Contains(string(body), `pi.on("tool_call"`) || strings.Contains(string(body), "setActiveTools([])") {
		t.Fatal("an ordinary session must not have its tools disabled")
	}
}
