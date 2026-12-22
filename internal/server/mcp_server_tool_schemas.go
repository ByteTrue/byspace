package server

// MCP tool input and output schemas use JSON Schema 2020-12, matching the upstream reference
// tool catalog. Descriptions are intentionally part of the advertised protocol: orchestrating
// agents read them to choose parameters.

const mcpListHostsInputSchema = `{"type":"object","properties":{},"additionalProperties":false}`

const mcpHostDirectoryOutputSchema = `{
  "type":"object",
  "properties":{
    "self":{"type":"object","properties":{"serverId":{"type":"string"},"label":{"type":"string"}},"required":["serverId","label"],"additionalProperties":true},
    "hosts":{"type":"array","items":{"type":"object","properties":{
      "registrationId":{"type":"string"},
      "serverId":{"type":["string","null"]},
      "label":{"type":["string","null"]},
      "source":{"type":"object","properties":{"id":{"type":"string"},"key":{"type":"string"}},"required":["id","key"],"additionalProperties":true},
      "metadata":{"type":"object","additionalProperties":{"type":"string"}},
      "enabled":{"type":"boolean"},
      "status":{"type":"string"},
      "targetDescription":{"type":"string"},
      "lastOnlineAt":{"type":["string","null"]},
      "nextRetryAt":{"type":["string","null"]},
      "error":{"type":["object","null"]},
      "version":{"type":["string","null"]},
      "permissions":{"type":"array","items":{"type":"string"}},
      "connectedAt":{"type":["string","null"]}
    },"required":["registrationId","serverId","label","source","metadata","enabled","status","targetDescription","lastOnlineAt","nextRetryAt","error"],"additionalProperties":true}}
  },
  "required":["self","hosts"],
  "additionalProperties":false
}`

const mcpListWorkspacesInputSchema = `{
  "type":"object",
  "properties":{
    "query":{"type":"string","description":"Search query ranked across workspace name, title, branch, project, directory path, workspaceId, labels, and metadata."},
    "projectId":{"type":"string","minLength":1,"description":"Filter to an exact project ID."},
    "cwd":{"type":"string","minLength":1,"description":"Filter to exact or descendant directory path (expands leading ~)."},
    "includeBackground":{"type":"boolean","default":false,"description":"Include background workspaces (defaults to false)."},
    "limit":{"type":"integer","minimum":1,"maximum":100,"default":20,"description":"Maximum number of workspaces to return (default 20, max 100)."},
    "serverId":{"type":"string","minLength":1,"description":"Destination server ID from list_hosts; omit for this host."}
  },
  "additionalProperties":false
}`

const mcpListWorkspacesOutputSchema = `{
  "type":"object",
  "properties":{
    "workspaces":{"type":"array","items":{"type":"object","properties":{
      "workspaceId":{"type":"string"},
      "projectId":{"type":["string","null"]},
      "project":{"type":["string","null"]},
      "name":{"type":"string"},
      "branch":{"type":"string"},
      "cwd":{"type":"string"},
      "isolation":{"type":"string","enum":["local","worktree","managed"]},
      "updatedAt":{"type":"string"},
      "background":{"type":"boolean"},
      "hasMetadata":{"type":"boolean"}
    },"required":["workspaceId","projectId","project","name","cwd","isolation","updatedAt"],"additionalProperties":false}},
    "totalCount":{"type":"integer","minimum":0},
    "hasMore":{"type":"boolean"}
  },
  "required":["workspaces","totalCount","hasMore"],
  "additionalProperties":false
}`

const mcpInspectWorkspaceInputSchema = `{
  "type":"object",
  "properties":{
    "workspaceId":{"type":"string","minLength":1,"description":"Workspace ID to inspect. Omit on the local host in agent scope to inspect your current workspace."},
    "serverId":{"type":"string","minLength":1,"description":"Destination server ID from list_hosts; omit for this host."}
  },
  "additionalProperties":false
}`

const mcpInspectWorkspaceOutputSchema = `{
  "type":"object",
  "properties":{
    "workspaceId":{"type":"string"},
    "projectId":{"type":["string","null"]},
    "project":{"type":["string","null"]},
    "name":{"type":"string"},
    "title":{"type":["string","null"]},
    "cwd":{"type":"string"},
    "isolation":{"type":"string","enum":["local","worktree","managed"]},
    "kind":{"type":"string","enum":["directory","local_checkout","worktree"]},
    "branch":{"type":["string","null"]},
    "baseBranch":{"type":["string","null"]},
    "background":{"type":"boolean"},
    "parentWorkspaceId":{"type":"string"},
    "labels":{"type":"array","items":{"type":"string"}},
    "metadata":{"type":"object","additionalProperties":true},
    "status":{"type":"string","enum":["needs_input","failed","running","waiting","attention","done"]},
    "activityAt":{"type":["string","null"]},
    "createdAt":{"type":["string","null"]},
    "updatedAt":{"type":["string","null"]},
    "lastUserMessageAt":{"type":["string","null"]}
  },
  "required":["workspaceId","projectId","project","name","title","cwd","isolation","kind","branch","baseBranch","background","labels","metadata","status","activityAt","createdAt","updatedAt","lastUserMessageAt"],
  "additionalProperties":false
}`

const mcpCreateWorkspaceInputSchema = `{
  "type":"object",
  "properties":{
    "isolation":{"type":"string","enum":["local","worktree","managed"],"description":"Workspace backing type."},
    "path":{"type":"string","minLength":1,"description":"Local directory or source checkout. Defaults to your current workspace. Local isolation adopts an existing directory and never creates one. Forbidden for managed isolation."},
    "projectId":{"type":"string","minLength":1,"description":"Existing project id to own the workspace. Forbidden for managed isolation."},
    "title":{"type":"string","minLength":1,"description":"User-visible workspace title."},
    "background":{"type":"boolean","description":"Hide the workspace from the UI. Inherits your visibility when omitted. Omit unless the user asks for a specific value."},
    "mode":{"type":"string","enum":["branch-off","checkout-branch","checkout-pr"],"description":"Worktree creation mode. Defaults to branch-off."},
    "worktreeSlug":{"type":"string","minLength":1,"description":"Managed worktree path slug (requires isolation worktree)."},
    "branchName":{"type":"string","minLength":1,"description":"New branch name for branch-off mode."},
    "baseBranch":{"type":"string","minLength":1,"description":"Base ref for branch-off mode. Defaults to the repository default branch. A bare branch name resolves remote-first (origin/<name>); pass refs/heads/<name> to branch from local commits."},
    "branch":{"type":"string","minLength":1,"description":"Existing branch for checkout-branch mode."},
    "prNumber":{"type":"integer","minimum":1,"description":"Pull request or change request number for checkout-pr mode."},
    "forge":{"type":"string","minLength":1,"description":"Forge for checkout-pr mode. Defaults to the source checkout."},
    "metadata":{"type":"object","additionalProperties":true,"description":"Optional structured metadata to attach to the workspace (top-level JSON keys; null values are omitted). Common keys include issues and body/summary/notes; any JSON-serializable custom keys are allowed."},
    "serverId":{"type":"string","minLength":1,"description":"Destination server ID from list_hosts; omit for this host."}
  },
  "required":["isolation"],
  "additionalProperties":false
}`

const mcpWorkspaceSummaryOutputSchema = `{
  "type":"object",
  "properties":{
    "parentWorkspaceId":{"type":"string"},
    "workspaceId":{"type":"string"},
    "projectId":{"type":["string","null"]},
    "cwd":{"type":"string"},
    "isolation":{"type":"string","enum":["local","worktree","managed"]},
    "kind":{"type":"string","enum":["directory","local_checkout","worktree"]},
    "title":{"type":["string","null"]},
    "background":{"type":"boolean"},
    "metadata":{"type":"object","additionalProperties":true}
  },
  "required":["workspaceId","projectId","cwd","isolation","kind","title","background","metadata"],
  "additionalProperties":false
}`

const mcpArchiveWorkspaceInputSchema = `{
  "type":"object",
  "properties":{
    "workspaceId":{"type":"string","minLength":1,"description":"Workspace ID to archive."},
    "force":{"type":"boolean","default":false,"description":"Archive even when safety checks report warnings. Default: false."}
  },
  "required":["workspaceId"],
  "additionalProperties":false
}`

const mcpArchiveWorkspaceOutputSchema = `{
  "type":"object",
  "properties":{
    "workspaceId":{"type":"string"},
    "archivedAgentIds":{"type":"array","items":{"type":"string"}},
    "removedDirectory":{"type":"boolean"},
    "directoryLeftBehind":{"type":"object","properties":{"path":{"type":"string"},"reason":{"type":"string"}},"required":["path","reason"],"additionalProperties":false},
    "blocked":{"type":"boolean"},
    "warnings":{"type":"array","items":{"type":"object","additionalProperties":true}},
    "error":{"type":"string"}
  },
  "required":["workspaceId","archivedAgentIds","removedDirectory"],
  "additionalProperties":false
}`

const mcpRenameWorkspaceInputSchema = `{
  "type":"object",
  "properties":{
    "workspaceId":{"type":"string","minLength":1,"description":"Workspace id to rename. Omit to rename your current workspace."},
    "title":{"type":"string","minLength":1,"description":"New user-visible workspace title."}
  },
  "required":["title"],
  "additionalProperties":false
}`

const mcpRenameWorkspaceOutputSchema = `{
  "type":"object",
  "properties":{
    "success":{"type":"boolean"},
    "workspaceId":{"type":"string"},
    "title":{"type":"string"}
  },
  "required":["success","workspaceId","title"],
  "additionalProperties":false
}`

const mcpUpdateWorkspaceInputSchema = `{
  "type":"object",
  "properties":{
    "workspaceId":{"type":"string","minLength":1,"description":"Workspace id to update. Omit to update your current workspace."},
    "title":{"type":["string","null"],"minLength":1,"description":"New user-visible workspace title. Pass null to clear and revert to the derived name."},
    "metadata":{"type":"object","additionalProperties":true,"description":"Structured metadata patch (top-level keys replace; null removes a key). Common keys include issues and body/summary/notes; any JSON-serializable custom keys are allowed."},
    "serverId":{"type":"string","minLength":1,"description":"Destination server ID from list_hosts; omit for this host."}
  },
  "additionalProperties":false
}`

const mcpListModelsInputSchema = `{
  "type":"object",
  "properties":{
    "provider":{"type":"string","minLength":1,"description":"Provider ID (for example claude, codex, opencode)."}
  },
  "required":["provider"],
  "additionalProperties":false
}`

const mcpListModelsOutputSchema = `{
  "type":"object",
  "properties":{
    "provider":{"type":"string"},
    "models":{"type":"array","items":{"type":"object","properties":{
      "provider":{"type":"string"},
      "id":{"type":"string"},
      "label":{"type":["string","null"]},
      "aliases":{"type":"array","items":{"type":"string"}},
      "isSelectable":{"type":"boolean"},
      "description":{"type":["string","null"]},
      "isDefault":{"type":"boolean"},
      "metadata":{"type":"object","additionalProperties":true},
      "thinkingOptions":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"label":{"type":"string"},"description":{"type":"string"},"isDefault":{"type":"boolean"}},"required":["id","label"],"additionalProperties":true}},
      "defaultThinkingOptionId":{"type":"string"},
      "legacy":{"type":"boolean"}
    },"required":["provider","id"],"additionalProperties":true}}
  },
  "required":["provider","models"],
  "additionalProperties":false
}`

const mcpListProfilesOutputSchema = `{
  "type":"object",
  "properties":{
    "profiles":{"type":"array","items":{"type":"object","properties":{
      "id":{"type":"string"},
      "name":{"type":"string"},
      "icon":{"type":"string"},
      "color":{"type":"string"},
      "provider":{"type":"string"},
      "model":{"type":"string"},
      "modeId":{"type":"string"},
      "thinkingOptionId":{"type":"string"},
      "featureValues":{"type":"object","additionalProperties":true},
      "options":{"type":"object","additionalProperties":true},
      "systemPrompt":{"type":"string"},
      "notes":{"type":"string"},
      "tier":{"type":"string"},
      "usageReportIds":{"type":"array","items":{"type":"string"}}
    },"required":["id","name","provider"],"additionalProperties":true}}
  },
  "required":["profiles"],
  "additionalProperties":false
}`

const mcpListProvidersOutputSchema = `{
  "type":"object",
  "properties":{
    "providers":{"type":"array","items":{"type":"object","properties":{
      "id":{"type":"string"},
      "label":{"type":["string","null"]},
      "description":{"type":["string","null"]},
      "enabled":{"type":"boolean"},
      "modes":{"type":"array","items":{"type":"object","properties":{
        "id":{"type":"string"},
        "label":{"type":"string"},
        "description":{"type":["string","null"]},
        "icon":{"type":["string","null"]},
        "colorTier":{"type":["string","null"]},
        "isUnattended":{"type":["boolean","null"]}
      },"required":["id","label"],"additionalProperties":true}},
      "status":{"type":"string"},
      "error":{"type":"string"}
    },"required":["id","label","description","enabled","modes","status"],"additionalProperties":true}}
  },
  "required":["providers"],
  "additionalProperties":false
}`

const mcpInspectProviderInputSchema = `{
  "type":"object",
  "properties":{
    "provider":{"type":"string","minLength":1,"description":"Provider ID, optionally followed by a model ID in the <provider>/<model> format."},
    "cwd":{"type":"string","minLength":1,"description":"Working directory used to resolve provider feature availability. Required outside an agent-scoped session."},
    "settings":{"type":"object","properties":{
      "modeId":{"type":"string"},
      "model":{"type":"string"},
      "thinkingOptionId":{"type":"string"},
      "features":{"type":"object","additionalProperties":true}
    },"additionalProperties":false,"description":"Draft provider settings used to compute available features."}
  },
  "required":["provider"],
  "additionalProperties":false
}`

const mcpInspectProviderOutputSchema = `{
  "type":"object",
  "properties":{
    "provider":{"type":"string"},
    "label":{"type":["string","null"]},
    "description":{"type":["string","null"]},
    "enabled":{"type":"boolean"},
    "status":{"type":"string"},
    "modes":{"type":"array","items":{"type":"object","additionalProperties":true}},
    "selectedModel":{"type":["string","null"]},
    "features":{"type":"array","items":{"type":"object","properties":{
      "type":{"type":"string","enum":["toggle","select"]},
      "id":{"type":"string"},
      "label":{"type":"string"},
      "description":{"type":"string"},
      "tooltip":{"type":"string"},
      "icon":{"type":"string"},
      "value":{"type":["boolean","string","null"]},
      "options":{"type":"array","items":{"type":"object","additionalProperties":true}}
    },"required":["type","id","label"],"additionalProperties":true}}
  },
  "required":["provider","label","description","enabled","status","modes","selectedModel","features"],
  "additionalProperties":false
}`

const mcpListPendingPermissionsOutputSchema = `{
  "type":"object",
  "properties":{
    "permissions":{"type":"array","items":{"type":"object","properties":{
      "agentId":{"type":"string"},
      "status":{"type":"string","enum":["initializing","idle","running","error","closed"]},
      "request":{"type":"object","properties":{
        "id":{"type":"string"},
        "provider":{"type":"string"},
        "name":{"type":"string"},
        "kind":{"type":"string","enum":["tool","plan","question","mode","other"]},
        "title":{"type":"string"},
        "description":{"type":"string"},
        "input":{"type":"object","additionalProperties":true},
        "detail":{"type":"object","additionalProperties":true},
        "suggestions":{"type":"array","items":{"type":"object","additionalProperties":true}},
        "actions":{"type":"array","items":{"type":"object","additionalProperties":true}},
        "metadata":{"type":"object","additionalProperties":true}
      },"required":["id"],"additionalProperties":true}
    },"required":["agentId","status","request"],"additionalProperties":false}}
  },
  "required":["permissions"],
  "additionalProperties":false
}`
