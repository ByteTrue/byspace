// AUTO-GENERATED prototype — issue #403 H2 protocol codegen experiment. DO NOT EDIT.
// Source: prototype/protocol-codegen/contract.json
/* eslint-disable complexity, max-depth, no-shadow -- Generated structural validator. */

export type __Path = Array<string | number>;
export interface __Issue { path: __Path; code: string; message: string; }
export type ValidationResult<T> = { success: true; data: T } | { success: false; error: { issues: __Issue[] } };

export class ValidationError extends Error {
  readonly issues: __Issue[];
  constructor(issues: __Issue[]) {
    super(issues.map((issue) => `${issue.path.map(String).join(".")}: ${issue.message}`).join("; "));
    this.name = "ValidationError";
    this.issues = issues;
  }
}

function __isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export interface ServerInfoPayload {
  status: "server_info";
  serverId: string;
  hostname?: unknown;
  version?: unknown;
  machineKind?: unknown;
  webPushPublicKey?: string;
  protocolVersion?: number;
  permissions?: Array<DaemonPermission>;
  passwordConfigured?: boolean;
  passwordManagedByEnv?: boolean;
  localCredentialAuth?: boolean;
  currentAccount?: CurrentAccount;
  features?: ServerInfoFeatures;
}

export type DaemonPermission = "daemon.read" | "daemon.manage" | "tunnel.manage" | "access.manage" | "workspace.read" | "workspace.write" | "workspace.manage" | "automation.manage";

export interface CurrentAccount {
  id: string;
  label: string;
  avatarRevision: string | null;
}

export interface ServerInfoFeatures {
  webPush?: boolean;
  connectedClients?: boolean;
  daemonPasswordManagement?: boolean;
  daemonAccounts?: boolean;
  connectedHosts?: boolean;
  hostMultiplexing?: boolean;
  networkTunnel?: boolean;
  routedNetworkTunnel?: boolean;
  tailscale?: boolean;
  mcpServer?: boolean;
  mcpServerOAuth?: boolean;
  workspaceScriptTunnels?: boolean;
  tunnelProviders?: boolean;
  daemonDiagnostics?: boolean;
}

export interface CreateBySpaceWorktreeRequest {
  type: "workspace.worktree.create.request";
  cwd: string;
  projectId?: string;
  worktreeSlug?: string;
  nameContext?: string;
  firstAgentContext?: FirstAgentContext;
  refName?: string;
  action?: "branch-off" | "checkout";
  checkoutSource?: ChangeRequestCheckoutSource;
  requestId: string;
}

export interface FirstAgentContext {
  prompt?: string;
  attachments?: Array<AgentAttachment>;
}

export interface ChangeRequestCheckoutSource {
  kind: "change_request";
  forge?: string;
  number: number;
  projectPath?: string;
}

export type AgentAttachment = ForgeChangeRequestAttachment | ForgeIssueAttachment | TextAttachment | ReviewAttachment | UploadedFileAttachment;

export interface ForgeChangeRequestAttachment {
  type: "forge_change_request";
  mimeType: "application/byspace-forge-change-request";
  forge: string;
  number: number;
  title: string;
  url: string;
  body?: string | null;
  projectPath?: string;
  baseRefName?: string | null;
  headRefName?: string | null;
}

export interface ForgeIssueAttachment {
  type: "forge_issue";
  mimeType: "application/byspace-forge-issue";
  forge: string;
  number: number;
  title: string;
  url: string;
  body?: string | null;
  projectPath?: string;
}

export interface TextAttachment {
  type: "text";
  mimeType: "text/plain";
  contextKind?: string;
  title?: string | null;
  text: string;
  externalResource?: ExternalResourceAttachmentMetadata;
}

export interface ExternalResourceAttachmentMetadata {
  provider: string;
  providerLabel: string;
  resourceType: string;
  id: string;
  identifier: string;
  title: string;
  url: string;
}

export interface ReviewAttachment {
  type: "review";
  mimeType: "application/byspace-review";
  cwd: string;
  mode: "uncommitted" | "base";
  baseRef?: string | null;
  comments: Array<ReviewAttachmentComment>;
}

export interface ReviewAttachmentComment {
  filePath: string;
  side: "old" | "new";
  lineNumber: number;
  body: string;
  context: ReviewAttachmentCommentContext;
}

export interface ReviewAttachmentCommentContext {
  hunkHeader: string;
  targetLine: ReviewAttachmentContextLine;
  lines: Array<ReviewAttachmentContextLine>;
}

export interface ReviewAttachmentContextLine {
  oldLineNumber: number | null;
  newLineNumber: number | null;
  type: "add" | "remove" | "context";
  content: string;
}

export interface UploadedFileAttachment {
  type: "uploaded_file";
  id: string;
  fileName: string;
  mimeType: string;
  size: number;
  path: string;
}

export interface ProvidersSnapshotUpdate {
  type: "providers_snapshot_update";
  payload: ProvidersSnapshotUpdatePayload;
}

export interface ProvidersSnapshotUpdatePayload {
  cwd?: string;
  entries: Array<ProviderSnapshotEntry>;
  compactSnapshot?: CompactProviderSnapshot;
  snapshotHash?: string;
  fetchedAt?: Record<string, string>;
  generatedAt: string;
}

export interface ProviderSnapshotEntry {
  provider: string;
  status: "ready" | "loading" | "error" | "unavailable";
  enabled: boolean;
  source?: "builtin" | "custom";
  error?: string;
  models?: Array<AgentModelDefinition>;
  modes?: Array<AgentMode>;
  fetchedAt?: string;
  label?: string;
  description?: string;
  iconSvg?: string;
  defaultModeId?: string | null;
  shownModels?: Array<string>;
  supportsChief?: boolean;
}

export interface AgentModelDefinition {
  provider: string;
  id: string;
  aliases?: Array<string>;
  isSelectable?: boolean;
  label: string;
  description?: string;
  isDefault?: boolean;
  metadata?: Record<string, unknown>;
  contextWindowMaxTokens?: number;
  thinkingOptions?: Array<AgentSelectOption>;
  defaultThinkingOptionId?: string;
  legacy?: boolean;
}

export interface AgentSelectOption {
  id: string;
  label: string;
  description?: string;
  isDefault?: boolean;
  metadata?: Record<string, unknown>;
}

export interface AgentMode {
  id: string;
  label: string;
  description?: string;
  icon?: string;
  colorTier?: string;
  permissionTier?: "planning" | "safe" | "moderate" | "dangerous";
  isUnattended?: boolean;
}

export interface CompactProviderSnapshot {
  entries: Array<CompactProviderSnapshotEntry>;
  thinkingSets: Array<ProviderSnapshotThinkingSet>;
}

export interface CompactProviderSnapshotEntry {
  provider: string;
  status: "ready" | "loading" | "error" | "unavailable";
  enabled: boolean;
  source?: "builtin" | "custom";
  error?: string;
  models?: Array<CompactProviderSnapshotModel>;
  modes?: Array<AgentMode>;
  fetchedAt?: string;
  label?: string;
  description?: string;
  iconSvg?: string;
  defaultModeId?: string | null;
  shownModels?: Array<string>;
  supportsChief?: boolean;
}

export interface CompactProviderSnapshotModel {
  id: string;
  aliases?: Array<string>;
  isSelectable?: boolean;
  label: string;
  description?: string;
  isDefault?: boolean;
  metadata?: Record<string, unknown>;
  contextWindowMaxTokens?: number;
  defaultThinkingOptionId?: string;
  legacy?: boolean;
  thinkingSet?: number;
}

export interface ProviderSnapshotThinkingSet {
  options: Array<AgentSelectOption>;
  defaultOptionId?: string;
}

function __read_AgentAttachment(input: unknown, path: __Path, issues: __Issue[]): AgentAttachment | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  switch (input["type"]) {
    case "forge_change_request":
      return __read_ForgeChangeRequestAttachment(input, path, issues);
    case "forge_issue":
      return __read_ForgeIssueAttachment(input, path, issues);
    case "text":
      return __read_TextAttachment(input, path, issues);
    case "review":
      return __read_ReviewAttachment(input, path, issues);
    case "uploaded_file":
      return __read_UploadedFileAttachment(input, path, issues);
    default:
      issues.push({ path: path.concat("type"), code: "invalid_value", message: "Invalid discriminator value. Expected \"forge_change_request\" | \"forge_issue\" | \"text\" | \"review\" | \"uploaded_file\"" });
      return undefined;
  }
}

function __read_ServerInfoPayload(input: unknown, path: __Path, issues: __Issue[]): ServerInfoPayload | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = { ...input };
  {
    const __value = input["status"];
    if (__value === undefined) {
      issues.push({ path: path.concat("status"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("status"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "server_info") {
      issues.push({ path: path.concat("status"), code: "invalid_value", message: "Expected \"server_info\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["status"] = __parsed;
    }
  }
  {
    const __value = input["serverId"];
    if (__value === undefined) {
      issues.push({ path: path.concat("serverId"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("serverId"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("serverId"), code: "invalid_type", message: "Expected string" });
      } else if (!new RegExp("\\S").test(__value)) {
      issues.push({ path: path.concat("serverId"), code: "too_small", message: "Expected a string containing a non-whitespace character" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["serverId"] = __parsed;
    }
  }
  {
    const __value = input["hostname"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      __parsed = __value;
      if (issues.length === __issueCount) out["hostname"] = __parsed;
    }
  }
  {
    const __value = input["version"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      __parsed = __value;
      if (issues.length === __issueCount) out["version"] = __parsed;
    }
  }
  {
    const __value = input["machineKind"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      __parsed = __value;
      if (issues.length === __issueCount) out["machineKind"] = __parsed;
    }
  }
  {
    const __value = input["webPushPublicKey"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("webPushPublicKey"), code: "invalid_type", message: "Expected string" });
      } else if (!new RegExp("\\S").test(__value)) {
      issues.push({ path: path.concat("webPushPublicKey"), code: "too_small", message: "Expected a string containing a non-whitespace character" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["webPushPublicKey"] = __parsed;
    }
  }
  {
    const __value = input["protocolVersion"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "number" || !Number.isFinite(__value)) {
      issues.push({ path: path.concat("protocolVersion"), code: "invalid_type", message: "Expected finite number" });
      } else {
        if (!Number.isInteger(__value)) {
      issues.push({ path: path.concat("protocolVersion"), code: "invalid_type", message: "Expected integer" });
        }
        if (issues.length === __issueCount) __parsed = __value;
      }
      if (issues.length === __issueCount) out["protocolVersion"] = __parsed;
    }
  }
  {
    const __value = input["permissions"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("permissions"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("permissions").concat(i);
          if (typeof __value[i] !== "string" || !__enumValues_0.includes(__value[i] as never)) {
          issues.push({ path: __itemPath, code: "invalid_value", message: "Expected one of \"daemon.read\" | \"daemon.manage\" | \"tunnel.manage\" | \"access.manage\" | \"workspace.read\" | \"workspace.write\" | \"workspace.manage\" | \"automation.manage\"" });
          } else {
            __item = __value[i];
          }
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["permissions"] = __parsed;
    }
  }
  {
    const __value = input["passwordConfigured"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("passwordConfigured"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["passwordConfigured"] = __parsed;
    }
  }
  {
    const __value = input["passwordManagedByEnv"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("passwordManagedByEnv"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["passwordManagedByEnv"] = __parsed;
    }
  }
  {
    const __value = input["localCredentialAuth"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("localCredentialAuth"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["localCredentialAuth"] = __parsed;
    }
  }
  {
    const __value = input["currentAccount"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      __parsed = __read_CurrentAccount(__value, path.concat("currentAccount"), issues);
      if (issues.length === __issueCount) out["currentAccount"] = __parsed;
    }
  }
  {
    const __value = input["features"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      __parsed = __read_ServerInfoFeatures(__value, path.concat("features"), issues);
      if (issues.length === __issueCount) out["features"] = __parsed;
    }
  }
  return out as unknown as ServerInfoPayload;
}

function __read_CurrentAccount(input: unknown, path: __Path, issues: __Issue[]): CurrentAccount | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["id"];
    if (__value === undefined) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["id"] = __parsed;
    }
  }
  {
    const __value = input["label"];
    if (__value === undefined) {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["label"] = __parsed;
    }
  }
  {
    const __value = input["avatarRevision"];
    if (__value === undefined) {
      issues.push({ path: path.concat("avatarRevision"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      out["avatarRevision"] = null;
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("avatarRevision"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["avatarRevision"] = __parsed;
    }
  }
  return out as unknown as CurrentAccount;
}

function __read_ServerInfoFeatures(input: unknown, path: __Path, issues: __Issue[]): ServerInfoFeatures | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["webPush"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("webPush"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["webPush"] = __parsed;
    }
  }
  {
    const __value = input["connectedClients"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("connectedClients"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["connectedClients"] = __parsed;
    }
  }
  {
    const __value = input["daemonPasswordManagement"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("daemonPasswordManagement"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["daemonPasswordManagement"] = __parsed;
    }
  }
  {
    const __value = input["daemonAccounts"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("daemonAccounts"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["daemonAccounts"] = __parsed;
    }
  }
  {
    const __value = input["connectedHosts"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("connectedHosts"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["connectedHosts"] = __parsed;
    }
  }
  {
    const __value = input["hostMultiplexing"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("hostMultiplexing"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["hostMultiplexing"] = __parsed;
    }
  }
  {
    const __value = input["networkTunnel"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("networkTunnel"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["networkTunnel"] = __parsed;
    }
  }
  {
    const __value = input["routedNetworkTunnel"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("routedNetworkTunnel"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["routedNetworkTunnel"] = __parsed;
    }
  }
  {
    const __value = input["tailscale"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("tailscale"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["tailscale"] = __parsed;
    }
  }
  {
    const __value = input["mcpServer"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("mcpServer"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["mcpServer"] = __parsed;
    }
  }
  {
    const __value = input["mcpServerOAuth"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("mcpServerOAuth"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["mcpServerOAuth"] = __parsed;
    }
  }
  {
    const __value = input["workspaceScriptTunnels"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("workspaceScriptTunnels"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["workspaceScriptTunnels"] = __parsed;
    }
  }
  {
    const __value = input["tunnelProviders"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("tunnelProviders"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["tunnelProviders"] = __parsed;
    }
  }
  {
    const __value = input["daemonDiagnostics"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("daemonDiagnostics"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["daemonDiagnostics"] = __parsed;
    }
  }
  return out as unknown as ServerInfoFeatures;
}

function __read_CreateBySpaceWorktreeRequest(input: unknown, path: __Path, issues: __Issue[]): CreateBySpaceWorktreeRequest | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["type"];
    if (__value === undefined) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "workspace.worktree.create.request") {
      issues.push({ path: path.concat("type"), code: "invalid_value", message: "Expected \"workspace.worktree.create.request\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["type"] = __parsed;
    }
  }
  {
    const __value = input["cwd"];
    if (__value === undefined) {
      issues.push({ path: path.concat("cwd"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("cwd"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("cwd"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["cwd"] = __parsed;
    }
  }
  {
    const __value = input["projectId"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("projectId"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["projectId"] = __parsed;
    }
  }
  {
    const __value = input["worktreeSlug"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("worktreeSlug"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["worktreeSlug"] = __parsed;
    }
  }
  {
    const __value = input["nameContext"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("nameContext"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["nameContext"] = __parsed;
    }
  }
  {
    const __value = input["firstAgentContext"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      __parsed = __read_FirstAgentContext(__value, path.concat("firstAgentContext"), issues);
      if (issues.length === __issueCount) out["firstAgentContext"] = __parsed;
    }
  }
  {
    const __value = input["refName"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("refName"), code: "invalid_type", message: "Expected string" });
      } else if (__value.length < 1) {
      issues.push({ path: path.concat("refName"), code: "too_small", message: "Expected at least 1 character(s)" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["refName"] = __parsed;
    }
  }
  {
    const __value = input["action"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string" || !__enumValues_1.includes(__value as never)) {
      issues.push({ path: path.concat("action"), code: "invalid_value", message: "Expected one of \"branch-off\" | \"checkout\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["action"] = __parsed;
    }
  }
  {
    const __value = input["checkoutSource"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      __parsed = __read_ChangeRequestCheckoutSource(__value, path.concat("checkoutSource"), issues);
      if (issues.length === __issueCount) out["checkoutSource"] = __parsed;
    }
  }
  {
    const __value = input["requestId"];
    if (__value === undefined) {
      issues.push({ path: path.concat("requestId"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("requestId"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("requestId"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["requestId"] = __parsed;
    }
  }
  return out as unknown as CreateBySpaceWorktreeRequest;
}

function __read_FirstAgentContext(input: unknown, path: __Path, issues: __Issue[]): FirstAgentContext | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["prompt"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("prompt"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["prompt"] = __parsed;
    }
  }
  {
    const __value = input["attachments"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("attachments"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("attachments").concat(i);
          __item = __read_AgentAttachment(__value[i], __itemPath, issues);
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["attachments"] = __parsed;
    }
  }
  return out as unknown as FirstAgentContext;
}

function __read_ChangeRequestCheckoutSource(input: unknown, path: __Path, issues: __Issue[]): ChangeRequestCheckoutSource | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["kind"];
    if (__value === undefined) {
      issues.push({ path: path.concat("kind"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("kind"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "change_request") {
      issues.push({ path: path.concat("kind"), code: "invalid_value", message: "Expected \"change_request\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["kind"] = __parsed;
    }
  }
  {
    const __value = input["forge"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("forge"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["forge"] = __parsed;
    }
  }
  {
    const __value = input["number"];
    if (__value === undefined) {
      issues.push({ path: path.concat("number"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("number"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "number" || !Number.isFinite(__value)) {
      issues.push({ path: path.concat("number"), code: "invalid_type", message: "Expected finite number" });
      } else {
        if (!Number.isInteger(__value)) {
      issues.push({ path: path.concat("number"), code: "invalid_type", message: "Expected integer" });
        }
        if (__value < 1) {
      issues.push({ path: path.concat("number"), code: "too_small", message: "Expected number >= 1" });
        }
        if (issues.length === __issueCount) __parsed = __value;
      }
      if (issues.length === __issueCount) out["number"] = __parsed;
    }
  }
  {
    const __value = input["projectPath"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("projectPath"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["projectPath"] = __parsed;
    }
  }
  return out as unknown as ChangeRequestCheckoutSource;
}

function __read_ForgeChangeRequestAttachment(input: unknown, path: __Path, issues: __Issue[]): ForgeChangeRequestAttachment | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["type"];
    if (__value === undefined) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "forge_change_request") {
      issues.push({ path: path.concat("type"), code: "invalid_value", message: "Expected \"forge_change_request\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["type"] = __parsed;
    }
  }
  {
    const __value = input["mimeType"];
    if (__value === undefined) {
      issues.push({ path: path.concat("mimeType"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("mimeType"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "application/byspace-forge-change-request") {
      issues.push({ path: path.concat("mimeType"), code: "invalid_value", message: "Expected \"application/byspace-forge-change-request\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["mimeType"] = __parsed;
    }
  }
  {
    const __value = input["forge"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("forge"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["forge"] = __parsed;
    } else {
      out["forge"] = "github";
    }
  }
  {
    const __value = input["number"];
    if (__value === undefined) {
      issues.push({ path: path.concat("number"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("number"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "number" || !Number.isFinite(__value)) {
      issues.push({ path: path.concat("number"), code: "invalid_type", message: "Expected finite number" });
      } else {
        if (!Number.isInteger(__value)) {
      issues.push({ path: path.concat("number"), code: "invalid_type", message: "Expected integer" });
        }
        if (__value < 1) {
      issues.push({ path: path.concat("number"), code: "too_small", message: "Expected number >= 1" });
        }
        if (issues.length === __issueCount) __parsed = __value;
      }
      if (issues.length === __issueCount) out["number"] = __parsed;
    }
  }
  {
    const __value = input["title"];
    if (__value === undefined) {
      issues.push({ path: path.concat("title"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("title"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("title"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["title"] = __parsed;
    }
  }
  {
    const __value = input["url"];
    if (__value === undefined) {
      issues.push({ path: path.concat("url"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("url"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("url"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["url"] = __parsed;
    }
  }
  {
    const __value = input["body"];
    if (__value !== undefined) {
      if (__value === null) {
        out["body"] = null;
      } else {
        const __issueCount = issues.length;
        let __parsed: unknown;
        if (typeof __value !== "string") {
        issues.push({ path: path.concat("body"), code: "invalid_type", message: "Expected string" });
        } else {
          __parsed = __value;
        }
        if (issues.length === __issueCount) out["body"] = __parsed;
      }
    }
  }
  {
    const __value = input["projectPath"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("projectPath"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["projectPath"] = __parsed;
    }
  }
  {
    const __value = input["baseRefName"];
    if (__value !== undefined) {
      if (__value === null) {
        out["baseRefName"] = null;
      } else {
        const __issueCount = issues.length;
        let __parsed: unknown;
        if (typeof __value !== "string") {
        issues.push({ path: path.concat("baseRefName"), code: "invalid_type", message: "Expected string" });
        } else {
          __parsed = __value;
        }
        if (issues.length === __issueCount) out["baseRefName"] = __parsed;
      }
    }
  }
  {
    const __value = input["headRefName"];
    if (__value !== undefined) {
      if (__value === null) {
        out["headRefName"] = null;
      } else {
        const __issueCount = issues.length;
        let __parsed: unknown;
        if (typeof __value !== "string") {
        issues.push({ path: path.concat("headRefName"), code: "invalid_type", message: "Expected string" });
        } else {
          __parsed = __value;
        }
        if (issues.length === __issueCount) out["headRefName"] = __parsed;
      }
    }
  }
  return out as unknown as ForgeChangeRequestAttachment;
}

function __read_ForgeIssueAttachment(input: unknown, path: __Path, issues: __Issue[]): ForgeIssueAttachment | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["type"];
    if (__value === undefined) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "forge_issue") {
      issues.push({ path: path.concat("type"), code: "invalid_value", message: "Expected \"forge_issue\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["type"] = __parsed;
    }
  }
  {
    const __value = input["mimeType"];
    if (__value === undefined) {
      issues.push({ path: path.concat("mimeType"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("mimeType"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "application/byspace-forge-issue") {
      issues.push({ path: path.concat("mimeType"), code: "invalid_value", message: "Expected \"application/byspace-forge-issue\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["mimeType"] = __parsed;
    }
  }
  {
    const __value = input["forge"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("forge"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["forge"] = __parsed;
    } else {
      out["forge"] = "github";
    }
  }
  {
    const __value = input["number"];
    if (__value === undefined) {
      issues.push({ path: path.concat("number"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("number"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "number" || !Number.isFinite(__value)) {
      issues.push({ path: path.concat("number"), code: "invalid_type", message: "Expected finite number" });
      } else {
        if (!Number.isInteger(__value)) {
      issues.push({ path: path.concat("number"), code: "invalid_type", message: "Expected integer" });
        }
        if (__value < 1) {
      issues.push({ path: path.concat("number"), code: "too_small", message: "Expected number >= 1" });
        }
        if (issues.length === __issueCount) __parsed = __value;
      }
      if (issues.length === __issueCount) out["number"] = __parsed;
    }
  }
  {
    const __value = input["title"];
    if (__value === undefined) {
      issues.push({ path: path.concat("title"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("title"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("title"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["title"] = __parsed;
    }
  }
  {
    const __value = input["url"];
    if (__value === undefined) {
      issues.push({ path: path.concat("url"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("url"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("url"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["url"] = __parsed;
    }
  }
  {
    const __value = input["body"];
    if (__value !== undefined) {
      if (__value === null) {
        out["body"] = null;
      } else {
        const __issueCount = issues.length;
        let __parsed: unknown;
        if (typeof __value !== "string") {
        issues.push({ path: path.concat("body"), code: "invalid_type", message: "Expected string" });
        } else {
          __parsed = __value;
        }
        if (issues.length === __issueCount) out["body"] = __parsed;
      }
    }
  }
  {
    const __value = input["projectPath"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("projectPath"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["projectPath"] = __parsed;
    }
  }
  return out as unknown as ForgeIssueAttachment;
}

function __read_TextAttachment(input: unknown, path: __Path, issues: __Issue[]): TextAttachment | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["type"];
    if (__value === undefined) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "text") {
      issues.push({ path: path.concat("type"), code: "invalid_value", message: "Expected \"text\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["type"] = __parsed;
    }
  }
  {
    const __value = input["mimeType"];
    if (__value === undefined) {
      issues.push({ path: path.concat("mimeType"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("mimeType"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "text/plain") {
      issues.push({ path: path.concat("mimeType"), code: "invalid_value", message: "Expected \"text/plain\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["mimeType"] = __parsed;
    }
  }
  {
    const __value = input["contextKind"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("contextKind"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["contextKind"] = __parsed;
    }
  }
  {
    const __value = input["title"];
    if (__value !== undefined) {
      if (__value === null) {
        out["title"] = null;
      } else {
        const __issueCount = issues.length;
        let __parsed: unknown;
        if (typeof __value !== "string") {
        issues.push({ path: path.concat("title"), code: "invalid_type", message: "Expected string" });
        } else {
          __parsed = __value;
        }
        if (issues.length === __issueCount) out["title"] = __parsed;
      }
    }
  }
  {
    const __value = input["text"];
    if (__value === undefined) {
      issues.push({ path: path.concat("text"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("text"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("text"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["text"] = __parsed;
    }
  }
  {
    const __value = input["externalResource"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      __parsed = __read_ExternalResourceAttachmentMetadata(__value, path.concat("externalResource"), issues);
      if (issues.length === __issueCount) out["externalResource"] = __parsed;
    }
  }
  return out as unknown as TextAttachment;
}

function __read_ExternalResourceAttachmentMetadata(input: unknown, path: __Path, issues: __Issue[]): ExternalResourceAttachmentMetadata | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["provider"];
    if (__value === undefined) {
      issues.push({ path: path.concat("provider"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("provider"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("provider"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["provider"] = __parsed;
    }
  }
  {
    const __value = input["providerLabel"];
    if (__value === undefined) {
      issues.push({ path: path.concat("providerLabel"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("providerLabel"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("providerLabel"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["providerLabel"] = __parsed;
    }
  }
  {
    const __value = input["resourceType"];
    if (__value === undefined) {
      issues.push({ path: path.concat("resourceType"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("resourceType"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("resourceType"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["resourceType"] = __parsed;
    }
  }
  {
    const __value = input["id"];
    if (__value === undefined) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["id"] = __parsed;
    }
  }
  {
    const __value = input["identifier"];
    if (__value === undefined) {
      issues.push({ path: path.concat("identifier"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("identifier"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("identifier"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["identifier"] = __parsed;
    }
  }
  {
    const __value = input["title"];
    if (__value === undefined) {
      issues.push({ path: path.concat("title"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("title"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("title"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["title"] = __parsed;
    }
  }
  {
    const __value = input["url"];
    if (__value === undefined) {
      issues.push({ path: path.concat("url"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("url"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("url"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["url"] = __parsed;
    }
  }
  return out as unknown as ExternalResourceAttachmentMetadata;
}

function __read_ReviewAttachment(input: unknown, path: __Path, issues: __Issue[]): ReviewAttachment | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["type"];
    if (__value === undefined) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "review") {
      issues.push({ path: path.concat("type"), code: "invalid_value", message: "Expected \"review\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["type"] = __parsed;
    }
  }
  {
    const __value = input["mimeType"];
    if (__value === undefined) {
      issues.push({ path: path.concat("mimeType"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("mimeType"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "application/byspace-review") {
      issues.push({ path: path.concat("mimeType"), code: "invalid_value", message: "Expected \"application/byspace-review\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["mimeType"] = __parsed;
    }
  }
  {
    const __value = input["cwd"];
    if (__value === undefined) {
      issues.push({ path: path.concat("cwd"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("cwd"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("cwd"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["cwd"] = __parsed;
    }
  }
  {
    const __value = input["mode"];
    if (__value === undefined) {
      issues.push({ path: path.concat("mode"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("mode"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string" || !__enumValues_2.includes(__value as never)) {
      issues.push({ path: path.concat("mode"), code: "invalid_value", message: "Expected one of \"uncommitted\" | \"base\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["mode"] = __parsed;
    }
  }
  {
    const __value = input["baseRef"];
    if (__value !== undefined) {
      if (__value === null) {
        out["baseRef"] = null;
      } else {
        const __issueCount = issues.length;
        let __parsed: unknown;
        if (typeof __value !== "string") {
        issues.push({ path: path.concat("baseRef"), code: "invalid_type", message: "Expected string" });
        } else {
          __parsed = __value;
        }
        if (issues.length === __issueCount) out["baseRef"] = __parsed;
      }
    }
  }
  {
    const __value = input["comments"];
    if (__value === undefined) {
      issues.push({ path: path.concat("comments"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("comments"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("comments"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("comments").concat(i);
          __item = __read_ReviewAttachmentComment(__value[i], __itemPath, issues);
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["comments"] = __parsed;
    }
  }
  return out as unknown as ReviewAttachment;
}

function __read_ReviewAttachmentComment(input: unknown, path: __Path, issues: __Issue[]): ReviewAttachmentComment | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["filePath"];
    if (__value === undefined) {
      issues.push({ path: path.concat("filePath"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("filePath"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("filePath"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["filePath"] = __parsed;
    }
  }
  {
    const __value = input["side"];
    if (__value === undefined) {
      issues.push({ path: path.concat("side"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("side"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string" || !__enumValues_3.includes(__value as never)) {
      issues.push({ path: path.concat("side"), code: "invalid_value", message: "Expected one of \"old\" | \"new\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["side"] = __parsed;
    }
  }
  {
    const __value = input["lineNumber"];
    if (__value === undefined) {
      issues.push({ path: path.concat("lineNumber"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("lineNumber"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "number" || !Number.isFinite(__value)) {
      issues.push({ path: path.concat("lineNumber"), code: "invalid_type", message: "Expected finite number" });
      } else {
        if (!Number.isInteger(__value)) {
      issues.push({ path: path.concat("lineNumber"), code: "invalid_type", message: "Expected integer" });
        }
        if (__value < 1) {
      issues.push({ path: path.concat("lineNumber"), code: "too_small", message: "Expected number >= 1" });
        }
        if (issues.length === __issueCount) __parsed = __value;
      }
      if (issues.length === __issueCount) out["lineNumber"] = __parsed;
    }
  }
  {
    const __value = input["body"];
    if (__value === undefined) {
      issues.push({ path: path.concat("body"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("body"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("body"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["body"] = __parsed;
    }
  }
  {
    const __value = input["context"];
    if (__value === undefined) {
      issues.push({ path: path.concat("context"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("context"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      __parsed = __read_ReviewAttachmentCommentContext(__value, path.concat("context"), issues);
      if (issues.length === __issueCount) out["context"] = __parsed;
    }
  }
  return out as unknown as ReviewAttachmentComment;
}

function __read_ReviewAttachmentCommentContext(input: unknown, path: __Path, issues: __Issue[]): ReviewAttachmentCommentContext | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["hunkHeader"];
    if (__value === undefined) {
      issues.push({ path: path.concat("hunkHeader"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("hunkHeader"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("hunkHeader"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["hunkHeader"] = __parsed;
    }
  }
  {
    const __value = input["targetLine"];
    if (__value === undefined) {
      issues.push({ path: path.concat("targetLine"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("targetLine"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      __parsed = __read_ReviewAttachmentContextLine(__value, path.concat("targetLine"), issues);
      if (issues.length === __issueCount) out["targetLine"] = __parsed;
    }
  }
  {
    const __value = input["lines"];
    if (__value === undefined) {
      issues.push({ path: path.concat("lines"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("lines"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("lines"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("lines").concat(i);
          __item = __read_ReviewAttachmentContextLine(__value[i], __itemPath, issues);
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["lines"] = __parsed;
    }
  }
  return out as unknown as ReviewAttachmentCommentContext;
}

function __read_ReviewAttachmentContextLine(input: unknown, path: __Path, issues: __Issue[]): ReviewAttachmentContextLine | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["oldLineNumber"];
    if (__value === undefined) {
      issues.push({ path: path.concat("oldLineNumber"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      out["oldLineNumber"] = null;
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "number" || !Number.isFinite(__value)) {
      issues.push({ path: path.concat("oldLineNumber"), code: "invalid_type", message: "Expected finite number" });
      } else {
        if (!Number.isInteger(__value)) {
      issues.push({ path: path.concat("oldLineNumber"), code: "invalid_type", message: "Expected integer" });
        }
        if (__value < 1) {
      issues.push({ path: path.concat("oldLineNumber"), code: "too_small", message: "Expected number >= 1" });
        }
        if (issues.length === __issueCount) __parsed = __value;
      }
      if (issues.length === __issueCount) out["oldLineNumber"] = __parsed;
    }
  }
  {
    const __value = input["newLineNumber"];
    if (__value === undefined) {
      issues.push({ path: path.concat("newLineNumber"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      out["newLineNumber"] = null;
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "number" || !Number.isFinite(__value)) {
      issues.push({ path: path.concat("newLineNumber"), code: "invalid_type", message: "Expected finite number" });
      } else {
        if (!Number.isInteger(__value)) {
      issues.push({ path: path.concat("newLineNumber"), code: "invalid_type", message: "Expected integer" });
        }
        if (__value < 1) {
      issues.push({ path: path.concat("newLineNumber"), code: "too_small", message: "Expected number >= 1" });
        }
        if (issues.length === __issueCount) __parsed = __value;
      }
      if (issues.length === __issueCount) out["newLineNumber"] = __parsed;
    }
  }
  {
    const __value = input["type"];
    if (__value === undefined) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string" || !__enumValues_4.includes(__value as never)) {
      issues.push({ path: path.concat("type"), code: "invalid_value", message: "Expected one of \"add\" | \"remove\" | \"context\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["type"] = __parsed;
    }
  }
  {
    const __value = input["content"];
    if (__value === undefined) {
      issues.push({ path: path.concat("content"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("content"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("content"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["content"] = __parsed;
    }
  }
  return out as unknown as ReviewAttachmentContextLine;
}

function __read_UploadedFileAttachment(input: unknown, path: __Path, issues: __Issue[]): UploadedFileAttachment | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["type"];
    if (__value === undefined) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "uploaded_file") {
      issues.push({ path: path.concat("type"), code: "invalid_value", message: "Expected \"uploaded_file\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["type"] = __parsed;
    }
  }
  {
    const __value = input["id"];
    if (__value === undefined) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["id"] = __parsed;
    }
  }
  {
    const __value = input["fileName"];
    if (__value === undefined) {
      issues.push({ path: path.concat("fileName"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("fileName"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("fileName"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["fileName"] = __parsed;
    }
  }
  {
    const __value = input["mimeType"];
    if (__value === undefined) {
      issues.push({ path: path.concat("mimeType"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("mimeType"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("mimeType"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["mimeType"] = __parsed;
    }
  }
  {
    const __value = input["size"];
    if (__value === undefined) {
      issues.push({ path: path.concat("size"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("size"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "number" || !Number.isFinite(__value)) {
      issues.push({ path: path.concat("size"), code: "invalid_type", message: "Expected finite number" });
      } else {
        if (!Number.isInteger(__value)) {
      issues.push({ path: path.concat("size"), code: "invalid_type", message: "Expected integer" });
        }
        if (__value < 0) {
      issues.push({ path: path.concat("size"), code: "too_small", message: "Expected number >= 0" });
        }
        if (issues.length === __issueCount) __parsed = __value;
      }
      if (issues.length === __issueCount) out["size"] = __parsed;
    }
  }
  {
    const __value = input["path"];
    if (__value === undefined) {
      issues.push({ path: path.concat("path"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("path"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("path"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["path"] = __parsed;
    }
  }
  return out as unknown as UploadedFileAttachment;
}

function __read_ProvidersSnapshotUpdate(input: unknown, path: __Path, issues: __Issue[]): ProvidersSnapshotUpdate | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["type"];
    if (__value === undefined) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("type"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (__value !== "providers_snapshot_update") {
      issues.push({ path: path.concat("type"), code: "invalid_value", message: "Expected \"providers_snapshot_update\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["type"] = __parsed;
    }
  }
  {
    const __value = input["payload"];
    if (__value === undefined) {
      issues.push({ path: path.concat("payload"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("payload"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      __parsed = __read_ProvidersSnapshotUpdatePayload(__value, path.concat("payload"), issues);
      if (issues.length === __issueCount) out["payload"] = __parsed;
    }
  }
  return out as unknown as ProvidersSnapshotUpdate;
}

function __read_ProvidersSnapshotUpdatePayload(input: unknown, path: __Path, issues: __Issue[]): ProvidersSnapshotUpdatePayload | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["cwd"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("cwd"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["cwd"] = __parsed;
    }
  }
  {
    const __value = input["entries"];
    if (__value === undefined) {
      issues.push({ path: path.concat("entries"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("entries"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("entries"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("entries").concat(i);
          __item = __read_ProviderSnapshotEntry(__value[i], __itemPath, issues);
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["entries"] = __parsed;
    }
  }
  {
    const __value = input["compactSnapshot"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      __parsed = __read_CompactProviderSnapshot(__value, path.concat("compactSnapshot"), issues);
      if (issues.length === __issueCount) out["compactSnapshot"] = __parsed;
    }
  }
  {
    const __value = input["snapshotHash"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("snapshotHash"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["snapshotHash"] = __parsed;
    }
  }
  {
    const __value = input["fetchedAt"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!__isRecord(__value)) {
      issues.push({ path: path.concat("fetchedAt"), code: "invalid_type", message: "Expected object record" });
      } else {
        const __recordOut: Record<string, unknown> = {};
        for (const __key of Object.keys(__value)) {
          let __recValue: unknown;
          const __issueCount = issues.length;
          const __keyPath = path.concat("fetchedAt").concat(__key);
          if (typeof __value[__key] !== "string") {
          issues.push({ path: __keyPath, code: "invalid_type", message: "Expected string" });
          } else {
            __recValue = __value[__key];
          }
          if (issues.length === __issueCount) __recordOut[__key] = __recValue;
        }
        __parsed = __recordOut;
      }
      if (issues.length === __issueCount) out["fetchedAt"] = __parsed;
    }
  }
  {
    const __value = input["generatedAt"];
    if (__value === undefined) {
      issues.push({ path: path.concat("generatedAt"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("generatedAt"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("generatedAt"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["generatedAt"] = __parsed;
    }
  }
  return out as unknown as ProvidersSnapshotUpdatePayload;
}

function __read_ProviderSnapshotEntry(input: unknown, path: __Path, issues: __Issue[]): ProviderSnapshotEntry | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["provider"];
    if (__value === undefined) {
      issues.push({ path: path.concat("provider"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("provider"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("provider"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["provider"] = __parsed;
    }
  }
  {
    const __value = input["status"];
    if (__value === undefined) {
      issues.push({ path: path.concat("status"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("status"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string" || !__enumValues_5.includes(__value as never)) {
      issues.push({ path: path.concat("status"), code: "invalid_value", message: "Expected one of \"ready\" | \"loading\" | \"error\" | \"unavailable\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["status"] = __parsed;
    }
  }
  {
    const __value = input["enabled"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("enabled"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["enabled"] = __parsed;
    } else {
      out["enabled"] = true;
    }
  }
  {
    const __value = input["source"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string" || !__enumValues_6.includes(__value as never)) {
      issues.push({ path: path.concat("source"), code: "invalid_value", message: "Expected one of \"builtin\" | \"custom\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["source"] = __parsed;
    }
  }
  {
    const __value = input["error"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("error"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["error"] = __parsed;
    }
  }
  {
    const __value = input["models"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("models"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("models").concat(i);
          __item = __read_AgentModelDefinition(__value[i], __itemPath, issues);
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["models"] = __parsed;
    }
  }
  {
    const __value = input["modes"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("modes"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("modes").concat(i);
          __item = __read_AgentMode(__value[i], __itemPath, issues);
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["modes"] = __parsed;
    }
  }
  {
    const __value = input["fetchedAt"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("fetchedAt"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["fetchedAt"] = __parsed;
    }
  }
  {
    const __value = input["label"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["label"] = __parsed;
    }
  }
  {
    const __value = input["description"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("description"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["description"] = __parsed;
    }
  }
  {
    const __value = input["iconSvg"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("iconSvg"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["iconSvg"] = __parsed;
    }
  }
  {
    const __value = input["defaultModeId"];
    if (__value !== undefined) {
      if (__value === null) {
        out["defaultModeId"] = null;
      } else {
        const __issueCount = issues.length;
        let __parsed: unknown;
        if (typeof __value !== "string") {
        issues.push({ path: path.concat("defaultModeId"), code: "invalid_type", message: "Expected string" });
        } else {
          __parsed = __value;
        }
        if (issues.length === __issueCount) out["defaultModeId"] = __parsed;
      }
    }
  }
  {
    const __value = input["shownModels"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("shownModels"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("shownModels").concat(i);
          if (typeof __value[i] !== "string") {
          issues.push({ path: __itemPath, code: "invalid_type", message: "Expected string" });
          } else {
            __item = __value[i];
          }
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["shownModels"] = __parsed;
    }
  }
  {
    const __value = input["supportsChief"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("supportsChief"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["supportsChief"] = __parsed;
    }
  }
  return out as unknown as ProviderSnapshotEntry;
}

function __read_AgentModelDefinition(input: unknown, path: __Path, issues: __Issue[]): AgentModelDefinition | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["provider"];
    if (__value === undefined) {
      issues.push({ path: path.concat("provider"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("provider"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("provider"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["provider"] = __parsed;
    }
  }
  {
    const __value = input["id"];
    if (__value === undefined) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["id"] = __parsed;
    }
  }
  {
    const __value = input["aliases"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("aliases"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("aliases").concat(i);
          if (typeof __value[i] !== "string") {
          issues.push({ path: __itemPath, code: "invalid_type", message: "Expected string" });
          } else {
            __item = __value[i];
          }
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["aliases"] = __parsed;
    }
  }
  {
    const __value = input["isSelectable"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("isSelectable"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["isSelectable"] = __parsed;
    }
  }
  {
    const __value = input["label"];
    if (__value === undefined) {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["label"] = __parsed;
    }
  }
  {
    const __value = input["description"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("description"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["description"] = __parsed;
    }
  }
  {
    const __value = input["isDefault"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("isDefault"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["isDefault"] = __parsed;
    }
  }
  {
    const __value = input["metadata"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!__isRecord(__value)) {
      issues.push({ path: path.concat("metadata"), code: "invalid_type", message: "Expected object record" });
      } else {
        const __recordOut: Record<string, unknown> = {};
        for (const __key of Object.keys(__value)) {
          let __recValue: unknown;
          const __issueCount = issues.length;
          const __keyPath = path.concat("metadata").concat(__key);
          __recValue = __value[__key];
          if (issues.length === __issueCount) __recordOut[__key] = __recValue;
        }
        __parsed = __recordOut;
      }
      if (issues.length === __issueCount) out["metadata"] = __parsed;
    }
  }
  {
    const __value = input["contextWindowMaxTokens"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "number" || !Number.isFinite(__value)) {
      issues.push({ path: path.concat("contextWindowMaxTokens"), code: "invalid_type", message: "Expected finite number" });
      } else {
        if (issues.length === __issueCount) __parsed = __value;
      }
      if (issues.length === __issueCount) out["contextWindowMaxTokens"] = __parsed;
    }
  }
  {
    const __value = input["thinkingOptions"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("thinkingOptions"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("thinkingOptions").concat(i);
          __item = __read_AgentSelectOption(__value[i], __itemPath, issues);
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["thinkingOptions"] = __parsed;
    }
  }
  {
    const __value = input["defaultThinkingOptionId"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("defaultThinkingOptionId"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["defaultThinkingOptionId"] = __parsed;
    }
  }
  {
    const __value = input["legacy"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("legacy"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["legacy"] = __parsed;
    }
  }
  return out as unknown as AgentModelDefinition;
}

function __read_AgentSelectOption(input: unknown, path: __Path, issues: __Issue[]): AgentSelectOption | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["id"];
    if (__value === undefined) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["id"] = __parsed;
    }
  }
  {
    const __value = input["label"];
    if (__value === undefined) {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["label"] = __parsed;
    }
  }
  {
    const __value = input["description"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("description"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["description"] = __parsed;
    }
  }
  {
    const __value = input["isDefault"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("isDefault"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["isDefault"] = __parsed;
    }
  }
  {
    const __value = input["metadata"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!__isRecord(__value)) {
      issues.push({ path: path.concat("metadata"), code: "invalid_type", message: "Expected object record" });
      } else {
        const __recordOut: Record<string, unknown> = {};
        for (const __key of Object.keys(__value)) {
          let __recValue: unknown;
          const __issueCount = issues.length;
          const __keyPath = path.concat("metadata").concat(__key);
          __recValue = __value[__key];
          if (issues.length === __issueCount) __recordOut[__key] = __recValue;
        }
        __parsed = __recordOut;
      }
      if (issues.length === __issueCount) out["metadata"] = __parsed;
    }
  }
  return out as unknown as AgentSelectOption;
}

function __read_AgentMode(input: unknown, path: __Path, issues: __Issue[]): AgentMode | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["id"];
    if (__value === undefined) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["id"] = __parsed;
    }
  }
  {
    const __value = input["label"];
    if (__value === undefined) {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["label"] = __parsed;
    }
  }
  {
    const __value = input["description"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("description"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["description"] = __parsed;
    }
  }
  {
    const __value = input["icon"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("icon"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["icon"] = __parsed;
    }
  }
  {
    const __value = input["colorTier"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("colorTier"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["colorTier"] = __parsed;
    }
  }
  {
    const __value = input["permissionTier"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string" || !__enumValues_7.includes(__value as never)) {
      issues.push({ path: path.concat("permissionTier"), code: "invalid_value", message: "Expected one of \"planning\" | \"safe\" | \"moderate\" | \"dangerous\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["permissionTier"] = __parsed;
    }
  }
  {
    const __value = input["isUnattended"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("isUnattended"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["isUnattended"] = __parsed;
    }
  }
  return out as unknown as AgentMode;
}

function __read_CompactProviderSnapshot(input: unknown, path: __Path, issues: __Issue[]): CompactProviderSnapshot | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["entries"];
    if (__value === undefined) {
      issues.push({ path: path.concat("entries"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("entries"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("entries"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("entries").concat(i);
          __item = __read_CompactProviderSnapshotEntry(__value[i], __itemPath, issues);
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["entries"] = __parsed;
    }
  }
  {
    const __value = input["thinkingSets"];
    if (__value === undefined) {
      issues.push({ path: path.concat("thinkingSets"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("thinkingSets"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("thinkingSets"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("thinkingSets").concat(i);
          __item = __read_ProviderSnapshotThinkingSet(__value[i], __itemPath, issues);
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["thinkingSets"] = __parsed;
    }
  }
  return out as unknown as CompactProviderSnapshot;
}

function __read_CompactProviderSnapshotEntry(input: unknown, path: __Path, issues: __Issue[]): CompactProviderSnapshotEntry | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["provider"];
    if (__value === undefined) {
      issues.push({ path: path.concat("provider"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("provider"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("provider"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["provider"] = __parsed;
    }
  }
  {
    const __value = input["status"];
    if (__value === undefined) {
      issues.push({ path: path.concat("status"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("status"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string" || !__enumValues_5.includes(__value as never)) {
      issues.push({ path: path.concat("status"), code: "invalid_value", message: "Expected one of \"ready\" | \"loading\" | \"error\" | \"unavailable\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["status"] = __parsed;
    }
  }
  {
    const __value = input["enabled"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("enabled"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["enabled"] = __parsed;
    } else {
      out["enabled"] = true;
    }
  }
  {
    const __value = input["source"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string" || !__enumValues_6.includes(__value as never)) {
      issues.push({ path: path.concat("source"), code: "invalid_value", message: "Expected one of \"builtin\" | \"custom\"" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["source"] = __parsed;
    }
  }
  {
    const __value = input["error"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("error"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["error"] = __parsed;
    }
  }
  {
    const __value = input["models"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("models"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("models").concat(i);
          __item = __read_CompactProviderSnapshotModel(__value[i], __itemPath, issues);
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["models"] = __parsed;
    }
  }
  {
    const __value = input["modes"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("modes"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("modes").concat(i);
          __item = __read_AgentMode(__value[i], __itemPath, issues);
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["modes"] = __parsed;
    }
  }
  {
    const __value = input["fetchedAt"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("fetchedAt"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["fetchedAt"] = __parsed;
    }
  }
  {
    const __value = input["label"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["label"] = __parsed;
    }
  }
  {
    const __value = input["description"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("description"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["description"] = __parsed;
    }
  }
  {
    const __value = input["iconSvg"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("iconSvg"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["iconSvg"] = __parsed;
    }
  }
  {
    const __value = input["defaultModeId"];
    if (__value !== undefined) {
      if (__value === null) {
        out["defaultModeId"] = null;
      } else {
        const __issueCount = issues.length;
        let __parsed: unknown;
        if (typeof __value !== "string") {
        issues.push({ path: path.concat("defaultModeId"), code: "invalid_type", message: "Expected string" });
        } else {
          __parsed = __value;
        }
        if (issues.length === __issueCount) out["defaultModeId"] = __parsed;
      }
    }
  }
  {
    const __value = input["shownModels"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("shownModels"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("shownModels").concat(i);
          if (typeof __value[i] !== "string") {
          issues.push({ path: __itemPath, code: "invalid_type", message: "Expected string" });
          } else {
            __item = __value[i];
          }
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["shownModels"] = __parsed;
    }
  }
  {
    const __value = input["supportsChief"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("supportsChief"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["supportsChief"] = __parsed;
    }
  }
  return out as unknown as CompactProviderSnapshotEntry;
}

function __read_CompactProviderSnapshotModel(input: unknown, path: __Path, issues: __Issue[]): CompactProviderSnapshotModel | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["id"];
    if (__value === undefined) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("id"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["id"] = __parsed;
    }
  }
  {
    const __value = input["aliases"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("aliases"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("aliases").concat(i);
          if (typeof __value[i] !== "string") {
          issues.push({ path: __itemPath, code: "invalid_type", message: "Expected string" });
          } else {
            __item = __value[i];
          }
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["aliases"] = __parsed;
    }
  }
  {
    const __value = input["isSelectable"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("isSelectable"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["isSelectable"] = __parsed;
    }
  }
  {
    const __value = input["label"];
    if (__value === undefined) {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("label"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["label"] = __parsed;
    }
  }
  {
    const __value = input["description"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("description"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["description"] = __parsed;
    }
  }
  {
    const __value = input["isDefault"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("isDefault"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["isDefault"] = __parsed;
    }
  }
  {
    const __value = input["metadata"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!__isRecord(__value)) {
      issues.push({ path: path.concat("metadata"), code: "invalid_type", message: "Expected object record" });
      } else {
        const __recordOut: Record<string, unknown> = {};
        for (const __key of Object.keys(__value)) {
          let __recValue: unknown;
          const __issueCount = issues.length;
          const __keyPath = path.concat("metadata").concat(__key);
          __recValue = __value[__key];
          if (issues.length === __issueCount) __recordOut[__key] = __recValue;
        }
        __parsed = __recordOut;
      }
      if (issues.length === __issueCount) out["metadata"] = __parsed;
    }
  }
  {
    const __value = input["contextWindowMaxTokens"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "number" || !Number.isFinite(__value)) {
      issues.push({ path: path.concat("contextWindowMaxTokens"), code: "invalid_type", message: "Expected finite number" });
      } else {
        if (issues.length === __issueCount) __parsed = __value;
      }
      if (issues.length === __issueCount) out["contextWindowMaxTokens"] = __parsed;
    }
  }
  {
    const __value = input["defaultThinkingOptionId"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("defaultThinkingOptionId"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["defaultThinkingOptionId"] = __parsed;
    }
  }
  {
    const __value = input["legacy"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "boolean") {
      issues.push({ path: path.concat("legacy"), code: "invalid_type", message: "Expected boolean" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["legacy"] = __parsed;
    }
  }
  {
    const __value = input["thinkingSet"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "number" || !Number.isFinite(__value)) {
      issues.push({ path: path.concat("thinkingSet"), code: "invalid_type", message: "Expected finite number" });
      } else {
        if (!Number.isInteger(__value)) {
      issues.push({ path: path.concat("thinkingSet"), code: "invalid_type", message: "Expected integer" });
        }
        if (__value < 0) {
      issues.push({ path: path.concat("thinkingSet"), code: "too_small", message: "Expected number >= 0" });
        }
        if (issues.length === __issueCount) __parsed = __value;
      }
      if (issues.length === __issueCount) out["thinkingSet"] = __parsed;
    }
  }
  return out as unknown as CompactProviderSnapshotModel;
}

function __read_ProviderSnapshotThinkingSet(input: unknown, path: __Path, issues: __Issue[]): ProviderSnapshotThinkingSet | undefined {
  if (!__isRecord(input)) {
    issues.push({ path, code: "invalid_type", message: "Expected object" });
    return undefined;
  }
  const out: Record<string, unknown> = {};
  {
    const __value = input["options"];
    if (__value === undefined) {
      issues.push({ path: path.concat("options"), code: "invalid_type", message: "Required field is missing" });
    } else if (__value === null) {
      issues.push({ path: path.concat("options"), code: "invalid_type", message: "Expected non-null value" });
    } else {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (!Array.isArray(__value)) {
      issues.push({ path: path.concat("options"), code: "invalid_type", message: "Expected array" });
      } else {
        const __list: unknown[] = [];
        for (let i = 0; i < __value.length; i++) {
          let __item: unknown;
          const __issueCount = issues.length;
          const __itemPath = path.concat("options").concat(i);
          __item = __read_AgentSelectOption(__value[i], __itemPath, issues);
          if (issues.length === __issueCount) __list.push(__item);
        }
        __parsed = __list;
      }
      if (issues.length === __issueCount) out["options"] = __parsed;
    }
  }
  {
    const __value = input["defaultOptionId"];
    if (__value !== undefined) {
      const __issueCount = issues.length;
      let __parsed: unknown;
      if (typeof __value !== "string") {
      issues.push({ path: path.concat("defaultOptionId"), code: "invalid_type", message: "Expected string" });
      } else {
        __parsed = __value;
      }
      if (issues.length === __issueCount) out["defaultOptionId"] = __parsed;
    }
  }
  return out as unknown as ProviderSnapshotThinkingSet;
}

const __enumValues_0 = ["daemon.read", "daemon.manage", "tunnel.manage", "access.manage", "workspace.read", "workspace.write", "workspace.manage", "automation.manage"] as const;
const __enumValues_1 = ["branch-off", "checkout"] as const;
const __enumValues_2 = ["uncommitted", "base"] as const;
const __enumValues_3 = ["old", "new"] as const;
const __enumValues_4 = ["add", "remove", "context"] as const;
const __enumValues_5 = ["ready", "loading", "error", "unavailable"] as const;
const __enumValues_6 = ["builtin", "custom"] as const;
const __enumValues_7 = ["planning", "safe", "moderate", "dangerous"] as const;

export const prototypeSchemas = {
  "server_info": {
    safeParse(input: unknown): ValidationResult<ServerInfoPayload> {
      const issues: __Issue[] = [];
      const data = __read_ServerInfoPayload(input, [], issues);
      if (issues.length > 0) return { success: false, error: { issues } };
      return { success: true, data: data as ServerInfoPayload };
    },
    parse(input: unknown): ServerInfoPayload {
      const result = this.safeParse(input);
      if (!result.success) throw new ValidationError(result.error.issues);
      return result.data;
    },
  },
  "workspace.worktree.create.request": {
    safeParse(input: unknown): ValidationResult<CreateBySpaceWorktreeRequest> {
      const issues: __Issue[] = [];
      const data = __read_CreateBySpaceWorktreeRequest(input, [], issues);
      if (issues.length > 0) return { success: false, error: { issues } };
      return { success: true, data: data as CreateBySpaceWorktreeRequest };
    },
    parse(input: unknown): CreateBySpaceWorktreeRequest {
      const result = this.safeParse(input);
      if (!result.success) throw new ValidationError(result.error.issues);
      return result.data;
    },
  },
  "providers_snapshot_update": {
    safeParse(input: unknown): ValidationResult<ProvidersSnapshotUpdate> {
      const issues: __Issue[] = [];
      const data = __read_ProvidersSnapshotUpdate(input, [], issues);
      if (issues.length > 0) return { success: false, error: { issues } };
      return { success: true, data: data as ProvidersSnapshotUpdate };
    },
    parse(input: unknown): ProvidersSnapshotUpdate {
      const result = this.safeParse(input);
      if (!result.success) throw new ValidationError(result.error.issues);
      return result.data;
    },
  },
} as const;
