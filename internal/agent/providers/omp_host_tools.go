package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type ompHostTool struct {
	server string
	tool   string
}

type ompHostTools struct {
	mu      sync.Mutex
	tools   map[string]ompHostTool
	clients map[string]*mcp.ClientSession
	closed  bool
	active  int
}

func connectOMPHostTools(ctx context.Context, servers map[string]sdk.MCPServerConfig, cwd string, env []string) (*ompHostTools, []map[string]any, error) {
	bridge := &ompHostTools{tools: make(map[string]ompHostTool), clients: make(map[string]*mcp.ClientSession)}
	definitions := make([]map[string]any, 0)
	for name, config := range servers {
		var transport mcp.Transport
		switch config.Type {
		case "stdio":
			if strings.TrimSpace(config.Command) == "" {
				bridge.close()
				return nil, nil, fmt.Errorf("OMP MCP server %q has no command", name)
			}
			command := proc.Command(config.Command, config.Args...)
			command.Dir = cwd
			command.Env = mergeEnvironment(env, config.Env)
			transport = &mcp.CommandTransport{Command: command}
		case "http", "sse":
			if strings.TrimSpace(config.URL) == "" {
				bridge.close()
				return nil, nil, fmt.Errorf("OMP MCP server %q has no URL", name)
			}
			client := &http.Client{Transport: headerTransport{headers: config.Headers}}
			if config.Type == "sse" {
				transport = &mcp.SSEClientTransport{Endpoint: config.URL, HTTPClient: client}
			} else {
				transport = &mcp.StreamableClientTransport{Endpoint: config.URL, HTTPClient: client}
			}
		default:
			bridge.close()
			return nil, nil, fmt.Errorf("OMP MCP server %q has unsupported type %q", name, config.Type)
		}
		session, err := mcp.NewClient(&mcp.Implementation{Name: "byspace-omp", Version: "1"}, nil).Connect(ctx, transport, nil)
		if err != nil {
			bridge.close()
			return nil, nil, fmt.Errorf("connect OMP MCP server %q: %w", name, err)
		}
		bridge.clients[name] = session
		for tool, err := range session.Tools(ctx, nil) {
			if err != nil {
				bridge.close()
				return nil, nil, fmt.Errorf("list OMP MCP tools from %q: %w", name, err)
			}
			wireName := ompBridgeToolName(name, tool.Name)
			bridge.tools[wireName] = ompHostTool{server: name, tool: tool.Name}
			definitions = append(definitions, map[string]any{"name": wireName, "label": name + " / " + tool.Name, "description": tool.Description, "loadMode": "essential", "parameters": tool.InputSchema})
		}
	}
	return bridge, definitions, nil
}

func (b *ompHostTools) idle() bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.closed && b.active == 0
}

func (b *ompHostTools) handle(ctx context.Context, transport ompTransport, event map[string]any) bool {
	if event["type"] != "host_tool_call" {
		return false
	}
	if b == nil {
		return false
	}
	id, name := stringValue(event["id"]), stringValue(event["toolName"])
	b.mu.Lock()
	tool, ok := b.tools[name]
	session := b.clients[tool.server]
	closed := b.closed
	if id != "" {
		b.active++
	}
	b.mu.Unlock()
	if id == "" {
		return true
	}
	go func() {
		defer func() { b.mu.Lock(); b.active--; b.mu.Unlock() }()
		var result map[string]any
		if !ok || session == nil || closed {
			result = map[string]any{"type": "host_tool_result", "id": id, "content": []any{map[string]any{"type": "text", "text": "Unknown or closed host tool: " + name}}, "isError": true}
		} else {
			args, _ := event["arguments"].(map[string]any)
			response, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool.tool, Arguments: args})
			if err != nil {
				result = map[string]any{"type": "host_tool_result", "id": id, "content": []any{map[string]any{"type": "text", "text": err.Error()}}, "isError": true}
			} else {
				result = map[string]any{"type": "host_tool_result", "id": id, "content": response.Content, "isError": response.IsError, "structuredContent": response.StructuredContent}
			}
		}
		_ = transport.Send(result)
	}()
	return true
}

func (b *ompHostTools) close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for _, session := range b.clients {
		_ = session.Close()
	}
	clear(b.clients)
	clear(b.tools)
}

type headerTransport struct {
	headers map[string]string
	base    http.RoundTripper
}

func (t headerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	copy := request.Clone(request.Context())
	for key, value := range t.headers {
		copy.Header.Set(key, value)
	}
	return base.RoundTrip(copy)
}
func mapEnv(values map[string]string) []string {
	out := make([]string, 0, len(values))
	for key, value := range values {
		out = append(out, key+"="+value)
	}
	return out
}
func ompBridgeToolName(server, tool string) string {
	clean := func(v string) string {
		v = strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
				return r
			}
			return '_'
		}, v)
		if len(v) > 20 {
			v = v[:20]
		}
		return v
	}
	sum := sha256.Sum256([]byte(server + "\x00" + tool))
	return "mcp_" + clean(server) + "__" + clean(tool) + "_" + hex.EncodeToString(sum[:6])
}
func ompSystemPromptArgs(prompt string) []string {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return nil
	}
	return []string{"--append-system-prompt", prompt}
}
func currentOMPEnvironment(env []string) []string {
	if len(env) > 0 {
		return env
	}
	return os.Environ()
}

func mergeEnvironment(base []string, additions map[string]string) []string {
	values := make(map[string]string)
	for _, entry := range base {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			values[key] = value
		}
	}
	for key, value := range additions {
		values[key] = value
	}
	out := make([]string, 0, len(values))
	for key, value := range values {
		out = append(out, key+"="+value)
	}
	return out
}
