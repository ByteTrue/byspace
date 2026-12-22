package server

import "fmt"

const mcpAgentStatusEnum = `["initializing","idle","running","error","closed"]`

const mcpSuccessOutputSchema = `{"type":"object","properties":{"success":{"type":"boolean"}},"required":["success"],"additionalProperties":false}`

const mcpAgentIDInputSchema = `{
  "type":"object",
  "properties":{
    "agentId":{"type":"string","minLength":1,"description":"Full agent UUID or a unique ID prefix."}
  },
  "required":["agentId"],
  "additionalProperties":false
}`

const mcpListAgentsInputSchema = `{
  "type":"object",
  "properties":{
    "query":{"type":"string","description":"Search query ranked across title, ID, directory path, workspace name, branch, project name, and provider/model."},
    "workspaceId":{"type":"string","minLength":1,"description":"Filter to an exact workspace ID."},
    "cwd":{"type":"string","minLength":1,"description":"Filter to exact or descendant directory path (expands leading ~)."},
    "statuses":{"type":"array","items":{"type":"string","enum":["initializing","idle","running","error","closed"]},"description":"Filter by agent lifecycle status."},
    "labels":{"type":"object","additionalProperties":{"type":"string"},"description":"Filter by exact label key=value pairs."},
    "includeArchived":{"type":"boolean","default":false,"description":"Include archived agents (defaults to false)."},
    "includeBackground":{"type":"boolean","default":false,"description":"Include background agents and agents in background workspaces (defaults to false)."},
    "limit":{"type":"integer","minimum":1,"maximum":100,"default":20,"description":"Maximum number of agents to return (default 20, max 100)."},
    "serverId":{"type":"string","minLength":1,"description":"Destination server ID from list_hosts; omit for this host."}
  },
  "additionalProperties":false
}`

const mcpAgentDiscoveryItemSchema = `{
  "type":"object",
  "properties":{
    "agentId":{"type":"string"},
    "title":{"type":"string"},
    "status":{"type":"string","enum":["initializing","idle","running","error","closed"]},
    "waitingOn":{"type":"integer","minimum":1},
    "provider":{"type":"string"},
    "workspaceId":{"type":"string"},
    "cwd":{"type":"string"},
    "updatedAt":{"type":"string"},
    "requiresAttention":{"const":true},
    "attentionReason":{"type":"string"},
    "background":{"const":true},
    "archivedAt":{"type":"string"},
    "labels":{"type":"object","additionalProperties":{"type":"string"}}
  },
  "required":["agentId","title","status","provider","cwd","updatedAt"],
  "additionalProperties":false
}`

var mcpListAgentsOutputSchema = fmt.Sprintf(`{
  "type":"object",
  "properties":{
    "agents":{"type":"array","items":%s},
    "totalCount":{"type":"integer","minimum":0},
    "hasMore":{"type":"boolean"}
  },
  "required":["agents","totalCount","hasMore"],
  "additionalProperties":false
}`, mcpAgentDiscoveryItemSchema)

const mcpProviderModeSchema = `{
  "type":"object",
  "properties":{
    "id":{"type":"string"},
    "label":{"type":["string","null"]},
    "description":{"type":["string","null"]},
    "icon":{"type":["string","null"]},
    "colorTier":{"type":["string","null"]},
    "permissionTier":{"type":["string","null"]},
    "isUnattended":{"type":["boolean","null"]}
  },
  "required":["id","label"],
  "additionalProperties":true
}`

const mcpAgentPermissionRequestSchema = `{
  "type":"object",
  "properties":{
    "id":{"type":"string"},
    "provider":{"type":"string"},
    "name":{"type":"string"},
    "mcp":{"type":"object","properties":{"server":{"type":"string"},"tool":{"type":"string"}},"required":["server","tool"],"additionalProperties":true},
    "kind":{"type":"string","enum":["tool","plan","question","mode","other"]},
    "title":{"type":"string"},
    "description":{"type":"string"},
    "input":{"type":"object","additionalProperties":true},
    "detail":{},
    "suggestions":{"type":"array","items":{"type":"object","additionalProperties":true}},
    "actions":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"label":{"type":"string"},"behavior":{"type":"string","enum":["allow","deny"]},"variant":{"type":"string"},"intent":{"type":"string"}},"required":["id","label","behavior"],"additionalProperties":true}},
    "metadata":{"type":"object","additionalProperties":true}
  },
  "required":["id","provider","name","kind"],
  "additionalProperties":true
}`

const mcpAgentFeatureSchema = `{
  "type":"object",
  "properties":{
    "type":{"type":"string","enum":["toggle","select"]},
    "id":{"type":"string"},
    "label":{"type":"string"},
    "description":{"type":"string"},
    "tooltip":{"type":"string"},
    "icon":{"type":"string"},
    "value":{"type":["boolean","string","null"]},
    "options":{"type":"array","items":{"type":"object","additionalProperties":true}}
  },
  "required":["type","id","label"],
  "additionalProperties":true
}`

const mcpAgentCapabilitiesSchema = `{
  "type":"object",
  "properties":{
    "supportsStreaming":{"type":"boolean"},
    "supportsSessionPersistence":{"type":"boolean"},
    "supportsSessionListing":{"type":"boolean"},
    "supportsDynamicModes":{"type":"boolean"},
    "supportsMcpServers":{"type":"boolean"},
    "supportsReasoningStream":{"type":"boolean"},
    "supportsToolInvocations":{"type":"boolean"},
    "supportsRewindConversation":{"type":"boolean"},
    "supportsRewindFiles":{"type":"boolean"},
    "supportsRewindBoth":{"type":"boolean"}
  },
  "required":["supportsStreaming","supportsSessionPersistence","supportsDynamicModes","supportsMcpServers","supportsReasoningStream","supportsToolInvocations"],
  "additionalProperties":{"type":"boolean"}
}`

var mcpAgentSnapshotSchema = fmt.Sprintf(`{
  "type":"object",
  "properties":{
    "id":{"type":"string"},
    "provider":{"type":"string"},
    "cwd":{"type":"string"},
    "workspaceId":{"type":"string"},
    "model":{"type":["string","null"]},
    "features":{"type":"array","items":%s},
    "options":{"type":"object","additionalProperties":true},
    "controls":{"type":"array","items":{"type":"object","additionalProperties":true}},
    "thinkingOptionId":{"type":["string","null"]},
    "effectiveThinkingOptionId":{"type":["string","null"]},
    "createdAt":{"type":"string"},
    "updatedAt":{"type":"string"},
    "lastUserMessageAt":{"type":["string","null"]},
    "status":{"type":"string","enum":["initializing","idle","running","error","closed"]},
    "backgroundWork":{"type":"object","additionalProperties":true},
    "waitingOn":{"type":"integer","minimum":0},
    "localWaitingOn":{"type":"integer","minimum":0},
    "activeTurn":{"anyOf":[{"type":"null"},{"type":"object","properties":{"turnId":{"type":"string"},"startedAt":{"type":["string","null"]}},"required":["turnId","startedAt"],"additionalProperties":true}]},
    "nextTurnPending":{"type":"boolean"},
    "lastSettledTurnId":{"type":["string","null"]},
    "capabilities":%s,
    "currentModeId":{"type":["string","null"]},
    "availableModes":{"type":"array","items":%s},
    "pendingPermissions":{"type":"array","items":%s},
    "persistence":{"anyOf":[{"type":"null"},{"type":"object","properties":{"provider":{"type":"string"},"sessionId":{"type":"string"},"nativeHandle":{"type":"string"},"metadata":{"type":"object","additionalProperties":true}},"required":["provider","sessionId"],"additionalProperties":true}]},
    "runtimeInfo":{"type":"object","properties":{"provider":{"type":"string"},"sessionId":{"type":["string","null"]},"model":{"type":["string","null"]},"thinkingOptionId":{"type":["string","null"]},"modeId":{"type":["string","null"]},"extra":{"type":"object","additionalProperties":true}},"required":["provider","sessionId"],"additionalProperties":true},
    "usageScopeKey":{"type":"string"},
    "lastUsage":{"type":"object","additionalProperties":true},
    "sessionMetrics":{"type":"array","items":{"type":"object","additionalProperties":true}},
    "lastError":{"type":"string"},
    "title":{"type":["string","null"]},
    "labels":{"type":"object","additionalProperties":{"type":"string"}},
    "metadata":{"type":"object","additionalProperties":true},
    "requiresAttention":{"type":"boolean"},
    "attentionReason":{"type":["string","null"],"enum":["finished","error","permission",null]},
    "attentionTimestamp":{"type":["string","null"]},
    "archivedAt":{"type":["string","null"]},
    "providerUnavailable":{"type":"boolean"},
    "internal":{"type":"boolean"},
    "background":{"type":"boolean"}
  },
  "required":["id","provider","cwd","model","createdAt","updatedAt","lastUserMessageAt","status","capabilities","currentModeId","availableModes","pendingPermissions","persistence","title","labels"],
  "additionalProperties":true
}`, mcpAgentFeatureSchema, mcpAgentCapabilitiesSchema, mcpProviderModeSchema, mcpAgentPermissionRequestSchema)

const mcpGetAgentStatusInputSchema = `{
  "type":"object",
  "properties":{
    "agentId":{"type":"string","minLength":1,"description":"Full agent UUID or a unique ID prefix."},
    "serverId":{"type":"string","minLength":1,"description":"Destination server ID from list_hosts; omit for this host."}
  },
  "required":["agentId"],
  "additionalProperties":false
}`

var mcpGetAgentStatusOutputSchema = fmt.Sprintf(`{
  "type":"object",
  "properties":{
    "status":{"type":"string","enum":%s},
    "snapshot":%s
  },
  "required":["status","snapshot"],
  "additionalProperties":false
}`, mcpAgentStatusEnum, mcpAgentSnapshotSchema)

const mcpGetAgentActivityInputSchema = `{
  "type":"object",
  "properties":{
    "agentId":{"type":"string","minLength":1,"description":"Full agent UUID or a unique ID prefix."},
    "limit":{"type":"number","description":"Optional limit for number of activities to include (most recent first)."},
    "serverId":{"type":"string","minLength":1,"description":"Destination server ID from list_hosts; omit for this host."}
  },
  "required":["agentId"],
  "additionalProperties":false
}`

const mcpGetAgentActivityOutputSchema = `{
  "type":"object",
  "properties":{
    "agentId":{"type":"string"},
    "updateCount":{"type":"number"},
    "currentModeId":{"type":["string","null"]},
    "content":{"type":"string"}
  },
  "required":["agentId","updateCount","currentModeId","content"],
  "additionalProperties":false
}`

const mcpCreateAgentInputSchema = `{
  "type":"object",
  "properties":{
    "title":{"type":"string","minLength":1,"maxLength":60,"description":"Short descriptive title (<= 60 chars) summarizing the agent's focus."},
    "provider":{"type":"string","minLength":1,"pattern":"^[^/]+/.+$","description":"Provider and model in the <provider>/<model> format."},
    "initialPrompt":{"type":"string","minLength":1,"description":"Required first task to run immediately after creation."},
    "workspaceId":{"type":"string","minLength":1,"description":"Existing workspace ID. Top-level creation without workspaceId creates a new local workspace."},
    "labels":{"type":"object","additionalProperties":{"type":"string"},"description":"Labels to set on the agent."},
    "settings":{"type":"object","properties":{
      "modeId":{"type":"string","description":"Session mode to configure before the first run."},
      "thinkingOptionId":{"type":"string","description":"Thinking option ID."},
      "features":{"type":"object","additionalProperties":true,"description":"Provider-specific feature values."},
      "systemPrompt":{"type":"string","description":"Optional system prompt applied to the new agent."}
    },"additionalProperties":false},
    "background":{"type":"boolean","description":"Hide the agent from tabs, default lists, subagent track, and notifications."},
    "detached":{"type":"boolean","description":"Agent-scoped only: create an independent agent with no parent link."},
    "subscribe":{"type":"boolean","description":"Agent-scoped only: create a durable subscription for lifecycle updates."},
    "serverId":{"type":"string","minLength":1,"description":"Destination server ID from list_hosts; omit for this host."}
  },
  "required":["title","provider","initialPrompt"],
  "additionalProperties":false
}`

var mcpCreateAgentOutputSchema = fmt.Sprintf(`{
  "type":"object",
  "properties":{
    "agentId":{"type":"string"},
    "type":{"type":"string"},
    "status":{"type":"string","enum":%s},
    "cwd":{"type":"string"},
    "workspaceId":{"type":"string"},
    "currentModeId":{"type":["string","null"]},
    "availableModes":{"type":"array","items":%s},
    "detached":{"type":"boolean"},
    "subscribed":{"type":"boolean"},
    "guidance":{"type":"string"}
  },
  "required":["agentId","type","status","cwd","currentModeId","availableModes"],
  "additionalProperties":false
}`, mcpAgentStatusEnum, mcpProviderModeSchema)

const mcpSendAgentPromptInputSchema = `{
  "type":"object",
  "properties":{
    "agentId":{"type":"string","minLength":1,"description":"Full agent UUID or a unique ID prefix."},
    "prompt":{"type":"string","description":"Prompt text to send."},
    "sessionMode":{"type":"string","description":"Optional mode ID to apply before running the prompt."},
    "activeTurnBehavior":{"type":"string","enum":["interrupt","steer","queue"],"description":"Delivery mode when a turn is running."},
    "serverId":{"type":"string","minLength":1,"description":"Destination server ID from list_hosts; omit for this host."}
  },
  "required":["agentId","prompt"],
  "additionalProperties":false
}`

const mcpSendAgentPromptOutputSchema = `{
  "type":"object",
  "properties":{
    "success":{"type":"boolean"},
    "disposition":{"type":"string","enum":["turn_started","out_of_band","steered"]},
    "deliveryStatus":{"type":"string","enum":["queued"]},
    "messageId":{"type":"string"},
    "activeTurnBehavior":{"type":"string","enum":["interrupt","steer","queue"]},
    "status":{"type":"string","enum":["initializing","idle","running","error","closed"]},
    "subscribed":{"type":"boolean"},
    "guidance":{"type":"string"}
  },
  "required":["success","status"],
  "additionalProperties":false
}`

const mcpUpdateAgentInputSchema = `{
  "type":"object",
  "properties":{
    "agentId":{"type":"string","minLength":1,"description":"Full agent UUID or a unique ID prefix."},
    "name":{"type":"string","description":"Updated display name."},
    "labels":{"type":"object","additionalProperties":{"type":"string"},"description":"Labels to set on the agent."},
    "settings":{"type":"object","properties":{
      "modeId":{"type":"string","description":"Session mode ID."},
      "model":{"type":["string","null"],"description":"Model ID. Pass null to clear."},
      "thinkingOptionId":{"type":["string","null"],"description":"Thinking option ID. Pass null to clear."},
      "features":{"type":"object","additionalProperties":true,"description":"Provider-specific feature values."}
    },"additionalProperties":false}
  },
  "required":["agentId"],
  "additionalProperties":false
}`

const mcpSetAgentModeInputSchema = `{
  "type":"object",
  "properties":{
    "agentId":{"type":"string","minLength":1,"description":"Full agent UUID or a unique ID prefix."},
    "modeId":{"type":"string","minLength":1,"description":"Target provider mode ID."}
  },
  "required":["agentId","modeId"],
  "additionalProperties":false
}`

const mcpSetAgentModeOutputSchema = `{
  "type":"object",
  "properties":{
    "success":{"type":"boolean"},
    "newMode":{"type":"string"}
  },
  "required":["success","newMode"],
  "additionalProperties":false
}`

const mcpRespondToPermissionInputSchema = `{
  "type":"object",
  "properties":{
    "agentId":{"type":"string","minLength":1,"description":"Full agent UUID or a unique ID prefix."},
    "requestId":{"type":"string","minLength":1,"description":"Pending permission request ID."},
    "response":{"type":"object","properties":{
      "behavior":{"type":"string","enum":["allow","deny"]},
      "selectedActionId":{"type":"string"},
      "updatedInput":{"type":"object","additionalProperties":true},
      "updatedPermissions":{"type":"array","items":{"type":"object","additionalProperties":true}},
      "message":{"type":"string"},
      "interrupt":{"type":"boolean"}
    },"required":["behavior"],"additionalProperties":false}
  },
  "required":["agentId","requestId","response"],
  "additionalProperties":false
}`

const mcpListWorkspaceScriptsInputSchema = `{
  "type":"object",
  "properties":{
    "workspaceId":{"type":"string","minLength":1,"description":"Workspace ID whose configured scripts to list."}
  },
  "required":["workspaceId"],
  "additionalProperties":false
}`

const mcpWorkspaceScriptInputSchema = `{
  "type":"object",
  "properties":{
    "workspaceId":{"type":"string","minLength":1,"description":"Workspace ID containing the configured script."},
    "scriptName":{"type":"string","minLength":1,"description":"Configured byspace.json script name."}
  },
  "required":["workspaceId","scriptName"],
  "additionalProperties":false
}`

const mcpWorkspaceScriptTunnelSchema = `{
  "type":"object",
  "properties":{
    "exposureId":{"type":"string"},
    "providerId":{"type":"string"},
    "state":{"type":"string","enum":["connecting","ready","reconnecting","error","closed"]},
    "url":{"type":["string","null"]},
    "stability":{"type":["string","null"],"enum":["ephemeral","stable",null]},
    "detail":{"type":["string","null"]},
    "error":{"type":["string","null"]}
  },
  "required":["exposureId","providerId","state","url","stability","detail","error"],
  "additionalProperties":false
}`

var mcpWorkspaceScriptPayloadSchema = fmt.Sprintf(`{
  "type":"object",
  "properties":{
    "scriptName":{"type":"string"},
    "type":{"type":"string","enum":["script","service"]},
    "port":{"type":["integer","null"],"minimum":1},
    "lifecycle":{"type":"string","enum":["running","stopped"]},
    "health":{"type":["string","null"],"enum":["healthy","unhealthy",null]},
    "exitCode":{"type":["integer","null"]},
    "terminalId":{"type":["string","null"]},
    "tunnel":{"anyOf":[{"type":"null"},%s]}
  },
  "required":["scriptName","port","lifecycle","health"],
  "additionalProperties":false
}`, mcpWorkspaceScriptTunnelSchema)

var mcpListWorkspaceScriptsOutputSchema = fmt.Sprintf(`{
  "type":"object",
  "properties":{
    "scripts":{"type":"array","items":%s}
  },
  "required":["scripts"],
  "additionalProperties":false
}`, mcpWorkspaceScriptPayloadSchema)

var mcpWorkspaceScriptOutputSchema = fmt.Sprintf(`{
  "type":"object",
  "properties":{
    "script":%s
  },
  "required":["script"],
  "additionalProperties":false
}`, mcpWorkspaceScriptPayloadSchema)

const mcpListTerminalsInputSchema = `{
  "type":"object",
  "properties":{
    "cwd":{"type":"string","description":"Optional working directory. Required unless all is true."},
    "all":{"type":"boolean","default":false,"description":"List terminals across all working directories."}
  },
  "additionalProperties":false
}`

const mcpListTerminalsOutputSchema = `{
  "type":"object",
  "properties":{
    "terminals":{"type":"array","items":{"type":"object","properties":{
      "id":{"type":"string"},
      "name":{"type":"string"},
      "cwd":{"type":"string"}
    },"required":["id","name","cwd"],"additionalProperties":false}}
  },
  "required":["terminals"],
  "additionalProperties":false
}`

const mcpCreateTerminalInputSchema = `{
  "type":"object",
  "properties":{
    "cwd":{"type":"string","description":"Working directory for the terminal."},
    "name":{"type":"string","description":"Optional display name for the terminal."}
  },
  "additionalProperties":false
}`

const mcpTerminalSummaryOutputSchema = `{
  "type":"object",
  "properties":{
    "id":{"type":"string"},
    "name":{"type":"string"},
    "cwd":{"type":"string"}
  },
  "required":["id","name","cwd"],
  "additionalProperties":false
}`

const mcpTerminalIDInputSchema = `{
  "type":"object",
  "properties":{
    "terminalId":{"type":"string","minLength":1,"description":"Terminal ID."}
  },
  "required":["terminalId"],
  "additionalProperties":false
}`

const mcpCaptureTerminalInputSchema = `{
  "type":"object",
  "properties":{
    "terminalId":{"type":"string","minLength":1,"description":"Terminal ID to capture."},
    "start":{"type":"number","description":"Starting line index. Overridden by scrollback: true."},
    "end":{"type":"number","description":"Ending line index."},
    "scrollback":{"type":"boolean","description":"Capture from the beginning of scrollback (start: 0)."},
    "stripAnsi":{"type":"boolean","default":true,"description":"Strip ANSI escape sequences. Default: true."}
  },
  "required":["terminalId"],
  "additionalProperties":false
}`

const mcpCaptureTerminalOutputSchema = `{
  "type":"object",
  "properties":{
    "terminalId":{"type":"string"},
    "lines":{"type":"array","items":{"type":"string"}},
    "totalLines":{"type":"integer","minimum":0}
  },
  "required":["terminalId","lines","totalLines"],
  "additionalProperties":false
}`

const mcpSendTerminalKeysInputSchema = `{
  "type":"object",
  "properties":{
    "terminalId":{"type":"string","minLength":1,"description":"Target terminal ID."},
    "keys":{"type":"string","description":"Key token or text to send."},
    "literal":{"type":"boolean","description":"Send keys literally without interpreting key tokens. Default: false."}
  },
  "required":["terminalId","keys"],
  "additionalProperties":false
}`

const mcpCreateScheduleInputSchema = `{
  "type":"object",
  "properties":{
    "prompt":{"type":"string","minLength":1,"description":"Prompt sent to each scheduled run."},
    "cron":{"type":"string","minLength":1,"description":"Five-field cron expression."},
    "timezone":{"type":"string","minLength":1,"description":"IANA time zone for the cron cadence (for example America/New_York). Default: UTC."},
    "name":{"type":"string","description":"Optional schedule name."},
    "provider":{"type":"string","minLength":1,"description":"Provider or provider/model (for example codex or codex/gpt-5.4)."},
    "cwd":{"type":"string","description":"Working directory. Defaults to the daemon cwd."},
    "isolation":{"type":"string","enum":["local","worktree"],"description":"Workspace isolation for scheduled runs."},
    "archiveOnFinish":{"type":"boolean","description":"Archive each run's workspace and agent when the run ends. Default: true; pass false to keep them active."},
    "maxRuns":{"type":"integer","minimum":1,"description":"Maximum number of runs (positive integer)."},
    "expiresIn":{"type":"string","minLength":1,"description":"Relative expiry duration: integer seconds or s/m/h units (for example 30s, 5m, 2h30m)."}
  },
  "required":["prompt","cron","provider"],
  "additionalProperties":false
}`

const mcpUpdateScheduleInputSchema = `{
  "type":"object",
  "properties":{
    "id":{"type":"string","minLength":1,"description":"Schedule ID."},
    "cron":{"type":"string","description":"New five-field cron expression."},
    "timezone":{"type":"string","minLength":1,"description":"IANA time zone for the cron cadence; requires cron."},
    "name":{"type":["string","null"],"description":"New schedule name, or null to clear."},
    "prompt":{"type":"string","minLength":1,"description":"Replacement prompt text."},
    "maxRuns":{"type":["integer","null"],"minimum":1,"description":"New positive run limit, or null to clear."},
    "provider":{"type":"string","minLength":1,"description":"New provider or provider/model."},
    "model":{"type":["string","null"],"minLength":1,"description":"New model ID, or null to clear."},
    "mode":{"type":["string","null"],"minLength":1,"description":"New mode ID, or null to clear."},
    "cwd":{"type":"string","minLength":1,"description":"New working directory."},
    "archiveOnFinish":{"type":"boolean","description":"Whether to archive later runs' workspaces when each run ends."},
    "expiresIn":{"type":"string","minLength":1,"description":"New relative expiry duration (integer seconds or s/m/h units). Mutually exclusive with clearExpires."},
    "clearExpires":{"type":"boolean","description":"Pass true to clear any schedule expiry."},
    "every":{"type":"string","description":"Legacy interval input converted to an equivalent five-field cron cadence."}
  },
  "required":["id"],
  "additionalProperties":false
}`

const mcpScheduleIDInputSchema = `{
  "type":"object",
  "properties":{
    "id":{"type":"string","minLength":1,"description":"Schedule ID."}
  },
  "required":["id"],
  "additionalProperties":false
}`

const mcpScheduleCadenceSchema = `{
  "oneOf":[
    {"type":"object","properties":{"type":{"const":"every"},"everyMs":{"type":"integer","minimum":1}},"required":["type","everyMs"],"additionalProperties":false},
    {"type":"object","properties":{"type":{"const":"cron"},"expression":{"type":"string","minLength":1},"timezone":{"type":"string","minLength":1}},"required":["type","expression"],"additionalProperties":false}
  ]
}`

const mcpScheduleTargetConfigSchema = `{
  "type":"object",
  "properties":{
    "provider":{"type":"string"},
    "cwd":{"type":"string"},
    "modeId":{"type":"string"},
    "model":{"type":"string"},
    "thinkingOptionId":{"type":"string"},
    "archiveOnFinish":{"type":"boolean"},
    "isolation":{"type":"string","enum":["local","worktree"]},
    "title":{"type":["string","null"]},
    "providerOptions":{"type":"object","additionalProperties":true},
    "featureValues":{"type":"object","additionalProperties":true},
    "systemPrompt":{"type":"string"}
  },
  "required":["provider","cwd"],
  "additionalProperties":false
}`

var mcpScheduleTargetSchema = fmt.Sprintf(`{
  "oneOf":[
    {"type":"object","properties":{"type":{"const":"agent"},"agentId":{"type":"string"}},"required":["type","agentId"],"additionalProperties":false},
    {"type":"object","properties":{"type":{"const":"new-agent"},"config":%s},"required":["type","config"],"additionalProperties":false}
  ]
}`, mcpScheduleTargetConfigSchema)

const mcpScheduleRunSchema = `{
  "type":"object",
  "properties":{
    "id":{"type":"string"},
    "scheduledFor":{"type":"string"},
    "startedAt":{"type":"string"},
    "endedAt":{"type":["string","null"]},
    "status":{"type":"string","enum":["running","succeeded","failed"]},
    "agentId":{"type":["string","null"]},
    "workspaceId":{"type":["string","null"]},
    "output":{"type":["string","null"]},
    "error":{"type":["string","null"]}
  },
  "required":["id","scheduledFor","startedAt","endedAt","status","agentId","output","error"],
  "additionalProperties":false
}`

var mcpScheduleSummaryOutputSchema = fmt.Sprintf(`{
  "type":"object",
  "properties":{
    "id":{"type":"string"},
    "name":{"type":["string","null"]},
    "prompt":{"type":"string","minLength":1},
    "cadence":%s,
    "target":%s,
    "status":{"type":"string","enum":["active","paused","completed"]},
    "createdAt":{"type":"string"},
    "updatedAt":{"type":"string"},
    "nextRunAt":{"type":["string","null"]},
    "lastRunAt":{"type":["string","null"]},
    "pausedAt":{"type":["string","null"]},
    "expiresAt":{"type":["string","null"]},
    "maxRuns":{"type":["integer","null"],"minimum":1}
  },
  "required":["id","name","prompt","cadence","target","status","createdAt","updatedAt","nextRunAt","lastRunAt","pausedAt","expiresAt","maxRuns"],
  "additionalProperties":false
}`, mcpScheduleCadenceSchema, mcpScheduleTargetSchema)

var mcpStoredScheduleOutputSchema = fmt.Sprintf(`{
  "type":"object",
  "properties":{
    "id":{"type":"string"},
    "name":{"type":["string","null"]},
    "prompt":{"type":"string","minLength":1},
    "cadence":%s,
    "target":%s,
    "status":{"type":"string","enum":["active","paused","completed"]},
    "createdAt":{"type":"string"},
    "updatedAt":{"type":"string"},
    "nextRunAt":{"type":["string","null"]},
    "lastRunAt":{"type":["string","null"]},
    "pausedAt":{"type":["string","null"]},
    "expiresAt":{"type":["string","null"]},
    "maxRuns":{"type":["integer","null"],"minimum":1},
    "runs":{"type":"array","items":%s}
  },
  "required":["id","name","prompt","cadence","target","status","createdAt","updatedAt","nextRunAt","lastRunAt","pausedAt","expiresAt","maxRuns","runs"],
  "additionalProperties":false
}`, mcpScheduleCadenceSchema, mcpScheduleTargetSchema, mcpScheduleRunSchema)

var mcpListSchedulesOutputSchema = fmt.Sprintf(`{
  "type":"object",
  "properties":{
    "schedules":{"type":"array","items":%s}
  },
  "required":["schedules"],
  "additionalProperties":false
}`, mcpScheduleSummaryOutputSchema)

const mcpScheduleLogsOutputSchema = `{
  "type":"object",
  "properties":{
    "runs":{"type":"array","items":` + mcpScheduleRunSchema + `}
  },
  "required":["runs"],
  "additionalProperties":false
}`
