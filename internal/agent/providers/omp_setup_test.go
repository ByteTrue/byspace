package providers

import (
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOMPSetupRejectsUnsupportedConfiguredMCPServer(t *testing.T) {
	_, _, err := connectOMPHostTools(t.Context(), map[string]sdk.MCPServerConfig{"bad": {Type: "unknown", URL: "https://mcp.invalid"}}, t.TempDir(), nil)
	if err == nil || !strings.Contains(err.Error(), `OMP MCP server "bad" has unsupported type "unknown"`) {
		t.Fatalf("MCP setup error = %v", err)
	}
}
