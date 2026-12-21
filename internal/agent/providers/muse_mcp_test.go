package providers

import (
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"reflect"
	"testing"
)

func TestMuseMCPServersMapNativeTransports(t *testing.T) {
	got := museMCPServers(map[string]sdk.MCPServerConfig{"local": {Type: "stdio", Command: "node", Args: []string{"server.js"}, Env: map[string]string{"TOKEN": "x"}}, "remote": {Type: "http", URL: "https://mcp.example", Headers: map[string]string{"Authorization": "Bearer x"}}})
	local := got["local"].(map[string]any)
	if local["transport"] != "stdio" || local["framing"] != "lineDelimitedJson" || local["command"] != "node" {
		t.Fatalf("local=%v", local)
	}
	remote := got["remote"].(map[string]any)
	if remote["transport"] != "streamableHttp" || remote["url"] != "https://mcp.example" {
		t.Fatalf("remote=%v", remote)
	}
	if !reflect.DeepEqual(local["env"], map[string]string{"TOKEN": "x"}) {
		t.Fatalf("env=%v", local["env"])
	}
}
