package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/authz"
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
		return buildMCPServerForPermissions(r, mcpPermissionsFromContext(req.Context()), mcpCallerAgentIDFromContext(req.Context()) != "")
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

type mcpToolDefinition struct {
	name         string
	title        string
	description  string
	permission   string
	readOnly     bool
	inputSchema  string
	outputSchema string
}

const mcpGenericInputSchema = `{"type":"object","additionalProperties":true}`

const mcpNoInputSchema = `{"type":"object","properties":{},"additionalProperties":false}`

func mcpToolDefs() []mcpToolDefinition {
	def := func(name, title, description, permission, inputSchema, outputSchema string, readOnly bool) mcpToolDefinition {
		return mcpToolDefinition{
			name: name, title: title, description: description, permission: permission,
			readOnly: readOnly, inputSchema: inputSchema, outputSchema: outputSchema,
		}
	}
	return []mcpToolDefinition{
		def("list_hosts", "List hosts", "Discover this host and registered destination hosts for fleet tools.", "daemon.read", mcpListHostsInputSchema, mcpHostDirectoryOutputSchema, true),
		def("list_workspaces", "List workspaces", "List active workspaces as compact summaries. Supports search query, projectId, and cwd filtering, bounded by limit (default 20, max 100).", "workspace.read", mcpListWorkspacesInputSchema, mcpListWorkspacesOutputSchema, true),
		def("inspect_workspace", "Inspect workspace", "Inspect a single active workspace in full detail, including metadata, branches, labels, status, and timestamps.", "workspace.read", mcpInspectWorkspaceInputSchema, mcpInspectWorkspaceOutputSchema, true),
		def("list_agents", "List agents", "List recent agents as compact summaries across the host. Supports search query, workspaceId, cwd, statuses, and labels filtering, bounded by limit (default 20, max 100).", "workspace.read", mcpListAgentsInputSchema, mcpListAgentsOutputSchema, true),
		def("get_agent_status", "Get agent status", "Return the latest snapshot for an agent, including lifecycle state, capabilities, and pending permissions.", "workspace.read", mcpGetAgentStatusInputSchema, mcpGetAgentStatusOutputSchema, true),
		def("get_agent_activity", "Get agent activity", "Return recent agent timeline entries as a curated summary.", "workspace.read", mcpGetAgentActivityInputSchema, mcpGetAgentActivityOutputSchema, true),
		def("list_workspace_scripts", "List workspace scripts", "List configured workspace scripts and their lifecycle, service port, active tunnel, health, and terminal ID.", "workspace.read", mcpListWorkspaceScriptsInputSchema, mcpListWorkspaceScriptsOutputSchema, true),
		def("list_terminals", "List terminals", "List terminals for one working directory or across all working directories.", "workspace.read", mcpListTerminalsInputSchema, mcpListTerminalsOutputSchema, true),
		def("capture_terminal", "Capture terminal", "Capture plain-text terminal output lines from a terminal session.", "workspace.read", mcpCaptureTerminalInputSchema, mcpCaptureTerminalOutputSchema, true),
		def("list_pending_permissions", "List pending permissions", "Return all pending permission requests across all agents with the normalized payloads.", "workspace.read", mcpNoInputSchema, mcpListPendingPermissionsOutputSchema, true),
		def("list_providers", "List providers", "List configured agent providers, availability, and their modes.", "daemon.read", mcpNoInputSchema, mcpListProvidersOutputSchema, true),
		def("list_models", "List models", "List models for a provider.", "daemon.read", mcpListModelsInputSchema, mcpListModelsOutputSchema, true),
		def("list_profiles", "List profiles", "List agent profiles: named provider/model/mode bundles a human configured for specific kinds of work. Read each profile's notes to pick the one that fits the task; copy its values into create_agent. Returns an empty list if none are configured.", "daemon.read", mcpNoInputSchema, mcpListProfilesOutputSchema, true),
		def("inspect_provider", "Inspect provider", "Inspect compact provider capabilities for orchestration, including modes and draft feature settings. Use list_models for the full model list.", "daemon.read", mcpInspectProviderInputSchema, mcpInspectProviderOutputSchema, true),
		def("create_workspace", "Create workspace", "Create a workspace using an existing local checkout, a new BySpace-managed worktree, or a standalone managed directory without a project.", "workspace.manage", mcpCreateWorkspaceInputSchema, mcpWorkspaceSummaryOutputSchema, false),
		def("archive_workspace", "Archive workspace", "Archive a workspace. If archiving would delete or interrupt something, the call fails and lists the warnings without changing anything. Report them to the user. Pass force: true only when the user agreed or the work is known to be disposable.", "workspace.manage", mcpArchiveWorkspaceInputSchema, mcpArchiveWorkspaceOutputSchema, false),
		def("rename_workspace", "Rename workspace", "Rename a workspace by setting its user-visible title. Omit workspaceId to rename your current workspace.", "workspace.manage", mcpRenameWorkspaceInputSchema, mcpRenameWorkspaceOutputSchema, false),
		def("update_workspace", "Update workspace", "Update a workspace's title and/or structured metadata. Omit workspaceId to update your current workspace. Metadata is a top-level patch where keys replace their values and null removes a key.", "workspace.manage", mcpUpdateWorkspaceInputSchema, mcpWorkspaceSummaryOutputSchema, false),
		def("create_agent", "Create agent", "Create an agent and start its initial turn asynchronously (returns without waiting for completion). Requires a <provider>/<model> pair and an initial prompt.", "workspace.write", mcpCreateAgentInputSchema, mcpCreateAgentOutputSchema, false),
		def("send_agent_prompt", "Send agent prompt", "Send a prompt to an agent and return immediately without changing subscriptions.", "workspace.write", mcpSendAgentPromptInputSchema, mcpSendAgentPromptOutputSchema, false),
		def("cancel_agent", "Cancel agent", "Abort an agent's active run while keeping the agent session alive for future prompts.", "workspace.write", mcpAgentIDInputSchema, mcpSuccessOutputSchema, false),
		def("archive_agent", "Archive agent", "Soft-deletes an agent, interrupting an active run if needed, and removes it from active listings.", "workspace.write", mcpAgentIDInputSchema, mcpSuccessOutputSchema, false),
		def("kill_agent", "Kill agent", "Terminate an agent session permanently.", "workspace.write", mcpAgentIDInputSchema, mcpSuccessOutputSchema, false),
		def("update_agent", "Update agent", "Update an agent's display name, labels, and/or runtime settings.", "workspace.write", mcpUpdateAgentInputSchema, mcpSuccessOutputSchema, false),
		def("set_agent_mode", "Set agent mode", "Switch an agent's operational mode (for example plan, bypassPermissions, read-only, auto).", "workspace.write", mcpSetAgentModeInputSchema, mcpSetAgentModeOutputSchema, false),
		def("respond_to_permission", "Respond to permission", "Approve or deny a pending permission request.", "workspace.write", mcpRespondToPermissionInputSchema, mcpSuccessOutputSchema, false),
		def("start_workspace_script", "Start workspace script", "Start a configured byspace.json script through BySpace's managed launcher.", "workspace.write", mcpWorkspaceScriptInputSchema, mcpWorkspaceScriptOutputSchema, false),
		def("stop_workspace_script", "Stop workspace script", "Stop a running workspace script through its supervised terminal.", "workspace.write", mcpWorkspaceScriptInputSchema, mcpWorkspaceScriptOutputSchema, false),
		def("create_terminal", "Create terminal", "Creates a PTY terminal session in a working directory. Returns { id, name, cwd }.", "workspace.write", mcpCreateTerminalInputSchema, mcpTerminalSummaryOutputSchema, false),
		def("kill_terminal", "Kill terminal", "Terminates an existing terminal session.", "workspace.write", mcpTerminalIDInputSchema, mcpSuccessOutputSchema, false),
		def("send_terminal_keys", "Send terminal keys", "Send text or a key token (Enter, Tab, Escape, Space, BSpace, Up, Down, Left, Right, Home, End, Insert, Delete, PageUp, PageDown, F1-F12; combine C-, M-, S- prefixes). Set literal=true to send text unchanged.", "workspace.write", mcpSendTerminalKeysInputSchema, mcpSuccessOutputSchema, false),
		def("create_schedule", "Create schedule", "Create a recurring schedule that starts a new agent on a cron cadence. A matching name and target refresh an active or paused schedule. It resumes only if its run limit and expiry allow further runs.", "automation.manage", mcpCreateScheduleInputSchema, mcpScheduleSummaryOutputSchema, false),
		def("list_schedules", "List schedules", "List all new-agent schedules managed by the daemon.", "automation.manage", mcpNoInputSchema, mcpListSchedulesOutputSchema, true),
		def("inspect_schedule", "Inspect schedule", "Inspect a schedule and its run history.", "automation.manage", mcpScheduleIDInputSchema, mcpStoredScheduleOutputSchema, true),
		def("pause_schedule", "Pause schedule", "Pause an active schedule.", "automation.manage", mcpScheduleIDInputSchema, mcpSuccessOutputSchema, false),
		def("resume_schedule", "Resume schedule", "Resume a paused schedule.", "automation.manage", mcpScheduleIDInputSchema, mcpSuccessOutputSchema, false),
		def("delete_schedule", "Delete schedule", "Delete a schedule permanently.", "automation.manage", mcpScheduleIDInputSchema, mcpSuccessOutputSchema, false),
		def("update_schedule", "Update schedule", "Update an existing schedule. Only provided fields are changed; omitted fields remain unchanged.", "automation.manage", mcpUpdateScheduleInputSchema, mcpStoredScheduleOutputSchema, false),
		def("schedule_logs", "Schedule logs", "Get the run history (logs) for a schedule.", "automation.manage", mcpScheduleIDInputSchema, mcpScheduleLogsOutputSchema, true),
		def("run_schedule_once", "Run schedule once", "Run a schedule immediately without changing its cron cadence.", "automation.manage", mcpScheduleIDInputSchema, mcpStoredScheduleOutputSchema, false),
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
	case "subscribe_agent", "unsubscribe_agent", "list_agent_subscriptions", "subscribe_change_request", "unsubscribe_change_request":
		out, err := r.mcpSubscription(timeoutCtx, def.name, input)
		return nil, out, err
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
	case "create_heartbeat", "delete_heartbeat":
		output, err := r.mcpHeartbeat(timeoutCtx, def.name, input)
		return nil, output, err
	case "create_schedule":
		output, err := r.mcpCreateSchedule(timeoutCtx, permissions, input)
		return nil, output, err
	case "list_schedules":
		output, err := r.mcpListSchedules(timeoutCtx, permissions)
		return nil, output, err
	case "inspect_schedule":
		output, err := r.mcpScheduleOperation(timeoutCtx, permissions, "schedule.inspect.request", input)
		return nil, output, err
	case "pause_schedule":
		output, err := r.mcpScheduleOperation(timeoutCtx, permissions, "schedule.pause.request", input)
		return nil, output, err
	case "resume_schedule":
		output, err := r.mcpScheduleOperation(timeoutCtx, permissions, "schedule.resume.request", input)
		return nil, output, err
	case "delete_schedule":
		output, err := r.mcpScheduleOperation(timeoutCtx, permissions, "schedule.delete.request", input)
		return nil, output, err
	case "schedule_logs":
		output, err := r.mcpScheduleOperation(timeoutCtx, permissions, "schedule.logs.request", input)
		return nil, output, err
	case "run_schedule_once":
		output, err := r.mcpScheduleOperation(timeoutCtx, permissions, "schedule.run_once.request", input)
		return nil, output, err
	case "update_schedule":
		output, err := r.mcpUpdateSchedule(timeoutCtx, permissions, input)
		return nil, output, err
	}
	return nil, nil, fmt.Errorf("MCP tool %s is not handled", def.name)
}

func buildMCPServerForPermissions(r *mcpServerRuntime, permissions []string, agentScoped bool) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Name: "byspace", Title: "BySpace", Version: r.s.version,
	}, &mcp.ServerOptions{HasTools: true})
	granted := map[string]struct{}{}
	for _, permission := range permissions {
		granted[permission] = struct{}{}
	}
	defs := mcpToolDefs()
	if agentScoped {
		defs = append(defs, mcpHeartbeatTools...)
		defs = append(defs, mcpSubscriptionTools...)
	}
	for _, def := range defs {
		if def.name == "respond_to_permission" && !authz.New(permissions).AllowsInbound("agent.permission.respond.request") {
			continue
		}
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
			result, output, err := executeMCPTool(ctx, r, definition, permissions, input)
			switch definition.name {
			case "list_pending_permissions", "get_agent_status", "get_agent_activity", "list_agents":
				caller, _ := ctx.Value(permissionCallerKey{}).(permissionCaller)
				if caller.canRead == nil || !caller.canRead() {
					return nil, nil, fmt.Errorf("Session access changed")
				}
			}
			return result, output, err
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
