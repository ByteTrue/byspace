package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpPermissionsContextKey struct{}

func withMCPPermissions(ctx context.Context, permissions []string) context.Context {
	return context.WithValue(ctx, mcpPermissionsContextKey{}, append([]string(nil), permissions...))
}

func mcpPermissionsFromContext(ctx context.Context) []string {
	permissions, _ := ctx.Value(mcpPermissionsContextKey{}).([]string)
	return permissions
}

func newMCPStreamableHandler(r *mcpServerRuntime) *mcp.StreamableHTTPHandler {
	return mcp.NewStreamableHTTPHandler(func(req *http.Request) *mcp.Server {
		return buildMCPServerForPermissions(r, mcpPermissionsFromContext(req.Context()))
	}, &mcp.StreamableHTTPOptions{
		Stateless:                  true,
		JSONResponse:               true,
		MaxRequestBodyBytes:        4 << 20,
		DisableLocalhostProtection: true,
	})
}

type mcpCaptureSink struct {
	mu       sync.Mutex
	messages []map[string]any
}

func (s *mcpCaptureSink) SendText(_ context.Context, text string) error {
	var envelope struct {
		Type    string         `json:"type"`
		Message map[string]any `json:"message"`
	}
	if err := json.Unmarshal([]byte(text), &envelope); err != nil {
		return nil
	}
	if envelope.Type == "session" && envelope.Message != nil {
		s.mu.Lock()
		s.messages = append(s.messages, envelope.Message)
		s.mu.Unlock()
	}
	return nil
}

func (s *mcpCaptureSink) SendBinary(context.Context, []byte) error { return nil }
func (s *mcpCaptureSink) Close(websocket.StatusCode, string) error { return nil }

func (s *mcpCaptureSink) resultForRequest(requestID string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var last map[string]any
	for _, message := range s.messages {
		payload, _ := message["payload"].(map[string]any)
		if payload == nil {
			continue
		}
		if payload["requestId"] != requestID {
			continue
		}
		messageType, _ := message["type"].(string)
		if messageType == "rpc_error" {
			messageText, _ := payload["error"].(string)
			if messageText == "" {
				messageText = "MCP tool request failed"
			}
			return nil, errors.New(messageText)
		}
		if messageType == "status" {
			if status, _ := payload["status"].(string); strings.HasSuffix(status, "failed") || status == "error" {
				messageText, _ := payload["error"].(string)
				if messageText == "" {
					messageText = "MCP tool request failed"
				}
				return nil, errors.New(messageText)
			}
		}
		last = payload
	}
	if last == nil {
		return nil, errors.New("MCP tool request did not receive a response")
	}
	return last, nil
}

func (r *mcpServerRuntime) invokeRPC(ctx context.Context, permissions []string, messageType string, input map[string]any, transform func(map[string]any)) (map[string]any, error) {
	requestID := "mcp_" + randomHex(8)
	if input == nil {
		input = map[string]any{}
	}
	message := make(map[string]any, len(input)+2)
	for key, value := range input {
		message[key] = value
	}
	if transform != nil {
		transform(message)
	}
	message["type"] = messageType
	message["requestId"] = requestID
	raw, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	sink := &mcpCaptureSink{}
	s := r.s
	s.mu.Lock()
	if s.sinkPermissions == nil {
		s.sinkPermissions = map[frameSink][]string{}
	}
	if s.sinkAuthMethods == nil {
		s.sinkAuthMethods = map[frameSink]string{}
	}
	s.sinkPermissions[sink] = append([]string(nil), permissions...)
	s.sinkAuthMethods[sink] = "mcp"
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.sinkPermissions, sink)
		delete(s.sinkAuthMethods, sink)
		s.mu.Unlock()
	}()
	s.handleSessionMessage(ctx, sink, json.RawMessage(raw))
	return sink.resultForRequest(requestID)
}

type mcpToolDefinition struct {
	name        string
	title       string
	description string
	permission  string
	readOnly    bool
	operation   string
	inputSchema string
	transform   func(map[string]any)
}

const mcpGenericInputSchema = `{"type":"object","additionalProperties":true}`

func mcpToolDefs() []mcpToolDefinition {
	generic := func(name, title, description, permission, operation string, readOnly bool) mcpToolDefinition {
		return mcpToolDefinition{
			name: name, title: title, description: description, permission: permission,
			readOnly: readOnly, operation: operation, inputSchema: mcpGenericInputSchema,
		}
	}
	return []mcpToolDefinition{
		generic("list_hosts", "List hosts", "List hosts available to BySpace.", "daemon.read", "__list_hosts__", true),
		generic("list_workspaces", "List workspaces", "List active workspaces.", "workspace.read", "fetch_workspaces_request", true),
		generic("inspect_workspace", "Inspect workspace", "Inspect a workspace.", "workspace.read", "fetch_workspaces_request", true),
		generic("list_agents", "List agents", "List agents.", "workspace.read", "fetch_agents_request", true),
		generic("get_agent_status", "Get agent status", "Get an agent's current status.", "workspace.read", "fetch_agent_request", true),
		generic("get_agent_activity", "Get agent activity", "Get an agent's current activity.", "workspace.read", "fetch_agent_request", true),
		generic("list_workspace_scripts", "List workspace scripts", "List scripts configured for a workspace.", "workspace.read", "workspace.script.list.request", true),
		generic("list_terminals", "List terminals", "List terminals.", "workspace.read", "list_terminals_request", true),
		generic("capture_terminal", "Capture terminal", "Capture terminal output.", "workspace.read", "capture_terminal_request", true),
		generic("list_pending_permissions", "List pending permissions", "List agent permission prompts waiting for an answer.", "workspace.read", "__empty_list__", true),
		generic("list_providers", "List providers", "List available agent providers.", "daemon.read", "list_available_providers_request", true),
		generic("list_models", "List models", "List models for a provider.", "daemon.read", "list_provider_models_request", true),
		generic("list_profiles", "List profiles", "List agent profiles.", "daemon.read", "agent.profile.list.request", true),
		generic("inspect_provider", "Inspect provider", "Inspect a provider's diagnostics.", "daemon.read", "provider_diagnostic_request", true),
		generic("create_workspace", "Create workspace", "Create a workspace.", "workspace.manage", "workspace.create.request", false),
		generic("archive_workspace", "Archive workspace", "Archive a workspace.", "workspace.manage", "archive_workspace_request", false),
		generic("rename_workspace", "Rename workspace", "Rename a workspace.", "workspace.manage", "workspace.label...", false),
		generic("update_workspace", "Update workspace", "Update a workspace.", "workspace.manage", "workspace.create.request", false),
		generic("create_agent", "Create agent", "Create and optionally prompt an agent.", "workspace.write", "create_agent_request", false),
		generic("send_agent_prompt", "Send agent prompt", "Send a prompt to an agent.", "workspace.write", "send_agent_message_request", false),
		generic("cancel_agent", "Cancel agent", "Cancel an agent's active turn.", "workspace.write", "cancel_agent_request", false),
		generic("archive_agent", "Archive agent", "Archive an agent.", "workspace.write", "archive_agent_request", false),
		generic("kill_agent", "Kill agent", "Delete an agent.", "workspace.write", "archive_agent_request", false),
		generic("update_agent", "Update agent", "Update an agent.", "workspace.write", "update_agent_request", false),
		generic("set_agent_mode", "Set agent mode", "Set an agent's mode.", "workspace.write", "set_agent_mode_request", false),
		generic("respond_to_permission", "Respond to permission", "Answer an agent permission request.", "workspace.write", "agent_permission_response", false),
		generic("start_workspace_script", "Start workspace script", "Start a workspace script.", "workspace.write", "workspace.script.start.request", false),
		generic("stop_workspace_script", "Stop workspace script", "Stop a workspace script.", "workspace.write", "workspace.script.stop.request", false),
		generic("create_terminal", "Create terminal", "Create a terminal.", "workspace.write", "create_terminal_request", false),
		generic("kill_terminal", "Kill terminal", "Kill a terminal.", "workspace.write", "kill_terminal_request", false),
		generic("send_terminal_keys", "Send terminal keys", "Send input to a terminal.", "workspace.write", "terminal_input", false),
		generic("create_schedule", "Create schedule", "Create a schedule.", "automation.manage", "schedule/create", false),
		generic("list_schedules", "List schedules", "List schedules.", "automation.manage", "schedule/list", true),
		generic("inspect_schedule", "Inspect schedule", "Inspect a schedule.", "automation.manage", "schedule/inspect", true),
		generic("pause_schedule", "Pause schedule", "Pause a schedule.", "automation.manage", "schedule/pause", false),
		generic("resume_schedule", "Resume schedule", "Resume a schedule.", "automation.manage", "schedule/resume", false),
		generic("delete_schedule", "Delete schedule", "Delete a schedule.", "automation.manage", "schedule/delete", false),
		generic("update_schedule", "Update schedule", "Update a schedule.", "automation.manage", "schedule/update", false),
		generic("schedule_logs", "Schedule logs", "Read schedule run logs.", "automation.manage", "schedule/logs", true),
		generic("run_schedule_once", "Run schedule once", "Run a schedule once.", "automation.manage", "schedule/run-once", false),
	}
}

func buildMCPServerForPermissions(r *mcpServerRuntime, permissions []string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Name: "byspace", Title: "BySpace", Version: r.s.version,
	}, &mcp.ServerOptions{HasTools: true})
	granted := map[string]struct{}{}
	for _, permission := range permissions {
		granted[permission] = struct{}{}
	}
	for _, def := range mcpToolDefs() {
		if _, ok := granted[def.permission]; !ok {
			continue
		}
		definition := def
		tool := &mcp.Tool{
			Name: definition.name, Title: definition.title, Description: definition.description,
			InputSchema: json.RawMessage(definition.inputSchema),
		}
		if definition.readOnly {
			tool.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true}
		}
		mcp.AddTool[map[string]any, any](server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, input map[string]any) (*mcp.CallToolResult, any, error) {
			if input == nil {
				input = map[string]any{}
			}
			if definition.operation == "__list_hosts__" {
				hostname := r.s.hostnameForMCP()
				payload, err := r.invokeRPC(ctx, permissions, "hosts.list.request", nil, nil)
				if err != nil {
					return nil, nil, err
				}
				hosts := []any{map[string]any{"serverId": r.s.serverID, "name": hostname, "isLocal": true}}
				if remote, ok := payload["hosts"].([]any); ok {
					hosts = append(hosts, remote...)
				}
				return nil, map[string]any{"hosts": hosts}, nil
			}
			if definition.operation == "__empty_list__" {
				return nil, map[string]any{"items": []any{}}, nil
			}
			timeoutCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			payload, err := r.invokeRPC(timeoutCtx, permissions, definition.operation, input, mcpToolTransform(definition.name))
			if err != nil {
				return nil, nil, err
			}
			return nil, payload, nil
		})
	}
	return server
}

func (s *Server) hostnameForMCP() string {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		return s.serverID
	}
	return hostname
}

func mcpToolTransform(toolName string) func(map[string]any) {
	switch toolName {
	case "send_agent_prompt":
		return func(message map[string]any) {
			if prompt, ok := message["prompt"]; ok {
				if _, hasText := message["text"]; !hasText {
					message["text"] = prompt
				}
				delete(message, "prompt")
			}
		}
	case "create_agent":
		return func(message map[string]any) {
			if cwd, ok := message["cwd"]; ok {
				config, _ := message["config"].(map[string]any)
				if config == nil {
					config = map[string]any{}
				}
				if _, exists := config["cwd"]; !exists {
					config["cwd"] = cwd
				}
				message["config"] = config
				delete(message, "cwd")
			}
		}
	case "capture_terminal":
		return func(message map[string]any) {
			if _, ok := message["stripAnsi"]; !ok {
				message["stripAnsi"] = true
			}
		}
	case "create_terminal":
		return func(message map[string]any) {
			if _, ok := message["cols"]; !ok {
				message["cols"] = 80
			}
			if _, ok := message["rows"]; !ok {
				message["rows"] = 24
			}
		}
	case "send_terminal_keys":
		return func(message map[string]any) {
			keys := message["keys"]
			if text, ok := keys.(string); ok {
				delete(message, "keys")
				message["message"] = map[string]any{"type": "input", "data": text}
			}
		}
	}
	return nil
}
