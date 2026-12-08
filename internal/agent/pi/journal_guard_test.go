package pi

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Only the runtime writes the journal and its cursors. The generated extension blocks a tool call
// that would write one of those files and leaves reading them alone, because the memory skill
// tells the agent to read history.jsonl.
func TestIntegrationExtensionBlocksWritesToProtectedPaths(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available")
	}
	path, cleanup, err := WriteIntegrationExtension(ExtensionOptions{
		ProtectedPaths: []string{
			filepath.Join("ws", "memory", "history.jsonl"),
			filepath.Join("ws", "memory", ".cursor"),
			filepath.Join("ws", "memory", ".dream_cursor"),
			filepath.Join("ws", "memory", ".archive_position.json"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	driver := `import byspaceIntegration from "./byspace-integration.mjs";

const handlers = [];
const pi = {
  on: (name, handler) => handlers.push({ name, handler }),
  registerCommand: () => {},
  registerMcpServer: () => {},
  setActiveTools: () => {},
};
byspaceIntegration(pi);
const guard = handlers.filter((entry) => entry.name === "tool_call").pop();
if (!guard) {
  console.log(JSON.stringify({ error: "the extension registered no tool_call handler" }));
  process.exit(0);
}

const writes = [
  { tool: "bash", input: { command: "echo checkpoint >> memory/history.jsonl" } },
  { tool: "bash", input: { command: "echo 5 > C:\\ws\\memory\\.cursor" } },
  { tool: "bash", input: { command: "cat notes.md | tee memory/.dream_cursor" } },
  { tool: "bash", input: { command: "sed -i 's/a/b/' memory/history.jsonl" } },
  { tool: "bash", input: { command: "rm memory/.archive_position.json" } },
  { tool: "bash", input: { command: "mv /tmp/evil memory/history.jsonl" } },
  { tool: "bash", input: { command: "cp /tmp/evil memory/.cursor" } },
  { tool: "bash", input: { command: "dd if=/dev/zero of=memory/history.jsonl" } },
  { tool: "bash", input: { command: "Set-Content -Path memory/.dream_cursor -Value 5" } },
  { tool: "bash", input: { command: "node -e \"require('fs').writeFileSync('memory/history.jsonl','x')\"" } },
  { tool: "bash", input: { command: "python -c \"open('memory/history.jsonl','a').write('x')\"" } },
  { tool: "write", input: { path: "memory/history.jsonl", content: "x" } },
  { tool: "edit", input: { path: "C:\\ws\\memory\\.cursor", oldText: "1", newText: "2" } },
];
const reads = [
  { tool: "bash", input: { command: "grep -n Postgres memory/history.jsonl" } },
  { tool: "bash", input: { command: "cat memory/history.jsonl" } },
  { tool: "bash", input: { command: "rg cursor memory/.cursor" } },
  { tool: "bash", input: { command: "head -n 5 memory/history.jsonl > /tmp/copy.jsonl" } },
  { tool: "bash", input: { command: "wc -l memory/.dream_cursor" } },
  { tool: "bash", input: { command: "jq -r .content memory/.archive_position.json" } },
  { tool: "bash", input: { command: "sed -n '1,5p' memory/history.jsonl" } },
  { tool: "read", input: { path: "memory/history.jsonl" } },
];

const out = { writes: [], reads: [] };
for (const [key, cases] of [["writes", writes], ["reads", reads]]) {
  for (const testCase of cases) {
    const result = await guard.handler({ toolName: testCase.tool, toolCallId: "call-1", input: testCase.input });
    out[key].push({ tool: testCase.tool, input: testCase.input, blocked: !!(result && result.block) });
  }
}
console.log(JSON.stringify(out));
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
		Error  string
		Writes []map[string]any
		Reads  []map[string]any
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("driver output: %v\n%s", err, raw)
	}
	if result.Error != "" {
		t.Fatal(result.Error)
	}
	if len(result.Writes) == 0 || len(result.Reads) == 0 {
		t.Fatalf("driver produced no cases: %s", raw)
	}
	for _, c := range result.Writes {
		if blocked, _ := c["blocked"].(bool); !blocked {
			t.Errorf("%v %v was not blocked", c["tool"], c["input"])
		}
	}
	for _, c := range result.Reads {
		if blocked, _ := c["blocked"].(bool); blocked {
			t.Errorf("%v %v was blocked", c["tool"], c["input"])
		}
	}
}
