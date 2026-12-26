package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime/debug"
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

type mcpCallerAgentIDContextKey struct{}

func withMCPCallerAgentID(ctx context.Context, agentID string) context.Context {
	return context.WithValue(ctx, mcpCallerAgentIDContextKey{}, agentID)
}

func mcpCallerAgentIDFromContext(ctx context.Context) string {
	agentID, _ := ctx.Value(mcpCallerAgentIDContextKey{}).(string)
	return strings.TrimSpace(agentID)
}

func newMCPStreamableHandler(r *mcpServerRuntime) *mcp.StreamableHTTPHandler {
	return mcp.NewStreamableHTTPHandler(func(req *http.Request) *mcp.Server {
		return buildMCPServerForPermissions(r, mcpPermissionsFromContext(req.Context()))
	}, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: 4 << 20,
		// The daemon authenticates every /mcp request itself (bearer token or OAuth) and owns
		// which hosts it listens on. Disabling the SDK's localhost-only guard lets a configured
		// public URL or tunnel reach the handler without weakening auth; tunnel exposures use an
		// isolated loopback listener with the same auth checks.
		DisableLocalhostProtection: true,
	})
}

type mcpCapturedMessage struct {
	MessageType string
	Payload     map[string]any
}

type mcpCaptureSink struct {
	mu       sync.Mutex
	messages []mcpCapturedMessage
	notify   chan struct{}
}

func newMCPCaptureSink() *mcpCaptureSink {
	return &mcpCaptureSink{notify: make(chan struct{}, 1)}
}

func (s *mcpCaptureSink) SendText(_ context.Context, text string) error {
	var envelope struct {
		Type    string         `json:"type"`
		Message map[string]any `json:"message"`
	}
	if err := json.Unmarshal([]byte(text), &envelope); err != nil {
		return nil
	}
	if envelope.Type != "session" || envelope.Message == nil {
		return nil
	}
	messageType, _ := envelope.Message["type"].(string)
	if messageType == "" {
		return nil
	}
	payload, _ := envelope.Message["payload"].(map[string]any)
	if payload == nil {
		payload = map[string]any{}
	}
	s.mu.Lock()
	s.messages = append(s.messages, mcpCapturedMessage{MessageType: messageType, Payload: payload})
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
	return nil
}

func (s *mcpCaptureSink) SendBinary(context.Context, []byte) error { return nil }
func (s *mcpCaptureSink) Close(websocket.StatusCode, string) error { return nil }

func (s *mcpCaptureSink) snapshot() []mcpCapturedMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]mcpCapturedMessage, len(s.messages))
	copy(out, s.messages)
	return out
}

func mcpPayloadError(payload map[string]any) string {
	if payload == nil {
		return ""
	}
	value, exists := payload["error"]
	if !exists || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		if strings.TrimSpace(typed) == "" {
			return "MCP tool request failed"
		}
		return strings.TrimSpace(typed)
	case map[string]any:
		if message, ok := typed["message"].(string); ok && strings.TrimSpace(message) != "" {
			return strings.TrimSpace(message)
		}
		if encoded, err := json.Marshal(typed); err == nil && string(encoded) != "{}" && string(encoded) != "null" {
			return string(encoded)
		}
		return ""
	case error:
		return typed.Error()
	case bool:
		if typed {
			return "MCP tool request failed"
		}
		return ""
	}
	return fmt.Sprint(value)
}

func mcpMessageRequestID(payload map[string]any) string {
	id, _ := payload["requestId"].(string)
	return id
}

func mcpErrorForMessage(message mcpCapturedMessage, requestID, requestType string) (bool, error) {
	payload := message.Payload
	sameRequest := requestID != "" && mcpMessageRequestID(payload) == requestID
	switch message.MessageType {
	case "rpc_error":
		if !sameRequest {
			if reqType, _ := payload["requestType"].(string); reqType != requestType || mcpMessageRequestID(payload) != "" {
				return false, nil
			}
		}
		text := mcpPayloadError(payload)
		if text == "" {
			text = "MCP tool request failed"
		}
		return true, errors.New(text)
	case "status":
		if !sameRequest {
			return false, nil
		}
		status, _ := payload["status"].(string)
		text := mcpPayloadError(payload)
		if text != "" {
			return true, errors.New(text)
		}
		if status == "error" || strings.HasSuffix(status, "failed") {
			return true, errors.New("MCP tool request failed")
		}
	}
	return false, nil
}

func mcpMessageIsSuccess(message mcpCapturedMessage, requestID string) (bool, bool, error) {
	payload := message.Payload
	sameRequest := requestID != "" && mcpMessageRequestID(payload) == requestID
	if !sameRequest {
		return false, false, nil
	}
	if message.MessageType == "rpc_error" {
		return false, false, nil
	}
	if text := mcpPayloadError(payload); text != "" {
		return true, true, errors.New(text)
	}
	return true, true, nil
}

func (s *mcpCaptureSink) resultForRequest(requestID string) (map[string]any, error) {
	messages := s.snapshot()
	var last map[string]any
	for _, message := range messages {
		if matched, err := mcpErrorForMessage(message, requestID, ""); matched {
			return nil, err
		}
		if matched, isSuccess, err := mcpMessageIsSuccess(message, requestID); matched {
			if err != nil {
				return nil, err
			}
			if isSuccess {
				last = message.Payload
			}
		}
	}
	if last == nil {
		return nil, errors.New("MCP tool request did not receive a response")
	}
	return last, nil
}

type mcpRPCOptions struct {
	noResponse        bool
	preserveRequestID bool
	detachContext     bool
}

func mcpMessageExpectsNoResponse(messageType string) bool {
	switch messageType {
	case "terminal_input", "agent.permission.respond.request":
		return true
	}
	return false
}

func mcpMessageIsAsync(messageType string) bool {
	switch messageType {
	case "archive_workspace_request", "byspace_worktree_archive_request":
		return true
	}
	return false
}

func (r *mcpServerRuntime) invokeRPC(ctx context.Context, permissions []string, messageType string, input map[string]any, transform func(map[string]any)) (map[string]any, error) {
	return r.invokeRPCWithOptions(ctx, permissions, messageType, input, transform, mcpRPCOptions{})
}

func (r *mcpServerRuntime) invokeRPCWithOptions(ctx context.Context, permissions []string, messageType string, input map[string]any, transform func(map[string]any), options mcpRPCOptions) (map[string]any, error) {
	if options.noResponse == false {
		options.noResponse = mcpMessageExpectsNoResponse(messageType)
	}
	asyncHandler := mcpMessageIsAsync(messageType)
	requestID := "mcp_" + randomHex(8)
	if input == nil {
		input = map[string]any{}
	}
	if options.preserveRequestID {
		if existing, _ := input["requestId"].(string); strings.TrimSpace(existing) != "" {
			requestID = existing
		}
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
	sink := newMCPCaptureSink()
	s := r.s
	callerAgentID := mcpCallerAgentIDFromContext(ctx)
	principalID := "mcp"
	if callerAgentID != "" {
		principalID = "agent:" + callerAgentID
	}
	principal := newPrincipal(principalID, "", "", "", "mcp", permissions, nil)
	sessionContext := newAdmittedSessionContext(principal)
	s.mu.Lock()
	if s.sinkPermissions == nil {
		s.sinkPermissions = map[frameSink][]string{}
	}
	if s.sinkAuthMethods == nil {
		s.sinkAuthMethods = map[frameSink]string{}
	}
	if s.mcpCaptureSinks == nil {
		s.mcpCaptureSinks = map[frameSink]struct{}{}
	}
	s.sinkPermissions[sink] = append([]string(nil), permissions...)
	s.sinkAuthMethods[sink] = "mcp"
	if callerAgentID != "" {
		if s.sinkAgentIDs == nil {
			s.sinkAgentIDs = map[frameSink]string{}
		}
		s.sinkAgentIDs[sink] = callerAgentID
	}
	s.mcpCaptureSinks[sink] = struct{}{}
	s.mu.Unlock()
	if s.connectionRegistry == nil {
		s.connectionRegistry = newConnectionRegistry()
	}
	if !s.connectionRegistry.register(sink, sessionContext) {
		s.connectionRegistry.update(sink, sessionContext)
	}
	defer s.cleanupConnection(sink)

	handlerCtx := ctx
	if options.detachContext {
		handlerCtx = context.WithoutCancel(ctx)
	}
	done := make(chan struct{})
	panicCh := make(chan any, 1)
	go func() {
		defer close(done)
		defer func() {
			recovered := recover()
			if recovered == nil {
				return
			}
			slog.Error(
				"MCP tool handler panicked",
				"messageType", messageType,
				"requestId", requestID,
				"panic", recovered,
				"stack", string(debug.Stack()),
			)
			panicCh <- recovered
		}()
		s.handleSessionMessage(handlerCtx, sink, json.RawMessage(raw))
	}()

	check := func() (map[string]any, bool, error) {
		messages := sink.snapshot()
		for _, captured := range messages {
			if matched, err := mcpErrorForMessage(captured, requestID, messageType); matched {
				return nil, true, err
			}
			if matched, _, err := mcpMessageIsSuccess(captured, requestID); matched {
				if err != nil {
					return nil, true, err
				}
				return captured.Payload, true, nil
			}
		}
		return nil, false, nil
	}

	doneCh := done
	for {
		// Drain and inspect messages before waiting so a synchronous handler's reply is never
		// missed between the goroutine finishing and the select racing on done.
		if payload, decided, err := check(); decided {
			if err != nil {
				return nil, err
			}
			return payload, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("MCP tool request did not receive a response: %w", ctx.Err())
		case <-sink.notify:
		case <-doneCh:
			doneCh = nil
			select {
			case recovered := <-panicCh:
				return nil, fmt.Errorf("MCP tool handler failed: %v", recovered)
			default:
			}
			if payload, decided, err := check(); decided {
				if err != nil {
					return nil, err
				}
				return payload, nil
			}
			if options.noResponse {
				return map[string]any{}, nil
			}
			if !asyncHandler {
				// A synchronous handler that sends no reply produced no result at all.
				return nil, errors.New("MCP tool request did not receive a response")
			}
		}
	}
}

type mcpToolDefinition struct {
	name         string
	title        string
	description  string
	permission   string
	readOnly     bool
	operation    string
	inputSchema  string
	outputSchema string
	transform    func(map[string]any)
}

const mcpGenericInputSchema = `{"type":"object","additionalProperties":true}`

const mcpNoInputSchema = `{"type":"object","properties":{},"additionalProperties":false}`

func mcpToolDefs() []mcpToolDefinition {
	def := func(name, title, description, permission, operation, inputSchema, outputSchema string, readOnly bool) mcpToolDefinition {
		return mcpToolDefinition{
			name: name, title: title, description: description, permission: permission,
			readOnly: readOnly, operation: operation, inputSchema: inputSchema, outputSchema: outputSchema,
		}
	}
	return []mcpToolDefinition{
		def("list_hosts", "List hosts", "Discover this host and registered destination hosts for fleet tools.", "daemon.read", "__list_hosts__", mcpListHostsInputSchema, mcpHostDirectoryOutputSchema, true),
		def("list_workspaces", "List workspaces", "List active workspaces as compact summaries. Supports search query, projectId, and cwd filtering, bounded by limit (default 20, max 100).", "workspace.read", "fetch_workspaces_request", mcpListWorkspacesInputSchema, mcpListWorkspacesOutputSchema, true),
		def("inspect_workspace", "Inspect workspace", "Inspect a single active workspace in full detail, including metadata, branches, labels, status, and timestamps.", "workspace.read", "fetch_workspaces_request", mcpInspectWorkspaceInputSchema, mcpInspectWorkspaceOutputSchema, true),
		def("list_agents", "List agents", "List recent agents as compact summaries across the host. Supports search query, workspaceId, cwd, statuses, and labels filtering, bounded by limit (default 20, max 100).", "workspace.read", "__list_agents__", mcpListAgentsInputSchema, mcpListAgentsOutputSchema, true),
		def("get_agent_status", "Get agent status", "Return the latest snapshot for an agent, including lifecycle state, capabilities, and pending permissions.", "workspace.read", "__get_agent_status__", mcpGetAgentStatusInputSchema, mcpGetAgentStatusOutputSchema, true),
		def("get_agent_activity", "Get agent activity", "Return recent agent timeline entries as a curated summary.", "workspace.read", "__get_agent_activity__", mcpGetAgentActivityInputSchema, mcpGetAgentActivityOutputSchema, true),
		def("list_workspace_scripts", "List workspace scripts", "List configured workspace scripts and their lifecycle, service port, active tunnel, health, and terminal ID.", "workspace.read", "__list_workspace_scripts__", mcpListWorkspaceScriptsInputSchema, mcpListWorkspaceScriptsOutputSchema, true),
		def("list_terminals", "List terminals", "List terminals for one working directory or across all working directories.", "workspace.read", "__list_terminals__", mcpListTerminalsInputSchema, mcpListTerminalsOutputSchema, true),
		def("capture_terminal", "Capture terminal", "Capture plain-text terminal output lines from a terminal session.", "workspace.read", "__capture_terminal__", mcpCaptureTerminalInputSchema, mcpCaptureTerminalOutputSchema, true),
		def("list_pending_permissions", "List pending permissions", "Return all pending permission requests across all agents with the normalized payloads.", "workspace.read", "__pending_permissions__", mcpNoInputSchema, mcpListPendingPermissionsOutputSchema, true),
		def("list_providers", "List providers", "List configured agent providers, availability, and their modes.", "daemon.read", "__list_providers__", mcpNoInputSchema, mcpListProvidersOutputSchema, true),
		def("list_models", "List models", "List models for a provider.", "daemon.read", "__list_models__", mcpListModelsInputSchema, mcpListModelsOutputSchema, true),
		def("list_profiles", "List profiles", "List agent profiles: named provider/model/mode bundles a human configured for specific kinds of work. Read each profile's notes to pick the one that fits the task; copy its values into create_agent. Returns an empty list if none are configured.", "daemon.read", "__list_profiles__", mcpNoInputSchema, mcpListProfilesOutputSchema, true),
		def("inspect_provider", "Inspect provider", "Inspect compact provider capabilities for orchestration, including modes and draft feature settings. Use list_models for the full model list.", "daemon.read", "__inspect_provider__", mcpInspectProviderInputSchema, mcpInspectProviderOutputSchema, true),
		def("create_workspace", "Create workspace", "Create a workspace using an existing local checkout, a new BySpace-managed worktree, or a standalone managed directory without a project.", "workspace.manage", "workspace.create.request", mcpCreateWorkspaceInputSchema, mcpWorkspaceSummaryOutputSchema, false),
		def("archive_workspace", "Archive workspace", "Archive a workspace. If archiving would delete or interrupt something, the call fails and lists the warnings without changing anything. Report them to the user. Pass force: true only when the user agreed or the work is known to be disposable.", "workspace.manage", "archive_workspace_request", mcpArchiveWorkspaceInputSchema, mcpArchiveWorkspaceOutputSchema, false),
		def("rename_workspace", "Rename workspace", "Rename a workspace by setting its user-visible title. Omit workspaceId to rename your current workspace.", "workspace.manage", "__rename_workspace__", mcpRenameWorkspaceInputSchema, mcpRenameWorkspaceOutputSchema, false),
		def("update_workspace", "Update workspace", "Update a workspace's title and/or structured metadata. Omit workspaceId to update your current workspace. Metadata is a top-level patch where keys replace their values and null removes a key.", "workspace.manage", "__update_workspace__", mcpUpdateWorkspaceInputSchema, mcpWorkspaceSummaryOutputSchema, false),
		def("create_agent", "Create agent", "Create an agent and start its initial turn asynchronously (returns without waiting for completion). Requires a <provider>/<model> pair and an initial prompt.", "workspace.write", "__create_agent__", mcpCreateAgentInputSchema, mcpCreateAgentOutputSchema, false),
		def("send_agent_prompt", "Send agent prompt", "Send a prompt to an agent and return immediately without changing subscriptions.", "workspace.write", "__send_agent_prompt__", mcpSendAgentPromptInputSchema, mcpSendAgentPromptOutputSchema, false),
		def("cancel_agent", "Cancel agent", "Abort an agent's active run while keeping the agent session alive for future prompts.", "workspace.write", "__cancel_agent__", mcpAgentIDInputSchema, mcpSuccessOutputSchema, false),
		def("archive_agent", "Archive agent", "Soft-deletes an agent, interrupting an active run if needed, and removes it from active listings.", "workspace.write", "__archive_agent__", mcpAgentIDInputSchema, mcpSuccessOutputSchema, false),
		def("kill_agent", "Kill agent", "Terminate an agent session permanently.", "workspace.write", "__kill_agent__", mcpAgentIDInputSchema, mcpSuccessOutputSchema, false),
		def("update_agent", "Update agent", "Update an agent's display name, labels, and/or runtime settings.", "workspace.write", "__update_agent__", mcpUpdateAgentInputSchema, mcpSuccessOutputSchema, false),
		def("set_agent_mode", "Set agent mode", "Switch an agent's operational mode (for example plan, bypassPermissions, read-only, auto).", "workspace.write", "__set_agent_mode__", mcpSetAgentModeInputSchema, mcpSetAgentModeOutputSchema, false),
		def("respond_to_permission", "Respond to permission", "Approve or deny a pending permission request.", "workspace.write", "__respond_to_permission__", mcpRespondToPermissionInputSchema, mcpSuccessOutputSchema, false),
		def("start_workspace_script", "Start workspace script", "Start a configured byspace.json script through BySpace's managed launcher.", "workspace.write", "__start_workspace_script__", mcpWorkspaceScriptInputSchema, mcpWorkspaceScriptOutputSchema, false),
		def("stop_workspace_script", "Stop workspace script", "Stop a running workspace script through its supervised terminal.", "workspace.write", "__stop_workspace_script__", mcpWorkspaceScriptInputSchema, mcpWorkspaceScriptOutputSchema, false),
		def("create_terminal", "Create terminal", "Creates a PTY terminal session in a working directory. Returns { id, name, cwd }.", "workspace.write", "__create_terminal__", mcpCreateTerminalInputSchema, mcpTerminalSummaryOutputSchema, false),
		def("kill_terminal", "Kill terminal", "Terminates an existing terminal session.", "workspace.write", "__kill_terminal__", mcpTerminalIDInputSchema, mcpSuccessOutputSchema, false),
		def("send_terminal_keys", "Send terminal keys", "Send text or a key token (Enter, Tab, Escape, Space, BSpace, Up, Down, Left, Right, Home, End, Insert, Delete, PageUp, PageDown, F1-F12; combine C-, M-, S- prefixes). Set literal=true to send text unchanged.", "workspace.write", "__send_terminal_keys__", mcpSendTerminalKeysInputSchema, mcpSuccessOutputSchema, false),
		def("create_schedule", "Create schedule", "Create a recurring schedule that starts a new agent on a cron cadence.", "automation.manage", "__create_schedule__", mcpCreateScheduleInputSchema, mcpScheduleSummaryOutputSchema, false),
		def("list_schedules", "List schedules", "List all new-agent schedules managed by the daemon.", "automation.manage", "__list_schedules__", mcpNoInputSchema, mcpListSchedulesOutputSchema, true),
		def("inspect_schedule", "Inspect schedule", "Inspect a schedule and its run history.", "automation.manage", "__inspect_schedule__", mcpScheduleIDInputSchema, mcpStoredScheduleOutputSchema, true),
		def("pause_schedule", "Pause schedule", "Pause an active schedule.", "automation.manage", "__pause_schedule__", mcpScheduleIDInputSchema, mcpSuccessOutputSchema, false),
		def("resume_schedule", "Resume schedule", "Resume a paused schedule.", "automation.manage", "__resume_schedule__", mcpScheduleIDInputSchema, mcpSuccessOutputSchema, false),
		def("delete_schedule", "Delete schedule", "Delete a schedule permanently.", "automation.manage", "__delete_schedule__", mcpScheduleIDInputSchema, mcpSuccessOutputSchema, false),
		def("update_schedule", "Update schedule", "Update an existing schedule. Only provided fields are changed; omitted fields remain unchanged.", "automation.manage", "__update_schedule__", mcpUpdateScheduleInputSchema, mcpStoredScheduleOutputSchema, false),
		def("schedule_logs", "Schedule logs", "Get the run history (logs) for a schedule.", "automation.manage", "__schedule_logs__", mcpScheduleIDInputSchema, mcpScheduleLogsOutputSchema, true),
		def("run_schedule_once", "Run schedule once", "Run a schedule immediately without changing its cron cadence.", "automation.manage", "__run_schedule_once__", mcpScheduleIDInputSchema, mcpStoredScheduleOutputSchema, false),
	}
}

func executeMCPTool(ctx context.Context, r *mcpServerRuntime, def mcpToolDefinition, permissions []string, input map[string]any) (*mcp.CallToolResult, any, error) {
	timeoutCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	switch def.name {
	case "list_hosts":
		output, err := r.mcpListHosts(timeoutCtx, permissions)
		return nil, output, err
	case "list_workspaces":
		output, err := r.mcpListWorkspaces(input)
		return nil, output, err
	case "inspect_workspace":
		output, err := r.mcpInspectWorkspace(timeoutCtx, input)
		return nil, output, err
	case "create_workspace":
		output, err := r.mcpCreateWorkspace(timeoutCtx, input)
		return nil, output, err
	case "archive_workspace":
		result, output, err := r.mcpArchiveWorkspace(timeoutCtx, input)
		if result != nil {
			return result, nil, err
		}
		return nil, output, err
	case "rename_workspace":
		output, err := r.mcpRenameWorkspace(timeoutCtx, input)
		return nil, output, err
	case "update_workspace":
		output, err := r.mcpUpdateWorkspace(timeoutCtx, input)
		return nil, output, err
	case "list_providers":
		output, err := r.mcpListProviders()
		return nil, output, err
	case "list_models":
		output, err := r.mcpListModels(timeoutCtx, input)
		return nil, output, err
	case "list_profiles":
		output, err := r.mcpListProfiles()
		return nil, output, err
	case "inspect_provider":
		output, err := r.mcpInspectProvider(timeoutCtx, input)
		return nil, output, err
	case "list_pending_permissions":
		output := r.mcpListPendingPermissions()
		return nil, output, nil
	case "list_agents":
		output, err := r.mcpListAgents(input)
		return nil, output, err
	case "get_agent_status":
		output, err := r.mcpGetAgentStatus(timeoutCtx, permissions, input)
		return nil, output, err
	case "get_agent_activity":
		output, err := r.mcpGetAgentActivity(input)
		return nil, output, err
	case "create_agent":
		output, err := r.mcpCreateAgent(timeoutCtx, permissions, input)
		return nil, output, err
	case "send_agent_prompt":
		output, err := r.mcpSendAgentPrompt(timeoutCtx, permissions, input)
		return nil, output, err
	case "cancel_agent":
		output, err := r.mcpCancelAgent(timeoutCtx, permissions, input)
		return nil, output, err
	case "archive_agent":
		output, err := r.mcpArchiveAgent(timeoutCtx, permissions, input)
		return nil, output, err
	case "kill_agent":
		output, err := r.mcpKillAgent(timeoutCtx, permissions, input)
		return nil, output, err
	case "update_agent":
		output, err := r.mcpUpdateAgent(timeoutCtx, permissions, input)
		return nil, output, err
	case "set_agent_mode":
		output, err := r.mcpSetAgentMode(timeoutCtx, permissions, input)
		return nil, output, err
	case "respond_to_permission":
		output, err := r.mcpRespondToPermission(timeoutCtx, permissions, input)
		return nil, output, err
	case "list_workspace_scripts":
		output, err := r.mcpListWorkspaceScripts(timeoutCtx, permissions, input)
		return nil, output, err
	case "start_workspace_script":
		output, err := r.mcpStartWorkspaceScript(timeoutCtx, permissions, input)
		return nil, output, err
	case "stop_workspace_script":
		output, err := r.mcpStopWorkspaceScript(timeoutCtx, permissions, input)
		return nil, output, err
	case "list_terminals":
		output, err := r.mcpListTerminals(timeoutCtx, permissions, input)
		return nil, output, err
	case "create_terminal":
		output, err := r.mcpCreateTerminal(timeoutCtx, permissions, input)
		return nil, output, err
	case "kill_terminal":
		output, err := r.mcpKillTerminal(timeoutCtx, permissions, input)
		return nil, output, err
	case "capture_terminal":
		output, err := r.mcpCaptureTerminal(timeoutCtx, permissions, input)
		return nil, output, err
	case "send_terminal_keys":
		output, err := r.mcpSendTerminalKeys(timeoutCtx, permissions, input)
		return nil, output, err
	case "create_schedule":
		output, err := r.mcpCreateSchedule(timeoutCtx, permissions, input)
		return nil, output, err
	case "list_schedules":
		output, err := r.mcpListSchedules(timeoutCtx, permissions)
		return nil, output, err
	case "inspect_schedule":
		output, err := r.mcpScheduleOperation(timeoutCtx, permissions, "schedule/inspect", input)
		return nil, output, err
	case "pause_schedule":
		output, err := r.mcpScheduleOperation(timeoutCtx, permissions, "schedule/pause", input)
		return nil, output, err
	case "resume_schedule":
		output, err := r.mcpScheduleOperation(timeoutCtx, permissions, "schedule/resume", input)
		return nil, output, err
	case "delete_schedule":
		output, err := r.mcpScheduleOperation(timeoutCtx, permissions, "schedule/delete", input)
		return nil, output, err
	case "schedule_logs":
		output, err := r.mcpScheduleOperation(timeoutCtx, permissions, "schedule/logs", input)
		return nil, output, err
	case "run_schedule_once":
		output, err := r.mcpScheduleOperation(timeoutCtx, permissions, "schedule/run-once", input)
		return nil, output, err
	case "update_schedule":
		output, err := r.mcpUpdateSchedule(timeoutCtx, permissions, input)
		return nil, output, err
	}
	if def.operation == "__empty_list__" {
		return nil, map[string]any{"items": []any{}}, nil
	}
	payload, err := r.invokeRPC(timeoutCtx, permissions, def.operation, input, mcpToolTransform(def.name))
	if err != nil {
		return nil, nil, err
	}
	return nil, payload, nil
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
		if definition.outputSchema != "" {
			tool.OutputSchema = json.RawMessage(definition.outputSchema)
		}
		if definition.readOnly {
			tool.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true}
		}
		mcp.AddTool[map[string]any, any](server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, input map[string]any) (*mcp.CallToolResult, any, error) {
			if input == nil {
				input = map[string]any{}
			}
			return executeMCPTool(ctx, r, definition, permissions, input)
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
