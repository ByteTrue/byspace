package providers

import (
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOMPSetupCarriesSystemInstructionsInNativeLaunch(t *testing.T) {
	args := ompSystemPromptArgs("  Follow workspace instructions.  ")
	if len(args) != 2 || args[0] != "--append-system-prompt" || args[1] != "Follow workspace instructions." {
		t.Fatalf("system prompt launch args = %#v", args)
	}
	if got := ompSystemPromptArgs(" \n "); len(got) != 0 {
		t.Fatalf("empty system prompt launch args = %#v", got)
	}
}

func TestOMPSetupRejectsUnsupportedConfiguredMCPServer(t *testing.T) {
	_, _, err := connectOMPHostTools(t.Context(), map[string]sdk.MCPServerConfig{"bad": {Type: "unknown", URL: "https://mcp.invalid"}}, t.TempDir(), nil)
	if err == nil || !strings.Contains(err.Error(), `OMP MCP server "bad" has unsupported type "unknown"`) {
		t.Fatalf("MCP setup error = %v", err)
	}
}
