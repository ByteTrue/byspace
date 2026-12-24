package server

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// mcpToolPermissionRule is the MCP surface's mapping from a top-level tool to the daemon
// permission that exposes it and the authorization-table operations that back its work.
// Tools that update workspace records directly have no WebSocket RPC; their permission and
// read-only classification are still checked against the daemon permission table.
type mcpToolPermissionRule struct {
	permission string
	operations []string
	readOnly   bool
}

var mcpToolPermissionRules = map[string]mcpToolPermissionRule{
	"list_hosts":               {permission: "daemon.read", operations: []string{"hosts.list.request"}, readOnly: true},
	"list_workspaces":          {permission: "workspace.read", operations: []string{"fetch_workspaces_request"}, readOnly: true},
	"inspect_workspace":        {permission: "workspace.read", operations: []string{"fetch_workspaces_request"}, readOnly: true},
	"list_agents":              {permission: "workspace.read", operations: []string{"fetch_agents_request"}, readOnly: true},
	"get_agent_status":         {permission: "workspace.read", operations: []string{"fetch_agent_request"}, readOnly: true},
	"get_agent_activity":       {permission: "workspace.read", operations: []string{"fetch_agent_history_request", "fetch_agent_timeline_request"}, readOnly: true},
	"list_workspace_scripts":   {permission: "workspace.read", operations: []string{"workspace.script.list.request"}, readOnly: true},
	"list_terminals":           {permission: "workspace.read", operations: []string{"list_terminals_request"}, readOnly: true},
	"capture_terminal":         {permission: "workspace.read", operations: []string{"capture_terminal_request"}, readOnly: true},
	"list_pending_permissions": {permission: "workspace.read", operations: []string{"fetch_agents_request"}, readOnly: true},
	"list_providers":           {permission: "daemon.read", operations: []string{"list_available_providers_request"}, readOnly: true},
	"list_models":              {permission: "daemon.read", operations: []string{"list_provider_models_request"}, readOnly: true},
	"list_profiles":            {permission: "daemon.read", operations: []string{"agent.profile.list.request"}, readOnly: true},
	"inspect_provider":         {permission: "daemon.read", operations: []string{"list_provider_modes_request", "list_provider_features_request", "list_available_providers_request"}, readOnly: true},
	"create_workspace":         {permission: "workspace.manage", operations: []string{"workspace.create.request"}},
	"archive_workspace":        {permission: "workspace.manage", operations: []string{"archive_workspace_request"}},
	"rename_workspace":         {permission: "workspace.manage"},
	"update_workspace":         {permission: "workspace.manage"},
	"create_agent":             {permission: "workspace.write", operations: []string{"create_agent_request"}},
	"send_agent_prompt":        {permission: "workspace.write", operations: []string{"send_agent_message_request", "set_agent_mode_request"}},
	"cancel_agent":             {permission: "workspace.write", operations: []string{"cancel_agent_request"}},
	"archive_agent":            {permission: "workspace.write", operations: []string{"archive_agent_request"}},
	"kill_agent":               {permission: "workspace.write", operations: []string{"delete_agent_request"}},
	"update_agent":             {permission: "workspace.write", operations: []string{"agent.config.apply.request", "set_agent_model_request", "set_agent_thinking_request", "update_agent_request"}},
	"set_agent_mode":           {permission: "workspace.write", operations: []string{"set_agent_mode_request"}},
	"respond_to_permission":    {permission: "workspace.write", operations: []string{"agent.permission.respond.request"}},
	"start_workspace_script":   {permission: "workspace.write", operations: []string{"workspace.script.start.request"}},
	"stop_workspace_script":    {permission: "workspace.write", operations: []string{"workspace.script.stop.request"}},
	"create_terminal":          {permission: "workspace.write", operations: []string{"create_terminal_request"}},
	"kill_terminal":            {permission: "workspace.write", operations: []string{"kill_terminal_request"}},
	"send_terminal_keys":       {permission: "workspace.write", operations: []string{"terminal_input"}},
	"create_schedule":          {permission: "automation.manage", operations: []string{"schedule/create"}},
	"list_schedules":           {permission: "automation.manage", operations: []string{"schedule/list"}, readOnly: true},
	"inspect_schedule":         {permission: "automation.manage", operations: []string{"schedule/inspect"}, readOnly: true},
	"pause_schedule":           {permission: "automation.manage", operations: []string{"schedule/pause"}},
	"resume_schedule":          {permission: "automation.manage", operations: []string{"schedule/resume"}},
	"delete_schedule":          {permission: "automation.manage", operations: []string{"schedule/delete"}},
	"update_schedule":          {permission: "automation.manage", operations: []string{"schedule/update"}},
	"schedule_logs":            {permission: "automation.manage", operations: []string{"schedule/logs"}, readOnly: true},
	"run_schedule_once":        {permission: "automation.manage", operations: []string{"schedule/run-once"}},
}

// validateMCPToolPermissions checks the registered catalog, tool definitions, permission
// mapping and authorization table against each other in both directions. It returns
// deterministic problem descriptions, including missing mappings, orphan entries and
// classification mismatches, and nothing for an aligned catalog.
func validateMCPToolPermissions(
	registered []string,
	defs []mcpToolDefinition,
	rules map[string]mcpToolPermissionRule,
	inbound map[string][]string,
	validPermissions []string,
) []string {
	problems := make([]string, 0)
	valid := make(map[string]bool, len(validPermissions))
	for _, permission := range validPermissions {
		valid[permission] = true
	}

	catalog := make(map[string]bool, len(registered))
	for _, name := range registered {
		if strings.TrimSpace(name) == "" {
			problems = append(problems, "empty registered tool name")
			continue
		}
		if catalog[name] {
			problems = append(problems, fmt.Sprintf("duplicate registered tool %q", name))
			continue
		}
		catalog[name] = true
	}

	defsByName := make(map[string]mcpToolDefinition, len(defs))
	for _, def := range defs {
		if _, duplicate := defsByName[def.name]; duplicate {
			problems = append(problems, fmt.Sprintf("duplicate tool definition %q", def.name))
			continue
		}
		defsByName[def.name] = def
		if !catalog[def.name] {
			problems = append(problems, fmt.Sprintf("tool definition %q is not registered", def.name))
		}
	}
	for name := range catalog {
		if _, ok := defsByName[name]; !ok {
			problems = append(problems, fmt.Sprintf("registered tool %q has no definition", name))
		}
	}

	for name := range catalog {
		rule, ok := rules[name]
		if !ok {
			problems = append(problems, fmt.Sprintf("missing permission mapping for tool %q", name))
			continue
		}
		def, ok := defsByName[name]
		if !ok {
			continue
		}
		if rule.permission == "" {
			problems = append(problems, fmt.Sprintf("classification mismatch: tool %q has no permission", name))
		}
		if !valid[rule.permission] {
			problems = append(problems, fmt.Sprintf("classification mismatch: tool %q uses unknown permission %q", name, rule.permission))
		}
		if def.permission != rule.permission {
			problems = append(problems, fmt.Sprintf("classification mismatch: tool %q permission %q does not match mapping %q", name, def.permission, rule.permission))
		}
		if !valid[def.permission] {
			problems = append(problems, fmt.Sprintf("classification mismatch: tool %q definition uses unknown permission %q", name, def.permission))
		}
		if def.readOnly != rule.readOnly {
			problems = append(problems, fmt.Sprintf("classification mismatch: tool %q readOnly=%t does not match mapping readOnly=%t", name, def.readOnly, rule.readOnly))
		}
		if strings.HasSuffix(rule.permission, ".read") && !rule.readOnly {
			problems = append(problems, fmt.Sprintf("classification mismatch: tool %q read permission %q is not marked read-only", name, rule.permission))
		}
		for _, operation := range rule.operations {
			if strings.TrimSpace(operation) == "" {
				problems = append(problems, fmt.Sprintf("classification mismatch: tool %q maps to an empty operation", name))
				continue
			}
			requirements, ok := inbound[operation]
			if !ok {
				problems = append(problems, fmt.Sprintf("classification mismatch: tool %q maps to unclassified operation %q", name, operation))
				continue
			}
			if !slices.Contains(requirements, rule.permission) {
				problems = append(problems, fmt.Sprintf("classification mismatch: tool %q permission %q is not accepted by authorization for %q (%v)", name, rule.permission, operation, requirements))
			}
		}
	}

	for name := range rules {
		if !catalog[name] {
			problems = append(problems, fmt.Sprintf("orphan permission mapping entry for tool %q", name))
		}
	}
	sort.Strings(problems)
	return problems
}
