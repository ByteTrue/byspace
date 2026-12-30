import type { CheckoutDiffCompare } from "@/protocol/generated/domains/checkout-messages.gen";
import type { NotificationPreferences } from "@/protocol/notification-preferences";
import type { SupportedLocale } from "@/protocol/locale";
import { DeliveryUnconfirmedError } from "@/daemon/delivery-error";
import { DaemonRpcError } from "@/rpc/error";
import { ProviderSnapshotUpdates } from "./provider-snapshots/index.js";
import { ConnectionSubscriptions, type TimelineSubscription } from "./connection/index.js";
import type { z } from "zod";
import type { AgentAttentionNotificationPayload } from "@/protocol/agent-attention-notification";
import type { McpHubConfigPayload, McpHubConfigSetRequest } from "@/protocol/mcp-hub/rpc-schemas";
import { parseServerInfoStatusPayload, type ServerInfoStatusPayload } from "@/protocol/server-info";
import { normalizeAgentAttachments, normalizeTextAttachment } from "@/protocol/agent-attachments";
import { normalizeAgentSnapshotPayload } from "@/protocol/normalize";
import {
  AgentCreateFailedStatusPayloadSchema,
  AgentCreatedStatusPayloadSchema,
  AgentRefreshedStatusPayloadSchema,
  AgentResumedStatusPayloadSchema,
  CheckoutRenameBranchResponseSchema,
  RenameTerminalResponseSchema,
  TerminalShellDetectResponseSchema,
  RestartRequestedStatusPayloadSchema,
  ShutdownRequestedStatusPayloadSchema,
  DaemonUpdateGetStateResponseSchema,
  DaemonUpdateCheckAndInstallResponseSchema,
  SessionInboundMessageSchema,
  KNOWN_HELLO_REJECTED_REASONS,
  type HelloRejectedAction,
  type ActiveTurnBehavior,
  type AccessInvitationSummary,
  type HostAdd,
  type HostDirectory,
  type HostSummary,
  type HostUpdate,
  type HelloClientInfo,
  type SessionScope,
  type McpServerStatus,
  type McpServerCredential,
  type McpServerApproval,
  type McpServerConfigureAuthPatch,
  type WSOutboundMessage,
  type WSHelloChallengeMessage,
} from "@/protocol/messages";
import { parseHelloRejectedAction } from "@/protocol/hello-rejected-action";
import type { TunnelExposure, TunnelProviderInfo } from "@/protocol/tunnels";
import { validateWSOutboundMessage } from "@/protocol/validation/ws-outbound";
import { generatedInboundProtocolSchemas } from "@/protocol/generated/domains/index.gen";
import type { GeneratedInboundProtocolMessageType } from "@/protocol/generated/domains/index.gen";
import type { CreateBySpaceWorktreeRequest as GeneratedCreateBySpaceWorktreeRequest } from "@/protocol/generated/domains/workspace-messages.gen";
import { signDeviceAuthChallenge, type DeviceKeypair, type DeviceKeyStore } from "./device-auth";
import { detectBrowserClientInfo } from "./client-info";
import type { ProjectPlacementPayload } from "@/protocol/project-placement";
import type {
  AgentStreamEventPayload,
  AgentSnapshotPayload,
  CreateAgentRequestMessage,
  FileDownloadTokenResponse,
  FileUploadResponse,
  FileExplorerResponse,
  FileVersion,
  FileWriteResult,
  FetchAgentTimelineResponseMessage,
  AgentForkContextResponseMessage,
  CheckoutStatusResponse,
  CheckoutCommit,
  CheckoutWorktree,
  CheckoutDiffUpdate,
  ParsedDiffFile,
  CheckoutCommitResponse,
  CheckoutMergeResponse,
  CheckoutMergeFromBaseResponse,
  CheckoutPullResponse,
  CheckoutPushResponse,
  CheckoutRefreshResponse,
  CheckoutPrCreateResponse,
  CheckoutPrMergeResponse,
  CheckoutPrMergeMethod,
  CheckoutForgeSetAutoMergeResponse,
  CheckoutForgeGetCheckDetailsResponse,
  CheckoutPrStatusResponse,
  PullRequestTimelineResponse,
  CheckoutSwitchBranchResponse,
  StashSaveResponse,
  StashPopResponse,
  StashListResponse,
  ValidateBranchResponse,
  BranchSuggestionsResponse,
  ForgeSearchResponse,
  ForgeSearchRequest,
  DirectorySuggestionsResponse,
  BySpaceWorktreeListResponse,
  BySpaceWorktreeArchiveResponse,
  ProjectIconSource,
  ProjectIconGetResponse,
  ProjectAddResponse,
  ProjectCreateDirectoryResponse,
  OpenProjectResponseMessage,
  WorkspaceGithubSearchRepositoriesResponse,
  ProjectGithubCloneProtocol,
  ProjectGithubCloneResponse,
  ArchiveWorkspaceResponseMessage,
  WorkspaceSetupStatusResponseMessage,
  ListCommandsResponse,
  ListProviderFeaturesResponseMessage,
  ListProviderModelsResponseMessage,
  ListProviderModesResponseMessage,
  ListAvailableProvidersResponse,
  GetProvidersSnapshotResponseMessage,
  RefreshProvidersSnapshotResponseMessage,
  ProviderDiagnosticResponseMessage,
  DaemonGetStatusResponse,
  DaemonGetPairingOfferResponse,
  DaemonAuthPasswordSetResponse,
  DaemonTailscaleSetResponse,
  DaemonClientsListResponse,
  DaemonClientsChanged,
  DaemonSessionSummary,
  DiagnosticsResponse,
  AgentRewindResponseMessage,
  ListTerminalsResponse,
  CreateTerminalResponse,
  CreateTerminalRequest,
  SubscribeTerminalResponse,
  SubscribeTerminalRequest,
  CloseItemsResponse,
  KillTerminalResponse,
  CaptureTerminalResponse,
  TerminalInput,
  SessionInboundMessage,
  SessionOutboundMessage,
  SendAgentMessageRequest,
  BySpaceConfigRaw,
  BySpaceConfigRevision,
  WorkspaceCreateRequest,
  WorkspaceRecoveryState,
  WorkspaceRecoveryRestoreRequest,
  AgentSkillSelection,
  AgentSkillsStatus,
  AgentSkillsSaveResult,
  AgentSkillTargets,
  ChiefTriggerRequest,
  ChiefGetStatusResponse,
  ChiefTriggerResponse,
} from "@/protocol/messages";
import type {
  AgentHandoffRecovery,
  AgentRewindRecovery,
  AgentPermissionRequest,
  AgentPermissionResponse,
  AgentPersistenceHandle,
  AgentProviderNotice,
  AgentProvider,
  AgentSessionConfig,
} from "@/protocol/agent-types";
import type {
  AgentConfigApply,
  MutableDaemonConfig,
  MutableDaemonConfigPatch,
} from "@/protocol/messages";
import { isRelayClientWebSocketUrl } from "@/protocol/daemon-endpoints";
import { terminalSubscriptionKey } from "@/protocol/terminal-subscription-key";
import { fileReadWindow, maxFileRead, verifyFileRead, type FileReadOptions } from "./file-read";
import { decodeDiffFrame, type DiffFrame } from "@/protocol/binary-frames/diff";
import {
  decodeFileTransferFrame,
  encodeFileReadProgress,
  encodeFileTransferFrame,
  FileTransferOpcode,
  type FileTransferFrame,
} from "@/protocol/binary-frames/file-transfer";
import {
  asUint8Array,
  decodeTerminalStreamFrame,
  TerminalStreamOpcode,
} from "@/protocol/binary-frames/terminal";
import {
  decodeHostRouteFrame,
  encodeHostRouteFrame,
  HOST_ROUTE_OPCODE,
  type HostRouteFrame,
} from "@/protocol/binary-frames/host-route";
import { createRelayE2eeTransportFactory } from "./daemon-connection-relay-e2ee-transport.js";
import {
  createWebSocketTransportFactory,
  defaultWebSocketFactory,
} from "./daemon-connection-websocket-transport.js";
import {
  decodeMessageData,
  describeTransportClose,
  describeTransportError,
} from "./daemon-connection-transport-utils.js";
import type {
  DaemonTransport,
  DaemonTransportFactory,
  WebSocketFactory,
} from "./daemon-connection-transport-types.js";
import { DaemonConnectionRuntimeMetrics } from "./daemon-connection-runtime-metrics.js";
import {
  normalizeProviderSnapshotUpdateMessage,
  normalizeProvidersSnapshotPayload,
} from "./compat/normalize-provider-models.js";
import { DiffFrameAssembler } from "./diff-frame-assembler.js";
import { TerminalStreamRouter, type TerminalStreamEvent } from "./terminal-stream-router.js";

export interface Logger {
  debug(obj: object, msg?: string): void;
  info(obj: object, msg?: string): void;
  warn(obj: object, msg?: string): void;
  error(obj: object, msg?: string): void;
}

const consoleLogger: Logger = {
  debug: () => {},
  info: (obj, msg) => console.log(msg, obj),
  warn: (obj, msg) => console.warn(msg, obj),
  error: (obj, msg) => console.error(msg, obj),
};

const perfNow: () => number =
  typeof performance !== "undefined" && typeof performance.now === "function"
    ? () => performance.now()
    : () => Date.now();

const PROJECT_GITHUB_CLONE_TIMEOUT_MS = 5 * 60 * 1000;

/**
 * Git metadata RPCs (commit message, PR title/body) run agent LLM generation
 * with retries before the actual git/forge call, so they can legitimately take
 * far longer than the 60s default session RPC timeout. The connection timed out
 * first and surfaced an error while the daemon kept going and still completed
 * the operation.
 */
const CHECKOUT_GIT_METADATA_TIMEOUT_MS = 5 * 60 * 1000;

/**
 * Archiving a worktree runs teardown commands, a forced git worktree removal
 * and retried directory deletion on the daemon before it answers. On Windows
 * those deletes hit EBUSY while another process still holds handles in the
 * tree, which pushed a real archive past the 60s default session RPC timeout.
 * The connection timed out first, reported a failure, and rolled its optimistic
 * hide back while the daemon still archived the workspace.
 */
const ARCHIVE_WORKSPACE_TIMEOUT_MS = 5 * 60 * 1000;

interface ImportAgentInputBase {
  cwd?: string;
  workspaceId?: string;
  labels?: Record<string, string>;
}

export type ImportAgentInput =
  | (ImportAgentInputBase & {
      providerId: string;
      providerHandleId: string;
    })
  | (ImportAgentInputBase & {
      provider: AgentProvider;
      sessionId: string;
    });

function resolveHelloDeviceLabel(
  config: DaemonConnectionConfig,
  clientInfo: HelloClientInfo | undefined,
): string | undefined {
  if (config.deviceLabel?.trim()) return config.deviceLabel.trim().slice(0, 128);
  if (config.clientInfo?.name?.trim()) return config.clientInfo.name.trim().slice(0, 128);
  const composed = [clientInfo?.browserName, clientInfo?.osName]
    .filter((part): part is string => Boolean(part))
    .join(" on ")
    .trim();
  return composed ? composed.slice(0, 128) : undefined;
}

function buildHelloDevice(
  config: DaemonConnectionConfig,
  keypair: DeviceKeypair,
  clientInfo: HelloClientInfo | undefined,
): { alg: "ed25519"; publicKeyB64: string; label?: string } {
  const label = resolveHelloDeviceLabel(config, clientInfo);
  return {
    alg: keypair.alg,
    publicKeyB64: keypair.publicKeyB64,
    ...(label ? { label } : {}),
  };
}

function normalizePassword(value: string | undefined): string | null {
  if (typeof value !== "string") {
    return null;
  }
  return value.length > 0 ? value : null;
}

function extractCorrelatedResponseIdentity(input: unknown): CorrelatedResponseIdentity | null {
  if (!input || typeof input !== "object") {
    return null;
  }

  const envelope = input as { type?: unknown; message?: unknown };
  if (envelope.type !== "session" || !envelope.message || typeof envelope.message !== "object") {
    return null;
  }

  const message = envelope.message as { type?: unknown; payload?: unknown };
  if (
    typeof message.type !== "string" ||
    !(message.type === "rpc_error" || message.type.endsWith(".response"))
  ) {
    return null;
  }
  if (!message.payload || typeof message.payload !== "object") {
    return null;
  }

  const payload = message.payload as { requestId?: unknown };
  if (typeof payload.requestId !== "string") {
    return null;
  }

  return {
    requestId: payload.requestId,
    responseType: message.type,
  };
}

export type {
  DaemonTransport,
  DaemonTransportFactory,
  WebSocketFactory,
  WebSocketLike,
} from "./daemon-connection-transport-types.js";

export type { TerminalStreamEvent };

export type ConnectionState =
  | { status: "idle" }
  | { status: "connecting"; attempt: number }
  | { status: "connected" }
  | {
      status: "disconnected";
      reason?: string;
      closeCode?: number;
      closeReason?: string;
    }
  | { status: "disposed" };

/** Structured detail for the most recent failed connection attempt. */
export interface DaemonConnectionFailureInfo {
  message: string | null;
  phase?: "connect" | "tls" | "relay" | "e2ee" | "hello" | "transport" | "unknown";
  transport?: string;
  closeCode?: number;
  closeReason?: string;
  helloRejection?: DaemonHelloRejection | null;
}

export type DaemonEvent =
  | {
      type: "agent_update";
      agentId: string;
      payload: Extract<SessionOutboundMessage, { type: "agent_update" }>["payload"];
    }
  | {
      type: "workspace_update";
      workspaceId: string;
      payload: Extract<SessionOutboundMessage, { type: "workspace_update" }>["payload"];
    }
  | {
      type: "project.update";
      payload: Extract<SessionOutboundMessage, { type: "project.update" }>["payload"];
    }
  | {
      type: "workspace_setup_progress";
      workspaceId: string;
      payload: Extract<SessionOutboundMessage, { type: "workspace_setup_progress" }>["payload"];
    }
  | {
      type: "agent_stream";
      agentId: string;
      event: AgentStreamEventPayload;
      timestamp: string;
      seq?: number;
      epoch?: string;
    }
  | { type: "status"; payload: { status: string } & Record<string, unknown> }
  | { type: "agent_deleted"; agentId: string }
  | {
      type: "agent.permission.requested";
      agentId: string;
      request: AgentPermissionRequest;
    }
  | {
      type: "agent_permission_resolved";
      agentId: string;
      requestId: string;
      resolution: AgentPermissionResponse;
    }
  | {
      type: "providers_snapshot_update";
      payload: Extract<SessionOutboundMessage, { type: "providers_snapshot_update" }>["payload"];
    }
  | {
      type: "chief.status.update";
      payload: Extract<SessionOutboundMessage, { type: "chief.status.update" }>["payload"];
    }
  | { type: "error"; message: string };

export type DaemonEventHandler = (event: DaemonEvent) => void;

export interface DaemonConnectionConfig {
  clientInfo?: HelloClientInfo;
  /** Deliver compact bodies/hash references to a caller-owned snapshot cache.
   * The default keeps public SDK snapshot entries expanded. */
  providerSnapshots?: "wire";
  url: string;
  connectionId: string;
  /** Saved route kind, used to describe failures without exposing credentials. */
  transportKind?: string;
  appVersion?: string;
  runtimeGeneration?: number | null;
  password?: string;
  deviceKeyStore?: DeviceKeyStore;
  deviceLabel?: string;
  invite?: string;
  serverId?: string;
  pinnedDaemonPublicKeyB64?: string;
  suppressSendErrors?: boolean;
  transportFactory?: DaemonTransportFactory;
  webSocketFactory?: WebSocketFactory;
  logger?: Logger;
  connectTimeoutMs?: number;
  e2ee?: {
    enabled?: boolean;
    daemonPublicKeyB64?: string;
  };
  reconnect?: {
    enabled?: boolean;
    baseDelayMs?: number;
    maxDelayMs?: number;
  };
  runtimeMetricsIntervalMs?: number;
  runtimeMetricsWindowMs?: number;
  trace?: DaemonConnectionTrace;
}

export interface DaemonConnectionTrace {
  isEnabled(): boolean;
  beginSection(name: string, args?: Record<string, string>): void;
  endSection(): void;
}

export interface SendMessageOptions {
  providerSwitch?: SendAgentMessageRequest["providerSwitch"];
  messageId?: string;
  activeTurnBehavior?: ActiveTurnBehavior;
  images?: Array<{ data: string; mimeType: string }>;
  attachments?: SendAgentMessageRequest["attachments"];
}

export interface AgentAttentionRequiredNotification {
  agentId: string;
  reason: "finished" | "error" | "permission";
  timestamp: string;
  shouldNotify: boolean;
  notification?: AgentAttentionNotificationPayload;
}

type AgentConfigOverrides = Partial<Omit<AgentSessionConfig, "provider" | "cwd">>;

export interface CreateAgentRequestOptions extends AgentConfigOverrides {
  background?: boolean;
  config?: AgentSessionConfig;
  provider?: AgentProvider;
  cwd?: string;
  env?: CreateAgentRequestMessage["env"];
  workspaceId?: string;
  callerAgentId?: string;
  initialPrompt?: string;
  idempotencyKey?: string;
  optimisticMessageId?: string;
  outputSchema?: Record<string, unknown>;
  images?: CreateAgentRequestMessage["images"];
  attachments?: CreateAgentRequestMessage["attachments"];
  worktree?: CreateAgentRequestMessage["worktree"];
  autoArchive?: CreateAgentRequestMessage["autoArchive"];
  // Simple form of a BySpace-owned worktree for this agent; the structured
  // `worktree` field above is the one the UI sends.
  worktreeName?: string;
  requestId?: string;
  labels?: Record<string, string>;
}

export interface CreateBySpaceWorktreeInput extends Pick<
  GeneratedCreateBySpaceWorktreeRequest,
  | "cwd"
  | "projectId"
  | "worktreeSlug"
  | "firstAgentContext"
  | "refName"
  | "action"
  | "checkoutSource"
> {}

type CheckoutStatusPayload = CheckoutStatusResponse["payload"];
type SubscribeCheckoutDiffPayload = Extract<
  SessionOutboundMessage,
  { type: "checkout.diff.subscribe.response" }
>["payload"];
type CheckoutDiffPayload = Omit<SubscribeCheckoutDiffPayload, "subscriptionId">;
type CheckoutCommitPayload = CheckoutCommitResponse["payload"];
type CheckoutMergePayload = CheckoutMergeResponse["payload"];
type CheckoutMergeFromBasePayload = CheckoutMergeFromBaseResponse["payload"];
type CheckoutPullPayload = CheckoutPullResponse["payload"];
type CheckoutPushPayload = CheckoutPushResponse["payload"];
type CheckoutRefreshPayload = CheckoutRefreshResponse["payload"];
type CheckoutPrCreatePayload = CheckoutPrCreateResponse["payload"];
type CheckoutPrMergePayload = CheckoutPrMergeResponse["payload"];
type CheckoutForgeSetAutoMergePayload = CheckoutForgeSetAutoMergeResponse["payload"];
type CheckoutForgeGetCheckDetailsPayload = CheckoutForgeGetCheckDetailsResponse["payload"];
type CheckoutPrStatusPayload = CheckoutPrStatusResponse["payload"];
type PullRequestTimelinePayload = PullRequestTimelineResponse["payload"];
type CheckoutSwitchBranchPayload = CheckoutSwitchBranchResponse["payload"];
export type RenameBranchResult = z.infer<typeof CheckoutRenameBranchResponseSchema>["payload"];
type StashSavePayload = StashSaveResponse["payload"];
type StashPopPayload = StashPopResponse["payload"];
type StashListPayload = StashListResponse["payload"];
type ValidateBranchPayload = ValidateBranchResponse["payload"];
type BranchSuggestionsPayload = BranchSuggestionsResponse["payload"];
type ForgeSearchPayload = ForgeSearchResponse["payload"];
type DirectorySuggestionsPayload = DirectorySuggestionsResponse["payload"];
type BySpaceWorktreeListPayload = BySpaceWorktreeListResponse["payload"];
type BySpaceWorktreeArchivePayload = BySpaceWorktreeArchiveResponse["payload"];
type CreateBySpaceWorktreePayload = Extract<
  SessionOutboundMessage,
  { type: "workspace.worktree.create.response" }
>["payload"];
type WorkspaceCreatePayload = Extract<
  SessionOutboundMessage,
  { type: "workspace.create.response" }
>["payload"];
type FileExplorerPayload = FileExplorerResponse["payload"];
export type ConfigWriteOptions = Pick<
  Extract<SessionInboundMessage, { type: "daemon.config.set.request" }>,
  "previousAgentProfiles" | "providerEdit" | "providerCredential"
>;
type FileExplorerRequest = Extract<SessionInboundMessage, { type: "file.explorer.request" }>;
type FileExplorerInput = Omit<FileExplorerRequest, "type" | "requestId"> & { requestId?: string };
export type ImageReadInput = Pick<FileExplorerRequest, "cwd" | "ifImageDigest"> & { path: string };
export type FileExplorerDirectoryPayload = NonNullable<FileExplorerPayload["directory"]>;
type FileExplorerFilePayload = NonNullable<FileExplorerPayload["file"]>;
export interface FileReadResult {
  bytes: Uint8Array;
  mime: string;
  size: number;
  path: string;
  kind: FileExplorerFilePayload["kind"];
  modifiedAt: string;
  revision?: string;
  imageDigest?: string;
}
export type ImageReadResult = FileReadResult | { kind: "unchanged"; imageDigest: string };
export interface FileUploadInput {
  fileName: string;
  mimeType: string;
  bytes: Uint8Array | ArrayBuffer;
  modifiedAt?: string;
  requestId?: string;
  chunkSize?: number;
}
export type FileUploadResult = FileUploadResponse["payload"];
type FileDownloadTokenPayload = FileDownloadTokenResponse["payload"];
type ListProviderFeaturesPayload = ListProviderFeaturesResponseMessage["payload"];
type ListProviderModelsPayload = ListProviderModelsResponseMessage["payload"];
type ListProviderModesPayload = ListProviderModesResponseMessage["payload"];
type ListAvailableProvidersPayload = ListAvailableProvidersResponse["payload"];
type GetProvidersSnapshotPayload = GetProvidersSnapshotResponseMessage["payload"];
type RefreshProvidersSnapshotPayload = RefreshProvidersSnapshotResponseMessage["payload"];
type ProviderDiagnosticPayload = ProviderDiagnosticResponseMessage["payload"];
export type ProviderUsageListPayload = Extract<
  SessionOutboundMessage,
  { type: "provider.usage.list.response" }
>["payload"];
type DaemonStatusPayload = DaemonGetStatusResponse["payload"];
type DaemonPairingOfferPayload = DaemonGetPairingOfferResponse["payload"];
type DiagnosticsPayload = DiagnosticsResponse["payload"];
type ReadProjectConfigPayload = Extract<
  SessionOutboundMessage,
  { type: "project.config.read.response" }
>["payload"];
type WriteProjectConfigPayload = Extract<
  SessionOutboundMessage,
  { type: "project.config.write.response" }
>["payload"];

type ListCommandsPayload = ListCommandsResponse["payload"];
type ListCommandsDraftConfig = Pick<
  AgentSessionConfig,
  "provider" | "cwd" | "modeId" | "model" | "thinkingOptionId" | "featureValues" | "providerOptions"
>;
export interface WriteProjectConfigInput {
  repoRoot: string;
  config: BySpaceConfigRaw;
  expectedRevision: BySpaceConfigRevision | null;
  requestId?: string;
}
interface ListCommandsOptions {
  agentId: string;
  requestId?: string;
  draftConfig?: ListCommandsDraftConfig;
}
interface ProviderInstallationInspectOptions {
  provider: string;
  refresh?: boolean;
}
type ListTerminalsPayload = ListTerminalsResponse["payload"];
type CreateTerminalPayload = CreateTerminalResponse["payload"];
export type RenameTerminalResult = z.infer<typeof RenameTerminalResponseSchema>["payload"];
export type DetectTerminalShellsResult = z.infer<
  typeof TerminalShellDetectResponseSchema
>["payload"];
type SubscribeTerminalPayload = SubscribeTerminalResponse["payload"];
type CloseItemsPayload = CloseItemsResponse["payload"];
type KillTerminalPayload = KillTerminalResponse["payload"];
type CaptureTerminalPayload = CaptureTerminalResponse["payload"];
type ScheduleCreatePayload = Extract<
  SessionOutboundMessage,
  { type: "schedule.create.response" }
>["payload"];
type ScheduleListPayload = Extract<
  SessionOutboundMessage,
  { type: "schedule.list.response" }
>["payload"];
type ScheduleInspectPayload = Extract<
  SessionOutboundMessage,
  { type: "schedule.inspect.response" }
>["payload"];
type ScheduleLogsPayload = Extract<
  SessionOutboundMessage,
  { type: "schedule.logs.response" }
>["payload"];
type SchedulePausePayload = Extract<
  SessionOutboundMessage,
  { type: "schedule.pause.response" }
>["payload"];
type ScheduleResumePayload = Extract<
  SessionOutboundMessage,
  { type: "schedule.resume.response" }
>["payload"];
type ScheduleDeletePayload = Extract<
  SessionOutboundMessage,
  { type: "schedule.delete.response" }
>["payload"];
type ScheduleRunOncePayload = Extract<
  SessionOutboundMessage,
  { type: "schedule.run_once.response" }
>["payload"];
type ScheduleUpdatePayload = Extract<
  SessionOutboundMessage,
  { type: "schedule.update.response" }
>["payload"];
export type FetchAgentTimelinePayload = FetchAgentTimelineResponseMessage["payload"];
export type AgentForkContextPayload = AgentForkContextResponseMessage["payload"];

export type FetchAgentTimelineDirection = FetchAgentTimelinePayload["direction"];
export type FetchAgentTimelineProjection = FetchAgentTimelinePayload["projection"];
export type FetchAgentTimelineCursor = NonNullable<FetchAgentTimelinePayload["startCursor"]>;
export interface FetchAgentOptions {
  agentId: string;
  requestId?: string;
  timeout?: number;
}
export interface FetchAgentTimelineOptions {
  direction?: FetchAgentTimelineDirection;
  cursor?: FetchAgentTimelineCursor;
  limit?: number;
  projection?: FetchAgentTimelineProjection;
  mergeWindow?: boolean;
  requestId?: string;
  timeout?: number;
}

export type AgentTimelineSearchTextPayload = Extract<
  SessionOutboundMessage,
  { type: "agent.timeline.search_text.list.response" }
>["payload"];

export type AgentTimelinePromptIndexPayload = Extract<
  SessionOutboundMessage,
  { type: "agent.timeline.list_prompts.response" }
>["payload"];

export type ProviderSubagentListPayload = Extract<
  SessionOutboundMessage,
  { type: "agent.provider_subagents.list.response" }
>["payload"];
export type ProviderSubagentTimelinePayload = Extract<
  SessionOutboundMessage,
  { type: "agent.provider_subagents.timeline.get.response" }
>["payload"];
export interface FetchProviderSubagentTimelineOptions {
  direction?: ProviderSubagentTimelinePayload["direction"];
  cursor?: FetchAgentTimelineCursor;
  limit?: number;
  requestId?: string;
  timeout?: number;
}

export interface AgentForkContextOptions {
  boundaryCursor?: FetchAgentTimelineCursor;
  boundaryMessageId?: string;
  requestId?: string;
}

function normalizeFirstAgentContext(
  context: GeneratedCreateBySpaceWorktreeRequest["firstAgentContext"],
): GeneratedCreateBySpaceWorktreeRequest["firstAgentContext"] {
  if (!context) return context;
  const { attachments, ...rest } = context;
  if (attachments === undefined) return rest;
  return { ...rest, attachments: normalizeAgentAttachments(attachments) };
}

function isGeneratedInboundMessageType(
  type: SessionInboundMessage["type"],
): type is GeneratedInboundProtocolMessageType & SessionInboundMessage["type"] {
  return Object.prototype.hasOwnProperty.call(generatedInboundProtocolSchemas, type);
}

function validateGeneratedRequest(message: SessionInboundMessage): SessionInboundMessage {
  if (!isGeneratedInboundMessageType(message.type)) return message;
  return generatedInboundProtocolSchemas[message.type].parse(message);
}

type AgentRefreshedStatusPayload = z.infer<typeof AgentRefreshedStatusPayloadSchema>;
type RestartRequestedStatusPayload = z.infer<typeof RestartRequestedStatusPayloadSchema>;
type ShutdownRequestedStatusPayload = z.infer<typeof ShutdownRequestedStatusPayloadSchema>;
export interface ShutdownServerOptions {
  requestId?: string;
  timeout?: number;
}
export interface DaemonStatusOptions {
  requestId?: string;
  timeout?: number;
  includeProviders?: boolean;
  forceRefresh?: boolean;
}
export interface DaemonPairingOfferOptions {
  requestId?: string;
  timeout?: number;
}
export interface SetDaemonPasswordInput {
  password: string | null;
  currentPassword?: string;
}
export type SetDaemonPasswordResult = DaemonAuthPasswordSetResponse["payload"];
export type AccessStatusPayload = Extract<
  SessionOutboundMessage,
  { type: "access.status.get.response" }
>["payload"];
export type AccessPolicyResult = Extract<
  SessionOutboundMessage,
  { type: "access.policy.set.response" }
>["payload"];
export type AccessAccountsPayload = Extract<
  SessionOutboundMessage,
  { type: "access.accounts.list.response" }
>["payload"];
export type AccessAccountEntry = AccessAccountsPayload["accounts"][number];
export interface AccessInvitationCreateInput {
  targetKind: "existing_account" | "new_account";
  targetAccountId?: string;
  targetLabel?: string;
  targetPermissions?: readonly string[];
  expiresInMs?: number;
}
export interface AccessAccountUpdate {
  accountId?: string;
  label?: string;
  permissions?: string[];
  metadata?: Record<string, unknown>;
}
export interface DaemonClientsListOptions {
  observe?: boolean;
  includeInternal?: boolean;
  requestId?: string;
  timeout?: number;
}
export type DaemonClientsListPayload = DaemonClientsListResponse["payload"];
export type { DaemonClientsChanged, DaemonSessionSummary };
type DaemonUpdateState = z.infer<typeof DaemonUpdateGetStateResponseSchema>["payload"]["state"];
type DaemonUpdateCheckAndInstallResult = z.infer<
  typeof DaemonUpdateCheckAndInstallResponseSchema
>["payload"];
type FetchAgentsPayload = Extract<
  SessionOutboundMessage,
  { type: "agent.list.response" }
>["payload"];
type FetchAgentsRequest = Extract<SessionInboundMessage, { type: "agent.list.request" }>;
export type FetchAgentsOptions = Omit<FetchAgentsRequest, "type" | "requestId"> & {
  requestId?: string;
  timeout?: number;
};
export type FetchAgentsEntry = FetchAgentsPayload["entries"][number];
export type FetchAgentsPageInfo = FetchAgentsPayload["pageInfo"];
type FetchAgentHistoryPayload = Extract<
  SessionOutboundMessage,
  { type: "agent.history.list.response" }
>["payload"];
type FetchAgentHistoryRequest = Extract<
  SessionInboundMessage,
  { type: "agent.history.list.request" }
>;
export type FetchAgentHistoryOptions = Omit<FetchAgentHistoryRequest, "type" | "requestId"> & {
  requestId?: string;
};
export type FetchAgentHistoryEntry = FetchAgentHistoryPayload["entries"][number];
export type FetchAgentHistoryPageInfo = FetchAgentHistoryPayload["pageInfo"];
type FetchRecentProviderSessionsPayload = Extract<
  SessionOutboundMessage,
  { type: "provider.session.list_recent.response" }
>["payload"];
type FetchRecentProviderSessionsRequest = Extract<
  SessionInboundMessage,
  { type: "provider.session.list_recent.request" }
>;
export type FetchRecentProviderSessionsOptions = Omit<
  FetchRecentProviderSessionsRequest,
  "type" | "requestId"
> & {
  requestId?: string;
};
export type FetchRecentProviderSessionEntry = FetchRecentProviderSessionsPayload["entries"][number];
type FetchWorkspacesPayload = Extract<
  SessionOutboundMessage,
  { type: "workspace.list.response" }
>["payload"];
type WorkspaceArchiveListRequest = Extract<
  SessionInboundMessage,
  { type: "workspace.archive.list.request" }
>;
type WorkspaceArchiveListPayload = Extract<
  SessionOutboundMessage,
  { type: "workspace.archive.list.response" }
>["payload"];
type WorkspaceArchiveListOptions = Omit<WorkspaceArchiveListRequest, "type" | "requestId">;

type FetchWorkspacesRequest = Extract<SessionInboundMessage, { type: "workspace.list.request" }>;
export type FetchWorkspacesOptions = Omit<FetchWorkspacesRequest, "type" | "requestId"> & {
  requestId?: string;
};
export type FetchWorkspacesEntry = FetchWorkspacesPayload["entries"][number];
export type FetchWorkspacesPageInfo = FetchWorkspacesPayload["pageInfo"];
export type WorkspaceLabelListPayload = Extract<
  SessionOutboundMessage,
  { type: "workspace.label.list.response" }
>["payload"];
export type WorkspaceLabelAssignmentPayload = Extract<
  SessionOutboundMessage,
  { type: "workspace.label.assignment.set.response" }
>["payload"];
export type WorkspaceLabelUpdatePayload = Extract<
  SessionOutboundMessage,
  { type: "workspace.label.update.response" }
>["payload"];
export type WorkspaceLabelDeletePayload = Extract<
  SessionOutboundMessage,
  { type: "workspace.label.delete.response" }
>["payload"];
export type WorkspaceLabelDeleteInspectPayload = Extract<
  SessionOutboundMessage,
  { type: "workspace.label.delete.inspect.response" }
>["payload"];
export type ProjectDiscoveryPayload = CorrelatedResponsePayload<"project.discover.response">;
export type ProjectListPayload = Extract<
  SessionOutboundMessage,
  { type: "project.list.response" }
>["payload"];
type ProjectListRequest = Extract<SessionInboundMessage, { type: "project.list.request" }>;
export type ProjectListOptions = Omit<ProjectListRequest, "type" | "requestId"> & {
  requestId?: string;
};
export interface CreateScheduleOptions {
  prompt: string;
  name?: string | null;
  cadence: {
    type: "cron";
    expression: string;
    timezone?: string;
  };
  target:
    | {
        type: "self";
        agentId: string;
      }
    | {
        type: "agent";
        agentId: string;
      }
    | {
        type: "new-agent";
        config: {
          provider: AgentProvider;
          cwd: string;
          modeId?: string;
          model?: string;
          thinkingOptionId?: string;
          archiveOnFinish?: boolean;
          isolation?: "local" | "worktree";
          title?: string | null;
          providerOptions?: AgentSessionConfig["providerOptions"];
          systemPrompt?: string;
          mcpServers?: AgentSessionConfig["mcpServers"];
        };
      };
  maxRuns?: number;
  expiresAt?: string;
  runOnCreate?: boolean;
  requestId?: string;
}
export interface InspectScheduleOptions {
  id: string;
  requestId?: string;
}
export interface UpdateScheduleNewAgentConfig {
  provider?: string;
  model?: string | null;
  modeId?: string | null;
  thinkingOptionId?: string | null;
  archiveOnFinish?: boolean;
  isolation?: "local" | "worktree";
  cwd?: string;
}
export interface UpdateScheduleOptions {
  expectedRevision: string;
  id: string;
  name?: string | null;
  prompt?: string;
  cadence?: {
    type: "cron";
    expression: string;
    timezone?: string;
  };
  newAgentConfig?: UpdateScheduleNewAgentConfig;
  maxRuns?: number | null;
  expiresAt?: string | null;
  requestId?: string;
}

export type ChiefGetStatusPayload = ChiefGetStatusResponse["payload"];
export type ChiefTriggerPayload = ChiefTriggerResponse["payload"];

export interface ChiefGetStatusOptions {
  requestId?: string;
}

export interface ChiefTriggerOptions {
  action: ChiefTriggerRequest["action"];
  requestId?: string;
}

export interface RenameBranchInput {
  cwd: string;
  branch: string;
  requestId?: string;
}
export interface RenameTerminalInput {
  terminalId: string;
  title: string;
  requestId?: string;
}
export interface DetectTerminalShellsInput {
  requestId?: string;
}
type OpenProjectPayload = OpenProjectResponseMessage["payload"];
type ProjectAddPayload = ProjectAddResponse["payload"];
export type ProjectCreateDirectoryPayload = ProjectCreateDirectoryResponse["payload"];
export type WorkspaceGithubSearchRepositoriesPayload =
  WorkspaceGithubSearchRepositoriesResponse["payload"];
type ProjectGithubClonePayload = ProjectGithubCloneResponse["payload"];
type ArchiveWorkspacePayload = ArchiveWorkspaceResponseMessage["payload"];
export type ArchiveImpact = NonNullable<
  CorrelatedResponsePayload<"workspace.archive.preview.response">["impact"]
>;
interface ProjectRemoval {
  removedWorkspaceIds: string[];
  cleanupIncomplete?: boolean;
}
type WorkspaceSetupStatusPayload = WorkspaceSetupStatusResponseMessage["payload"];

export interface FetchAgentResult {
  agent: AgentSnapshotPayload;
  project: ProjectPlacementPayload | null;
}

export interface WaitForFinishResult {
  status: "idle" | "error" | "permission" | "timeout";
  final: AgentSnapshotPayload | null;
  error: string | null;
  lastMessage: string | null;
}

interface Waiter<T> {
  predicate: (msg: SessionOutboundMessage) => T | null;
  resolve(value: T): void;
  reject(error: Error): void;
  timeoutHandle: ReturnType<typeof setTimeout> | null;
  requestId?: string;
}

interface WaitHandle<T> {
  promise: Promise<T>;
  cancel: (error: Error) => void;
}

interface WaitOptions {
  skipQueue?: boolean;
  requestId?: string;
}

interface CorrelatedResponseIdentity {
  requestId: string;
  responseType?: string;
}

interface PendingBinaryFileRead {
  cwd: string;
  path: string;
  maxBytes?: number;
}

interface BinaryFileTransferState extends PendingBinaryFileRead {
  mime: string;
  size: number;
  encoding: Extract<
    FileTransferFrame,
    { opcode: typeof FileTransferOpcode.FileBegin }
  >["metadata"]["encoding"];
  modifiedAt: string;
  revision?: string;
  bytes: Uint8Array;
  offset: number;
}

type RpcWaitResult<T> = { kind: "ok"; value: T } | { kind: "error"; error: DaemonRpcError };
type GetDaemonConfigResponse = Extract<
  SessionOutboundMessage,
  { type: "daemon.config.get.response" }
>;
type SetDaemonConfigResponse = Extract<
  SessionOutboundMessage,
  { type: "daemon.config.set.response" }
>;
type CorrelatedResponseMessage =
  | Extract<SessionOutboundMessage, { payload: { requestId: string } }>
  | GetDaemonConfigResponse
  | SetDaemonConfigResponse
  | PullRequestTimelineResponse;
type CorrelatedResponseType = CorrelatedResponseMessage["type"];
type CorrelatedResponsePayload<TType extends CorrelatedResponseType> = Extract<
  CorrelatedResponseMessage,
  { type: TType }
>["payload"];

function readCorrelatedResponsePayload<TType extends CorrelatedResponseType>(
  message: SessionOutboundMessage,
  type: TType,
): CorrelatedResponsePayload<TType> | null;
function readCorrelatedResponsePayload(
  message: SessionOutboundMessage,
  type: CorrelatedResponseType,
): CorrelatedResponseMessage["payload"] | null {
  if (message.type !== type) return null;
  return message.payload;
}
class DaemonProtocolError extends Error {
  readonly requestId: string;
  readonly responseType?: string;
  readonly code = "invalid_response";

  constructor(identity: CorrelatedResponseIdentity) {
    const responseLabel = identity.responseType ?? "unknown response";
    super(`Response validation failed for ${responseLabel}`);
    this.name = "DaemonProtocolError";
    this.requestId = identity.requestId;
    this.responseType = identity.responseType;
  }
}

class PingTimeoutError extends Error {
  constructor(readonly timeoutMs: number) {
    super(`Ping timed out (${timeoutMs}ms)`);
    this.name = "PingTimeoutError";
  }
}

function toTimeoutError(error: unknown, label: string, timeoutMs: number): Error {
  if (error instanceof PingTimeoutError) {
    return new Error(`${label} timed out (${timeoutMs}ms)`);
  }
  return error instanceof Error ? error : new Error(String(error));
}

const DEFAULT_RECONNECT_BASE_DELAY_MS = 1500;
const DEFAULT_RECONNECT_MAX_DELAY_MS = 30000;
const DEFAULT_SESSION_RPC_TIMEOUT_MS = 60_000;
const PUSH_TOKEN_REVOCATION_TIMEOUT_MS = 2_000;
const DEFAULT_CONNECT_TIMEOUT_MS = 15_000;
const DEFAULT_LIVENESS_TIMEOUT_MS = 5000;
const LIVENESS_HEARTBEAT_INTERVAL_MS = 10_000;
const LIVENESS_HEARTBEAT_TIMEOUT_MS = 15_000;
// How long the socket may go without ANY inbound traffic before a liveness
// timeout is allowed to tear it down. This must be measured in wall-clock time,
// not heartbeat-miss count: mobile browsers (Android PWA especially) silently
// freeze JS timers while the page looks foregrounded, and on resume the backlog
// of expired ping timeouts fires within a single tick. A miss counter would
// reach the teardown threshold instantly in that scenario, killing a healthy
// connection. 45s ≈ 4 heartbeat intervals: real outages are still detected
// quickly, while a frozen-then-resumed tab (silent for less than the deadline)
// survives and refreshes via the next pong.
const LIVENESS_DEADLINE_MS = 45_000;
const RESUME_PROBE_TIMEOUT_MS = 10_000;

/** Default timeout for waiting for connection before sending queued messages */
const DEFAULT_SEND_QUEUE_TIMEOUT_MS = DEFAULT_SESSION_RPC_TIMEOUT_MS;
function normalizeConnectionId(value: unknown): string | null {
  if (typeof value !== "string") {
    return null;
  }
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

function decodeBase64ToBytes(base64: string): Uint8Array {
  const binary = globalThis.atob(base64);
  const bytes = new Uint8Array(binary.length);
  for (let index = 0; index < binary.length; index += 1) {
    bytes[index] = binary.charCodeAt(index);
  }
  return bytes;
}

function explorerFileToBytes(file: FileExplorerFilePayload): FileReadResult {
  let bytes: Uint8Array;
  if (file.encoding === "base64" && file.content) {
    bytes = decodeBase64ToBytes(file.content);
  } else if (file.encoding === "utf-8" && file.content) {
    bytes = new TextEncoder().encode(file.content);
  } else {
    bytes = new Uint8Array();
  }

  return {
    bytes,
    mime: file.mimeType ?? "application/octet-stream",
    size: file.size,
    path: file.path,
    kind: file.kind,
    modifiedAt: file.modifiedAt,
    revision: file.revision,
    imageDigest: file.imageDigest,
  };
}

function matchesReadPath(cwd: string, requested: string, path: string): boolean {
  if (requested === path) return true;
  const base = cwd.endsWith("/") ? cwd : cwd + "/";
  if (requested === base + path) return true;
  return (
    /^[A-Za-z]:/.test(cwd) &&
    requested.replaceAll("\\", "/") === base.replaceAll("\\", "/").replace(/\/+$|$/, "/") + path
  );
}

function binaryFileKind(mime: string, encoding: string): FileReadResult["kind"] {
  if (mime.startsWith("image/")) {
    return "image";
  }
  if (encoding === "utf-8" || mime.startsWith("text/") || mime === "application/json") {
    return "text";
  }
  return "binary";
}

function getTransportFrameSize(frame: string | Uint8Array | ArrayBuffer): number {
  if (typeof frame === "string") {
    return frame.length;
  }
  return frame.byteLength;
}

function describeInboundTransportFrame(
  frame: unknown,
  rawBytes: Uint8Array | null,
): Record<string, string> {
  if (typeof frame === "string") {
    return { kind: "text", size: String(frame.length) };
  }
  if (rawBytes) {
    return { kind: "binary", size: String(rawBytes.byteLength) };
  }
  return { kind: "unknown", size: "0" };
}

function hashForLog(value: string): string {
  let hash = 0;
  for (let index = 0; index < value.length; index += 1) {
    hash = (hash * 31 + value.charCodeAt(index)) | 0;
  }
  return `h_${Math.abs(hash).toString(16)}`;
}

function extractTransportCloseInfo(event: unknown): {
  code: number | null;
  reason: string | null;
} {
  if (!event || typeof event !== "object") {
    if (typeof event === "string" && event.trim()) {
      return { code: null, reason: event.trim() };
    }
    return { code: null, reason: null };
  }
  const record = event as { code?: unknown; reason?: unknown; message?: unknown };
  const code = typeof record.code === "number" && Number.isFinite(record.code) ? record.code : null;
  const reason =
    (typeof record.reason === "string" && record.reason.trim()) ||
    (typeof record.message === "string" && record.message.trim()) ||
    null;
  return { code, reason };
}

function extractTransportErrorInfo(event: unknown): {
  message: string | null;
  code: number | null;
  reason: string | null;
} {
  if (!event || typeof event !== "object") {
    return {
      message: typeof event === "string" && event.trim() ? event.trim() : null,
      code: null,
      reason: null,
    };
  }
  const record = event as {
    message?: unknown;
    code?: unknown;
    reason?: unknown;
    error?: unknown;
  };
  const nested =
    record.error && typeof record.error === "object"
      ? (record.error as Record<string, unknown>)
      : null;
  const message =
    (typeof record.message === "string" && record.message.trim()) ||
    (typeof nested?.message === "string" && nested.message.trim()) ||
    null;
  const code = typeof record.code === "number" && Number.isFinite(record.code) ? record.code : null;
  const reason =
    (typeof record.reason === "string" && record.reason.trim()) ||
    (typeof nested?.reason === "string" && nested.reason.trim()) ||
    null;
  return { message, code, reason };
}

function toReasonCode(reason: string | null | undefined): string | null {
  if (!reason) {
    return null;
  }
  const normalized = reason.toLowerCase();
  if (normalized.includes("timed out")) {
    return "connect_timeout";
  }
  if (normalized.includes("disposed")) {
    return "disposed";
  }
  if (normalized.includes("connection closed")) {
    return "connection_closed";
  }
  if (normalized.includes("transport")) {
    return "transport_error";
  }
  if (normalized.includes("failed to connect")) {
    return "connect_failed";
  }
  return "unknown";
}

interface PendingSend {
  message: SessionInboundMessage;
  resolve: () => void;
  reject: (error: Error) => void;
  timeoutHandle: ReturnType<typeof setTimeout>;
}

interface PingProbe {
  promise: Promise<number>;
  resolve: (value: number) => void;
  reject: (error: Error) => void;
  timeoutHandle: ReturnType<typeof setTimeout>;
  startedAt: number;
  // Whether a timeout on this ping should be recorded as a liveness failure. Only the
  // heartbeat sets this; a latency measurement never drives teardown, even when a
  // heartbeat tick shares (dedupes onto) an in-flight measurement ping.
  drivesLivenessFailure: boolean;
}

export interface DaemonHelloRejection {
  reason: string;
  accepts: readonly string[];
  message?: string;
  action?: HelloRejectedAction;
}

export function normalizeHelloRejection(input: {
  reason?: unknown;
  accepts?: unknown;
  message?: unknown;
  action?: unknown;
}): DaemonHelloRejection {
  const reason =
    typeof input.reason === "string" && input.reason.trim().length > 0
      ? input.reason.trim()
      : "unknown";
  const accepts: string[] = [];
  if (reason !== "incompatible_protocol" && Array.isArray(input.accepts)) {
    for (const entry of input.accepts) {
      if (typeof entry !== "string") continue;
      const token = entry.trim().slice(0, 64);
      if (!token || accepts.includes(token)) continue;
      accepts.push(token);
      if (accepts.length >= 16) break;
    }
  }
  const action = parseHelloRejectedAction(input.action);
  return {
    reason,
    accepts,
    ...(typeof input.message === "string" && input.message.trim().length > 0
      ? { message: input.message.trim().slice(0, 1024) }
      : {}),
    ...(action !== undefined ? { action } : {}),
  };
}

const NON_RETRYABLE_HELLO_REJECTION_REASONS = new Set<string>(KNOWN_HELLO_REJECTED_REASONS);

export function describeHelloRejection(rejection: DaemonHelloRejection): string {
  switch (rejection.reason) {
    case "password_required":
      return "Password required";
    case "incorrect_password":
      return "Incorrect password";
    case "incompatible_protocol":
      return "Incompatible protocol version";
    case "auth_required":
      return "Authentication required";
    case "invalid_credential":
      return "Device not recognized";
    case "invalid_invite":
      return "Invalid invite";
    case "invite_expired":
      return "Invite expired";
    case "account_revoked":
      return "Account revoked";
    default:
      return rejection.message ?? `Connection refused (${rejection.reason})`;
  }
}

export class DaemonHelloRejectedError extends Error {
  readonly rejection: DaemonHelloRejection;
  readonly reason: string;
  readonly accepts: readonly string[];

  constructor(rejection: DaemonHelloRejection, message?: string) {
    super(message ?? describeHelloRejection(rejection));
    this.name = "DaemonHelloRejectedError";
    this.rejection = rejection;
    this.reason = rejection.reason;
    this.accepts = rejection.accepts;
  }
}

export function getDaemonHelloRejection(error: unknown): DaemonHelloRejection | null {
  return error instanceof DaemonHelloRejectedError ? error.rejection : null;
}

export type WorkspaceRestoreInput = Omit<WorkspaceRecoveryRestoreRequest, "type" | "requestId"> & {
  requestId?: string;
};

export class WorkspaceRecoveryActionChangedError extends Error {}

export class WorkspaceRecoveryConflictError extends Error {
  readonly conflictingWorkspaceId: string;

  constructor(message: string, conflictingWorkspaceId: string) {
    super(message);
    this.name = "WorkspaceRecoveryConflictError";
    this.conflictingWorkspaceId = conflictingWorkspaceId;
  }
}

export class AgentHandoffResolutionError extends Error {
  constructor(
    readonly agentId: string,
    readonly recovery: AgentHandoffRecovery,
    readonly requestId: string,
    message: string,
    cause?: unknown,
  ) {
    super(message, { cause });
    this.name = "AgentHandoffResolutionError";
  }
}

// Narrow domain views over the single transport kernel. Feature callers reach Agent,
// Workspace/Git, Terminal, Host, Schedules and MCP only through these handles.
export interface AgentClient {
  onAgentAttentionRequired(
    handler: (notification: AgentAttentionRequiredNotification) => void,
  ): () => void;
  clearAgentAttention(agentId: string | string[]): Promise<void>;
  fetchAgents(options?: FetchAgentsOptions): Promise<FetchAgentsPayload>;
  fetchAgentHistory(options?: FetchAgentHistoryOptions): Promise<FetchAgentHistoryPayload>;
  fetchRecentProviderSessions(
    options?: FetchRecentProviderSessionsOptions,
  ): Promise<FetchRecentProviderSessionsPayload>;
  fetchAgent(options: FetchAgentOptions): Promise<FetchAgentResult | null>;
  createAgent(options: CreateAgentRequestOptions): Promise<AgentSnapshotPayload>;
  deleteAgent(agentId: string): Promise<void>;
  getAgentSkillsStatus(): Promise<AgentSkillsStatus>;
  reconcileAgentSkills(): Promise<AgentSkillsStatus>;
  uninstallAgentSkills(): Promise<AgentSkillsStatus>;
  saveAgentSkillsSelection(
    selection: AgentSkillSelection,
    targets: AgentSkillTargets,
    confirmedRemovals?: readonly string[],
  ): Promise<AgentSkillsSaveResult>;
  archiveAgent(agentId: string): Promise<{ archivedAt: string }>;
  detachAgent(agentId: string): Promise<void>;
  resolveAgentRewind(agentId: string, recovery: AgentRewindRecovery): Promise<void>;
  resolveAgentHandoff(agentId: string, recovery: AgentHandoffRecovery): Promise<void>;
  setAgentMetadata(
    agentId: string,
    patch: Record<string, unknown>,
  ): Promise<Record<string, unknown>>;
  updateAgent(
    agentId: string,
    updates: { name?: string; labels?: Record<string, string> },
  ): Promise<void>;
  resumeAgent(
    handle: AgentPersistenceHandle,
    overrides?: Partial<AgentSessionConfig>,
  ): Promise<AgentSnapshotPayload>;
  importAgent(input: ImportAgentInput): Promise<AgentSnapshotPayload>;
  refreshAgent(agentId: string, requestId?: string): Promise<AgentRefreshedStatusPayload>;
  fetchAgentTimeline(
    agentId: string,
    options?: FetchAgentTimelineOptions,
  ): Promise<FetchAgentTimelinePayload>;
  listAgentTimelineSearchText(
    agentId: string,
    cursor?: NonNullable<AgentTimelineSearchTextPayload["nextCursor"]>,
  ): Promise<AgentTimelineSearchTextPayload>;
  listAgentTimelinePrompts(
    agentId: string,
    options?: { requestId?: string; timeout?: number },
  ): Promise<AgentTimelinePromptIndexPayload>;
  managePiBackgroundTerminal(
    agentId: string,
    taskId?: string,
  ): Promise<
    Extract<
      SessionOutboundMessage,
      { type: "agent.pi.manage_background_terminal.response" }
    >["payload"]
  >;
  listProviderSubagents(
    parentAgentId: string,
    options?: { requestId?: string; timeout?: number },
  ): Promise<ProviderSubagentListPayload>;
  fetchProviderSubagentTimeline(
    parentAgentId: string,
    subagentId: string,
    options?: FetchProviderSubagentTimelineOptions,
  ): Promise<ProviderSubagentTimelinePayload>;
  setAgentTimelineSubscription(agentIds: string[]): Promise<void>;
  subscribeAgentTimeline(
    agentId: string,
    handler: (
      message: Extract<
        SessionOutboundMessage,
        { type: "agent_stream" | "agent.timeline.replacement" }
      >,
    ) => void,
  ): TimelineSubscription;
  buildAgentForkContext(
    agentId: string,
    options?: AgentForkContextOptions,
  ): Promise<AgentForkContextPayload>;
  getMessageReceipt(
    agentId: string,
    messageId: string,
  ): Promise<CorrelatedResponsePayload<"agent.message.get_delivery.response">>;
  updateAgentSubscription(
    agentId: string,
    targetAgentId: string,
    action: "add" | "remove" | "get",
    targetServerId?: string,
  ): Promise<boolean>;
  switchAgentProvider(
    agentId: string,
    messageId: string,
    providerSwitch: NonNullable<SendMessageOptions["providerSwitch"]>,
    interrupt: boolean,
  ): Promise<void>;
  admitQueuedMessage(
    agentId: string,
    messageId: string,
    text: string,
    options?: Pick<SendMessageOptions, "images" | "attachments" | "providerSwitch">,
  ): Promise<number>;
  setChangeWatch(agentId: string, number: number, enabled: boolean): Promise<void>;
  listAgentQueue(agentId: string): Promise<CorrelatedResponsePayload<"agent.queue.list.response">>;
  withdrawQueuedMessage(
    agentId: string,
    messageId: string,
  ): Promise<CorrelatedResponsePayload<"agent.queue.withdraw.response">>;
  promoteQueuedMessage(
    agentId: string,
    messageId: string,
    activeTurnBehavior: "steer" | "interrupt",
  ): Promise<CorrelatedResponsePayload<"agent.queue.promote.response">>;
  reopenAgentQueue(agentId: string, revision: number): Promise<void>;
  getMessageDelivery(
    agentId: string,
    messageId: string,
  ): Promise<"unknown" | "pending" | "accepted">;
  sendAgentMessage(agentId: string, text: string, options?: SendMessageOptions): Promise<void>;
  sendMessage(agentId: string, text: string, options?: SendMessageOptions): Promise<void>;
  rewindAgent(
    agentId: string,
    messageId: string,
    mode: "conversation" | "files" | "both",
  ): Promise<AgentRewindResponseMessage["payload"]>;
  cancelAgent(agentId: string): Promise<void>;
  setAgentMode(
    agentId: string,
    modeId: string,
    options?: { expectedProvider: string },
  ): Promise<AgentProviderNotice | null>;
  setAgentModel(
    agentId: string,
    modelId: string | null,
    options?: { expectedProvider: string },
  ): Promise<void>;
  setAgentFeature(
    agentId: string,
    featureId: string,
    value: unknown,
    options?: { expectedProvider: string },
  ): Promise<void>;
  setAgentThinkingOption(
    agentId: string,
    thinkingOptionId: string | null,
    options?: { expectedProvider: string },
  ): Promise<AgentProviderNotice | null>;
  applyAgentConfig(
    agentId: string,
    config: AgentConfigApply,
    options?: { expectedProvider: string },
  ): Promise<AgentProviderNotice | null>;
  listCommands(options: ListCommandsOptions): Promise<ListCommandsPayload>;
  respondToPermission(
    agentId: string,
    requestId: string,
    response: AgentPermissionResponse,
  ): Promise<void>;
  respondToPermissionAndWait(
    agentId: string,
    requestId: string,
    response: AgentPermissionResponse,
    timeout?: number,
  ): Promise<void>;
  waitForAgentUpsert(
    agentId: string,
    predicate: (snapshot: AgentSnapshotPayload) => boolean,
    timeout?: number,
  ): Promise<AgentSnapshotPayload>;
  waitForFinish(
    agentId: string,
    timeout?: number,
    signal?: AbortSignal,
  ): Promise<WaitForFinishResult>;
}

export interface WorkspaceGitClient {
  fetchWorkspaces(options?: FetchWorkspacesOptions): Promise<FetchWorkspacesPayload>;
  listArchivedWorkspaces(
    options: WorkspaceArchiveListOptions,
  ): Promise<WorkspaceArchiveListPayload>;
  listProjects(options?: string | ProjectListOptions): Promise<ProjectListPayload>;
  openProject(cwd: string, requestId?: string): Promise<OpenProjectPayload>;
  listProjectDirectories(
    path: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "project.directory.list.response" }>["payload"]
  >;
  discoverProjects(
    onProgress: (snapshot: ProjectDiscoveryPayload) => void,
  ): Promise<ProjectDiscoveryPayload>;
  addProject(cwd: string, requestId?: string): Promise<ProjectAddPayload>;
  createProjectDirectory(
    input: { parentPath: string; name: string },
    requestId?: string,
  ): Promise<ProjectCreateDirectoryPayload>;
  searchGithubRepositories(
    input: { query: string; limit?: number },
    requestId?: string,
  ): Promise<WorkspaceGithubSearchRepositoriesPayload>;
  cloneGithubProject(
    input: { repo: string; targetDirectory: string; cloneProtocol?: ProjectGithubCloneProtocol },
    requestId?: string,
  ): Promise<ProjectGithubClonePayload>;
  renameProject(
    projectId: string,
    customName: string | null,
    requestId?: string,
  ): Promise<{ customName: string | null }>;
  setProjectIcon(projectId: string, source: ProjectIconSource, requestId?: string): Promise<void>;
  previewProjectRemoval(projectId: string): Promise<ArchiveImpact>;
  previewWorkspaceArchive(workspaceId: string): Promise<ArchiveImpact>;
  removeProject(projectId: string, requestId?: string, review?: string): Promise<ProjectRemoval>;
  getProjectIcon(projectId: string, requestId?: string): Promise<ProjectIconGetResponse["payload"]>;
  patchWorkspaceMetadata(
    workspaceId: string,
    patch: Record<string, unknown>,
    requestId?: string,
  ): Promise<Record<string, unknown>>;
  setWorkspacePinned(
    workspaceId: string,
    pinned: boolean,
    requestId?: string,
  ): Promise<{ pinnedAt: string | null }>;
  markWorkspaceUnread(workspaceId: string, requestId?: string): Promise<void>;
  clearWorkspaceAttention(workspaceId: string | string[]): Promise<void>;
  listWorkspaceLabels(options: {
    subscriptionId: string;
    sync?: { generation: string; afterSeq: number };
    requestId?: string;
  }): Promise<WorkspaceLabelListPayload>;
  setWorkspaceLabel(options: {
    workspaceId: string;
    label: Extract<
      SessionInboundMessage,
      { type: "workspace.label.assignment.set.request" }
    >["label"];
    assigned: boolean;
    requestId?: string;
  }): Promise<WorkspaceLabelAssignmentPayload>;
  updateWorkspaceLabel(options: {
    name: string;
    newName?: string;
    color?: Extract<SessionInboundMessage, { type: "workspace.label.update.request" }>["color"];
    requestId?: string;
  }): Promise<WorkspaceLabelUpdatePayload>;
  deleteWorkspaceLabel(options: {
    name: string;
    requestId?: string;
  }): Promise<WorkspaceLabelDeletePayload>;
  inspectWorkspaceLabelDelete(options: {
    name: string;
    requestId?: string;
  }): Promise<WorkspaceLabelDeleteInspectPayload>;
  startWorkspaceScript(
    workspaceId: string,
    scriptName: string,
    requestId?: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "workspace.script.start.response" }>["payload"]
  >;
  listWorkspaceScripts(
    workspaceId: string,
    requestId?: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "workspace.script.list.response" }>["payload"]
  >;
  startWorkspaceScriptWithStatus(
    workspaceId: string,
    scriptName: string,
    requestId?: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "workspace.script.start.response" }>["payload"]
  >;
  stopWorkspaceScript(
    workspaceId: string,
    scriptName: string,
    requestId?: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "workspace.script.stop.response" }>["payload"]
  >;
  openWorkspaceScriptTunnel(
    workspaceId: string,
    scriptName: string,
    providerId: string,
    requestId?: string,
  ): Promise<{
    script: Extract<
      SessionOutboundMessage,
      { type: "workspace.script.tunnel.open.response" }
    >["payload"]["script"];
    error: string | null;
  }>;
  closeWorkspaceScriptTunnel(
    workspaceId: string,
    scriptName: string,
    requestId?: string,
  ): Promise<{
    script: Extract<
      SessionOutboundMessage,
      { type: "workspace.script.tunnel.close.response" }
    >["payload"]["script"];
    error: string | null;
  }>;
  archiveWorkspace(
    workspaceId: string,
    requestId?: string,
    options?: { force?: boolean; review?: string },
  ): Promise<ArchiveWorkspacePayload>;
  undoWorkspaceArchive(
    workspaceId: string,
    archiveRequestId: string,
    requestId?: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "workspace.archive.undo.response" }>["payload"]
  >;
  fetchWorkspaceSetupStatus(
    workspaceId: string,
    requestId?: string,
  ): Promise<WorkspaceSetupStatusPayload>;
  runWorkspaceSetup(
    workspaceId: string,
    approveSource?: NonNullable<WorkspaceSetupStatusPayload["snapshot"]>["blockedSource"],
    requestId?: string,
  ): Promise<Extract<SessionOutboundMessage, { type: "workspace.setup.run.response" }>["payload"]>;
  inspectWorkspaceRecovery(
    workspaceId: string,
    requestId?: string,
  ): Promise<WorkspaceRecoveryState>;
  restoreWorkspace(input: WorkspaceRestoreInput): Promise<void>;
  createBySpaceWorktree(
    input: CreateBySpaceWorktreeInput,
    requestId?: string,
  ): Promise<CreateBySpaceWorktreePayload>;
  getBySpaceWorktreeList(
    input: { cwd?: string; repoRoot?: string },
    requestId?: string,
  ): Promise<BySpaceWorktreeListPayload>;
  archiveBySpaceWorktree(
    input: {
      worktreePath?: string;
      repoRoot?: string;
      branchName?: string;
      workspaceId?: string;
      scope?: "workspace" | "worktree";
      force?: boolean;
    },
    requestId?: string,
  ): Promise<BySpaceWorktreeArchivePayload>;
  createWorkspace(
    input: {
      source: WorkspaceCreateRequest["source"];
      firstAgentContext?: WorkspaceCreateRequest["firstAgentContext"];
    },
    requestId?: string,
  ): Promise<WorkspaceCreatePayload>;
  readProjectConfig(repoRoot: string, requestId?: string): Promise<ReadProjectConfigPayload>;
  writeProjectConfig(input: WriteProjectConfigInput): Promise<WriteProjectConfigPayload>;
  getCheckoutStatus(cwd: string, options?: { requestId?: string }): Promise<CheckoutStatusPayload>;
  getCheckoutDiff(
    cwd: string,
    compare: CheckoutDiffCompare,
    requestId?: string,
  ): Promise<CheckoutDiffPayload>;
  subscribeCheckoutDiff(
    cwd: string,
    compare: CheckoutDiffCompare,
    options?: { subscriptionId?: string; requestId?: string },
  ): Promise<SubscribeCheckoutDiffPayload>;
  unsubscribeCheckoutDiff(subscriptionId: string): void;
  checkoutCommit(
    cwd: string,
    input: { message?: string; addAll?: boolean },
    requestId?: string,
    timeout?: number,
  ): Promise<CheckoutCommitPayload>;
  checkoutMerge(
    cwd: string,
    input: { baseRef?: string; strategy?: "merge" | "squash"; requireCleanTarget?: boolean },
    requestId?: string,
  ): Promise<CheckoutMergePayload>;
  checkoutMergeFromBase(
    cwd: string,
    input: { baseRef?: string; requireCleanTarget?: boolean },
    requestId?: string,
  ): Promise<CheckoutMergeFromBasePayload>;
  checkoutPull(cwd: string, requestId?: string): Promise<CheckoutPullPayload>;
  checkoutPush(cwd: string, requestId?: string): Promise<CheckoutPushPayload>;
  checkoutRefresh(cwd: string, requestId?: string): Promise<CheckoutRefreshPayload>;
  listCheckoutCommits(
    cwd: string,
    requestId?: string,
  ): Promise<{ baseRef: string | null; commits: CheckoutCommit[] }>;
  listCheckoutWorktrees(
    cwd: string,
    requestId?: string,
  ): Promise<{ worktrees: CheckoutWorktree[] }>;
  getCommitFileDiff(
    cwd: string,
    sha: string,
    path: string,
    requestId?: string,
  ): Promise<{ file: ParsedDiffFile | null }>;
  checkoutPrCreate(
    cwd: string,
    input: { title?: string; body?: string; baseRef?: string },
    requestId?: string,
    timeout?: number,
  ): Promise<CheckoutPrCreatePayload>;
  checkoutPrMerge(
    cwd: string,
    input: { method: CheckoutPrMergeMethod },
    requestId?: string,
  ): Promise<CheckoutPrMergePayload>;
  checkoutForgeSetAutoMerge(
    cwd: string,
    input: { enabled: true; method: CheckoutPrMergeMethod } | { enabled: false },
    requestId?: string,
  ): Promise<CheckoutForgeSetAutoMergePayload>;
  checkoutForgeGetCheckDetails(
    input: {
      cwd: string;
      repoOwner?: string;
      repoName?: string;
      checkRunId?: number;
      workflowRunId?: number;
      changeRequestNumber?: number;
    },
    requestId?: string,
  ): Promise<CheckoutForgeGetCheckDetailsPayload>;
  checkoutPrStatus(cwd: string, requestId?: string): Promise<CheckoutPrStatusPayload>;
  pullRequestTimeline(
    input: { cwd: string; prNumber: number; repoOwner: string; repoName: string },
    requestId?: string,
  ): Promise<PullRequestTimelinePayload>;
  getWorkspaceBase(
    workspaceId: string,
    includeRefs: boolean,
  ): Promise<CorrelatedResponsePayload<"workspace.base.get.response">>;
  setWorkspaceBase(
    workspaceId: string,
    baseRef: string,
  ): Promise<CorrelatedResponsePayload<"workspace.base.set.response">>;
  checkoutSwitchBranch(
    cwd: string,
    branch: string,
    options?: { create: true; baseRef: string },
    requestId?: string,
  ): Promise<CheckoutSwitchBranchPayload>;
  renameBranch(input: RenameBranchInput): Promise<RenameBranchResult>;
  stashSave(
    cwd: string,
    options?: { branch?: string },
    requestId?: string,
  ): Promise<StashSavePayload>;
  stashPop(cwd: string, stashIndex: number, requestId?: string): Promise<StashPopPayload>;
  stashList(
    cwd: string,
    options?: { byspaceOnly?: boolean },
    requestId?: string,
  ): Promise<StashListPayload>;
  checkoutDiscardChanges(
    cwd: string,
    input: { paths: string[] },
  ): Promise<
    Extract<SessionOutboundMessage, { type: "checkout.discard_changes.response" }>["payload"]
  >;
  validateBranch(
    options: { cwd: string; branchName: string },
    requestId?: string,
  ): Promise<ValidateBranchPayload>;
  getBranchSuggestions(
    options: { cwd: string; query?: string; limit?: number },
    requestId?: string,
  ): Promise<BranchSuggestionsPayload>;
  searchForge(
    options: { cwd: string; query: string; limit?: number; kinds?: ForgeSearchRequest["kinds"] },
    requestId?: string,
  ): Promise<ForgeSearchPayload>;
  getDirectorySuggestions(
    options: {
      query: string;
      limit?: number;
      cwd?: string;
      includeFiles?: boolean;
      includeDirectories?: boolean;
      matchMode?: "fuzzy" | "suffix";
    },
    requestId?: string,
  ): Promise<DirectorySuggestionsPayload>;
  listDirectory(
    cwd: string,
    path: string,
    requestId?: string,
  ): Promise<FileExplorerDirectoryPayload>;
  readImage(input: ImageReadInput): Promise<ImageReadResult>;
  readFile(
    cwd: string,
    path: string,
    requestId?: string,
    maxBytes?: number,
    options?: FileReadOptions,
  ): Promise<FileReadResult>;
  subscribeFile(
    input: { cwd: string; path: string },
    onUpdate: (version: FileVersion) => void,
  ): Promise<{ initial: FileVersion; unsubscribe: () => void }>;
  writeFile(input: {
    cwd: string;
    path: string;
    content: string;
    expectedModifiedAt: string;
    expectedRevision?: string;
  }): Promise<FileWriteResult>;
  createFileEntry(input: {
    cwd: string;
    parentPath: string;
    name: string;
    kind: "file" | "directory";
  }): Promise<Extract<SessionOutboundMessage, { type: "fs.entry.create.response" }>["payload"]>;
  renameFileEntry(input: {
    cwd: string;
    path: string;
    name: string;
  }): Promise<Extract<SessionOutboundMessage, { type: "fs.entry.rename.response" }>["payload"]>;
  duplicateFileEntry(input: {
    cwd: string;
    path: string;
  }): Promise<Extract<SessionOutboundMessage, { type: "fs.entry.duplicate.response" }>["payload"]>;
  deleteFileEntry(input: {
    cwd: string;
    path: string;
  }): Promise<Extract<SessionOutboundMessage, { type: "fs.entry.delete.response" }>["payload"]>;
  uploadFile(input: FileUploadInput): Promise<FileUploadResult>;
  requestDownloadToken(
    cwd: string,
    path: string,
    requestId?: string,
  ): Promise<FileDownloadTokenPayload>;
}

export interface TerminalClient {
  subscribeTerminals(input: { cwd: string; workspaceId?: string }): void;
  unsubscribeTerminals(input: { cwd: string; workspaceId?: string }): void;
  listTerminals(
    cwd?: string,
    requestId?: string,
    options?: { workspaceId?: string },
  ): Promise<ListTerminalsPayload>;
  createTerminal(
    cwd: string,
    name?: string,
    requestId?: string,
    options?: {
      agentId?: string;
      command?: string;
      args?: string[];
      workspaceId?: string;
      size?: { rows: number; cols: number };
      defaultColors?: CreateTerminalRequest["defaultColors"];
    },
  ): Promise<CreateTerminalPayload>;
  renameTerminal(input: RenameTerminalInput): Promise<RenameTerminalResult>;
  detectTerminalShells(input?: DetectTerminalShellsInput): Promise<DetectTerminalShellsResult>;
  subscribeTerminal(
    terminalId: string,
    optionsOrRequestId?:
      | { restore?: SubscribeTerminalRequest["restore"]; requestId?: string }
      | string,
  ): Promise<SubscribeTerminalPayload>;
  unsubscribeTerminal(terminalId: string): void;
  sendTerminalInput(terminalId: string, message: TerminalInput["message"]): void;
  killTerminal(terminalId: string, requestId?: string): Promise<KillTerminalPayload>;
  closeItems(
    input: { agentIds?: string[]; terminalIds?: string[] },
    requestId?: string,
  ): Promise<CloseItemsPayload>;
  captureTerminal(
    terminalId: string,
    options?: { start?: number; end?: number; stripAnsi?: boolean },
    requestId?: string,
  ): Promise<CaptureTerminalPayload>;
  onTerminalStreamEvent(handler: (event: TerminalStreamEvent) => void): () => void;
  waitForTerminalStreamEvent(
    predicate: (event: TerminalStreamEvent) => boolean,
    timeout?: number,
  ): Promise<TerminalStreamEvent>;
}

export interface HostClient {
  on<TType extends SessionOutboundMessage["type"]>(
    type: TType,
    handler: (message: Extract<SessionOutboundMessage, { type: TType }>) => void,
  ): () => void;
  onHostRouteFrame(
    handler: (message: Extract<SessionOutboundMessage, { type: "hosts.route.frame" }>) => void,
  ): () => void;
  onHostRouteClosed(
    handler: (message: Extract<SessionOutboundMessage, { type: "hosts.route.closed" }>) => void,
  ): () => void;
  subscribeHostFrames(handler: (frame: HostRouteFrame) => void): () => void;
  subscribeConnectionStatus(listener: (status: ConnectionState) => void): () => void;
  listHosts(requestId?: string): Promise<HostDirectory>;
  observeHosts(requestId?: string): Promise<{ directory: HostDirectory; subscriptionId?: string }>;
  releaseHosts(): Promise<void>;
  addHost(input: HostAdd, requestId?: string): Promise<HostSummary>;
  updateHost(registrationId: string, patch: HostUpdate, requestId?: string): Promise<HostSummary>;
  removeHost(registrationId: string, requestId?: string): Promise<void>;
  openHostRoute(serverId: string, scopeId: string): Promise<string>;
  openHostLink(
    channelId: string,
    options?: { flowControl: true },
  ): Promise<string | { routeId: string; flowControl: boolean }>;
  acknowledgeHostLink(routeId: string, sequence: number): Promise<void>;
  sendHostFrame(routeId: string, data: string | Uint8Array): Promise<void>;
  cancelHostRoute(scopeId: string): void;
  closeHostRoute(routeId: string): void;
  createNetworkTunnelTicket(requestId?: string): Promise<{ ticket: string; expiresAtMs: number }>;
  listTunnelProviders(requestId?: string): Promise<{ providers: TunnelProviderInfo[] }>;
  listTunnelExposures(options?: {
    observe?: boolean;
    requestId?: string;
  }): Promise<{ exposures: TunnelExposure[]; subscriptionId?: string }>;
  openTunnelExposure(
    input: {
      providerId: string;
      host: string;
      port: number;
      id?: string;
      label?: string;
      slug?: string;
    },
    requestId?: string,
  ): Promise<TunnelExposure>;
  closeTunnelExposure(
    exposureId: string,
    requestId?: string,
  ): Promise<{ exposureId: string; closed: boolean }>;
}

export interface SchedulesClient {
  scheduleCreate(options: CreateScheduleOptions): Promise<ScheduleCreatePayload>;
  scheduleList(requestId?: string): Promise<ScheduleListPayload>;
  scheduleInspect(options: InspectScheduleOptions): Promise<ScheduleInspectPayload>;
  scheduleLogs(options: InspectScheduleOptions): Promise<ScheduleLogsPayload>;
  schedulePause(options: InspectScheduleOptions): Promise<SchedulePausePayload>;
  scheduleResume(options: InspectScheduleOptions): Promise<ScheduleResumePayload>;
  scheduleDelete(options: InspectScheduleOptions): Promise<ScheduleDeletePayload>;
  scheduleRunOnce(options: InspectScheduleOptions): Promise<ScheduleRunOncePayload>;
  scheduleUpdate(options: UpdateScheduleOptions): Promise<ScheduleUpdatePayload>;
}

export interface McpClient {
  getLastServerInfoMessage(): ServerInfoStatusPayload | null;
  getMcpServerStatus(options?: {
    observe?: boolean;
    requestId?: string;
  }): Promise<{ status: McpServerStatus; subscriptionId?: string }>;
  observeMcpServerStatus(): {
    subscribe(observer: {
      snapshot(snapshot: { status: McpServerStatus }): void;
      update(message: { type: string; payload: unknown }): void;
      error?(error: unknown): void;
    }): () => void;
    release(): Promise<void>;
  };
  configureMcpServer(
    patch: {
      enabled?: boolean;
      tunnelProviderId?: string | null;
      publicUrl?: string | null;
      auth?: McpServerConfigureAuthPatch;
    },
    requestId?: string,
  ): Promise<McpServerStatus>;
  getMcpServerAccess(options?: { observe?: boolean; requestId?: string }): Promise<{
    credentials: McpServerCredential[];
    approvals: McpServerApproval[];
    subscriptionId?: string;
  }>;
  observeMcpServerAccess(): {
    subscribe(observer: {
      snapshot(snapshot: {
        credentials: McpServerCredential[];
        approvals: McpServerApproval[];
      }): void;
      update(message: { type: string; payload: unknown }): void;
      error?(error: unknown): void;
    }): () => void;
    release(): Promise<void>;
  };
  createMcpServerToken(
    input: { label: string; permissions: string[]; expiresAt?: string },
    requestId?: string,
  ): Promise<{ credential: McpServerCredential; token: string }>;
  revokeMcpServerCredential(credentialId: string, requestId?: string): Promise<boolean>;
  decideMcpServerApproval(
    input:
      | { approvalId: string; decision: "approve"; permissions: string[] }
      | { approvalId: string; decision: "deny" },
    requestId?: string,
  ): Promise<void>;
  createMcpServerApprovalCode(
    permissions: string[],
    requestId?: string,
  ): Promise<{ code: string; expiresAt: string }>;
  getMcpHubConfig(): Promise<McpHubConfigPayload>;
  setMcpHubConfig(
    update: Omit<McpHubConfigSetRequest, "type" | "requestId">,
  ): Promise<McpHubConfigPayload>;
  listTunnelProviders(requestId?: string): Promise<{ providers: TunnelProviderInfo[] }>;
}

// Transport kernel and domain implementations shared by the narrow clients below.
class DaemonConnectionImpl
  implements
    AgentClient,
    WorkspaceGitClient,
    TerminalClient,
    HostClient,
    SchedulesClient,
    McpClient
{
  private readonly providerSnapshotUpdates = new ProviderSnapshotUpdates({
    fetch: (cwd) => this.requestProvidersSnapshot({ cwd }),
    emit: (message) => this.deliverSessionMessage(message),
    failed: (error) => this.logger.error({ err: error }, "Failed to resolve provider snapshot"),
  });
  private readonly subscriptions = new ConnectionSubscriptions({
    timelines: (agentIds) => (this.isConnected ? this.sendTimelineSubscription(agentIds) : null),
    failed: (error) =>
      this.logger.error({ err: error }, "Failed to update connection subscriptions"),
  });
  private transport: DaemonTransport | null = null;
  private transportCleanup: Array<() => void> = [];
  private rawMessageListeners: Set<(message: SessionOutboundMessage) => void> = new Set();
  private hostFrameListeners: Set<(frame: HostRouteFrame) => void> = new Set();
  private messageHandlers: Map<
    SessionOutboundMessage["type"],
    Set<(message: SessionOutboundMessage) => void>
  > = new Map();
  private eventListeners: Set<DaemonEventHandler> = new Set();
  private waiters: Set<Waiter<unknown>> = new Set();
  private checkoutStatusInFlight: Map<string, Promise<CheckoutStatusPayload>> = new Map();
  private connectionListeners: Set<(status: ConnectionState) => void> = new Set();
  private reconnectTimeout: ReturnType<typeof setTimeout> | null = null;
  private connectTimeout: ReturnType<typeof setTimeout> | null = null;
  private pendingGenericTransportErrorTimeout: ReturnType<typeof setTimeout> | null = null;
  private reconnectAttempt = 0;
  private shouldReconnect = true;
  private helloRejectionValue: DaemonHelloRejection | null = null;
  private activeDeviceKeypair: DeviceKeypair | null = null;
  private sentDeviceAuthHello = false;
  private connectPromise: Promise<void> | null = null;
  private connectResolve: (() => void) | null = null;
  private connectReject: ((error: Error) => void) | null = null;
  private lastErrorValue: string | null = null;
  private lastFailureValue: DaemonConnectionFailureInfo | null = null;
  private connectionState: ConnectionState = { status: "idle" };
  private checkoutDiffSubscriptions = new Map<
    string,
    {
      cwd: string;
      compare: CheckoutDiffCompare;
    }
  >();
  private terminalDirectorySubscriptions = new Map<string, { cwd: string; workspaceId?: string }>();
  private fileSubscriptions = new Map<
    string,
    { cwd: string; path: string; onUpdate: (version: FileVersion) => void }
  >();
  private readonly terminalStreams = new TerminalStreamRouter();
  private readonly diffFrames = new DiffFrameAssembler();
  private pendingBinaryFileReads = new Map<string, PendingBinaryFileRead>();
  private activeBinaryFileTransfers = new Map<string, BinaryFileTransferState>();
  private completedBinaryFileReads = new Map<string, FileReadResult>();
  private logger: Logger;
  private pendingSendQueue: PendingSend[] = [];
  private readonly logConnectionPath: "direct" | "relay";
  private readonly logServerId: string | null;
  private readonly logConnectionIdHash: string;
  private readonly logGeneration: number | null;
  private lastServerInfoMessage: ServerInfoStatusPayload | null = null;
  private runtimeMetricsInterval: ReturnType<typeof setInterval> | null = null;
  private runtimeMetrics: DaemonConnectionRuntimeMetrics | null = null;
  private pingProbe: PingProbe | null = null;
  private livenessHeartbeatTimer: ReturnType<typeof setTimeout> | null = null;
  private lastLivenessRttMs: number | null = null;
  private lastInboundAtMs: number | null = null;
  private resumeProbeTimer: ReturnType<typeof setTimeout> | null = null;

  constructor(private config: DaemonConnectionConfig) {
    this.logger = config.logger ?? consoleLogger;
    this.logConnectionPath = isRelayClientWebSocketUrl(this.config.url) ? "relay" : "direct";
    let parsedUrlForLog: URL | null = null;
    try {
      parsedUrlForLog = new URL(this.config.url);
    } catch {
      parsedUrlForLog = null;
    }
    const parsedServerIdForLog = normalizeConnectionId(
      parsedUrlForLog?.searchParams.get("serverId"),
    );
    this.logServerId = parsedServerIdForLog ?? parsedUrlForLog?.host ?? null;
    const resolvedConnectionId = normalizeConnectionId(this.config.connectionId);
    if (!resolvedConnectionId) {
      throw new Error("Daemon connection requires a non-empty connectionId");
    }
    this.config.connectionId = resolvedConnectionId;
    this.logConnectionIdHash = hashForLog(resolvedConnectionId);
    this.logGeneration =
      typeof this.config.runtimeGeneration === "number" &&
      Number.isFinite(this.config.runtimeGeneration)
        ? this.config.runtimeGeneration
        : null;
    const runtimeMetricsIntervalMs =
      typeof config.runtimeMetricsIntervalMs === "number" && config.runtimeMetricsIntervalMs > 0
        ? config.runtimeMetricsIntervalMs
        : 0;
    if (runtimeMetricsIntervalMs > 0) {
      const runtimeMetricsWindowMs =
        typeof config.runtimeMetricsWindowMs === "number" && config.runtimeMetricsWindowMs > 0
          ? Math.max(config.runtimeMetricsWindowMs, runtimeMetricsIntervalMs)
          : undefined;
      this.runtimeMetrics = new DaemonConnectionRuntimeMetrics(
        this.logger,
        {
          connectionPath: this.logConnectionPath,
          serverId: this.logServerId,
          getConnectionStatus: () => this.connectionState.status,
        },
        runtimeMetricsWindowMs ? { windowMs: runtimeMetricsWindowMs } : undefined,
      );
      this.runtimeMetricsInterval = setInterval(() => {
        this.runtimeMetrics?.flush();
      }, runtimeMetricsIntervalMs);
    }
  }

  // ============================================================================
  // Connection
  // ============================================================================

  async connect(): Promise<void> {
    if (this.connectionState.status === "disposed") {
      throw new Error("Daemon connection is disposed");
    }
    if (this.connectionState.status === "connected") {
      return;
    }
    if (this.connectPromise) {
      return this.connectPromise;
    }

    this.shouldReconnect = true;
    this.connectPromise = new Promise((resolve, reject) => {
      this.connectResolve = resolve;
      this.connectReject = reject;
      this.attemptConnect();
    });

    return this.connectPromise;
  }

  private transportKind(): string | undefined {
    if (this.config.transportKind) return this.config.transportKind;
    if (this.config.e2ee?.enabled) return "relay";
    if (this.config.url.startsWith("ws+unix:")) return "directSocket";
    if (this.config.url.includes("role=client")) return "relay";
    return undefined;
  }

  private recordFailure(
    reason: string | null,
    details?: Partial<DaemonConnectionFailureInfo>,
  ): void {
    const message =
      reason && reason.trim().length > 0 ? reason.trim() : details?.message?.trim() || null;
    if (message) {
      this.lastErrorValue = message;
    }
    const transport = details?.transport ?? this.transportKind();
    const { message: detailsMessage, ...rest } = details ?? {};
    this.lastFailureValue = {
      ...rest,
      message: message ?? detailsMessage ?? null,
      ...(transport ? { transport } : {}),
    };
  }

  private attemptConnect(): void {
    if (this.connectionState.status === "disposed") {
      this.rejectConnect(new Error("Daemon connection is disposed"));
      return;
    }
    if (!this.shouldReconnect) {
      this.rejectConnect(new Error("Daemon connection is closed"));
      return;
    }

    if (this.connectionState.status === "connecting") {
      return;
    }

    const headers: Record<string, string> = {};
    this.helloRejectionValue = null;

    try {
      // Reconnect can overlap with browser close/error delivery ordering.
      // Always dispose previous transport before constructing the next one.
      this.disposeTransport();
      const baseTransportFactory =
        this.config.transportFactory ??
        createWebSocketTransportFactory(this.config.webSocketFactory ?? defaultWebSocketFactory);
      const shouldUseRelayE2ee =
        this.config.e2ee?.enabled === true && isRelayClientWebSocketUrl(this.config.url);

      let transportFactory = baseTransportFactory;
      if (shouldUseRelayE2ee) {
        const daemonPublicKeyB64 = this.config.e2ee?.daemonPublicKeyB64;
        if (!daemonPublicKeyB64) {
          throw new Error("daemonPublicKeyB64 is required for relay E2EE");
        }
        transportFactory = createRelayE2eeTransportFactory({
          baseFactory: baseTransportFactory,
          daemonPublicKeyB64,
          logger: this.logger,
        });
      }
      const transportUrl = this.resolveTransportUrlForAttempt();
      const transport = transportFactory({ url: transportUrl, headers });
      this.transport = transport;
      this.lastServerInfoMessage = null;

      this.updateConnectionState(
        {
          status: "connecting",
          attempt: this.reconnectAttempt,
        },
        { event: "CONNECT_REQUEST" },
      );
      this.resetConnectTimeout();
      const timeoutMs = Math.max(1, this.config.connectTimeoutMs ?? DEFAULT_CONNECT_TIMEOUT_MS);
      this.connectTimeout = setTimeout(() => {
        if (this.connectionState.status !== "connecting") {
          return;
        }
        this.recordFailure("Connection timed out", {
          phase: "connect",
          closeReason: "Connection timed out",
        });
        this.disposeTransport(1001, "Connection timed out");
        this.scheduleReconnect({
          reason: "Connection timed out",
          event: "CONNECT_TIMEOUT",
          reasonCode: "connect_timeout",
        });
      }, timeoutMs);

      this.transportCleanup = [
        transport.onOpen(() => {
          if (this.transport !== transport) {
            return;
          }
          if (this.pendingGenericTransportErrorTimeout) {
            clearTimeout(this.pendingGenericTransportErrorTimeout);
            this.pendingGenericTransportErrorTimeout = null;
          }
          this.sendHelloMessage();
        }),
        transport.onClose((event) => {
          if (this.transport !== transport) {
            return;
          }
          this.resetConnectTimeout();
          if (this.pendingGenericTransportErrorTimeout) {
            clearTimeout(this.pendingGenericTransportErrorTimeout);
            this.pendingGenericTransportErrorTimeout = null;
          }
          const closeInfo = extractTransportCloseInfo(event);
          const reason = this.helloRejectionValue
            ? describeHelloRejection(this.helloRejectionValue)
            : describeTransportClose(event);
          if (reason) {
            const inherited = this.lastFailureValue;
            const helloRejection = this.helloRejectionValue ?? inherited?.helloRejection ?? null;
            const closeReason = closeInfo.reason ?? reason;
            const phase = helloRejection ? ("hello" as const) : inherited?.phase;
            let closeCode: number | undefined;
            if (closeInfo.code !== null) {
              closeCode = closeInfo.code;
            } else if (inherited?.closeCode !== undefined) {
              closeCode = inherited.closeCode;
            }
            this.recordFailure(reason, {
              ...(phase ? { phase } : {}),
              ...(helloRejection ? { helloRejection } : {}),
              ...(closeCode !== undefined ? { closeCode } : {}),
              ...(closeReason ? { closeReason } : {}),
            });
          }
          this.cleanupTransport();
          this.transport = null;
          this.scheduleReconnect({
            reason,
            event: "TRANSPORT_CLOSE",
            reasonCode: "transport_closed",
            ...(closeInfo.code !== null ? { closeCode: closeInfo.code } : {}),
            ...(closeInfo.reason ? { closeReason: closeInfo.reason } : {}),
          });
        }),
        transport.onError((event) => {
          if (this.transport !== transport) {
            return;
          }
          this.resetConnectTimeout();
          const errorInfo = extractTransportErrorInfo(event);
          const reason = describeTransportError(event);
          const isGeneric = reason === "Transport error";
          const failureDetails = {
            phase: /e2ee|encrypted|handshake/i.test(reason)
              ? ("e2ee" as const)
              : ("connect" as const),
            ...(errorInfo.code !== null ? { closeCode: errorInfo.code } : {}),
            ...(errorInfo.reason ? { closeReason: errorInfo.reason } : {}),
          };
          // Browser WebSocket.onerror often provides no useful details and is followed
          // by a close event (often with code 1006). Prefer surfacing the close details
          // instead of immediately disconnecting with a generic "Transport error".
          if (isGeneric) {
            this.lastErrorValue ??= reason;
            if (!this.pendingGenericTransportErrorTimeout) {
              this.pendingGenericTransportErrorTimeout = setTimeout(() => {
                this.pendingGenericTransportErrorTimeout = null;
                if (
                  this.transport === transport &&
                  (this.connectionState.status === "connected" ||
                    this.connectionState.status === "connecting")
                ) {
                  this.recordFailure(reason, failureDetails);
                  this.disposeTransport(1001, reason);
                  this.scheduleReconnect({
                    reason,
                    event: "TRANSPORT_ERROR",
                    reasonCode: "transport_error",
                    ...(errorInfo.code !== null ? { closeCode: errorInfo.code } : {}),
                    ...(errorInfo.reason ? { closeReason: errorInfo.reason } : {}),
                  });
                }
              }, 250);
            }
            return;
          }

          if (this.pendingGenericTransportErrorTimeout) {
            clearTimeout(this.pendingGenericTransportErrorTimeout);
            this.pendingGenericTransportErrorTimeout = null;
          }
          this.recordFailure(reason, failureDetails);
          this.disposeTransport(1001, reason);
          this.scheduleReconnect({
            reason,
            event: "TRANSPORT_ERROR",
            reasonCode: "transport_error",
            ...(errorInfo.code !== null ? { closeCode: errorInfo.code } : {}),
            ...(errorInfo.reason ? { closeReason: errorInfo.reason } : {}),
          });
        }),
        transport.onMessage((data) => {
          if (this.transport !== transport) {
            return;
          }
          this.handleTransportMessage(data);
        }),
      ];
    } catch (error) {
      this.resetConnectTimeout();
      const message = error instanceof Error ? error.message : "Failed to connect";
      this.recordFailure(message, { phase: "connect" });
      this.scheduleReconnect({
        reason: message,
        event: "CONNECT_FAILED",
        reasonCode: "connect_failed",
      });
      this.rejectConnect(error instanceof Error ? error : new Error(message));
    }
  }

  private resolveConnect(): void {
    if (this.connectResolve) {
      this.connectResolve();
    }
    this.connectPromise = null;
    this.connectResolve = null;
    this.connectReject = null;
  }

  private rejectConnect(error: Error): void {
    if (this.connectReject) {
      this.connectReject(error);
    }
    this.connectPromise = null;
    this.connectResolve = null;
    this.connectReject = null;
  }

  async close(): Promise<void> {
    if (this.connectionState.status === "disposed") {
      return;
    }
    this.shouldReconnect = false;
    this.subscriptions.close();
    this.rejectConnect(new Error("Daemon connection closed"));
    if (this.reconnectTimeout) {
      clearTimeout(this.reconnectTimeout);
      this.reconnectTimeout = null;
    }
    this.resetConnectTimeout();
    this.disposeTransport(1000, "Connection closed");
    this.providerSnapshotUpdates.clear();
    this.clearWaiters(new Error("Daemon connection closed"));
    this.rejectPendingSendQueue(new Error("Daemon connection closed"));
    this.rejectPingProbe(new Error("Daemon connection closed"));
    this.terminalStreams.clearSlots();
    this.fileSubscriptions.clear();
    this.lastServerInfoMessage = null;
    if (this.runtimeMetricsInterval) {
      clearInterval(this.runtimeMetricsInterval);
      this.runtimeMetricsInterval = null;
      this.runtimeMetrics?.flush({ final: true });
      this.runtimeMetrics = null;
    }
    this.updateConnectionState(
      { status: "disposed" },
      { event: "DISPOSE", reason: "Connection closed", reasonCode: "disposed" },
    );
  }

  ensureConnected(options?: { verifyLiveness?: boolean }): void {
    if (this.connectionState.status === "disposed") {
      return;
    }
    if (!this.shouldReconnect) {
      this.shouldReconnect = true;
    }
    if (this.connectionState.status === "connected") {
      if (options?.verifyLiveness) this.verifyAfterResume();
      return;
    }
    if (this.connectionState.status === "connecting") return;
    if (this.reconnectTimeout) {
      clearTimeout(this.reconnectTimeout);
      this.reconnectTimeout = null;
    }
    if (this.connectPromise) {
      this.attemptConnect();
      return;
    }
    // This fire-and-forget path reports failures through the connection state.
    void this.connect().catch(() => undefined);
  }

  getConnectionState(): ConnectionState {
    return this.connectionState;
  }

  subscribeConnectionStatus(listener: (status: ConnectionState) => void): () => void {
    this.connectionListeners.add(listener);
    listener(this.connectionState);
    return () => {
      this.connectionListeners.delete(listener);
    };
  }

  get isConnected(): boolean {
    return this.connectionState.status === "connected";
  }

  get isConnecting(): boolean {
    return this.connectionState.status === "connecting";
  }

  get lastError(): string | null {
    return this.lastErrorValue;
  }

  get lastFailure(): DaemonConnectionFailureInfo | null {
    return this.lastFailureValue;
  }

  get helloRejection(): DaemonHelloRejection | null {
    return this.helloRejectionValue;
  }

  getLastLivenessRttMs(): number | null {
    return this.lastLivenessRttMs;
  }

  // ============================================================================
  // Message Subscription
  // ============================================================================

  subscribe(handler: DaemonEventHandler): () => void {
    this.eventListeners.add(handler);
    this.updateEventSubscriptions();
    return () => {
      this.eventListeners.delete(handler);
      this.updateEventSubscriptions();
    };
  }

  subscribeRawMessages(handler: (message: SessionOutboundMessage) => void): () => void {
    this.rawMessageListeners.add(handler);
    return () => {
      this.rawMessageListeners.delete(handler);
    };
  }

  subscribeHostFrames(handler: (frame: HostRouteFrame) => void): () => void {
    this.hostFrameListeners.add(handler);
    return () => {
      this.hostFrameListeners.delete(handler);
    };
  }

  onHostRouteFrame(
    handler: (message: Extract<SessionOutboundMessage, { type: "hosts.route.frame" }>) => void,
  ): () => void {
    return this.on("hosts.route.frame", handler);
  }

  onHostRouteClosed(
    handler: (message: Extract<SessionOutboundMessage, { type: "hosts.route.closed" }>) => void,
  ): () => void {
    return this.on("hosts.route.closed", handler);
  }

  async listHosts(requestId?: string): Promise<HostDirectory> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "hosts.list.request" },
      responseType: "hosts.list.response",
    });
    return payload.directory;
  }

  async observeHosts(requestId?: string): Promise<{
    directory: HostDirectory;
    subscriptionId?: string;
  }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "hosts.list.request", observe: true },
      responseType: "hosts.list.response",
    });
    return {
      directory: payload.directory,
      ...(payload.subscriptionId ? { subscriptionId: payload.subscriptionId } : {}),
    };
  }

  async releaseHosts(): Promise<void> {
    await this.sendCorrelatedSessionRequest({
      message: { type: "hosts.list.request", observe: false },
      responseType: "hosts.list.response",
    });
  }

  async addHost(input: HostAdd, requestId?: string): Promise<HostSummary> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "hosts.add.request", input },
      responseType: "hosts.add.response",
    });
    return payload.host;
  }

  async updateHost(
    registrationId: string,
    patch: HostUpdate,
    requestId?: string,
  ): Promise<HostSummary> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "hosts.update.request", registrationId, patch },
      responseType: "hosts.update.response",
    });
    return payload.host;
  }

  async removeHost(registrationId: string, requestId?: string): Promise<void> {
    await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "hosts.remove.request", registrationId },
      responseType: "hosts.remove.response",
    });
  }

  async getMcpServerStatus(options?: {
    observe?: boolean;
    requestId?: string;
  }): Promise<{ status: McpServerStatus; subscriptionId?: string }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "mcp_server.get_status.request",
        ...(options?.observe !== undefined ? { observe: options.observe } : {}),
      },
      responseType: "mcp_server.get_status.response",
    });
    return {
      status: payload.status,
      ...(payload.subscriptionId ? { subscriptionId: payload.subscriptionId } : {}),
    };
  }

  observeMcpServerStatus(): {
    subscribe(observer: {
      snapshot(snapshot: { status: McpServerStatus }): void;
      update(message: { type: string; payload: unknown }): void;
      error?(error: unknown): void;
    }): () => void;
    release(): Promise<void>;
  } {
    let off: (() => void) | null = null;
    const active = { value: true };
    return {
      subscribe: (observer) => {
        off?.();
        let subscribed = true;
        const unsubscribe = this.on("mcp_server.status.changed", (message) => {
          if (subscribed) observer.update(message);
        });
        off = () => {
          subscribed = false;
          unsubscribe();
        };
        void (async () => {
          try {
            const payload = await this.getMcpServerStatus({ observe: true });
            if (subscribed && active.value) observer.snapshot({ status: payload.status });
          } catch (error) {
            if (subscribed && active.value) observer.error?.(error);
          }
        })();
        return () => {
          if (off) {
            off();
            off = null;
          }
        };
      },
      release: async () => {
        active.value = false;
        off?.();
        off = null;
        await this.getMcpServerStatus({ observe: false }).catch(() => undefined);
      },
    };
  }

  async configureMcpServer(
    patch: {
      enabled?: boolean;
      tunnelProviderId?: string | null;
      publicUrl?: string | null;
      auth?: McpServerConfigureAuthPatch;
    },
    requestId?: string,
  ): Promise<McpServerStatus> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "mcp_server.configure.request",
        ...(patch.enabled !== undefined ? { enabled: patch.enabled } : {}),
        ...(patch.tunnelProviderId !== undefined
          ? { tunnelProviderId: patch.tunnelProviderId }
          : {}),
        ...(patch.publicUrl !== undefined ? { publicUrl: patch.publicUrl } : {}),
        ...(patch.auth !== undefined ? { auth: patch.auth } : {}),
      },
      responseType: "mcp_server.configure.response",
    });
    return payload.status;
  }

  async getMcpServerAccess(options?: { observe?: boolean; requestId?: string }): Promise<{
    credentials: McpServerCredential[];
    approvals: McpServerApproval[];
    subscriptionId?: string;
  }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "mcp_server.access.list.request",
        ...(options?.observe !== undefined ? { observe: options.observe } : {}),
      },
      responseType: "mcp_server.access.list.response",
    });
    return {
      credentials: payload.credentials,
      approvals: payload.approvals,
      ...(payload.subscriptionId ? { subscriptionId: payload.subscriptionId } : {}),
    };
  }

  observeMcpServerAccess(): {
    subscribe(observer: {
      snapshot(snapshot: {
        credentials: McpServerCredential[];
        approvals: McpServerApproval[];
      }): void;
      update(message: { type: string; payload: unknown }): void;
      error?(error: unknown): void;
    }): () => void;
    release(): Promise<void>;
  } {
    let off: (() => void) | null = null;
    const active = { value: true };
    return {
      subscribe: (observer) => {
        off?.();
        let subscribed = true;
        const unsubscribe = this.on("mcp_server.access.changed", (message) => {
          if (subscribed) observer.update(message);
        });
        off = () => {
          subscribed = false;
          unsubscribe();
        };
        void (async () => {
          try {
            const payload = await this.getMcpServerAccess({ observe: true });
            if (subscribed && active.value) {
              observer.snapshot({
                credentials: payload.credentials,
                approvals: payload.approvals,
              });
            }
          } catch (error) {
            if (subscribed && active.value) observer.error?.(error);
          }
        })();
        return () => {
          if (off) {
            off();
            off = null;
          }
        };
      },
      release: async () => {
        active.value = false;
        off?.();
        off = null;
        await this.getMcpServerAccess({ observe: false }).catch(() => undefined);
      },
    };
  }

  async createMcpServerToken(
    input: { label: string; permissions: string[]; expiresAt?: string },
    requestId?: string,
  ): Promise<{ credential: McpServerCredential; token: string }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "mcp_server.tokens.create.request",
        label: input.label,
        permissions: input.permissions,
        ...(input.expiresAt !== undefined ? { expiresAt: input.expiresAt } : {}),
      },
      responseType: "mcp_server.tokens.create.response",
    });
    return { credential: payload.credential, token: payload.token };
  }

  async revokeMcpServerCredential(credentialId: string, requestId?: string): Promise<boolean> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "mcp_server.credentials.revoke.request", credentialId },
      responseType: "mcp_server.credentials.revoke.response",
    });
    return payload.revoked;
  }

  async decideMcpServerApproval(
    input:
      | { approvalId: string; decision: "approve"; permissions: string[] }
      | { approvalId: string; decision: "deny" },
    requestId?: string,
  ): Promise<void> {
    await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "mcp_server.approvals.decide.request",
        approvalId: input.approvalId,
        decision: input.decision,
        ...(input.decision === "approve" ? { permissions: input.permissions } : {}),
      },
      responseType: "mcp_server.approvals.decide.response",
    });
  }

  async createMcpServerApprovalCode(
    permissions: string[],
    requestId?: string,
  ): Promise<{ code: string; expiresAt: string }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "mcp_server.approval_codes.create.request", permissions },
      responseType: "mcp_server.approval_codes.create.response",
    });
    return { code: payload.code, expiresAt: payload.expiresAt };
  }

  async createNetworkTunnelTicket(
    requestId?: string,
  ): Promise<{ ticket: string; expiresAtMs: number }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "network.tunnel.create_ticket.request" },
      responseType: "network.tunnel.create_ticket.response",
    });
    return { ticket: payload.ticket, expiresAtMs: payload.expiresAtMs };
  }

  async listTunnelProviders(requestId?: string): Promise<{ providers: TunnelProviderInfo[] }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "tunnel.providers.list.request" },
      responseType: "tunnel.providers.list.response",
    });
    return { providers: payload.providers };
  }

  async listTunnelExposures(options?: {
    observe?: boolean;
    requestId?: string;
  }): Promise<{ exposures: TunnelExposure[]; subscriptionId?: string }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "tunnel.exposures.list.request",
        ...(options?.observe !== undefined ? { observe: options.observe } : {}),
      },
      responseType: "tunnel.exposures.list.response",
    });
    return {
      exposures: payload.exposures,
      ...(payload.subscriptionId ? { subscriptionId: payload.subscriptionId } : {}),
    };
  }

  async openTunnelExposure(
    input: {
      providerId: string;
      host: string;
      port: number;
      id?: string;
      label?: string;
      slug?: string;
    },
    requestId?: string,
  ): Promise<TunnelExposure> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "tunnel.exposure.open.request",
        providerId: input.providerId,
        host: input.host,
        port: input.port,
        ...(input.id !== undefined ? { id: input.id } : {}),
        ...(input.label !== undefined ? { label: input.label } : {}),
        ...(input.slug !== undefined ? { slug: input.slug } : {}),
      },
      responseType: "tunnel.exposure.open.response",
    });
    return payload.exposure;
  }

  async closeTunnelExposure(
    exposureId: string,
    requestId?: string,
  ): Promise<{ exposureId: string; closed: boolean }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "tunnel.exposure.close.request", exposureId },
      responseType: "tunnel.exposure.close.response",
    });
    return { exposureId: payload.exposureId, closed: payload.closed };
  }

  async openHostRoute(serverId: string, scopeId: string): Promise<string> {
    try {
      const payload = await this.sendCorrelatedSessionRequest({
        message: { type: "hosts.route.open.request", serverId, scopeId },
        responseType: "hosts.route.open.response",
      });
      return payload.routeId;
    } catch (error) {
      throw Object.assign(error instanceof Error ? error : new Error("Host route failed"), {
        serverId,
      });
    }
  }

  async openHostLink(
    channelId: string,
    options?: { flowControl: true },
  ): Promise<string | { routeId: string; flowControl: boolean }> {
    const response = await this.sendCorrelatedSessionRequest({
      message: {
        type: "hosts.link.open.request",
        channelId,
        ...(options?.flowControl ? { flowControl: true } : {}),
      },
      responseType: "hosts.link.open.response",
    });
    return options?.flowControl
      ? { routeId: response.routeId, flowControl: response.flowControl === true }
      : response.routeId;
  }

  acknowledgeHostLink(routeId: string, sequence: number): Promise<void> {
    this.sendSessionMessage(
      SessionInboundMessageSchema.parse({
        type: "hosts.link.ack.request",
        routeId,
        sequence,
      }),
    );
    return Promise.resolve();
  }

  sendHostFrame(routeId: string, data: string | Uint8Array): Promise<void> {
    if (typeof data === "string") {
      this.sendSessionMessage(
        SessionInboundMessageSchema.parse({
          type: "hosts.route.frame.request",
          routeId,
          data,
          binary: false,
        }),
      );
      return Promise.resolve();
    }
    if (!this.isConnected || !this.transport) {
      return Promise.reject(new Error("Transport not connected"));
    }
    this.sendTransportFrame(encodeHostRouteFrame(routeId, data));
    return Promise.resolve();
  }

  cancelHostRoute(scopeId: string): void {
    if (!this.isConnected || !this.transport) return;
    this.sendSessionMessage(
      SessionInboundMessageSchema.parse({
        type: "hosts.route.close.request",
        scopeId,
      }),
    );
  }

  closeHostRoute(routeId: string): void {
    if (!this.isConnected || !this.transport) return;
    this.sendSessionMessage(
      SessionInboundMessageSchema.parse({
        type: "hosts.route.close.request",
        routeId,
      }),
    );
  }

  on<TType extends SessionOutboundMessage["type"]>(
    type: TType,
    handler: (message: Extract<SessionOutboundMessage, { type: TType }>) => void,
  ): () => void;
  on(handler: DaemonEventHandler): () => void;
  on(
    arg1: SessionOutboundMessage["type"] | DaemonEventHandler,
    arg2?: (message: SessionOutboundMessage) => void,
  ): () => void {
    if (typeof arg1 === "function") {
      return this.subscribe(arg1);
    }

    const type = arg1;
    const handler = arg2!;

    if (!this.messageHandlers.has(type)) {
      this.messageHandlers.set(type, new Set());
    }
    this.messageHandlers.get(type)!.add(handler);
    this.updateEventSubscriptions();

    return () => {
      const handlers = this.messageHandlers.get(type);
      if (!handlers) {
        return;
      }
      handlers.delete(handler);
      if (handlers.size === 0) {
        this.messageHandlers.delete(type);
      }
      this.updateEventSubscriptions();
    };
  }

  onAgentAttentionRequired(
    handler: (notification: AgentAttentionRequiredNotification) => void,
  ): () => void {
    return this.on("agent_attention_required", (message) => {
      handler(message.payload);
    });
  }

  // ============================================================================
  // Core Send Helpers
  // ============================================================================

  private beginTraceSection(name: string, args?: Record<string, string>): boolean {
    const trace = this.config.trace;
    if (!trace?.isEnabled()) {
      return false;
    }
    trace.beginSection(name, args);
    return true;
  }

  private endTraceSection(isOpen: boolean): void {
    if (isOpen) {
      this.config.trace?.endSection();
    }
  }

  private traceInstant(name: string, args?: Record<string, string>): void {
    const isOpen = this.beginTraceSection(name, args);
    this.endTraceSection(isOpen);
  }

  private sendJsonMessage(envelopeType: string, messageType: string, message: unknown): void {
    this.traceInstant("byspace.ws.message.outbound", {
      envelopeType,
      messageType,
    });
    this.sendTransportFrame(JSON.stringify(message));
  }

  private sendTransportFrame(frame: string | Uint8Array | ArrayBuffer): void {
    if (!this.transport) {
      throw new Error("Transport not connected");
    }
    const isOpen = this.beginTraceSection("byspace.ws.frame.outbound", {
      kind: typeof frame === "string" ? "text" : "binary",
      size: String(getTransportFrameSize(frame)),
    });
    try {
      this.transport.send(frame);
    } finally {
      this.endTraceSection(isOpen);
    }
  }

  /**
   * Send a session message. For fire-and-forget messages (heartbeats, etc.),
   * failures are suppressed if `suppressSendErrors` is configured.
   * For RPC methods that wait for responses, use `sendSessionMessageOrThrow` instead.
   */
  private sendSessionMessage(message: SessionInboundMessage): void {
    if (!this.transport || this.connectionState.status !== "connected") {
      if (this.config.suppressSendErrors) {
        return;
      }
      throw new Error(`Transport not connected (status: ${this.connectionState.status})`);
    }
    const payload = validateGeneratedRequest(SessionInboundMessageSchema.parse(message));
    try {
      this.sendJsonMessage("session", payload.type, { type: "session", message: payload });
    } catch (error) {
      if (this.config.suppressSendErrors) {
        return;
      }
      throw error instanceof Error ? error : new Error(String(error));
    }
  }

  private sendBinaryFrame(frame: Uint8Array): void {
    if (!this.transport || this.connectionState.status !== "connected") {
      if (this.config.suppressSendErrors) {
        return;
      }
      throw new Error(`Transport not connected (status: ${this.connectionState.status})`);
    }
    try {
      this.traceInstant("byspace.ws.message.outbound", {
        envelopeType: "binary",
        messageType: "binary",
      });
      this.sendTransportFrame(frame);
    } catch (error) {
      if (this.config.suppressSendErrors) {
        return;
      }
      throw error instanceof Error ? error : new Error(String(error));
    }
  }

  /**
   * Send a session message for RPC methods that create waiters.
   * If the connection is still being established ("connecting"), the message
   * is queued and will be sent once connected (or rejected after timeout).
   * This prevents waiters from hanging forever when called during connection.
   */
  private sendSessionMessageOrThrow(message: SessionInboundMessage): Promise<void> {
    const status = this.connectionState.status;

    // If connected, send immediately
    if (this.transport && status === "connected") {
      const payload = validateGeneratedRequest(SessionInboundMessageSchema.parse(message));
      this.sendJsonMessage("session", payload.type, { type: "session", message: payload });
      return Promise.resolve();
    }

    // If connecting, queue the message to be sent once connected
    if (status === "connecting") {
      return new Promise((resolve, reject) => {
        const timeoutHandle = setTimeout(() => {
          // Remove from queue
          const idx = this.pendingSendQueue.findIndex((p) => p.resolve === resolve);
          if (idx !== -1) {
            this.pendingSendQueue.splice(idx, 1);
          }
          reject(new Error(`Timed out waiting for connection to send message`));
        }, DEFAULT_SEND_QUEUE_TIMEOUT_MS);

        this.pendingSendQueue.push({ message, resolve, reject, timeoutHandle });
      });
    }

    // Not connected and not connecting - fail immediately
    return Promise.reject(new Error(`Transport not connected (status: ${status})`));
  }

  /**
   * Flush pending send queue - called when connection is established.
   */
  private flushPendingSendQueue(): void {
    const queue = this.pendingSendQueue;
    this.pendingSendQueue = [];

    for (const pending of queue) {
      clearTimeout(pending.timeoutHandle);
      try {
        if (this.transport && this.connectionState.status === "connected") {
          const payload = validateGeneratedRequest(
            SessionInboundMessageSchema.parse(pending.message),
          );
          this.sendJsonMessage("session", payload.type, { type: "session", message: payload });
          pending.resolve();
        } else {
          pending.reject(new Error("Connection lost before message could be sent"));
        }
      } catch (error) {
        pending.reject(error instanceof Error ? error : new Error(String(error)));
      }
    }
  }

  /**
   * Reject all pending sends - called when connection fails or is closed.
   */
  private rejectPendingSendQueue(error: Error): void {
    const queue = this.pendingSendQueue;
    this.pendingSendQueue = [];

    for (const pending of queue) {
      clearTimeout(pending.timeoutHandle);
      pending.reject(error);
    }
  }

  private async sendRequest<T>(params: {
    requestId: string;
    message: SessionInboundMessage;
    timeout?: number;
    signal?: AbortSignal;
    select: (msg: SessionOutboundMessage) => T | null;
    options?: { skipQueue?: boolean };
  }): Promise<T> {
    params.signal?.throwIfAborted();
    const timeout = params.timeout ?? DEFAULT_SESSION_RPC_TIMEOUT_MS;
    const { promise, cancel } = this.waitForWithCancel<RpcWaitResult<T>>(
      (msg) => {
        if (msg.type === "rpc_error" && msg.payload.requestId === params.requestId) {
          return {
            kind: "error",
            error: new DaemonRpcError({
              requestId: msg.payload.requestId,
              error: msg.payload.error,
              requestType: msg.payload.requestType,
              code: msg.payload.code,
            }),
          };
        }
        // Older authorization responses use a correlated status rather than rpc_error.
        const denied = `Permission denied for ${params.message.type}`;
        if (
          msg.type === "status" &&
          msg.payload.status === "error" &&
          msg.payload.requestId === params.requestId &&
          msg.payload.error === denied
        ) {
          return {
            kind: "error",
            error: new DaemonRpcError({
              requestId: params.requestId,
              requestType: params.message.type,
              error: denied,
              code: "access_denied",
            }),
          };
        }
        const value = params.select(msg);
        if (value === null) {
          return null;
        }
        return { kind: "ok", value };
      },
      timeout,
      { ...params.options, requestId: params.requestId },
    );

    try {
      await this.sendSessionMessageOrThrow(params.message);
    } catch (error) {
      const err = error instanceof Error ? error : new Error(String(error));
      cancel(err);
      void promise.catch(() => undefined);
      throw err;
    }

    const signal = params.signal;
    const abort = () =>
      cancel(
        signal?.reason instanceof Error ? signal.reason : new DOMException("Aborted", "AbortError"),
      );
    if (signal?.aborted) abort();
    else signal?.addEventListener("abort", abort, { once: true });
    try {
      const result = await promise;
      if (result.kind === "error") throw result.error;
      return result.value;
    } finally {
      signal?.removeEventListener("abort", abort);
    }
  }

  private async sendCorrelatedRequest<
    TResponseType extends CorrelatedResponseType,
    TResult = CorrelatedResponsePayload<TResponseType>,
  >(params: {
    requestId: string;
    message: SessionInboundMessage;
    timeout?: number;
    signal?: AbortSignal;
    responseType: TResponseType;
    options?: { skipQueue?: boolean };
    selectPayload?: (payload: CorrelatedResponsePayload<TResponseType>) => TResult | null;
  }): Promise<TResult> {
    return this.sendRequest({
      requestId: params.requestId,
      message: params.message,
      timeout: params.timeout,
      signal: params.signal,
      options: params.options,
      select: (msg) => {
        const payload = readCorrelatedResponsePayload(msg, params.responseType);
        if (!payload || payload.requestId !== params.requestId) {
          return null;
        }
        if (!params.selectPayload) {
          return payload as TResult;
        }
        return params.selectPayload(payload);
      },
    });
  }

  private sendCorrelatedSessionRequest<
    TResponseType extends CorrelatedResponseType,
    TResult = CorrelatedResponsePayload<TResponseType>,
  >(params: {
    requestId?: string;
    message: { type: SessionInboundMessage["type"] } & Record<string, unknown>;
    responseType: TResponseType;
    timeout?: number;
    selectPayload?: (payload: CorrelatedResponsePayload<TResponseType>) => TResult | null;
  }): Promise<TResult> {
    const resolvedRequestId = this.createRequestId(params.requestId);
    const message = validateGeneratedRequest(
      SessionInboundMessageSchema.parse({
        ...params.message,
        requestId: resolvedRequestId,
      }),
    );
    return this.sendCorrelatedRequest({
      requestId: resolvedRequestId,
      message,
      responseType: params.responseType,
      timeout: params.timeout,
      options: { skipQueue: true },
      ...(params.selectPayload ? { selectPayload: params.selectPayload } : {}),
    });
  }

  private sendNamespacedCorrelatedSessionRequest<
    TResponseType extends CorrelatedResponseType,
    TResult = CorrelatedResponsePayload<TResponseType>,
  >(params: {
    requestId?: string;
    message: { type: Extract<SessionInboundMessage["type"], `${string}.request`> } & Record<
      string,
      unknown
    >;
    timeout?: number;
    selectPayload?: (payload: CorrelatedResponsePayload<TResponseType>) => TResult | null;
  }): Promise<TResult> {
    const responseType = params.message.type.replace(/\.request$/, ".response") as TResponseType;
    return this.sendCorrelatedSessionRequest({
      ...params,
      responseType,
    });
  }

  async clearAgentAttention(agentId: string | string[]): Promise<void> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.clear_attention.request",
      agentId,
      requestId,
    });
    await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.clear_attention.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    });
  }

  async clearWorkspaceAttention(workspaceId: string | string[]): Promise<void> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "workspace.clear_attention.request",
      workspaceId,
      requestId,
    });
    const response = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "workspace.clear_attention.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    });
    if (!response.success) {
      throw new Error(response.error ?? "Failed to clear workspace attention");
    }
  }

  async markWorkspaceUnread(workspaceId: string, requestId?: string): Promise<void> {
    const response =
      await this.sendNamespacedCorrelatedSessionRequest<"workspace.mark_unread.response">({
        requestId,
        message: {
          type: "workspace.mark_unread.request",
          workspaceId,
        },
      });
    if (!response.success) {
      throw new Error(response.error ?? "Failed to mark workspace unread");
    }
  }

  sendHeartbeat(params: {
    focusedAgentId: string | null;
    focusedTerminalId?: string | null;
    lastActivityAt: string;
    appVisible: boolean;
  }): void {
    this.sendSessionMessage({
      type: "connection_heartbeat",
      focusedAgentId: params.focusedAgentId,
      focusedTerminalId: params.focusedTerminalId ?? null,
      lastActivityAt: params.lastActivityAt,
      appVisible: params.appVisible,
    });
  }

  async registerPushToken(
    token: string,
    preferences: NotificationPreferences,
    locale: SupportedLocale,
  ): Promise<void> {
    const requestId = this.createRequestId();
    const response = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "push.register.request", token, preferences, locale, requestId },
      responseType: "push.register.response",
      timeout: PUSH_TOKEN_REVOCATION_TIMEOUT_MS,
    });
    if (response.error !== null)
      throw new DaemonRpcError({
        requestId,
        requestType: "push.register.request",
        error: response.error,
      });
  }

  async unregisterPushToken(token: string): Promise<void> {
    const requestId = this.createRequestId();
    const response = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "push.unregister.request", token, requestId },
      responseType: "push.unregister.response",
      timeout: PUSH_TOKEN_REVOCATION_TIMEOUT_MS,
    });
    if (response.error !== null)
      throw new DaemonRpcError({
        requestId,
        requestType: "push.unregister.request",
        error: response.error,
      });
  }

  async ping(params?: { requestId?: string; timeoutMs?: number }): Promise<{
    requestId: string;
    connectionSentAt: number;
    serverReceivedAt: number;
    serverSentAt: number;
    rttMs: number;
  }> {
    const requestId =
      params?.requestId ?? `ping-${Date.now()}-${Math.random().toString(36).slice(2)}`;
    const connectionSentAt = Date.now();

    const payload = await this.sendRequest({
      requestId,
      message: { type: "ping", requestId, connectionSentAt },
      timeout: params?.timeoutMs ?? 5000,
      select: (msg) => {
        if (msg.type !== "pong") return null;
        if (msg.payload.requestId !== requestId) return null;
        if (typeof msg.payload.serverReceivedAt !== "number") return null;
        if (typeof msg.payload.serverSentAt !== "number") return null;
        return msg.payload;
      },
    });

    return {
      requestId,
      connectionSentAt,
      serverReceivedAt: payload.serverReceivedAt,
      serverSentAt: payload.serverSentAt,
      rttMs: Date.now() - connectionSentAt,
    };
  }

  measureLatency(params?: { timeoutMs?: number }): Promise<number> {
    const timeoutMs = Math.max(1, params?.timeoutMs ?? DEFAULT_LIVENESS_TIMEOUT_MS);
    return this.sendPingAwaitRtt({ timeoutMs, drivesLivenessFailure: false }).catch((error) => {
      throw toTimeoutError(error, "Latency measurement", timeoutMs);
    });
  }

  private async livenessPing(params?: { timeoutMs?: number }): Promise<number> {
    const timeoutMs = Math.max(1, params?.timeoutMs ?? DEFAULT_LIVENESS_TIMEOUT_MS);
    try {
      const rttMs = await this.sendPingAwaitRtt({ timeoutMs, drivesLivenessFailure: true });
      this.lastLivenessRttMs = rttMs;
      return rttMs;
    } catch (error) {
      throw toTimeoutError(error, "Liveness check", timeoutMs);
    }
  }

  private sendPingAwaitRtt(params: {
    timeoutMs: number;
    drivesLivenessFailure: boolean;
  }): Promise<number> {
    if (this.connectionState.status !== "connected" || !this.transport) {
      return Promise.reject(
        new Error(`Transport not connected (status: ${this.connectionState.status})`),
      );
    }

    if (this.pingProbe) {
      return this.pingProbe.promise;
    }

    const startedAt = perfNow();
    const timeoutMs = params.timeoutMs;
    let resolveProbe: ((value: number) => void) | null = null;
    let rejectProbe: ((error: Error) => void) | null = null;
    const promise = new Promise<number>((resolve, reject) => {
      resolveProbe = resolve;
      rejectProbe = reject;
    });
    const probe: PingProbe = {
      promise,
      resolve: (value) => resolveProbe?.(value),
      reject: (error) => rejectProbe?.(error),
      timeoutHandle: setTimeout(() => {
        if (this.pingProbe !== probe) {
          return;
        }
        this.pingProbe = null;
        const error = new PingTimeoutError(timeoutMs);
        probe.reject(error);
        if (probe.drivesLivenessFailure) {
          this.recordLivenessFailure(toTimeoutError(error, "Liveness check", timeoutMs));
        }
      }, timeoutMs),
      startedAt,
      drivesLivenessFailure: params.drivesLivenessFailure,
    };
    this.pingProbe = probe;

    try {
      this.sendJsonMessage("ping", "ping", { type: "ping" });
    } catch (error) {
      this.clearPingProbe();
      const sendError = error instanceof Error ? error : new Error(String(error));
      if (probe.drivesLivenessFailure) {
        this.recordLivenessFailure(sendError);
      }
      return Promise.reject(sendError);
    }

    return promise;
  }

  // A WebSocket can still look OPEN after a network handoff. Send a fresh ping even if a
  // pre-sleep heartbeat is outstanding. Any valid inbound frame proves this path still works.
  private verifyAfterResume(): void {
    if (this.resumeProbeTimer !== null) return;
    const startedAt = Date.now();
    this.resumeProbeTimer = setTimeout(() => {
      this.resumeProbeTimer = null;
      // The page may have been frozen again with this timer still pending.
      if (Date.now() - startedAt >= LIVENESS_DEADLINE_MS) {
        this.verifyAfterResume();
        return;
      }
      this.disconnectForLiveness(
        new Error(`Liveness check timed out (${RESUME_PROBE_TIMEOUT_MS}ms)`),
      );
    }, RESUME_PROBE_TIMEOUT_MS);
    try {
      this.sendJsonMessage("ping", "ping", { type: "ping" });
    } catch (error) {
      this.disconnectForLiveness(error instanceof Error ? error : new Error(String(error)));
    }
  }

  private clearResumeProbe(): void {
    if (this.resumeProbeTimer === null) return;
    clearTimeout(this.resumeProbeTimer);
    this.resumeProbeTimer = null;
  }

  private recordInbound(): void {
    this.lastInboundAtMs = perfNow();
    this.clearResumeProbe();
  }

  private startLivenessHeartbeat(): void {
    this.stopLivenessHeartbeat();
    this.lastLivenessRttMs = null;
    this.scheduleNextLivenessHeartbeat();
  }

  private stopLivenessHeartbeat(): void {
    this.clearResumeProbe();
    if (!this.livenessHeartbeatTimer) {
      return;
    }
    clearTimeout(this.livenessHeartbeatTimer);
    this.livenessHeartbeatTimer = null;
  }

  private scheduleNextLivenessHeartbeat(): void {
    if (this.connectionState.status !== "connected" || this.livenessHeartbeatTimer) {
      return;
    }
    this.livenessHeartbeatTimer = setTimeout(() => {
      this.livenessHeartbeatTimer = null;
      this.livenessPing({ timeoutMs: LIVENESS_HEARTBEAT_TIMEOUT_MS })
        .catch(() => {})
        .finally(() => {
          this.scheduleNextLivenessHeartbeat();
        });
    }, LIVENESS_HEARTBEAT_INTERVAL_MS);
  }

  // ============================================================================
  // Agent RPCs (requestId-correlated)
  // ============================================================================

  async fetchAgents(options?: FetchAgentsOptions): Promise<FetchAgentsPayload> {
    const resolvedRequestId = this.createRequestId(options?.requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "agent.list.request",
      ...(options?.includeBackground ? { includeBackground: true } : {}),
      requestId: resolvedRequestId,
      ...(options?.scope ? { scope: options.scope } : {}),
      ...(options?.filter ? { filter: options.filter } : {}),
      ...(options?.sort ? { sort: options.sort } : {}),
      ...(options?.page ? { page: options.page } : {}),
      ...(options?.subscribe ? { subscribe: options.subscribe } : {}),
      ...(options?.sync ? { sync: options.sync } : {}),
    });
    return this.sendRequest({
      requestId: resolvedRequestId,
      message,
      timeout: options?.timeout,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.list.response") {
          return null;
        }
        if (msg.payload.requestId !== resolvedRequestId) {
          return null;
        }
        return msg.payload;
      },
    });
  }

  async fetchAgentHistory(options?: FetchAgentHistoryOptions): Promise<FetchAgentHistoryPayload> {
    const resolvedRequestId = this.createRequestId(options?.requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "agent.history.list.request",
      requestId: resolvedRequestId,
      ...(options?.filter ? { filter: options.filter } : {}),
      ...(options?.search ? { search: options.search } : {}),
      ...(options?.sort ? { sort: options.sort } : {}),
      ...(options?.page ? { page: options.page } : {}),
    });
    return this.sendRequest({
      requestId: resolvedRequestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.history.list.response") {
          return null;
        }
        if (msg.payload.requestId !== resolvedRequestId) {
          return null;
        }
        return msg.payload;
      },
    });
  }

  async fetchRecentProviderSessions(
    options?: FetchRecentProviderSessionsOptions,
  ): Promise<FetchRecentProviderSessionsPayload> {
    const resolvedRequestId = this.createRequestId(options?.requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "provider.session.list_recent.request",
      requestId: resolvedRequestId,
      ...(options?.cwd ? { cwd: options.cwd } : {}),
      ...(options?.providers ? { providers: options.providers } : {}),
      ...(options?.since ? { since: options.since } : {}),
      ...(options?.limit ? { limit: options.limit } : {}),
      ...(options?.query !== undefined ? { query: options.query } : {}),
    });
    return this.sendRequest({
      requestId: resolvedRequestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "provider.session.list_recent.response") {
          return null;
        }
        if (msg.payload.requestId !== resolvedRequestId) {
          return null;
        }
        return msg.payload;
      },
    });
  }

  listArchivedWorkspaces(
    options: WorkspaceArchiveListOptions,
  ): Promise<WorkspaceArchiveListPayload> {
    return this.sendNamespacedCorrelatedSessionRequest<"workspace.archive.list.response">({
      message: { ...options, type: "workspace.archive.list.request" },
    });
  }

  async fetchWorkspaces(options?: FetchWorkspacesOptions): Promise<FetchWorkspacesPayload> {
    const resolvedRequestId = this.createRequestId(options?.requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "workspace.list.request",
      requestId: resolvedRequestId,
      ...(options?.filter ? { filter: options.filter } : {}),
      ...(options?.sort ? { sort: options.sort } : {}),
      ...(options?.page ? { page: options.page } : {}),
      ...(options?.subscribe ? { subscribe: options.subscribe } : {}),
      ...(options?.sync ? { sync: options.sync } : {}),
    });
    return this.sendRequest({
      requestId: resolvedRequestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "workspace.list.response") {
          return null;
        }
        if (msg.payload.requestId !== resolvedRequestId) {
          return null;
        }
        return msg.payload;
      },
    });
  }

  listWorkspaceLabels(options: {
    subscriptionId: string;
    sync?: { generation: string; afterSeq: number };
    requestId?: string;
  }): Promise<WorkspaceLabelListPayload> {
    return this.sendNamespacedCorrelatedSessionRequest({
      requestId: options.requestId,
      message: {
        type: "workspace.label.list.request",
        subscribe: { subscriptionId: options.subscriptionId },
        ...(options.sync ? { sync: options.sync } : {}),
      },
    });
  }

  setWorkspaceLabel(options: {
    workspaceId: string;
    label: Extract<
      SessionInboundMessage,
      { type: "workspace.label.assignment.set.request" }
    >["label"];
    assigned: boolean;
    requestId?: string;
  }): Promise<WorkspaceLabelAssignmentPayload> {
    return this.sendNamespacedCorrelatedSessionRequest({
      requestId: options.requestId,
      message: {
        type: "workspace.label.assignment.set.request",
        workspaceId: options.workspaceId,
        label: options.label,
        assigned: options.assigned,
      },
    });
  }

  updateWorkspaceLabel(options: {
    name: string;
    newName?: string;
    color?: Extract<SessionInboundMessage, { type: "workspace.label.update.request" }>["color"];
    requestId?: string;
  }): Promise<WorkspaceLabelUpdatePayload> {
    return this.sendNamespacedCorrelatedSessionRequest<"workspace.label.update.response">({
      requestId: options.requestId,
      message: {
        type: "workspace.label.update.request",
        name: options.name,
        ...(options.newName === undefined ? {} : { newName: options.newName }),
        ...(options.color === undefined ? {} : { color: options.color }),
      },
    });
  }

  deleteWorkspaceLabel(options: {
    name: string;
    requestId?: string;
  }): Promise<WorkspaceLabelDeletePayload> {
    return this.sendNamespacedCorrelatedSessionRequest<"workspace.label.delete.response">({
      requestId: options.requestId,
      message: { type: "workspace.label.delete.request", name: options.name },
    });
  }

  inspectWorkspaceLabelDelete(options: {
    name: string;
    requestId?: string;
  }): Promise<WorkspaceLabelDeleteInspectPayload> {
    return this.sendNamespacedCorrelatedSessionRequest<"workspace.label.delete.inspect.response">({
      requestId: options.requestId,
      message: {
        type: "workspace.label.delete.inspect.request",
        name: options.name,
      },
    });
  }

  async listProjects(options?: string | ProjectListOptions): Promise<ProjectListPayload> {
    const requestId = typeof options === "string" ? options : options?.requestId;
    const resolvedRequestId = this.createRequestId(requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "project.list.request",
      requestId: resolvedRequestId,
      ...(typeof options === "object" && options.sync ? { sync: options.sync } : {}),
    });
    return this.sendRequest({
      requestId: resolvedRequestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "project.list.response") return null;
        if (msg.payload.requestId !== resolvedRequestId) return null;
        return msg.payload;
      },
    });
  }

  async openProject(cwd: string, requestId?: string): Promise<OpenProjectPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "project.open.request",
        cwd,
      },
      responseType: "project.open.response",
    });
  }

  async listProjectDirectories(path: string) {
    return this.sendNamespacedCorrelatedSessionRequest<"project.directory.list.response">({
      message: { type: "project.directory.list.request", path },
    });
  }

  async discoverProjects(
    onProgress: (snapshot: ProjectDiscoveryPayload) => void,
  ): Promise<ProjectDiscoveryPayload> {
    return this.sendNamespacedCorrelatedSessionRequest<"project.discover.response">({
      message: { type: "project.discover.request" },
      timeout: 25000,
      selectPayload: (snapshot) => {
        if (snapshot.done) return snapshot;
        onProgress(snapshot);
        return null;
      },
    });
  }

  async addProject(cwd: string, requestId?: string): Promise<ProjectAddPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "project.add.request",
        cwd,
      },
      responseType: "project.add.response",
    });
  }

  async createProjectDirectory(
    input: { parentPath: string; name: string },
    requestId?: string,
  ): Promise<ProjectCreateDirectoryPayload> {
    return this.sendNamespacedCorrelatedSessionRequest<"project.create_directory.response">({
      requestId,
      message: {
        type: "project.create_directory.request",
        parentPath: input.parentPath,
        name: input.name,
      },
    });
  }

  async searchGithubRepositories(
    input: { query: string; limit?: number },
    requestId?: string,
  ): Promise<WorkspaceGithubSearchRepositoriesPayload> {
    return this.sendNamespacedCorrelatedSessionRequest<"workspace.github.search_repositories.response">(
      {
        requestId,
        message: {
          type: "workspace.github.search_repositories.request",
          query: input.query,
          limit: input.limit,
        },
      },
    );
  }

  async cloneGithubProject(
    input: { repo: string; targetDirectory: string; cloneProtocol?: ProjectGithubCloneProtocol },
    requestId?: string,
  ): Promise<ProjectGithubClonePayload> {
    const message = {
      type: "project.github.clone.request",
      repo: input.repo,
      targetDirectory: input.targetDirectory,
      ...(input.cloneProtocol ? { cloneProtocol: input.cloneProtocol } : {}),
    } as const;
    return this.sendNamespacedCorrelatedSessionRequest<"project.github.clone.response">({
      requestId,
      message,
      timeout: PROJECT_GITHUB_CLONE_TIMEOUT_MS,
    });
  }

  async startWorkspaceScript(
    workspaceId: string,
    scriptName: string,
    requestId?: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "workspace.script.start.response" }>["payload"]
  > {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "workspace.script.start.request",
        workspaceId,
        scriptName,
      },
      responseType: "workspace.script.start.response",
    });
  }

  async listWorkspaceScripts(
    workspaceId: string,
    requestId?: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "workspace.script.list.response" }>["payload"]
  > {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "workspace.script.list.request", workspaceId },
      responseType: "workspace.script.list.response",
    });
  }

  async startWorkspaceScriptWithStatus(
    workspaceId: string,
    scriptName: string,
    requestId?: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "workspace.script.start.response" }>["payload"]
  > {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "workspace.script.start.request", workspaceId, scriptName },
      responseType: "workspace.script.start.response",
    });
  }

  async stopWorkspaceScript(
    workspaceId: string,
    scriptName: string,
    requestId?: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "workspace.script.stop.response" }>["payload"]
  > {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "workspace.script.stop.request", workspaceId, scriptName },
      responseType: "workspace.script.stop.response",
    });
  }

  async openWorkspaceScriptTunnel(
    workspaceId: string,
    scriptName: string,
    providerId: string,
    requestId?: string,
  ): Promise<{
    script: Extract<
      SessionOutboundMessage,
      { type: "workspace.script.tunnel.open.response" }
    >["payload"]["script"];
    error: string | null;
  }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "workspace.script.tunnel.open.request",
        workspaceId,
        scriptName,
        providerId,
      },
      responseType: "workspace.script.tunnel.open.response",
      timeout: 35_000,
    });
    return { script: payload.script ?? null, error: payload.error ?? null };
  }

  async closeWorkspaceScriptTunnel(
    workspaceId: string,
    scriptName: string,
    requestId?: string,
  ): Promise<{
    script: Extract<
      SessionOutboundMessage,
      { type: "workspace.script.tunnel.close.response" }
    >["payload"]["script"];
    error: string | null;
  }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "workspace.script.tunnel.close.request", workspaceId, scriptName },
      responseType: "workspace.script.tunnel.close.response",
    });
    return { script: payload.script ?? null, error: payload.error ?? null };
  }

  // Ordinary RPCs may queue on reconnect. A reviewed action must fail immediately.
  private requireArchiveConnection(): void {
    if (!this.isConnected || !this.transport) throw new Error("Archive host disconnected");
  }

  async previewWorkspaceArchive(workspaceId: string): Promise<ArchiveImpact> {
    this.requireArchiveConnection();
    const result =
      await this.sendNamespacedCorrelatedSessionRequest<"workspace.archive.preview.response">({
        message: { type: "workspace.archive.preview.request", workspaceId },
        timeout: 10000,
      });
    if (!result.impact || result.error) throw new Error("Workspace inspection failed");
    return result.impact;
  }

  async previewProjectRemoval(projectId: string): Promise<ArchiveImpact> {
    this.requireArchiveConnection();
    const result =
      await this.sendNamespacedCorrelatedSessionRequest<"project.remove.preview.response">({
        message: { type: "project.remove.preview.request", projectId },
        timeout: 10000,
      });
    if (!result.impact || result.error) throw new Error("Project inspection failed");
    return result.impact;
  }

  async archiveWorkspace(
    workspaceId: string,
    requestId?: string,
    options?: { force?: boolean; review?: string },
  ): Promise<ArchiveWorkspacePayload> {
    if (options?.review !== undefined) this.requireArchiveConnection();
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type:
          options?.review === undefined
            ? "workspace.archive.request"
            : "workspace.archive.commit.request",
        workspaceId,
        ...(options?.review !== undefined ? { review: options.review } : {}),
        ...(options?.force ? { force: true } : {}),
      },
      responseType:
        options?.review === undefined
          ? "workspace.archive.response"
          : "workspace.archive.commit.response",
      timeout: ARCHIVE_WORKSPACE_TIMEOUT_MS,
    });
  }

  async undoWorkspaceArchive(
    workspaceId: string,
    archiveRequestId: string,
    requestId?: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "workspace.archive.undo.response" }>["payload"]
  > {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "workspace.archive.undo.request", workspaceId, archiveRequestId },
      responseType: "workspace.archive.undo.response",
      timeout: ARCHIVE_WORKSPACE_TIMEOUT_MS,
    });
  }

  async fetchWorkspaceSetupStatus(
    workspaceId: string,
    requestId?: string,
  ): Promise<WorkspaceSetupStatusPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "workspace.setup.get_status.request",
        workspaceId,
      },
      responseType: "workspace.setup.get_status.response",
    });
  }

  async runWorkspaceSetup(
    workspaceId: string,
    approveSource?: NonNullable<WorkspaceSetupStatusPayload["snapshot"]>["blockedSource"],
    requestId?: string,
  ): Promise<Extract<SessionOutboundMessage, { type: "workspace.setup.run.response" }>["payload"]> {
    return this.sendNamespacedCorrelatedSessionRequest<"workspace.setup.run.response">({
      requestId,
      message: { type: "workspace.setup.run.request", workspaceId, approveSource },
    });
  }

  async fetchAgent(options: FetchAgentOptions): Promise<FetchAgentResult | null> {
    const resolvedRequestId = this.createRequestId(options.requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "agent.get.request",
      requestId: resolvedRequestId,
      agentId: options.agentId,
    });
    const payload = await this.sendRequest({
      requestId: resolvedRequestId,
      message,
      timeout: options.timeout,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.get.response") {
          return null;
        }
        if (msg.payload.requestId !== resolvedRequestId) {
          return null;
        }
        return msg.payload;
      },
    });
    if (payload.error) {
      throw new Error(payload.error);
    }
    if (!payload.agent) {
      return null;
    }
    return { agent: payload.agent, project: payload.project ?? null };
  }

  private resubscribeCheckoutDiffSubscriptions(): void {
    if (this.checkoutDiffSubscriptions.size === 0) {
      return;
    }
    for (const [subscriptionId, subscription] of this.checkoutDiffSubscriptions) {
      const message = SessionInboundMessageSchema.parse({
        type: "checkout.diff.subscribe.request",
        subscriptionId,
        cwd: subscription.cwd,
        compare: subscription.compare,
        requestId: this.createRequestId(),
      });
      this.sendSessionMessage(message);
    }
  }

  private resubscribeTerminalDirectorySubscriptions(): void {
    if (this.terminalDirectorySubscriptions.size === 0) {
      return;
    }
    for (const subscription of this.terminalDirectorySubscriptions.values()) {
      this.sendSessionMessage({
        type: "terminal.list.subscribe.request",
        cwd: subscription.cwd,
        ...(subscription.workspaceId !== undefined
          ? { workspaceId: subscription.workspaceId }
          : {}),
        requestId: this.createRequestId(),
      });
    }
  }

  private deliverFileUpdate(id: string, version: FileVersion): void {
    const sub = this.fileSubscriptions.get(id);
    if (sub && version.cwd === sub.cwd && version.path === sub.path) sub.onUpdate(version);
  }

  private resubscribeFileSubscriptions(): void {
    for (const [subscriptionId, subscription] of this.fileSubscriptions) {
      void this.sendCorrelatedSessionRequest({
        message: {
          type: "fs.file.subscribe.request",
          cwd: subscription.cwd,
          path: subscription.path,
          subscriptionId,
        },
        responseType: "fs.file.subscribe.response",
      })
        .then((payload) => {
          if (this.fileSubscriptions.get(subscriptionId) === subscription)
            this.deliverFileUpdate(subscriptionId, payload.initial);
          return undefined;
        })
        .catch(() => undefined);
    }
  }

  // ============================================================================
  // Agent Lifecycle
  // ============================================================================

  async createAgent(options: CreateAgentRequestOptions): Promise<AgentSnapshotPayload> {
    const requestId = this.createRequestId(options.requestId);
    const config = resolveAgentConfig(options, this.lastServerInfoMessage);

    const message = SessionInboundMessageSchema.parse({
      type: "agent.create.request",
      ...(options.background !== undefined ? { background: options.background } : {}),
      requestId,
      config,
      ...(options.env ? { env: options.env } : {}),
      ...(options.workspaceId !== undefined ? { workspaceId: options.workspaceId } : {}),
      ...(options.callerAgentId !== undefined ? { callerAgentId: options.callerAgentId } : {}),
      ...(options.initialPrompt !== undefined ? { initialPrompt: options.initialPrompt } : {}),
      idempotencyKey: options.idempotencyKey,
      ...(options.optimisticMessageId ? { messageId: options.optimisticMessageId } : {}),
      ...(options.outputSchema ? { outputSchema: options.outputSchema } : {}),
      ...(options.images && options.images.length > 0 ? { images: options.images } : {}),
      ...(options.attachments && options.attachments.length > 0
        ? { attachments: normalizeAgentAttachments(options.attachments) }
        : {}),
      ...(options.worktree ? { worktree: options.worktree } : {}),
      ...(options.autoArchive !== undefined ? { autoArchive: options.autoArchive } : {}),
      ...(options.worktreeName ? { worktreeName: options.worktreeName } : {}),
      labels: options.labels ?? {},
    });

    const status = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.create.response") {
          return null;
        }
        const created = AgentCreatedStatusPayloadSchema.safeParse(msg.payload);
        if (created.success && created.data.requestId === requestId) {
          return { ...created.data, agent: normalizeAgentSnapshotPayload(created.data.agent) };
        }
        const failed = AgentCreateFailedStatusPayloadSchema.safeParse(msg.payload);
        if (failed.success && failed.data.requestId === requestId) {
          return failed.data;
        }
        return null;
      },
    });
    if (status.status === "agent_create_failed") {
      throw new Error(status.error);
    }

    return status.agent;
  }

  async deleteAgent(agentId: string): Promise<void> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.delete.request",
      agentId,
      requestId,
    });
    await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.delete.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    });
  }

  async getAgentSkillsStatus(): Promise<AgentSkillsStatus> {
    const requestId = this.createRequestId();
    return this.sendCorrelatedSessionRequest({
      message: { type: "agent.skills.get_status.request", requestId },
      responseType: "agent.skills.get_status.response",
    });
  }

  async reconcileAgentSkills(): Promise<AgentSkillsStatus> {
    const requestId = this.createRequestId();
    return this.sendCorrelatedSessionRequest({
      message: { type: "agent.skills.reconcile.request", requestId },
      responseType: "agent.skills.reconcile.response",
    });
  }

  async uninstallAgentSkills(): Promise<AgentSkillsStatus> {
    const requestId = this.createRequestId();
    return this.sendCorrelatedSessionRequest({
      message: { type: "agent.skills.uninstall.request", requestId },
      responseType: "agent.skills.uninstall.response",
    });
  }

  async saveAgentSkillsSelection(
    selection: AgentSkillSelection,
    targets: AgentSkillTargets,
    confirmedRemovals?: readonly string[],
  ): Promise<AgentSkillsSaveResult> {
    const requestId = this.createRequestId();
    return this.sendCorrelatedSessionRequest({
      message: {
        type: "agent.skills.save_selection.request",
        requestId,
        selection,
        targets: [...targets],
        ...(confirmedRemovals ? { confirmedRemovals: [...confirmedRemovals] } : {}),
      },
      responseType: "agent.skills.save_selection.response",
    });
  }

  async archiveAgent(agentId: string): Promise<{ archivedAt: string }> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.archive.request",
      agentId,
      requestId,
    });
    const result = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.archive.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    });
    return { archivedAt: result.archivedAt };
  }

  async detachAgent(agentId: string): Promise<void> {
    const payload = await this.sendNamespacedCorrelatedSessionRequest<"agent.detach.response">({
      message: {
        type: "agent.detach.request",
        agentId,
      },
    });
    if (!payload.accepted) {
      throw new Error(payload.error ?? "detachAgent rejected");
    }
  }

  async resolveAgentRewind(agentId: string, recovery: AgentRewindRecovery): Promise<void> {
    const payload =
      await this.sendNamespacedCorrelatedSessionRequest<"agent.rewind.resolve.response">({
        message: {
          type: "agent.rewind.resolve.request",
          agentId,
          attemptId: recovery.attemptId,
          serverId: recovery.serverId,
          session: recovery.session,
        },
      });
    if (payload.agentId !== agentId || !payload.accepted)
      throw new Error(payload.error ?? "Agent rewind remains unresolved");
  }

  async resolveAgentHandoff(agentId: string, recovery: AgentHandoffRecovery): Promise<void> {
    const payload =
      await this.sendNamespacedCorrelatedSessionRequest<"agent.handoff.resolve.response">({
        message: {
          type: "agent.handoff.resolve.request",
          agentId,
          expectedProvider: recovery.provider,
          expectedSessionId: recovery.sessionId,
          expectedAttemptId: recovery.attemptId,
          resolution: "continue_without_resending_context",
        },
      });
    if (!payload.accepted) {
      throw new AgentHandoffResolutionError(
        agentId,
        recovery,
        payload.requestId,
        payload.error ?? "resolveAgentHandoff rejected",
      );
    }
  }

  async setAgentMetadata(
    agentId: string,
    patch: Record<string, unknown>,
  ): Promise<Record<string, unknown>> {
    const payload =
      await this.sendNamespacedCorrelatedSessionRequest<"agent.metadata.update.response">({
        requestId: this.createRequestId(),
        message: { type: "agent.metadata.update.request", agentId, patch },
      });
    if (!payload.accepted || !payload.metadata) {
      throw new Error(payload.error ?? "setAgentMetadata rejected");
    }
    return payload.metadata;
  }

  async updateAgent(
    agentId: string,
    updates: { name?: string; labels?: Record<string, string> },
  ): Promise<void> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.update.request",
      agentId,
      ...(updates.name !== undefined ? { name: updates.name } : {}),
      ...(updates.labels && Object.keys(updates.labels).length > 0
        ? { labels: updates.labels }
        : {}),
      requestId,
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.update.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    });
    if (!payload.accepted) {
      throw new Error(payload.error ?? "updateAgent rejected");
    }
  }

  async renameProject(
    projectId: string,
    customName: string | null,
    requestId?: string,
  ): Promise<{ customName: string | null }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "project.rename.request",
        projectId,
        customName,
      },
      responseType: "project.rename.response",
    });
    if (!payload.accepted) {
      throw new Error(payload.error ?? "renameProject rejected");
    }
    return { customName: payload.customName };
  }

  async setProjectIcon(
    projectId: string,
    source: ProjectIconSource,
    requestId?: string,
  ): Promise<void> {
    const payload = await this.sendNamespacedCorrelatedSessionRequest<"project.icon.set.response">({
      requestId,
      message: { type: "project.icon.set.request", projectId, source },
    });
    if (!payload.accepted) throw new Error(payload.error ?? "setProjectIcon rejected");
  }

  async removeProject(
    projectId: string,
    requestId?: string,
    review?: string,
  ): Promise<ProjectRemoval> {
    if (review !== undefined) this.requireArchiveConnection();
    const payload = await this.sendNamespacedCorrelatedSessionRequest<
      "project.remove.response" | "project.remove.commit.response"
    >({
      requestId,
      message: {
        type: review === undefined ? "project.remove.request" : "project.remove.commit.request",
        projectId,
        ...(review !== undefined ? { review } : {}),
      },
    });
    if (!payload.accepted) {
      throw new Error(payload.error ?? "removeProject rejected");
    }
    return {
      removedWorkspaceIds: payload.removedWorkspaceIds ?? [],
      ...(payload.cleanupIncomplete ? { cleanupIncomplete: true } : {}),
    };
  }

  async patchWorkspaceMetadata(
    workspaceId: string,
    patch: Record<string, unknown>,
    requestId?: string,
  ): Promise<Record<string, unknown>> {
    const payload =
      await this.sendNamespacedCorrelatedSessionRequest<"workspace.metadata.patch.response">({
        requestId,
        message: { type: "workspace.metadata.patch.request", workspaceId, patch },
      });
    if (payload.error || payload.metadata === null || payload.workspaceId !== workspaceId) {
      throw new Error(payload.error ?? "Invalid workspace metadata response");
    }
    return payload.metadata;
  }

  async setWorkspacePinned(
    workspaceId: string,
    pinned: boolean,
    requestId?: string,
  ): Promise<{ pinnedAt: string | null }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "workspace.pin.set.request",
        workspaceId,
        pinned,
      },
      responseType: "workspace.pin.set.response",
    });
    if (!payload.accepted) {
      throw new Error(payload.error ?? "setWorkspacePinned rejected");
    }
    return { pinnedAt: payload.pinnedAt };
  }

  async inspectWorkspaceRecovery(
    workspaceId: string,
    requestId?: string,
  ): Promise<WorkspaceRecoveryState> {
    const payload =
      await this.sendNamespacedCorrelatedSessionRequest<"workspace.recovery.inspect.response">({
        requestId,
        message: {
          type: "workspace.recovery.inspect.request",
          workspaceId,
        },
      });
    return payload.state;
  }

  async restoreWorkspace({
    workspaceId,
    expectedAction,
    requestId,
  }: WorkspaceRestoreInput): Promise<void> {
    const payload =
      await this.sendNamespacedCorrelatedSessionRequest<"workspace.recovery.restore.response">({
        requestId,
        message: {
          type: "workspace.recovery.restore.request",
          expectedAction,
          workspaceId,
        },
        timeout: 150_000,
      });
    if (!payload.accepted) {
      const message = payload.error ?? "Workspace recovery was rejected by the host";
      if (payload.actionChanged) throw new WorkspaceRecoveryActionChangedError(message);
      if (payload.conflictingWorkspaceId) {
        throw new WorkspaceRecoveryConflictError(message, payload.conflictingWorkspaceId);
      }
      throw new Error(message);
    }
  }

  async resumeAgent(
    handle: AgentPersistenceHandle,
    overrides?: Partial<AgentSessionConfig>,
  ): Promise<AgentSnapshotPayload> {
    if (overrides && "toolPolicy" in overrides)
      throw new Error("Agent tool policy cannot be overridden on resume");
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.resume.request",
      requestId,
      handle,
      ...(overrides ? { overrides } : {}),
    });

    const status = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.resume.response") {
          return null;
        }
        const resumed = AgentResumedStatusPayloadSchema.safeParse(msg.payload);
        if (resumed.success && resumed.data.requestId === requestId) {
          return { ...resumed.data, agent: normalizeAgentSnapshotPayload(resumed.data.agent) };
        }
        const failed = AgentCreateFailedStatusPayloadSchema.safeParse(msg.payload);
        if (failed.success && failed.data.requestId === requestId) {
          return failed.data;
        }
        return null;
      },
    });
    if (status.status === "agent_create_failed") {
      throw new Error(status.error);
    }

    return status.agent;
  }

  async importAgent(input: ImportAgentInput): Promise<AgentSnapshotPayload> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.import.request",
      requestId,
      ...("providerId" in input
        ? { providerId: input.providerId, providerHandleId: input.providerHandleId }
        : { provider: input.provider, sessionId: input.sessionId }),
      ...(input.cwd ? { cwd: input.cwd } : {}),
      ...(input.workspaceId ? { workspaceId: input.workspaceId } : {}),
      ...(input.labels && Object.keys(input.labels).length > 0 ? { labels: input.labels } : {}),
    });

    const status = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.import.response") {
          return null;
        }
        const resumed = AgentResumedStatusPayloadSchema.safeParse(msg.payload);
        if (resumed.success && resumed.data.requestId === requestId) {
          return { ...resumed.data, agent: normalizeAgentSnapshotPayload(resumed.data.agent) };
        }

        const failed = AgentCreateFailedStatusPayloadSchema.safeParse(msg.payload);
        if (failed.success && failed.data.requestId === requestId) {
          return failed.data;
        }

        return null;
      },
    });

    if (status.status === "agent_create_failed") {
      throw new Error(status.error);
    }

    return status.agent;
  }

  async refreshAgent(agentId: string, requestId?: string): Promise<AgentRefreshedStatusPayload> {
    const resolvedRequestId = this.createRequestId(requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "agent.refresh.request",
      agentId,
      requestId: resolvedRequestId,
    });
    return this.sendRequest({
      requestId: resolvedRequestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.refresh.response") {
          return null;
        }
        const refreshed = AgentRefreshedStatusPayloadSchema.safeParse(msg.payload);
        if (refreshed.success && refreshed.data.requestId === resolvedRequestId) {
          return refreshed.data;
        }
        return null;
      },
    });
  }

  async fetchAgentTimeline(
    agentId: string,
    options: FetchAgentTimelineOptions = {},
  ): Promise<FetchAgentTimelinePayload> {
    const resolvedRequestId = this.createRequestId(options.requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "agent.timeline.get.request",
      agentId,
      requestId: resolvedRequestId,
      ...(options.direction ? { direction: options.direction } : {}),
      ...(options.cursor ? { cursor: options.cursor } : {}),
      ...(typeof options.limit === "number" ? { limit: options.limit } : {}),
      ...(options.projection ? { projection: options.projection } : {}),
      ...(options.mergeWindow === true ? { mergeWindow: true } : {}),
    });

    const payload = await this.sendRequest({
      requestId: resolvedRequestId,
      message,
      timeout: options.timeout,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.timeline.get.response") {
          return null;
        }
        if (msg.payload.requestId !== resolvedRequestId) {
          return null;
        }
        return msg.payload;
      },
    });

    if (payload.error) {
      throw new Error(payload.error);
    }

    return payload;
  }

  async listAgentTimelineSearchText(
    agentId: string,
    cursor?: NonNullable<AgentTimelineSearchTextPayload["nextCursor"]>,
  ): Promise<AgentTimelineSearchTextPayload> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.timeline.search_text.list.request",
      agentId,
      requestId,
      cursor,
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (response) =>
        response.type === "agent.timeline.search_text.list.response" &&
        response.payload.requestId === requestId &&
        response.payload.agentId === agentId
          ? response.payload
          : null,
    });
    if (payload.error) throw new Error(payload.error);
    return payload;
  }

  async listAgentTimelinePrompts(
    agentId: string,
    options: { requestId?: string; timeout?: number } = {},
  ): Promise<AgentTimelinePromptIndexPayload> {
    const requestId = this.createRequestId(options.requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "agent.timeline.list_prompts.request",
      agentId,
      requestId,
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      timeout: options.timeout,
      options: { skipQueue: true },
      select: (response) =>
        response.type === "agent.timeline.list_prompts.response" &&
        response.payload.requestId === requestId
          ? response.payload
          : null,
    });
    if (payload.error) {
      throw new Error(payload.error);
    }
    return payload;
  }

  getAcpOnboardingPrompt() {
    return this.sendNamespacedCorrelatedSessionRequest<"provider.acp.get_onboarding_prompt.response">(
      {
        message: { type: "provider.acp.get_onboarding_prompt.request" },
      },
    );
  }

  getMcpHubConfig() {
    return this.sendNamespacedCorrelatedSessionRequest<"mcp_hub.config.get.response">({
      message: { type: "mcp_hub.config.get.request" },
    });
  }

  setMcpHubConfig(update: Omit<McpHubConfigSetRequest, "type" | "requestId">) {
    return this.sendNamespacedCorrelatedSessionRequest<"mcp_hub.config.set.response">({
      message: { type: "mcp_hub.config.set.request", ...update },
    });
  }

  managePiBackgroundTerminal(agentId: string, taskId?: string) {
    return this.sendNamespacedCorrelatedSessionRequest<"agent.pi.manage_background_terminal.response">(
      {
        message: {
          type: "agent.pi.manage_background_terminal.request",
          agentId,
          ...(taskId ? { taskId } : {}),
        },
      },
    );
  }

  async listProviderSubagents(
    parentAgentId: string,
    options: { requestId?: string; timeout?: number } = {},
  ): Promise<ProviderSubagentListPayload> {
    const requestId = this.createRequestId(options.requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "agent.provider_subagents.list.request",
      parentAgentId,
      requestId,
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      timeout: options.timeout,
      options: { skipQueue: true },
      select: (response) =>
        response.type === "agent.provider_subagents.list.response" &&
        response.payload.requestId === requestId
          ? response.payload
          : null,
    });
    if (payload.error) {
      throw new Error(payload.error);
    }
    return payload;
  }

  async fetchProviderSubagentTimeline(
    parentAgentId: string,
    subagentId: string,
    options: FetchProviderSubagentTimelineOptions = {},
  ): Promise<ProviderSubagentTimelinePayload> {
    const requestId = this.createRequestId(options.requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "agent.provider_subagents.timeline.get.request",
      parentAgentId,
      subagentId,
      requestId,
      ...(options.direction ? { direction: options.direction } : {}),
      ...(options.cursor ? { cursor: options.cursor } : {}),
      ...(typeof options.limit === "number" ? { limit: options.limit } : {}),
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      timeout: options.timeout,
      options: { skipQueue: true },
      select: (response) =>
        response.type === "agent.provider_subagents.timeline.get.response" &&
        response.payload.requestId === requestId
          ? response.payload
          : null,
    });
    if (payload.error) {
      throw new Error(payload.error);
    }
    return payload;
  }

  setAgentTimelineSubscription(agentIds: string[]): Promise<void> {
    return this.subscriptions.setViewed(agentIds);
  }

  subscribeAgentTimeline(
    agentId: string,
    handler: (
      message: Extract<
        SessionOutboundMessage,
        { type: "agent_stream" | "agent.timeline.replacement" }
      >,
    ) => void,
  ): TimelineSubscription {
    const stream = this.on("agent_stream", (message) => {
      if (message.payload.agentId === agentId) handler(message);
    });
    const replacement = this.on("agent.timeline.replacement", (message) => {
      if (message.payload.agentId === agentId) handler(message);
    });
    const release = this.subscriptions.observeTimeline(agentId);
    return Object.assign(
      () => {
        stream();
        replacement();
        release();
      },
      { ready: release.ready },
    );
  }

  private updateEventSubscriptions(): void {
    // The daemon broadcasts session events unconditionally; demand is tracked locally. Without
    // listeners there is no snapshot body to fetch, so drop the pending ones.
    if (this.eventListeners.size === 0 && !this.messageHandlers.has("providers_snapshot_update")) {
      this.providerSnapshotUpdates.clear();
    }
  }

  private async sendTimelineSubscription(agentIds: string[]): Promise<void> {
    if (this.connectionState.status !== "connected") return;
    const requestId = this.createRequestId();
    const normalizedAgentIds = [...new Set(agentIds)].sort();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.timeline.set_subscription.request",
      agentIds: normalizedAgentIds,
      requestId,
    });

    await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (response) => {
        if (response.type !== "agent.timeline.set_subscription.response") {
          return null;
        }
        return response.payload.requestId === requestId ? response.payload : null;
      },
    });
  }

  async buildAgentForkContext(
    agentId: string,
    options: AgentForkContextOptions = {},
  ): Promise<AgentForkContextPayload> {
    const resolvedRequestId = this.createRequestId(options.requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "agent.fork_context.request",
      agentId,
      requestId: resolvedRequestId,
      ...(options.boundaryCursor ? { boundaryCursor: options.boundaryCursor } : {}),
      ...(options.boundaryMessageId ? { boundaryMessageId: options.boundaryMessageId } : {}),
    });

    const payload = await this.sendRequest({
      requestId: resolvedRequestId,
      message,
      timeout: 15000,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.fork_context.response") {
          return null;
        }
        if (msg.payload.requestId !== resolvedRequestId) {
          return null;
        }
        return msg.payload;
      },
    });

    if (payload.error) {
      throw new Error(payload.error);
    }

    return {
      ...payload,
      attachment: payload.attachment ? normalizeTextAttachment(payload.attachment) : null,
    };
  }

  // ============================================================================
  // Agent Interaction
  // ============================================================================

  async getMessageDelivery(agentId: string, messageId: string) {
    return (await this.getMessageReceipt(agentId, messageId)).status;
  }

  async getMessageReceipt(agentId: string, messageId: string) {
    const payload = await this.sendCorrelatedSessionRequest({
      message: {
        type: "agent.message.get_delivery.request",
        agentId,
        messageId,
      },
      responseType: "agent.message.get_delivery.response",
    });
    if (payload.error || payload.agentId !== agentId || payload.messageId !== messageId) {
      throw new Error(payload.error ?? "Unexpected delivery receipt");
    }
    return payload;
  }

  async updateAgentSubscription(
    agentId: string,
    targetAgentId: string,
    action: "add" | "remove" | "get",
    targetServerId?: string,
  ) {
    const payload = await this.sendCorrelatedSessionRequest({
      message: {
        type: "agent.subscription.update.request",
        agentId,
        targetAgentId,
        action,
        targetServerId,
      },
      responseType: "agent.subscription.update.response",
    });
    if (
      payload.agentId !== agentId ||
      payload.targetAgentId !== targetAgentId ||
      payload.targetServerId !== targetServerId
    )
      throw new DeliveryUnconfirmedError("Unexpected Agent subscription");
    if (payload.error) throw new Error(payload.error);
    return payload.subscribed;
  }

  // The caller owns messageId before sending. Lost replies permit a receipt
  // lookup only, including when the original socket has already disappeared.
  async switchAgentProvider(
    agentId: string,
    messageId: string,
    providerSwitch: NonNullable<SendMessageOptions["providerSwitch"]>,
    interrupt: boolean,
  ) {
    const payload = await this.sendCorrelatedSessionRequest({
      message: {
        type: "agent.provider.switch.request",
        agentId,
        messageId,
        providerSwitch,
        interrupt,
      },
      responseType: "agent.provider.switch.response",
    }).catch((cause: unknown) => {
      if (cause instanceof DaemonRpcError) throw cause;
      throw new DeliveryUnconfirmedError(cause);
    });
    if (payload.agentId !== agentId || payload.messageId !== messageId)
      throw new DeliveryUnconfirmedError("Unexpected switch receipt");
    if (payload.error) throw new Error(payload.error);
  }

  async admitQueuedMessage(
    agentId: string,
    messageId: string,
    text: string,
    options?: Pick<SendMessageOptions, "images" | "attachments" | "providerSwitch">,
  ) {
    const payload = await this.sendCorrelatedSessionRequest({
      message: {
        type: "agent.queue.admit.request",
        ...(options?.providerSwitch ? { providerSwitch: options.providerSwitch } : {}),
        agentId,
        messageId,
        text,
        ...(options?.images ? { images: options.images } : {}),
        ...(options?.attachments
          ? { attachments: normalizeAgentAttachments(options.attachments) }
          : {}),
      },
      responseType: "agent.queue.admit.response",
    }).catch((cause: unknown) => {
      if (cause instanceof DaemonRpcError) throw cause;
      throw new DeliveryUnconfirmedError(cause);
    });
    if (payload.agentId !== agentId || payload.messageId !== messageId)
      throw new DeliveryUnconfirmedError("Unexpected queue receipt");
    if (payload.error) throw new Error(payload.error);
    if (payload.seq === null) throw new DeliveryUnconfirmedError("Missing queue receipt");
    return payload.seq;
  }

  async setChangeWatch(agentId: string, number: number, enabled: boolean) {
    const payload = await this.sendCorrelatedSessionRequest({
      message: { type: "agent.change_watch.set.request", agentId, number, enabled },
      responseType: "agent.change_watch.set.response",
    });
    if (payload.agentId !== agentId) throw new Error("Unexpected change watch recipient");
    if (payload.error) throw new Error(payload.error);
  }

  async listAgentQueue(agentId: string) {
    const payload = await this.sendCorrelatedSessionRequest({
      message: { type: "agent.queue.list.request", agentId },
      responseType: "agent.queue.list.response",
    });
    if (payload.error || payload.agentId !== agentId)
      throw new Error(payload.error ?? "Unexpected queue");
    return payload;
  }

  async withdrawQueuedMessage(agentId: string, messageId: string) {
    const payload = await this.sendCorrelatedSessionRequest({
      message: { type: "agent.queue.withdraw.request", agentId, messageId },
      responseType: "agent.queue.withdraw.response",
    });
    if (payload.agentId !== agentId || payload.messageId !== messageId || payload.error)
      throw new Error(payload.error ?? "Unexpected queue response");
    return payload;
  }

  async promoteQueuedMessage(
    agentId: string,
    messageId: string,
    activeTurnBehavior: "steer" | "interrupt",
  ) {
    const payload = await this.sendCorrelatedSessionRequest({
      message: { type: "agent.queue.promote.request", agentId, messageId, activeTurnBehavior },
      responseType: "agent.queue.promote.response",
    });
    if (payload.agentId !== agentId || payload.messageId !== messageId || payload.error)
      throw new Error(payload.error ?? "Unexpected queue response");
    return payload;
  }

  async reopenAgentQueue(agentId: string, revision: number) {
    const payload = await this.sendCorrelatedSessionRequest({
      message: { type: "agent.queue.reopen.request", agentId, revision },
      responseType: "agent.queue.reopen.response",
    }).catch((cause: unknown) => {
      if (cause instanceof DaemonRpcError) throw cause;
      throw new DeliveryUnconfirmedError(cause);
    });
    if (payload.agentId !== agentId) throw new DeliveryUnconfirmedError("Unexpected queue");
    if (payload.error) throw new Error(payload.error);
  }

  async sendAgentMessage(
    agentId: string,
    text: string,
    options?: SendMessageOptions,
  ): Promise<void> {
    const requestId = this.createRequestId();
    const messageId = options?.messageId ?? crypto.randomUUID();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.message.send.request",
      requestId,
      agentId,
      text,
      ...(messageId ? { messageId } : {}),
      ...(options?.activeTurnBehavior ? { activeTurnBehavior: options.activeTurnBehavior } : {}),
      ...(options?.providerSwitch ? { providerSwitch: options.providerSwitch } : {}),
      ...(options?.images ? { images: options.images } : {}),
      ...(options?.attachments
        ? { attachments: normalizeAgentAttachments(options.attachments) }
        : {}),
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.message.send.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    }).catch((error: unknown) => {
      if (error instanceof DaemonRpcError || error instanceof DaemonProtocolError) throw error;
      throw new DeliveryUnconfirmedError(error);
    });
    if (!payload.accepted) {
      throw new Error(payload.error ?? "sendAgentMessage rejected");
    }
  }

  async sendMessage(agentId: string, text: string, options?: SendMessageOptions): Promise<void> {
    await this.sendAgentMessage(agentId, text, options);
  }

  async rewindAgent(
    agentId: string,
    messageId: string,
    mode: "conversation" | "files" | "both",
  ): Promise<AgentRewindResponseMessage["payload"]> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.rewind.request",
      requestId,
      agentId,
      messageId,
      mode,
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.rewind.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    });
    if (!payload.ok || payload.agentId !== agentId) {
      throw new Error(payload.error ?? "Agent rewind failed");
    }
    // Acknowledge only the successful response to this live request. A lost
    // reply leaves the Host's fence visible until someone reviews it.
    if (payload.recovery) await this.resolveAgentRewind(agentId, payload.recovery);
    return payload;
  }

  async cancelAgent(agentId: string): Promise<void> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.cancel.request",
      agentId,
      requestId,
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.cancel.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    });
    if (payload.error) {
      throw new Error(payload.error);
    }
  }

  async setAgentMode(
    agentId: string,
    modeId: string,
    options?: { expectedProvider: string },
  ): Promise<AgentProviderNotice | null> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.mode.set.request",
      expectedProvider: options?.expectedProvider,
      agentId,
      modeId,
      requestId,
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.mode.set.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    });
    if (!payload.accepted) {
      throw new Error(payload.error ?? "setAgentMode rejected");
    }
    return payload.notice ?? null;
  }

  async setAgentModel(
    agentId: string,
    modelId: string | null,
    options?: { expectedProvider: string },
  ): Promise<void> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.model.set.request",
      expectedProvider: options?.expectedProvider,
      agentId,
      modelId,
      requestId,
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.model.set.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    });
    if (!payload.accepted) {
      throw new Error(payload.error ?? "setAgentModel rejected");
    }
  }

  async setAgentFeature(
    agentId: string,
    featureId: string,
    value: unknown,
    options?: { expectedProvider: string },
  ): Promise<void> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.feature.set.request",
      expectedProvider: options?.expectedProvider,
      agentId,
      featureId,
      value,
      requestId,
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.feature.set.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    });
    if (!payload.accepted) {
      throw new Error(payload.error ?? "setAgentFeature rejected");
    }
  }

  async setAgentThinkingOption(
    agentId: string,
    thinkingOptionId: string | null,
    options?: { expectedProvider: string },
  ): Promise<AgentProviderNotice | null> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.thinking.set.request",
      expectedProvider: options?.expectedProvider,
      agentId,
      thinkingOptionId,
      requestId,
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.thinking.set.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    });
    if (!payload.accepted) {
      throw new Error(payload.error ?? "setAgentThinkingOption rejected");
    }
    return payload.notice ?? null;
  }

  /**
   * Applies a whole agent-config bundle in one request. Use this instead of
   * chaining the single-field setters when the values belong together so connection
   * interruption and other mutations cannot interleave between steps. A
   * provider rejection can still leave earlier steps applied.
   */
  async applyAgentConfig(
    agentId: string,
    config: AgentConfigApply,
    options?: { expectedProvider: string },
  ): Promise<AgentProviderNotice | null> {
    const requestId = this.createRequestId();
    const message = SessionInboundMessageSchema.parse({
      type: "agent.config.apply.request",
      expectedProvider: options?.expectedProvider,
      agentId,
      config,
      requestId,
    });
    const payload = await this.sendRequest({
      requestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.config.apply.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        return msg.payload;
      },
    });
    if (!payload.accepted) {
      throw new Error(payload.error ?? "applyAgentConfig rejected");
    }
    return payload.notice ?? null;
  }

  async restartServer(reason?: string, requestId?: string): Promise<RestartRequestedStatusPayload> {
    const resolvedRequestId = this.createRequestId(requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "daemon.restart.request",
      ...(reason && reason.trim().length > 0 ? { reason } : {}),
      requestId: resolvedRequestId,
    });
    return this.sendRequest({
      requestId: resolvedRequestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "daemon.restart.response") {
          return null;
        }
        const restarted = RestartRequestedStatusPayloadSchema.safeParse(msg.payload);
        if (!restarted.success) {
          return null;
        }
        if (restarted.data.requestId !== resolvedRequestId) {
          return null;
        }
        return restarted.data;
      },
    });
  }

  async shutdownServer(options?: ShutdownServerOptions): Promise<ShutdownRequestedStatusPayload> {
    const resolvedRequestId = this.createRequestId(options?.requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "daemon.shutdown.request",
      requestId: resolvedRequestId,
    });
    return this.sendRequest({
      requestId: resolvedRequestId,
      message,
      timeout: options?.timeout,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "daemon.shutdown.response") {
          return null;
        }
        const shutdown = ShutdownRequestedStatusPayloadSchema.safeParse(msg.payload);
        if (!shutdown.success) {
          return null;
        }
        if (shutdown.data.requestId !== resolvedRequestId) {
          return null;
        }
        return shutdown.data;
      },
    });
  }

  async getDaemonUpdateState(requestId?: string): Promise<DaemonUpdateState> {
    const resolvedRequestId = this.createRequestId(requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "daemon.update.get_state.request",
      requestId: resolvedRequestId,
    });
    return this.sendRequest({
      requestId: resolvedRequestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        const parsed = DaemonUpdateGetStateResponseSchema.safeParse(msg);
        if (!parsed.success || parsed.data.payload.requestId !== resolvedRequestId) {
          return null;
        }
        return parsed.data.payload.state;
      },
    });
  }

  /**
   * The app doors' "Check for updates": the daemon looks the newest release up and installs what
   * it found only when its own auto-download preference allows it. The caller decides nothing.
   */
  async checkAndInstallDaemonUpdate(
    requestId?: string,
  ): Promise<DaemonUpdateCheckAndInstallResult> {
    const resolvedRequestId = this.createRequestId(requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "daemon.update.check_and_install.request",
      requestId: resolvedRequestId,
    });
    // Limit silence from the daemon independently of the asset's shorter
    // idle timer and retry budget. Connection loss already clears waiters.
    const controller = new AbortController();
    const arm = () =>
      setTimeout(() => controller.abort(new Error("Update response timed out")), 600_000);
    let idle = arm();
    let lastBytes = 0;
    try {
      return await this.sendRequest({
        requestId: resolvedRequestId,
        message,
        timeout: 0,
        signal: controller.signal,
        options: { skipQueue: true },
        select: (msg) => {
          if (
            msg.type === "daemon.update.progress" &&
            msg.payload.requestId === resolvedRequestId
          ) {
            if (msg.payload.downloadedBytes > lastBytes) {
              clearTimeout(idle);
              idle = arm();
            }
            lastBytes = msg.payload.downloadedBytes;
            return null;
          }
          const parsed = DaemonUpdateCheckAndInstallResponseSchema.safeParse(msg);
          if (!parsed.success || parsed.data.payload.requestId !== resolvedRequestId) {
            return null;
          }
          return parsed.data.payload;
        },
      });
    } finally {
      clearTimeout(idle);
    }
  }

  // ============================================================================
  // Git Operations
  // ============================================================================

  async getCheckoutStatus(
    cwd: string,
    options?: { requestId?: string },
  ): Promise<CheckoutStatusPayload> {
    const requestId = options?.requestId;

    if (!requestId) {
      const existing = this.checkoutStatusInFlight.get(cwd);
      if (existing) {
        return existing;
      }
    }

    const resolvedRequestId = this.createRequestId(requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "checkout.get_status.request",
      cwd,
      requestId: resolvedRequestId,
    });

    const responsePromise = this.sendRequest({
      requestId: resolvedRequestId,
      message,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "checkout.get_status.response") {
          return null;
        }
        if (msg.payload.requestId !== resolvedRequestId) {
          return null;
        }
        return msg.payload;
      },
    });

    if (!requestId) {
      this.checkoutStatusInFlight.set(cwd, responsePromise);
      void responsePromise
        .finally(() => {
          if (this.checkoutStatusInFlight.get(cwd) === responsePromise) {
            this.checkoutStatusInFlight.delete(cwd);
          }
        })
        .catch(() => undefined);
    }

    return responsePromise;
  }

  private normalizeCheckoutDiffCompare(compare: CheckoutDiffCompare): CheckoutDiffCompare {
    const ignoreWhitespace = compare.ignoreWhitespace === true;
    if (compare.mode === "uncommitted") {
      return { mode: compare.mode, ...(ignoreWhitespace ? { ignoreWhitespace } : {}) };
    }
    const ref = compare.baseRef;
    const baseRef =
      ref?.startsWith("refs/heads/") || ref?.startsWith("refs/remotes/") ? ref : ref?.trim();
    return {
      mode: compare.mode,
      ...(baseRef ? { baseRef } : {}),
      ...(ignoreWhitespace ? { ignoreWhitespace } : {}),
    };
  }

  async getCheckoutDiff(
    cwd: string,
    compare: CheckoutDiffCompare,
    requestId?: string,
  ): Promise<CheckoutDiffPayload> {
    const oneShotSubscriptionId = `oneshot-checkout-diff:${crypto.randomUUID()}`;
    try {
      const payload = await this.subscribeCheckoutDiff(cwd, compare, {
        subscriptionId: oneShotSubscriptionId,
        requestId,
      });
      return {
        cwd: payload.cwd,
        files: payload.files,
        error: payload.error,
        diffTooLarge: payload.diffTooLarge,
        requestId: payload.requestId,
      };
    } finally {
      try {
        this.unsubscribeCheckoutDiff(oneShotSubscriptionId);
      } catch {
        // Ignore disconnect races during one-shot cleanup.
      }
    }
  }

  async subscribeCheckoutDiff(
    cwd: string,
    compare: CheckoutDiffCompare,
    options?: { subscriptionId?: string; requestId?: string },
  ): Promise<SubscribeCheckoutDiffPayload> {
    const subscriptionId = options?.subscriptionId ?? crypto.randomUUID();
    const normalizedCompare = this.normalizeCheckoutDiffCompare(compare);
    const previousSubscription = this.checkoutDiffSubscriptions.get(subscriptionId) ?? null;
    this.checkoutDiffSubscriptions.set(subscriptionId, {
      cwd,
      compare: normalizedCompare,
    });

    const resolvedRequestId = this.createRequestId(options?.requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "checkout.diff.subscribe.request",
      subscriptionId,
      cwd,
      compare: normalizedCompare,
      requestId: resolvedRequestId,
    });

    try {
      return await this.sendCorrelatedRequest({
        requestId: resolvedRequestId,
        message,
        responseType: "checkout.diff.subscribe.response",
        options: { skipQueue: true },
        selectPayload: (payload) => {
          if (payload.subscriptionId !== subscriptionId) {
            return null;
          }
          return payload;
        },
      });
    } catch (error) {
      if (previousSubscription) {
        this.checkoutDiffSubscriptions.set(subscriptionId, previousSubscription);
      } else {
        this.checkoutDiffSubscriptions.delete(subscriptionId);
      }
      throw error;
    }
  }

  unsubscribeCheckoutDiff(subscriptionId: string): void {
    this.checkoutDiffSubscriptions.delete(subscriptionId);
    this.diffFrames.forget(subscriptionId);
    this.sendSessionMessage({
      type: "checkout.diff.unsubscribe.request",
      subscriptionId,
      requestId: this.createRequestId(),
    });
  }

  async checkoutCommit(
    cwd: string,
    input: { message?: string; addAll?: boolean },
    requestId?: string,
    timeout?: number,
  ): Promise<CheckoutCommitPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.commit.request",
        cwd,
        message: input.message,
        addAll: input.addAll,
      },
      responseType: "checkout.commit.response",
      timeout: timeout ?? CHECKOUT_GIT_METADATA_TIMEOUT_MS,
    });
  }

  async checkoutMerge(
    cwd: string,
    input: { baseRef?: string; strategy?: "merge" | "squash"; requireCleanTarget?: boolean },
    requestId?: string,
  ): Promise<CheckoutMergePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.merge.request",
        cwd,
        baseRef: input.baseRef,
        strategy: input.strategy,
        requireCleanTarget: input.requireCleanTarget,
      },
      responseType: "checkout.merge.response",
      timeout: CHECKOUT_GIT_METADATA_TIMEOUT_MS,
    });
  }

  async checkoutMergeFromBase(
    cwd: string,
    input: { baseRef?: string; requireCleanTarget?: boolean },
    requestId?: string,
  ): Promise<CheckoutMergeFromBasePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.merge_from_base.request",
        cwd,
        baseRef: input.baseRef,
        requireCleanTarget: input.requireCleanTarget,
      },
      responseType: "checkout.merge_from_base.response",
      timeout: CHECKOUT_GIT_METADATA_TIMEOUT_MS,
    });
  }

  async checkoutPull(cwd: string, requestId?: string): Promise<CheckoutPullPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.pull.request",
        cwd,
      },
      responseType: "checkout.pull.response",
    });
  }

  async checkoutPush(cwd: string, requestId?: string): Promise<CheckoutPushPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.push.request",
        cwd,
      },
      responseType: "checkout.push.response",
    });
  }

  async checkoutRefresh(cwd: string, requestId?: string): Promise<CheckoutRefreshPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.refresh.request",
        cwd,
      },
      responseType: "checkout.refresh.response",
    });
  }

  async listCheckoutCommits(
    cwd: string,
    requestId?: string,
  ): Promise<{ baseRef: string | null; commits: CheckoutCommit[] }> {
    const payload =
      await this.sendNamespacedCorrelatedSessionRequest<"checkout.commits.list.response">({
        requestId,
        message: {
          type: "checkout.commits.list.request",
          cwd,
        },
        timeout: 60000,
      });
    if (payload.error) {
      throw new Error(payload.error.message);
    }
    return { baseRef: payload.baseRef, commits: payload.commits };
  }

  async listCheckoutWorktrees(
    cwd: string,
    requestId?: string,
  ): Promise<{ worktrees: CheckoutWorktree[] }> {
    const payload =
      await this.sendNamespacedCorrelatedSessionRequest<"checkout.worktrees.list.response">({
        requestId,
        message: {
          type: "checkout.worktrees.list.request",
          cwd,
        },
        timeout: 60000,
      });
    if (payload.error) {
      throw new Error(payload.error.message);
    }
    return { worktrees: payload.worktrees };
  }

  async getCommitFileDiff(
    cwd: string,
    sha: string,
    path: string,
    requestId?: string,
  ): Promise<{ file: ParsedDiffFile | null }> {
    const payload =
      await this.sendNamespacedCorrelatedSessionRequest<"checkout.commits.file_diff.response">({
        requestId,
        message: {
          type: "checkout.commits.file_diff.request",
          cwd,
          sha,
          path,
        },
        timeout: 60000,
      });
    if (payload.error) {
      throw new Error(payload.error.message);
    }
    return { file: payload.file };
  }

  async checkoutPrCreate(
    cwd: string,
    input: { title?: string; body?: string; baseRef?: string },
    requestId?: string,
    timeout?: number,
  ): Promise<CheckoutPrCreatePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.pr.create.request",
        cwd,
        title: input.title,
        body: input.body,
        baseRef: input.baseRef,
      },
      responseType: "checkout.pr.create.response",
      timeout: timeout ?? CHECKOUT_GIT_METADATA_TIMEOUT_MS,
    });
  }

  async checkoutPrMerge(
    cwd: string,
    input: { method: CheckoutPrMergeMethod },
    requestId?: string,
  ): Promise<CheckoutPrMergePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.pr.merge.request",
        cwd,
        mergeMethod: input.method,
      },
      responseType: "checkout.pr.merge.response",
    });
  }

  async checkoutForgeSetAutoMerge(
    cwd: string,
    input: { enabled: true; method: CheckoutPrMergeMethod } | { enabled: false },
    requestId?: string,
  ): Promise<CheckoutForgeSetAutoMergePayload> {
    return this.sendNamespacedCorrelatedSessionRequest<"checkout.forge.set_auto_merge.response">({
      requestId,
      message: {
        type: "checkout.forge.set_auto_merge.request",
        cwd,
        enabled: input.enabled,
        ...(input.enabled ? { mergeMethod: input.method } : {}),
      },
      timeout: 60000,
    });
  }

  async checkoutForgeGetCheckDetails(
    input: {
      cwd: string;
      repoOwner?: string;
      repoName?: string;
      checkRunId?: number;
      workflowRunId?: number;
      changeRequestNumber?: number;
    },
    requestId?: string,
  ): Promise<CheckoutForgeGetCheckDetailsPayload> {
    return this.sendNamespacedCorrelatedSessionRequest<"checkout.forge.get_check_details.response">(
      {
        requestId,
        message: {
          type: "checkout.forge.get_check_details.request",
          cwd: input.cwd,
          repoOwner: input.repoOwner,
          repoName: input.repoName,
          checkRunId: input.checkRunId,
          workflowRunId: input.workflowRunId,
          changeRequestNumber: input.changeRequestNumber,
        },
        timeout: 60000,
      },
    );
  }

  async checkoutPrStatus(cwd: string, requestId?: string): Promise<CheckoutPrStatusPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.pr.get_status.request",
        cwd,
      },
      responseType: "checkout.pr.get_status.response",
    });
  }

  async pullRequestTimeline(
    input: { cwd: string; prNumber: number; repoOwner: string; repoName: string },
    requestId?: string,
  ): Promise<PullRequestTimelinePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.pr.timeline.get.request",
        cwd: input.cwd,
        prNumber: input.prNumber,
        repoOwner: input.repoOwner,
        repoName: input.repoName,
      },
      responseType: "checkout.pr.timeline.get.response",
    });
  }

  getWorkspaceBase(workspaceId: string, includeRefs: boolean) {
    return this.sendNamespacedCorrelatedSessionRequest<"workspace.base.get.response">({
      message: { type: "workspace.base.get.request", workspaceId, includeRefs },
    });
  }

  setWorkspaceBase(workspaceId: string, baseRef: string) {
    return this.sendNamespacedCorrelatedSessionRequest<"workspace.base.set.response">({
      message: { type: "workspace.base.set.request", workspaceId, baseRef },
      timeout: 10000,
    });
  }

  async checkoutSwitchBranch(
    cwd: string,
    branch: string,
    options?: { create: true; baseRef: string },
    requestId?: string,
  ): Promise<CheckoutSwitchBranchPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.switch_branch.request",
        ...options,
        cwd,
        branch,
      },
      responseType: "checkout.switch_branch.response",
    });
  }

  async renameBranch(input: RenameBranchInput): Promise<RenameBranchResult> {
    return this.sendCorrelatedSessionRequest({
      requestId: input.requestId,
      message: {
        type: "checkout.rename_branch.request",
        cwd: input.cwd,
        branch: input.branch,
      },
      responseType: "checkout.rename_branch.response",
    });
  }

  async stashSave(
    cwd: string,
    options?: { branch?: string },
    requestId?: string,
  ): Promise<StashSavePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.stash.save.request",
        cwd,
        branch: options?.branch,
      },
      responseType: "checkout.stash.save.response",
    });
  }

  async stashPop(cwd: string, stashIndex: number, requestId?: string): Promise<StashPopPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.stash.pop.request",
        cwd,
        stashIndex,
      },
      responseType: "checkout.stash.pop.response",
    });
  }

  async stashList(
    cwd: string,
    options?: { byspaceOnly?: boolean },
    requestId?: string,
  ): Promise<StashListPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.stash.list.request",
        cwd,
        byspaceOnly: options?.byspaceOnly,
      },
      responseType: "checkout.stash.list.response",
    });
  }

  async getBySpaceWorktreeList(
    input: { cwd?: string; repoRoot?: string },
    requestId?: string,
  ): Promise<BySpaceWorktreeListPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "workspace.worktree.list.request",
        cwd: input.cwd,
        repoRoot: input.repoRoot,
      },
      responseType: "workspace.worktree.list.response",
    });
  }

  async archiveBySpaceWorktree(
    input: {
      worktreePath?: string;
      repoRoot?: string;
      branchName?: string;
      workspaceId?: string;
      scope?: "workspace" | "worktree";
      force?: boolean;
    },
    requestId?: string,
  ): Promise<BySpaceWorktreeArchivePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "workspace.worktree.archive.request",
        ...(input.force ? { force: true } : {}),
        worktreePath: input.worktreePath,
        repoRoot: input.repoRoot,
        branchName: input.branchName,
        ...(input.workspaceId !== undefined ? { workspaceId: input.workspaceId } : {}),
        ...(input.scope !== undefined ? { scope: input.scope } : {}),
      },
      responseType: "workspace.worktree.archive.response",
    });
  }

  async createBySpaceWorktree(
    input: CreateBySpaceWorktreeInput,
    requestId?: string,
  ): Promise<CreateBySpaceWorktreePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "workspace.worktree.create.request",
        cwd: input.cwd,
        ...(input.projectId !== undefined ? { projectId: input.projectId } : {}),
        worktreeSlug: input.worktreeSlug,
        ...(input.firstAgentContext !== undefined
          ? { firstAgentContext: normalizeFirstAgentContext(input.firstAgentContext) }
          : {}),
        ...(input.refName !== undefined ? { refName: input.refName } : {}),
        ...(input.action !== undefined ? { action: input.action } : {}),
        ...(input.checkoutSource !== undefined ? { checkoutSource: input.checkoutSource } : {}),
      },
      responseType: "workspace.worktree.create.response",
    });
  }

  async createWorkspace(
    input: {
      source: WorkspaceCreateRequest["source"];
      firstAgentContext?: WorkspaceCreateRequest["firstAgentContext"];
    },
    requestId?: string,
  ): Promise<WorkspaceCreatePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "workspace.create.request",
        source: input.source,
        ...(input.firstAgentContext !== undefined
          ? { firstAgentContext: normalizeFirstAgentContext(input.firstAgentContext) }
          : {}),
      },
      responseType: "workspace.create.response",
    });
  }

  async validateBranch(
    options: { cwd: string; branchName: string },
    requestId?: string,
  ): Promise<ValidateBranchPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.validate_branch.request",
        cwd: options.cwd,
        branchName: options.branchName,
      },
      responseType: "checkout.validate_branch.response",
    });
  }

  async getBranchSuggestions(
    options: { cwd: string; query?: string; limit?: number },
    requestId?: string,
  ): Promise<BranchSuggestionsPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "checkout.suggest_branches.request",
        cwd: options.cwd,
        query: options.query,
        limit: options.limit,
      },
      responseType: "checkout.suggest_branches.response",
    });
  }

  async searchForge(
    options: { cwd: string; query: string; limit?: number; kinds?: ForgeSearchRequest["kinds"] },
    requestId?: string,
  ): Promise<ForgeSearchPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "forge.search.request",
        cwd: options.cwd,
        query: options.query,
        limit: options.limit,
        kinds: options.kinds,
      },
      responseType: "forge.search.response",
      timeout: 15000,
    });
  }

  async getDirectorySuggestions(
    options: {
      query: string;
      limit?: number;
      cwd?: string;
      includeFiles?: boolean;
      includeDirectories?: boolean;
      matchMode?: "fuzzy" | "suffix";
    },
    requestId?: string,
  ): Promise<DirectorySuggestionsPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "project.directory.suggest.request",
        query: options.query,
        cwd: options.cwd,
        includeFiles: options.includeFiles,
        includeDirectories: options.includeDirectories,
        matchMode: options.matchMode,
        limit: options.limit,
      },
      responseType: "project.directory.suggest.response",
      // Home-tree scans on large home dirs can take several seconds; don't cut
      // the suggestion request off early (it would surface as an empty list).
    });
  }

  // ============================================================================
  // File Explorer
  // ============================================================================

  private async requestFileExplorer({
    requestId,
    ...input
  }: FileExplorerInput): Promise<FileExplorerPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "file.explorer.request", ...input },
      responseType: "file.explorer.response",
      timeout: input.readWindow ? 300_000 : undefined,
    });
  }

  async listDirectory(
    cwd: string,
    path: string,
    requestId?: string,
  ): Promise<FileExplorerDirectoryPayload> {
    const payload = await this.requestFileExplorer({ cwd, path, mode: "list", requestId });
    if (payload.error) {
      throw new Error(payload.error);
    }
    if (!payload.directory) {
      throw new Error("Directory listing unavailable.");
    }
    return payload.directory;
  }

  async readImage(input: ImageReadInput): Promise<ImageReadResult> {
    const { ifImageDigest } = input;
    const payload = await this.requestFileExplorer({ ...input, mode: "file" });
    if (payload.error) throw new Error(payload.error);
    const file = payload.file;
    if (!file) throw new Error("File unavailable.");
    if (file.kind === "image" && file.encoding === "none") {
      if (!ifImageDigest || file.imageDigest !== ifImageDigest)
        throw new Error("Invalid image revision.");
      return { kind: "unchanged", imageDigest: ifImageDigest };
    }
    return explorerFileToBytes(file);
  }

  async readFile(
    cwd: string,
    path: string,
    requestId?: string,
    maxBytes?: number,
    options?: FileReadOptions,
  ): Promise<FileReadResult> {
    const id = this.createRequestId(requestId);
    const { signal, image } = options ?? {};
    signal?.throwIfAborted();
    if (this.pendingBinaryFileReads.has(id)) throw new Error("File request already pending");
    const limit = Math.min(maxBytes ?? maxFileRead, maxFileRead);
    this.pendingBinaryFileReads.set(id, { cwd, path, maxBytes: limit });
    const abort = () => this.rejectWaitersForRequestId(id, new Error("File read cancelled"));
    signal?.addEventListener("abort", abort, { once: true });
    const transport = this.transport;
    try {
      const payload = await this.requestFileExplorer({
        cwd,
        path,
        mode: "file",
        requestId: id,
        acceptBinary: true,
        readWindow: true,
        maxBytes,
        ifImageDigest: image?.digest,
      });
      if (payload.error) throw new Error(payload.error);
      if (payload.cwd !== cwd || payload.mode !== "file" || this.activeBinaryFileTransfers.has(id))
        throw new Error("Unexpected file response");
      const result =
        this.completedBinaryFileReads.get(id) ?? this.inlineFileRead(payload, path, image);
      const verified = await verifyFileRead(result, limit);
      signal?.throwIfAborted();
      if (transport !== this.transport) throw new Error("Connection lost");
      return verified;
    } catch (error) {
      if (transport === this.transport) this.cancelFileRead(id);
      throw error;
    } finally {
      signal?.removeEventListener("abort", abort);
      this.pendingBinaryFileReads.delete(id);
      this.activeBinaryFileTransfers.delete(id);
      this.completedBinaryFileReads.delete(id);
    }
  }

  private inlineFileRead(
    payload: FileExplorerPayload,
    path: string,
    image?: FileReadOptions["image"],
  ): FileReadResult {
    const file = payload.file;
    if (!file || file.path !== payload.path || !matchesReadPath(payload.cwd, path, file.path))
      throw new Error("File unavailable.");
    const result = explorerFileToBytes(file);
    if (file.kind === "image" && file.encoding === "none") {
      if (!image || file.imageDigest !== image.digest) throw new Error("Invalid image revision");
      return { ...result, bytes: image.bytes };
    }
    return result;
  }

  private cancelFileRead(id: string): void {
    try {
      this.sendBinaryFrame(encodeFileReadProgress(id, 0));
    } catch {
      // Disconnect also cancels the server-side read.
    }
  }

  async subscribeFile(
    input: { cwd: string; path: string },
    onUpdate: (version: FileVersion) => void,
  ): Promise<{ initial: FileVersion; unsubscribe: () => void }> {
    const subscriptionId = this.createRequestId();
    this.fileSubscriptions.set(subscriptionId, { ...input, onUpdate });
    try {
      const payload = await this.sendCorrelatedSessionRequest({
        message: {
          type: "fs.file.subscribe.request",
          cwd: input.cwd,
          path: input.path,
          subscriptionId,
        },
        responseType: "fs.file.subscribe.response",
      });
      return {
        initial: payload.initial,
        unsubscribe: () => {
          if (!this.fileSubscriptions.delete(subscriptionId)) return;
          void this.sendCorrelatedSessionRequest({
            message: { type: "fs.file.unsubscribe.request", subscriptionId },
            responseType: "fs.file.unsubscribe.response",
          }).catch(() => undefined);
        },
      };
    } catch (error) {
      this.fileSubscriptions.delete(subscriptionId);
      throw error;
    }
  }

  async writeFile(input: {
    cwd: string;
    path: string;
    content: string;
    expectedModifiedAt: string;
    expectedRevision?: string;
  }): Promise<FileWriteResult> {
    const payload = await this.sendCorrelatedSessionRequest({
      message: { type: "fs.file.write.request", ...input },
      responseType: "fs.file.write.response",
    });
    return payload.result;
  }

  async createFileEntry(input: {
    cwd: string;
    parentPath: string;
    name: string;
    kind: "file" | "directory";
  }): Promise<CorrelatedResponsePayload<"fs.entry.create.response">> {
    return this.sendNamespacedCorrelatedSessionRequest<"fs.entry.create.response">({
      message: { type: "fs.entry.create.request", ...input },
    });
  }

  async renameFileEntry(input: {
    cwd: string;
    path: string;
    name: string;
  }): Promise<CorrelatedResponsePayload<"fs.entry.rename.response">> {
    return this.sendNamespacedCorrelatedSessionRequest<"fs.entry.rename.response">({
      message: { type: "fs.entry.rename.request", ...input },
    });
  }

  async duplicateFileEntry(input: {
    cwd: string;
    path: string;
  }): Promise<CorrelatedResponsePayload<"fs.entry.duplicate.response">> {
    return this.sendNamespacedCorrelatedSessionRequest<"fs.entry.duplicate.response">({
      message: { type: "fs.entry.duplicate.request", ...input },
    });
  }

  async deleteFileEntry(input: {
    cwd: string;
    path: string;
  }): Promise<CorrelatedResponsePayload<"fs.entry.delete.response">> {
    return this.sendNamespacedCorrelatedSessionRequest<"fs.entry.delete.response">({
      message: { type: "fs.entry.delete.request", ...input },
    });
  }

  async checkoutDiscardChanges(
    cwd: string,
    input: { paths: string[] },
  ): Promise<CorrelatedResponsePayload<"checkout.discard_changes.response">> {
    return this.sendNamespacedCorrelatedSessionRequest<"checkout.discard_changes.response">({
      message: { type: "checkout.discard_changes.request", cwd, paths: input.paths },
    });
  }

  async uploadFile(input: FileUploadInput): Promise<FileUploadResult> {
    const originalTransport = this.transport;
    if (!this.isConnected || !originalTransport) throw new Error("Transport not connected");
    try {
      return await this.uploadFileOnce(input);
    } catch (error) {
      // Transfer frames are socket-local. Replay the original bytes from the
      // beginning with a fresh transfer ID, never a partial or stale file.
      if (input.requestId || error instanceof DaemonRpcError || !this.shouldReconnect) throw error;
      if (this.isConnected) {
        if (this.transport === originalTransport) throw error;
        return this.uploadFileOnce(input);
      }
      await new Promise<void>((resolve, reject) => {
        const timeout = setTimeout(() => {
          unsubscribe();
          reject(error);
        }, 30_000);
        const unsubscribe = this.subscribeConnectionStatus(({ status }) => {
          if (status !== "connected") return;
          clearTimeout(timeout);
          unsubscribe();
          resolve();
        });
      });
      return this.uploadFileOnce(input);
    }
  }

  private async uploadFileOnce(input: FileUploadInput): Promise<FileUploadResult> {
    const bytes = asUint8Array(input.bytes);
    if (!bytes) {
      throw new Error("File bytes are required.");
    }
    const resolvedRequestId = this.createRequestId(input.requestId);
    const modifiedAt = input.modifiedAt ?? new Date().toISOString();
    const responsePromise = this.sendCorrelatedRequest({
      requestId: resolvedRequestId,
      message: {
        type: "file.upload.request",
        fileName: input.fileName,
        mimeType: input.mimeType,
        size: bytes.byteLength,
        modifiedAt,
        requestId: resolvedRequestId,
      },
      responseType: "file.upload.response",
      options: { skipQueue: true },
    });

    try {
      this.sendBinaryFrame(
        encodeFileTransferFrame({
          opcode: FileTransferOpcode.FileBegin,
          requestId: resolvedRequestId,
          metadata: {
            mime: input.mimeType,
            size: bytes.byteLength,
            encoding: "binary",
            modifiedAt,
            fileName: input.fileName,
          },
        }),
      );

      const chunkSize = input.chunkSize ?? 1024 * 1024;
      for (let offset = 0; offset < bytes.byteLength; offset += chunkSize) {
        this.sendBinaryFrame(
          encodeFileTransferFrame({
            opcode: FileTransferOpcode.FileChunk,
            requestId: resolvedRequestId,
            payload: bytes.subarray(offset, Math.min(offset + chunkSize, bytes.byteLength)),
          }),
        );
      }

      this.sendBinaryFrame(
        encodeFileTransferFrame({
          opcode: FileTransferOpcode.FileEnd,
          requestId: resolvedRequestId,
        }),
      );
    } catch (error) {
      // A synchronous binary write can fail before we await the metadata reply.
      void responsePromise.catch(() => undefined);
      throw error;
    }

    return responsePromise;
  }

  async requestDownloadToken(
    cwd: string,
    path: string,
    requestId?: string,
  ): Promise<FileDownloadTokenPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "file.download_token.request",
        cwd,
        path,
      },
      responseType: "file.download_token.response",
    });
  }

  async getProjectIcon(
    projectId: string,
    requestId?: string,
  ): Promise<ProjectIconGetResponse["payload"]> {
    return this.sendNamespacedCorrelatedSessionRequest<"project.icon.get.response">({
      requestId,
      message: { type: "project.icon.get.request", projectId },
    });
  }

  // ============================================================================
  // Provider Models / Commands
  // ============================================================================

  async inspectProviderInstallation(options: ProviderInstallationInspectOptions) {
    return this.sendNamespacedCorrelatedSessionRequest<"provider.installation.inspect.response">({
      message: {
        type: "provider.installation.inspect.request",
        provider: options.provider,
        refresh: options.refresh ?? false,
      },
    });
  }

  async checkProviderInstallation(options: ProviderInstallationInspectOptions) {
    return this.sendNamespacedCorrelatedSessionRequest<"provider.installation.check.response">({
      message: {
        type: "provider.installation.check.request",
        provider: options.provider,
        refresh: options.refresh ?? false,
      },
    });
  }

  async updateProviderInstallation(provider: string) {
    return this.sendNamespacedCorrelatedSessionRequest<"provider.installation.update.response">({
      message: { type: "provider.installation.update.request", provider },
    });
  }

  async getProviderInstallationUpdate(provider: string) {
    return this.sendNamespacedCorrelatedSessionRequest<"provider.installation.get_update.response">(
      {
        message: { type: "provider.installation.get_update.request", provider },
      },
    );
  }

  async cancelProviderInstallationUpdate(provider: string, operationId: string) {
    return this.sendNamespacedCorrelatedSessionRequest<"provider.installation.cancel_update.response">(
      {
        message: { type: "provider.installation.cancel_update.request", provider, operationId },
      },
    );
  }

  async listProviderAccountUsage(
    options: { sourceId?: string; refresh?: boolean; requestId?: string } = {},
  ): Promise<ProviderUsageListPayload> {
    return this.sendNamespacedCorrelatedSessionRequest({
      requestId: options.requestId,
      message: {
        type: "provider.usage.list.request",
        sourceId: options.sourceId,
        refresh: options.refresh,
      },
    });
  }

  async listProviderModels(
    provider: AgentProvider,
    options?: { cwd?: string; requestId?: string },
  ): Promise<ListProviderModelsPayload> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "provider.models.list.request",
        provider,
        cwd: options?.cwd,
      },
      responseType: "provider.models.list.response",
      // Provider SDK cold starts (especially model discovery) can exceed 60s.
      timeout: 90000,
    });
    return payload;
  }

  async listProviderModes(
    provider: AgentProvider,
    options?: { cwd?: string; requestId?: string },
  ): Promise<ListProviderModesPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "provider.modes.list.request",
        provider,
        cwd: options?.cwd,
      },
      responseType: "provider.modes.list.response",
      timeout: 90000,
    });
  }

  async listProviderFeatures(
    draftConfig: ListCommandsDraftConfig,
    options?: { requestId?: string },
  ): Promise<ListProviderFeaturesPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "provider.features.list.request",
        draftConfig,
      },
      responseType: "provider.features.list.response",
      timeout: 90000,
    });
  }

  async listAvailableProviders(options?: {
    requestId?: string;
  }): Promise<ListAvailableProvidersPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "provider.availability.list.request",
      },
      responseType: "provider.availability.list.response",
    });
  }

  async getProvidersSnapshot(options?: {
    cwd?: string;
    ifNoneMatch?: string;
    requestId?: string;
  }): Promise<GetProvidersSnapshotPayload> {
    const payload = await this.requestProvidersSnapshot(options);
    return normalizeProvidersSnapshotPayload(payload, this.config.providerSnapshots !== "wire");
  }

  private requestProvidersSnapshot(options?: {
    cwd?: string;
    ifNoneMatch?: string;
    requestId?: string;
  }): Promise<GetProvidersSnapshotPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "provider.snapshot.get.request",
        cwd: options?.cwd,
        ifNoneMatch: options?.ifNoneMatch,
      },
      responseType: "provider.snapshot.get.response",
    });
  }

  async getDaemonConfig(
    requestId?: string,
  ): Promise<{ requestId: string; config: MutableDaemonConfig }> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "daemon.config.get.request",
      },
      responseType: "daemon.config.get.response",
    });
  }

  async setTailscaleEnabled(
    enabled: boolean,
    confirmed = false,
    requestId?: string,
  ): Promise<DaemonTailscaleSetResponse["payload"]> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "daemon.tailscale.set.request",
        enabled,
        confirmed,
      },
      responseType: "daemon.tailscale.set.response",
    });
  }

  async getDaemonStatus(options?: DaemonStatusOptions): Promise<DaemonStatusPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "daemon.get_status.request",
        ...(options?.includeProviders !== undefined
          ? { includeProviders: options.includeProviders }
          : {}),
        ...(options?.forceRefresh !== undefined ? { forceRefresh: options.forceRefresh } : {}),
      },
      responseType: "daemon.get_status.response",
      timeout: options?.timeout,
    });
  }

  async getDaemonPairingOffer(
    options?: DaemonPairingOfferOptions,
  ): Promise<DaemonPairingOfferPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "daemon.get_pairing_offer.request",
      },
      responseType: "daemon.get_pairing_offer.response",
      timeout: options?.timeout,
    });
  }

  async setDaemonPassword(
    input: SetDaemonPasswordInput,
    requestId?: string,
  ): Promise<SetDaemonPasswordResult> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "daemon.auth.password.set.request",
        password: input.password,
        ...(input.currentPassword !== undefined ? { currentPassword: input.currentPassword } : {}),
      },
      responseType: "daemon.auth.password.set.response",
    });
  }

  async listConnectedClients(
    options?: DaemonClientsListOptions,
  ): Promise<DaemonClientsListPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "daemon.clients.list.request",
        ...(options?.observe !== undefined ? { observe: options.observe } : {}),
        ...(options?.includeInternal !== undefined
          ? { includeInternal: options.includeInternal }
          : {}),
      },
      responseType: "daemon.clients.list.response",
      timeout: options?.timeout,
    });
  }

  async getAccessStatus(requestId?: string): Promise<AccessStatusPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "access.status.get.request" },
      responseType: "access.status.get.response",
    });
  }

  async setAccessPolicy(
    input: { mode?: "open" | "protected"; relayRequiresAuth?: boolean },
    requestId?: string,
  ): Promise<AccessPolicyResult> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "access.policy.set.request",
        ...(input.mode !== undefined ? { mode: input.mode } : {}),
        ...(input.relayRequiresAuth !== undefined
          ? { relayRequiresAuth: input.relayRequiresAuth }
          : {}),
      },
      responseType: "access.policy.set.response",
    });
  }

  async listAccessAccounts(options?: {
    observe?: boolean;
    requestId?: string;
  }): Promise<AccessAccountsPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "access.accounts.list.request",
        ...(options?.observe !== undefined ? { observe: options.observe } : {}),
      },
      responseType: "access.accounts.list.response",
    });
  }

  async createAccessInvitation(
    input: AccessInvitationCreateInput,
    requestId?: string,
  ): Promise<{ invitation: AccessInvitationSummary; token: string }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "access.invitation.create.request",
        targetKind: input.targetKind,
        ...(input.targetAccountId !== undefined ? { targetAccountId: input.targetAccountId } : {}),
        ...(input.targetLabel !== undefined ? { targetLabel: input.targetLabel } : {}),
        ...(input.targetPermissions !== undefined
          ? { targetPermissions: input.targetPermissions }
          : {}),
        ...(input.expiresInMs !== undefined ? { expiresInMs: input.expiresInMs } : {}),
      },
      responseType: "access.invitation.create.response",
    });
    return { invitation: payload.invitation, token: payload.token };
  }

  async listAccessInvitations(
    requestId?: string,
  ): Promise<{ invitations: AccessInvitationSummary[] }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "access.invitation.list.request" },
      responseType: "access.invitation.list.response",
    });
    return { invitations: payload.invitations };
  }

  async revokeAccessInvitation(
    invitationId: string,
    requestId?: string,
  ): Promise<{ invitationId: string; revoked: boolean }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "access.invitation.revoke.request", invitationId },
      responseType: "access.invitation.revoke.response",
    });
    return { invitationId: payload.invitationId, revoked: payload.revoked };
  }

  async updateAccessAccount(
    input: AccessAccountUpdate,
    requestId?: string,
  ): Promise<AccessAccountEntry> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "access.account.update.request",
        ...(input.accountId !== undefined ? { accountId: input.accountId } : {}),
        ...(input.label !== undefined ? { label: input.label } : {}),
        ...(input.permissions !== undefined ? { permissions: input.permissions } : {}),
        ...(input.metadata !== undefined ? { metadata: input.metadata } : {}),
      },
      responseType: "access.account.update.response",
    });
    return payload.account;
  }

  async setAccessAccountAvatar(
    input: { accountId?: string; source: { type: "default" } | { type: "upload"; data: string } },
    requestId?: string,
  ): Promise<{ accountId: string; avatarRevision: string | null }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "access.account.avatar.set.request",
        ...(input.accountId !== undefined ? { accountId: input.accountId } : {}),
        source: input.source,
      },
      responseType: "access.account.avatar.set.response",
    });
    return { accountId: payload.accountId, avatarRevision: payload.avatarRevision };
  }

  async getAccessAccountAvatar(
    accountId: string,
    requestId?: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "access.account.avatar.get.response" }>["payload"]
  > {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "access.account.avatar.get.request", accountId },
      responseType: "access.account.avatar.get.response",
    });
  }

  async revokeAccessAccount(
    accountId: string,
    requestId?: string,
  ): Promise<{ accountId: string; revoked: boolean }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "access.account.revoke.request", accountId },
      responseType: "access.account.revoke.response",
    });
    return { accountId: payload.accountId, revoked: payload.revoked };
  }

  async upsertExternalAccessAccount(
    input: {
      provider: string;
      subject: string;
      label: string;
      service?: boolean;
      permissions: string[];
      metadata?: Record<string, unknown>;
      allowReactivate?: boolean;
    },
    requestId?: string,
  ): Promise<AccessAccountEntry> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "access.account.upsert_external.request",
        provider: input.provider,
        subject: input.subject,
        label: input.label,
        permissions: input.permissions,
        ...(input.service !== undefined ? { service: input.service } : {}),
        ...(input.metadata !== undefined ? { metadata: input.metadata } : {}),
        ...(input.allowReactivate !== undefined ? { allowReactivate: input.allowReactivate } : {}),
      },
      responseType: "access.account.upsert_external.response",
    });
    return payload.account;
  }

  async revokeAccessCredential(
    credentialId: string,
    requestId?: string,
  ): Promise<{ credentialId: string; revoked: boolean }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "access.credential.revoke.request", credentialId },
      responseType: "access.credential.revoke.response",
    });
    return { credentialId: payload.credentialId, revoked: payload.revoked };
  }

  async evictAccessSession(
    input: { sessionId?: string; accountId?: string },
    requestId?: string,
  ): Promise<{ evicted: number }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "access.session.evict.request",
        ...(input.sessionId !== undefined ? { sessionId: input.sessionId } : {}),
        ...(input.accountId !== undefined ? { accountId: input.accountId } : {}),
      },
      responseType: "access.session.evict.response",
    });
    return { evicted: payload.evicted };
  }

  async setAccessSessionScope(
    input: { sessionId: string; scope: SessionScope | null },
    requestId?: string,
  ): Promise<{ sessionId: string; updated: boolean; scope: SessionScope | null }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "access.session.set_scope.request",
        sessionId: input.sessionId,
        scope: input.scope,
      },
      responseType: "access.session.set_scope.response",
    });
    return { sessionId: payload.sessionId, updated: payload.updated, scope: payload.scope };
  }

  async collectDiagnostics(requestId?: string): Promise<DiagnosticsPayload> {
    return this.sendNamespacedCorrelatedSessionRequest({
      requestId,
      message: {
        type: "diagnostics.request",
      },
    });
  }

  async patchDaemonConfig(
    config: MutableDaemonConfigPatch,
    requestId?: string,
    options?: ConfigWriteOptions,
  ): Promise<{ requestId: string; config: MutableDaemonConfig }> {
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "daemon.config.set.request",
        config,
        ...options,
      },
      responseType: "daemon.config.set.response",
    });
    // A refused write answers with the unchanged config plus the daemon's reason, so without this
    // the caller reads a rejection as a save.
    if (payload.error) {
      throw new DaemonRpcError({ requestId: payload.requestId, error: payload.error });
    }
    return payload;
  }

  async readProjectConfig(repoRoot: string, requestId?: string): Promise<ReadProjectConfigPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "project.config.read.request",
        repoRoot,
      },
      responseType: "project.config.read.response",
    });
  }

  async writeProjectConfig(input: WriteProjectConfigInput): Promise<WriteProjectConfigPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: input.requestId,
      message: {
        type: "project.config.write.request",
        repoRoot: input.repoRoot,
        config: input.config,
        expectedRevision: input.expectedRevision,
      },
      responseType: "project.config.write.response",
    });
  }

  async refreshProvidersSnapshot(options?: {
    cwd?: string;
    providers?: AgentProvider[];
    requestId?: string;
  }): Promise<RefreshProvidersSnapshotPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "provider.snapshot.refresh.request",
        cwd: options?.cwd,
        providers: options?.providers,
      },
      responseType: "provider.snapshot.refresh.response",
      timeout: 120000,
    });
  }

  async getProviderDiagnostic(
    provider: AgentProvider,
    options?: { requestId?: string },
  ): Promise<ProviderDiagnosticPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options?.requestId,
      message: {
        type: "provider.diagnostic.get.request",
        provider,
      },
      responseType: "provider.diagnostic.get.response",
      timeout: 180000,
    });
  }

  async listCommands(options: ListCommandsOptions): Promise<ListCommandsPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options.requestId,
      message: {
        type: "agent.commands.list.request",
        agentId: options.agentId,
        ...(options.draftConfig ? { draftConfig: options.draftConfig } : {}),
      },
      responseType: "agent.commands.list.response",
    });
  }

  // ============================================================================
  // Permissions
  // ============================================================================

  async respondToPermission(
    agentId: string,
    requestId: string,
    response: AgentPermissionResponse,
  ): Promise<void> {
    this.sendSessionMessage({
      type: "agent.permission.respond.request",
      agentId,
      requestId,
      response,
    });
  }

  async respondToPermissionAndWait(
    agentId: string,
    requestId: string,
    response: AgentPermissionResponse,
    timeout = 15000,
  ): Promise<void> {
    const message = SessionInboundMessageSchema.parse({
      type: "agent.permission.respond.request",
      agentId,
      requestId,
      response,
    });
    await this.sendRequest({
      requestId,
      message,
      timeout,
      options: { skipQueue: true },
      select: (msg) => {
        if (msg.type !== "agent.permission.respond.response") {
          return null;
        }
        if (msg.payload.requestId !== requestId) {
          return null;
        }
        if (msg.payload.agentId !== agentId) {
          return null;
        }
        return msg.payload;
      },
    });
  }

  // ============================================================================
  // Waiting / Streaming Helpers
  // ============================================================================

  async waitForAgentUpsert(
    agentId: string,
    predicate: (snapshot: AgentSnapshotPayload) => boolean,
    timeout = 60000,
  ): Promise<AgentSnapshotPayload> {
    const deadline = Date.now() + timeout;
    const remainingTimeoutMs = () => Math.max(1, deadline - Date.now());
    const timeoutError = () => new Error(`Timed out waiting for agent ${agentId}`);
    const fetchAgentWithinDeadline = () =>
      this.fetchAgent({ agentId, timeout: remainingTimeoutMs() }).catch(() => null);

    const initialResult = await fetchAgentWithinDeadline();
    if (initialResult && predicate(initialResult.agent)) {
      return initialResult.agent;
    }
    if (Date.now() >= deadline) {
      throw timeoutError();
    }

    return await new Promise<AgentSnapshotPayload>((resolve, reject) => {
      let settled = false;
      let pollInFlight = false;
      let pollTimer: ReturnType<typeof setInterval> | null = null;
      let timeoutTimer: ReturnType<typeof setTimeout> | null = null;
      let unsubscribe: (() => void) | null = null;

      const finish = (
        result: { kind: "ok"; snapshot: AgentSnapshotPayload } | { kind: "error"; error: Error },
      ) => {
        if (settled) {
          return;
        }
        settled = true;
        if (timeoutTimer) {
          clearTimeout(timeoutTimer);
          timeoutTimer = null;
        }
        if (pollTimer) {
          clearInterval(pollTimer);
          pollTimer = null;
        }
        if (unsubscribe) {
          unsubscribe();
          unsubscribe = null;
        }
        if (result.kind === "ok") {
          resolve(result.snapshot);
          return;
        }
        reject(result.error);
      };

      const maybeResolve = (snapshot: AgentSnapshotPayload | null) => {
        if (!snapshot) {
          return false;
        }
        if (!predicate(snapshot)) {
          return false;
        }
        finish({ kind: "ok", snapshot });
        return true;
      };

      const poll = async () => {
        if (settled || pollInFlight) {
          return;
        }
        pollInFlight = true;
        try {
          const result = await fetchAgentWithinDeadline();
          maybeResolve(result?.agent ?? null);
        } finally {
          pollInFlight = false;
        }
      };

      unsubscribe = this.on("agent_update", (message) => {
        if (settled) {
          return;
        }
        if (message.payload.kind !== "upsert") {
          return;
        }
        const snapshot = message.payload.agent;
        if (snapshot.id !== agentId) {
          return;
        }
        maybeResolve(snapshot);
      });

      const remaining = Math.max(1, deadline - Date.now());
      timeoutTimer = setTimeout(() => {
        finish({
          kind: "error",
          error: timeoutError(),
        });
      }, remaining);

      pollTimer = setInterval(() => {
        void poll();
      }, 250);
      void poll();
    });
  }

  async waitForFinish(
    agentId: string,
    timeout = 60000,
    signal?: AbortSignal,
  ): Promise<WaitForFinishResult> {
    const requestId = this.createRequestId();
    const hasTimeout = Number.isFinite(timeout) && timeout > 0;
    const message = SessionInboundMessageSchema.parse({
      type: "agent.wait_for_finish.request",
      requestId,
      agentId,
      ...(hasTimeout ? { timeoutMs: timeout } : {}),
    });
    const payload = await this.sendCorrelatedRequest({
      requestId,
      message,
      responseType: "agent.wait_for_finish.response",
      signal,
      timeout: hasTimeout ? timeout + 5000 : 0,
      options: { skipQueue: true },
    });
    return {
      status: payload.status,
      final: payload.final,
      error: payload.error,
      lastMessage: payload.lastMessage,
    };
  }

  // ============================================================================
  // Terminals
  // ============================================================================

  subscribeTerminals(input: { cwd: string; workspaceId?: string }): void {
    this.terminalDirectorySubscriptions.set(terminalSubscriptionKey(input.cwd, input.workspaceId), {
      cwd: input.cwd,
      workspaceId: input.workspaceId,
    });
    if (!this.transport || this.connectionState.status !== "connected") {
      return;
    }
    this.sendSessionMessage({
      type: "terminal.list.subscribe.request",
      cwd: input.cwd,
      ...(input.workspaceId !== undefined ? { workspaceId: input.workspaceId } : {}),
      requestId: this.createRequestId(),
    });
  }

  unsubscribeTerminals(input: { cwd: string; workspaceId?: string }): void {
    this.terminalDirectorySubscriptions.delete(
      terminalSubscriptionKey(input.cwd, input.workspaceId),
    );
    if (!this.transport || this.connectionState.status !== "connected") {
      return;
    }
    this.sendSessionMessage({
      type: "terminal.list.unsubscribe.request",
      cwd: input.cwd,
      ...(input.workspaceId !== undefined ? { workspaceId: input.workspaceId } : {}),
      requestId: this.createRequestId(),
    });
  }

  async listTerminals(
    cwd?: string,
    requestId?: string,
    options?: { workspaceId?: string },
  ): Promise<ListTerminalsPayload> {
    const resolvedRequestId = this.createRequestId(requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "terminal.list.request",
      ...(cwd === undefined ? {} : { cwd }),
      ...(options?.workspaceId !== undefined ? { workspaceId: options.workspaceId } : {}),
      requestId: resolvedRequestId,
    });
    return this.sendCorrelatedRequest({
      requestId: resolvedRequestId,
      message,
      responseType: "terminal.list.response",
      options: { skipQueue: true },
    });
  }

  async createTerminal(
    cwd: string,
    name?: string,
    requestId?: string,
    options?: {
      agentId?: string;
      command?: string;
      args?: string[];
      workspaceId?: string;
      size?: { rows: number; cols: number };
      defaultColors?: CreateTerminalRequest["defaultColors"];
    },
  ): Promise<CreateTerminalPayload> {
    const resolvedRequestId = this.createRequestId(requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "terminal.create.request",
      cwd,
      name,
      agentId: options?.agentId,
      command: options?.command,
      args: options?.args,
      ...(options?.workspaceId !== undefined ? { workspaceId: options.workspaceId } : {}),
      ...(options?.size !== undefined ? { size: options.size } : {}),
      ...(options?.defaultColors ? { defaultColors: options.defaultColors } : {}),
      requestId: resolvedRequestId,
    });
    return this.sendCorrelatedRequest({
      requestId: resolvedRequestId,
      message,
      responseType: "terminal.create.response",
      options: { skipQueue: true },
    });
  }

  async renameTerminal(input: RenameTerminalInput): Promise<RenameTerminalResult> {
    return this.sendCorrelatedSessionRequest({
      requestId: input.requestId,
      message: {
        type: "terminal.rename.request",
        terminalId: input.terminalId,
        title: input.title,
      },
      responseType: "terminal.rename.response",
    });
  }

  async detectTerminalShells(
    input: DetectTerminalShellsInput = {},
  ): Promise<DetectTerminalShellsResult> {
    return this.sendCorrelatedSessionRequest({
      requestId: input.requestId,
      message: {
        type: "terminal.shell.detect.request",
      },
      responseType: "terminal.shell.detect.response",
    });
  }

  async subscribeTerminal(
    terminalId: string,
    optionsOrRequestId?:
      | { restore?: SubscribeTerminalRequest["restore"]; requestId?: string }
      | string,
  ): Promise<SubscribeTerminalPayload> {
    const restore = typeof optionsOrRequestId === "object" ? optionsOrRequestId.restore : undefined;
    const requestId =
      typeof optionsOrRequestId === "object" ? optionsOrRequestId.requestId : optionsOrRequestId;
    const resolvedRequestId = this.createRequestId(requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "terminal.subscribe.request",
      terminalId,
      requestId: resolvedRequestId,
      ...(restore ? { restore } : {}),
    });
    const payload = await this.sendCorrelatedRequest({
      requestId: resolvedRequestId,
      message,
      responseType: "terminal.subscribe.response",
      options: { skipQueue: true },
    });
    if (payload.error === null) {
      this.terminalStreams.setSlot(terminalId, payload.slot);
    }
    return payload;
  }

  unsubscribeTerminal(terminalId: string): void {
    this.terminalStreams.removeTerminal(terminalId);
    this.sendSessionMessage({
      type: "terminal.unsubscribe.request",
      terminalId,
      requestId: this.createRequestId(),
    });
  }

  // ============================================================================
  sendTerminalInput(terminalId: string, message: TerminalInput["message"]): void {
    const frame = this.terminalStreams.encodeInput(terminalId, message);
    if (frame) {
      if (this.config.trace?.isEnabled()) {
        this.traceInstant("byspace.terminal.app.input-frame", {
          opcode: String(frame[0] ?? 0),
          size: String(Math.max(0, frame.byteLength - 2)),
        });
      }
      this.sendBinaryFrame(frame);
      return;
    }
    this.sendSessionMessage({
      type: "terminal.input.request",
      terminalId,
      message,
      requestId: this.createRequestId(),
    });
  }

  async killTerminal(terminalId: string, requestId?: string): Promise<KillTerminalPayload> {
    const resolvedRequestId = this.createRequestId(requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "terminal.kill.request",
      terminalId,
      requestId: resolvedRequestId,
    });
    return this.sendCorrelatedRequest({
      requestId: resolvedRequestId,
      message,
      responseType: "terminal.kill.response",
      options: { skipQueue: true },
    });
  }

  async closeItems(
    input: { agentIds?: string[]; terminalIds?: string[] },
    requestId?: string,
  ): Promise<CloseItemsPayload> {
    const resolvedRequestId = this.createRequestId(requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "agent.close_items.request",
      agentIds: input.agentIds ?? [],
      terminalIds: input.terminalIds ?? [],
      requestId: resolvedRequestId,
    });
    return this.sendCorrelatedRequest({
      requestId: resolvedRequestId,
      message,
      responseType: "agent.close_items.response",
      options: { skipQueue: true },
    });
  }

  async captureTerminal(
    terminalId: string,
    options?: { start?: number; end?: number; stripAnsi?: boolean },
    requestId?: string,
  ): Promise<CaptureTerminalPayload> {
    const resolvedRequestId = this.createRequestId(requestId);
    const message = SessionInboundMessageSchema.parse({
      type: "terminal.capture.request",
      terminalId,
      ...(options?.start === undefined ? {} : { start: options.start }),
      ...(options?.end === undefined ? {} : { end: options.end }),
      ...(options?.stripAnsi === undefined ? {} : { stripAnsi: options.stripAnsi }),
      requestId: resolvedRequestId,
    });
    return this.sendCorrelatedRequest({
      requestId: resolvedRequestId,
      message,
      responseType: "terminal.capture.response",
      options: { skipQueue: true },
    });
  }

  async scheduleCreate(options: CreateScheduleOptions): Promise<ScheduleCreatePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options.requestId,
      message: {
        type: "schedule.create.request",
        prompt: options.prompt,
        cadence: options.cadence,
        target: options.target,
        ...(options.name ? { name: options.name } : {}),
        ...(typeof options.maxRuns === "number" ? { maxRuns: options.maxRuns } : {}),
        ...(options.expiresAt ? { expiresAt: options.expiresAt } : {}),
        ...(typeof options.runOnCreate === "boolean" ? { runOnCreate: options.runOnCreate } : {}),
      },
      responseType: "schedule.create.response",
    });
  }

  async scheduleList(requestId?: string): Promise<ScheduleListPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "schedule.list.request",
      },
      responseType: "schedule.list.response",
    });
  }

  async scheduleInspect(options: InspectScheduleOptions): Promise<ScheduleInspectPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options.requestId,
      message: {
        type: "schedule.inspect.request",
        scheduleId: options.id,
      },
      responseType: "schedule.inspect.response",
    });
  }

  async scheduleLogs(options: InspectScheduleOptions): Promise<ScheduleLogsPayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options.requestId,
      message: {
        type: "schedule.logs.request",
        scheduleId: options.id,
      },
      responseType: "schedule.logs.response",
    });
  }

  async schedulePause(options: InspectScheduleOptions): Promise<SchedulePausePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options.requestId,
      message: {
        type: "schedule.pause.request",
        scheduleId: options.id,
      },
      responseType: "schedule.pause.response",
    });
  }

  async scheduleResume(options: InspectScheduleOptions): Promise<ScheduleResumePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options.requestId,
      message: {
        type: "schedule.resume.request",
        scheduleId: options.id,
      },
      responseType: "schedule.resume.response",
    });
  }

  async scheduleDelete(options: InspectScheduleOptions): Promise<ScheduleDeletePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options.requestId,
      message: {
        type: "schedule.delete.request",
        scheduleId: options.id,
      },
      responseType: "schedule.delete.response",
    });
  }

  async scheduleRunOnce(options: InspectScheduleOptions): Promise<ScheduleRunOncePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options.requestId,
      message: {
        type: "schedule.run_once.request",
        scheduleId: options.id,
      },
      responseType: "schedule.run_once.response",
    });
  }

  async scheduleUpdate(options: UpdateScheduleOptions): Promise<ScheduleUpdatePayload> {
    return this.sendCorrelatedSessionRequest({
      requestId: options.requestId,
      message: {
        type: "schedule.update.request",
        expectedRevision: options.expectedRevision,
        scheduleId: options.id,
        ...(options.name !== undefined ? { name: options.name } : {}),
        ...(options.prompt !== undefined ? { prompt: options.prompt } : {}),
        ...(options.cadence !== undefined ? { cadence: options.cadence } : {}),
        ...(options.newAgentConfig !== undefined ? { newAgentConfig: options.newAgentConfig } : {}),
        ...(options.maxRuns !== undefined ? { maxRuns: options.maxRuns } : {}),
        ...(options.expiresAt !== undefined ? { expiresAt: options.expiresAt } : {}),
      },
      responseType: "schedule.update.response",
    });
  }

  async getChiefStatus(options?: ChiefGetStatusOptions): Promise<ChiefGetStatusPayload> {
    return this.sendNamespacedCorrelatedSessionRequest<"chief.get_status.response">({
      requestId: options?.requestId,
      message: {
        type: "chief.get_status.request",
      },
    });
  }

  async triggerChief(options: ChiefTriggerOptions): Promise<ChiefTriggerPayload> {
    return this.sendNamespacedCorrelatedSessionRequest<"chief.trigger.response">({
      requestId: options.requestId,
      message: {
        type: "chief.trigger.request",
        action: options.action,
      },
      timeout: 180_000,
    });
  }

  onTerminalStreamEvent(handler: (event: TerminalStreamEvent) => void): () => void {
    return this.terminalStreams.onEvent(handler);
  }

  async waitForTerminalStreamEvent(
    predicate: (event: TerminalStreamEvent) => boolean,
    timeout = 5000,
  ): Promise<TerminalStreamEvent> {
    return new Promise<TerminalStreamEvent>((resolve, reject) => {
      const timeoutHandle = setTimeout(() => {
        unsubscribe();
        reject(new Error(`Timeout waiting for terminal stream event (${timeout}ms)`));
      }, timeout);

      const unsubscribe = this.onTerminalStreamEvent((event) => {
        if (!predicate(event)) {
          return;
        }
        clearTimeout(timeoutHandle);
        unsubscribe();
        resolve(event);
      });
    });
  }

  // ============================================================================
  // Internals
  // ============================================================================

  private createRequestId(requestId?: string): string {
    return requestId ?? crypto.randomUUID();
  }

  getLastServerInfoMessage(): ServerInfoStatusPayload | null {
    return this.lastServerInfoMessage;
  }

  private resolveTransportUrlForAttempt(): string {
    return this.config.url;
  }

  private sendHelloMessage(): void {
    const transport = this.transport;
    if (!transport) {
      this.scheduleReconnect({
        reason: "Transport unavailable before hello",
        event: "HELLO_TRANSPORT_MISSING",
        reasonCode: "transport_error",
      });
      return;
    }
    void this.sendHelloMessageAsync(transport);
  }

  private async sendHelloMessageAsync(
    transport: NonNullable<DaemonConnectionImpl["transport"]>,
  ): Promise<void> {
    try {
      const keyStore = this.config.deviceKeyStore ?? null;
      const keypair = keyStore ? await keyStore.getOrCreateKeypair() : null;
      if (this.transport !== transport) {
        return;
      }
      this.activeDeviceKeypair = keypair;
      this.sentDeviceAuthHello = keypair !== null;
      const password = normalizePassword(this.config.password);
      const auth = password ? { kind: "password" as const, password } : undefined;
      const invite = normalizePassword(this.config.invite);
      const clientInfo = this.config.clientInfo ?? detectBrowserClientInfo();
      const device =
        keypair !== null ? buildHelloDevice(this.config, keypair, clientInfo) : undefined;
      this.sendJsonMessage("hello", "hello", {
        type: "hello",
        clientId: this.config.connectionId,
        clientType: "browser",
        protocolVersion: 1,
        ...(this.config.appVersion ? { appVersion: this.config.appVersion } : {}),
        ...(clientInfo ? { clientInfo } : {}),
        ...(auth ? { auth } : {}),
        ...(invite ? { invite } : {}),
        ...(device ? { device, capabilities: { deviceAuth: true } } : {}),
      });
    } catch (error) {
      if (this.transport !== transport) {
        return;
      }
      const message = error instanceof Error ? error.message : "Failed to send hello message";
      this.lastErrorValue = message;
      this.scheduleReconnect({
        reason: message,
        event: "HELLO_SEND_FAILED",
        reasonCode: "transport_error",
      });
    }
  }

  private resolvePinnedServerId(): string | null {
    const configured = normalizePassword(this.config.serverId);
    if (configured) return configured;
    try {
      const parsed = new URL(this.config.url);
      if (!isRelayClientWebSocketUrl(this.config.url)) return null;
      const raw = parsed.searchParams.get("serverId")?.trim();
      return raw && raw.length > 0 ? raw : null;
    } catch {
      return null;
    }
  }

  private failDeviceAuthHandshake(message: string): void {
    this.shouldReconnect = false;
    this.lastErrorValue = message;
    this.disposeTransport(4401, message);
    this.updateConnectionState(
      { status: "disconnected", reason: message },
      { event: "DAEMON_IDENTITY_MISMATCH", reason: message, reasonCode: "auth_identity_mismatch" },
    );
    this.rejectConnect(new Error(message));
  }

  private handleHelloChallenge(challenge: WSHelloChallengeMessage): void {
    if (!this.sentDeviceAuthHello) {
      return;
    }
    const keypair = this.activeDeviceKeypair;
    if (!keypair) {
      this.failDeviceAuthHandshake("Device keypair unavailable for challenge response");
      return;
    }
    if (!challenge.nonce || !challenge.daemonPublicKeyB64) {
      this.failDeviceAuthHandshake("Invalid device authentication challenge");
      return;
    }
    const pinnedDaemonPublicKeyB64 =
      normalizePassword(this.config.pinnedDaemonPublicKeyB64) ??
      normalizePassword(this.config.e2ee?.daemonPublicKeyB64);
    if (pinnedDaemonPublicKeyB64 && challenge.daemonPublicKeyB64 !== pinnedDaemonPublicKeyB64) {
      this.failDeviceAuthHandshake("Daemon public key mismatch");
      return;
    }
    const pinnedServerId = this.resolvePinnedServerId();
    const challengeServerId = normalizePassword(challenge.serverId);
    if (pinnedServerId && challengeServerId && challengeServerId !== pinnedServerId) {
      this.failDeviceAuthHandshake("Daemon serverId mismatch");
      return;
    }
    const effectiveServerId = challengeServerId ?? pinnedServerId;
    if (!effectiveServerId) {
      this.failDeviceAuthHandshake("Daemon serverId is required for device authentication");
      return;
    }
    try {
      const signatureB64 = signDeviceAuthChallenge({
        privateKeyBytes: keypair.privateKeyBytes,
        serverId: effectiveServerId,
        daemonPublicKeyB64: challenge.daemonPublicKeyB64,
        nonce: challenge.nonce,
      });
      this.sendJsonMessage("hello.proof", "hello.proof", {
        type: "hello.proof",
        alg: "ed25519",
        signatureB64,
      });
    } catch (error) {
      const message = error instanceof Error ? error.message : "Failed to send hello.proof";
      this.disposeTransport(1011, message);
      this.scheduleReconnect({
        reason: message,
        event: "HELLO_PROOF_SEND_FAILED",
        reasonCode: "transport_error",
      });
    }
  }

  private disposeTransport(code = 1001, reason = "Reconnecting"): void {
    this.activeDeviceKeypair = null;
    this.sentDeviceAuthHello = false;
    this.providerSnapshotUpdates.pause();
    this.stopLivenessHeartbeat();
    this.cleanupTransport();
    if (this.transport) {
      try {
        this.transport.close(code, reason);
      } catch {
        // no-op
      }
      this.transport = null;
    }
  }

  private cleanupTransport(): void {
    this.resetConnectTimeout();
    if (this.pendingGenericTransportErrorTimeout) {
      clearTimeout(this.pendingGenericTransportErrorTimeout);
      this.pendingGenericTransportErrorTimeout = null;
    }
    for (const cleanup of this.transportCleanup) {
      try {
        cleanup();
      } catch {
        // no-op
      }
    }
    this.transportCleanup = [];
  }

  private resetConnectTimeout(): void {
    if (!this.connectTimeout) {
      return;
    }
    clearTimeout(this.connectTimeout);
    this.connectTimeout = null;
  }

  private handleTransportMessage(data: unknown): void {
    const rawData =
      data && typeof data === "object" && "data" in data ? (data as { data: unknown }).data : data;

    if (
      typeof Blob !== "undefined" &&
      rawData instanceof Blob &&
      typeof rawData.arrayBuffer === "function"
    ) {
      void rawData
        .arrayBuffer()
        .then((buffer) => {
          this.handleTransportMessage(buffer);
          return;
        })
        .catch(() => {
          // Ignore failed blob decoding and allow reconnect logic to recover.
        });
      return;
    }

    const rawBytes = asUint8Array(rawData);
    const isOpen = this.beginTraceSection(
      "byspace.ws.frame.inbound",
      describeInboundTransportFrame(rawData, rawBytes),
    );
    try {
      if (rawBytes && this.tryHandleBinaryFrame(rawBytes)) {
        return;
      }
      const payload = decodeMessageData(rawData);
      if (!payload) {
        return;
      }
      this.handleJsonPayload(payload, rawBytes?.byteLength);
    } finally {
      this.endTraceSection(isOpen);
    }
  }

  private handleHelloRejected(message: {
    reason?: unknown;
    accepts?: unknown;
    message?: unknown;
  }): void {
    const rejection = normalizeHelloRejection(message);
    this.helloRejectionValue = rejection;
    this.recordFailure(describeHelloRejection(rejection), {
      phase: "hello",
      helloRejection: rejection,
    });
    if (NON_RETRYABLE_HELLO_REJECTION_REASONS.has(rejection.reason)) {
      this.shouldReconnect = false;
    }
  }

  private handleJsonPayload(payload: string, rawBytesLength: number | undefined): void {
    const bytes = rawBytesLength ?? payload.length;
    const startMs = perfNow();
    let parsedJson: unknown;
    const parseTraceOpen = this.beginTraceSection("byspace.ws.json.parse", {
      size: String(bytes),
    });
    try {
      parsedJson = JSON.parse(payload);
    } catch {
      return;
    } finally {
      this.endTraceSection(parseTraceOpen);
    }

    const parsed = validateWSOutboundMessage(parsedJson);
    if (!parsed.success) {
      const responseIdentity = extractCorrelatedResponseIdentity(parsedJson);
      const envelopeType =
        parsedJson != null &&
        typeof parsedJson === "object" &&
        "type" in parsedJson &&
        typeof parsedJson.type === "string"
          ? parsedJson.type
          : "unknown";
      const msgType = responseIdentity?.responseType ?? envelopeType;
      // The identity goes into the message text, not only into the structured argument. Console sinks (bsk capture,
      // devtools' log panel, a bug report's pasted console) render an object argument as "Object", which is why a report
      // of this warning named nothing: "Message validation failed Object". The structured fields stay for loggers that
      // do serialize them.
      this.logger.warn(
        { msgType, envelopeType, error: parsed.error.message },
        `Message validation failed: ${msgType} (envelope ${envelopeType})`,
      );
      if (responseIdentity) {
        this.rejectWaitersForRequestId(
          responseIdentity.requestId,
          new DaemonProtocolError(responseIdentity),
        );
      }
      return;
    }

    this.recordInbound();

    if (parsed.data.type !== "session") {
      this.handleNonSessionMessage(parsed.data, bytes, startMs);
      return;
    }

    this.traceInstant("byspace.ws.message.inbound", {
      envelopeType: "session",
      messageType: parsed.data.message.type,
    });
    this.handleSessionMessage(parsed.data.message);
    const msgType = parsed.data.message.type;
    this.runtimeMetrics?.recordMessage(msgType, bytes, perfNow() - startMs);
    if (parsed.data.message.type === "agent_stream") {
      this.runtimeMetrics?.recordAgentStream(parsed.data.message.payload);
      if (this.config.trace?.isEnabled()) {
        this.traceInstant("byspace.agent.stream.inbound", {
          agentId: parsed.data.message.payload.agentId,
          size: String(bytes),
        });
      }
    }
  }

  private handleNonSessionMessage(
    message: Exclude<WSOutboundMessage, { type: "session" }>,
    bytes: number,
    startMs: number,
  ): void {
    if (message.type === "hello.challenge") {
      this.handleHelloChallenge(message);
      return;
    }
    if (message.type === "hello.rejected") {
      this.handleHelloRejected(message);
      return;
    }
    if (message.type === "pong") {
      this.traceInstant("byspace.ws.message.inbound", {
        envelopeType: "pong",
        messageType: "pong",
      });
      this.resolvePingProbe();
      this.runtimeMetrics?.recordMessage("pong", bytes, perfNow() - startMs);
    }
  }

  private tryHandleBinaryFrame(rawBytes: Uint8Array): boolean {
    const traceEnabled = this.config.trace?.isEnabled() === true;
    const receivedAtMs = traceEnabled ? perfNow() : 0;
    if (rawBytes[0] === HOST_ROUTE_OPCODE) {
      const frame = decodeHostRouteFrame(rawBytes);
      if (!frame) return false;
      this.recordInbound();
      for (const handler of this.hostFrameListeners) {
        try {
          handler(frame);
        } catch {
          // A listener failure must not break sibling routes.
        }
      }
      return true;
    }
    const fileFrame = decodeFileTransferFrame(rawBytes);
    if (fileFrame) {
      this.traceInstant("byspace.ws.message.inbound", {
        envelopeType: "binary",
        messageType: "file",
        opcode: String(fileFrame.opcode),
      });
      this.recordInbound();
      this.handleFileTransferFrame(fileFrame);
      this.runtimeMetrics?.recordBinaryFrame("other", rawBytes.byteLength, 0);
      return true;
    }

    const diffFrame = decodeDiffFrame(rawBytes);
    if (diffFrame) {
      this.recordInbound();
      this.handleDiffFrame(diffFrame);
      this.runtimeMetrics?.recordBinaryFrame("other", rawBytes.byteLength, 0);
      return true;
    }

    const frame = decodeTerminalStreamFrame(rawBytes);
    if (!frame) {
      return false;
    }
    if (traceEnabled) {
      const traceArgs = {
        opcode: String(frame.opcode),
        receivedAtMs: String(receivedAtMs),
        size: String(frame.payload.byteLength),
      };
      this.traceInstant("byspace.terminal.app.output-frame", traceArgs);
      this.traceInstant("byspace.terminal.app.frame-decoded", traceArgs);
    }
    this.traceInstant("byspace.ws.message.inbound", {
      envelopeType: "binary",
      messageType: "terminal",
      opcode: String(frame.opcode),
    });
    this.recordInbound();
    const binaryStartMs = perfNow();
    const terminalEmitOpen = traceEnabled
      ? this.beginTraceSection("byspace.terminal.app.terminal-emit", {
          opcode: String(frame.opcode),
        })
      : false;
    try {
      this.terminalStreams.handleFrame(frame);
    } finally {
      this.endTraceSection(terminalEmitOpen);
    }
    let frameKind: "output" | "snapshot" | "other" = "other";
    if (frame.opcode === TerminalStreamOpcode.Output) {
      frameKind = "output";
    } else if (frame.opcode === TerminalStreamOpcode.Snapshot) {
      frameKind = "snapshot";
    } else if (frame.opcode === TerminalStreamOpcode.Restore) {
      frameKind = "output";
    }
    this.runtimeMetrics?.recordBinaryFrame(
      frameKind,
      rawBytes.byteLength,
      perfNow() - binaryStartMs,
    );
    return true;
  }

  // A diff revision arrives as Begin, Bodies, End. The assembler keeps the bodies the daemon did
  // not resend and hands back the same payload shape the JSON checkout_diff_update carries, so
  // the push router needs no second path.
  private handleDiffFrame(frame: DiffFrame): void {
    const delivered = this.diffFrames.push(frame);
    if (!delivered) {
      return;
    }
    const subscription = this.checkoutDiffSubscriptions.get(delivered.subscriptionId);
    if (!subscription) {
      return;
    }
    const update: CheckoutDiffUpdate = {
      type: "checkout_diff_update",
      payload: {
        subscriptionId: delivered.subscriptionId,
        cwd: delivered.payload.cwd,
        files: delivered.payload.files,
        error: delivered.payload.error,
        ...(delivered.payload.diffTooLarge !== undefined
          ? { diffTooLarge: delivered.payload.diffTooLarge }
          : {}),
      },
    };
    this.deliverSessionMessage(update);
  }

  private handleFileTransferFrame(frame: FileTransferFrame): void {
    const id = frame.requestId;
    const pending = this.pendingBinaryFileReads.get(id);
    if (!pending) {
      if (frame.opcode === FileTransferOpcode.FileBegin) this.cancelFileRead(id);
      return;
    }
    const transfer = this.activeBinaryFileTransfers.get(id);
    const invalid = () => this.rejectWaitersForRequestId(id, new Error("Invalid file transfer"));
    if (this.completedBinaryFileReads.has(id)) return invalid();
    if (frame.opcode === FileTransferOpcode.FileBegin) {
      const { size, revision, fileName } = frame.metadata;
      if (
        transfer ||
        !revision ||
        size > (pending.maxBytes ?? maxFileRead) ||
        (fileName !== undefined && !matchesReadPath(pending.cwd, pending.path, fileName))
      )
        return invalid();
      this.activeBinaryFileTransfers.set(id, {
        ...pending,
        ...frame.metadata,
        bytes: new Uint8Array(size),
        offset: 0,
      });
      return;
    }
    if (!transfer) return invalid();
    if (frame.opcode === FileTransferOpcode.FileChunk) {
      if (!frame.payload.length || frame.payload.length > transfer.size - transfer.offset)
        return invalid();
      transfer.bytes.set(frame.payload, transfer.offset);
      transfer.offset += frame.payload.byteLength;
      if (transfer.offset % fileReadWindow === 0 || transfer.offset === transfer.size) {
        try {
          this.sendBinaryFrame(encodeFileReadProgress(id, transfer.offset));
        } catch {
          return invalid();
        }
      }
      return;
    }
    if (transfer.offset !== transfer.size) return invalid();
    this.activeBinaryFileTransfers.delete(id);
    this.completedBinaryFileReads.set(id, {
      bytes: transfer.bytes,
      mime: transfer.mime,
      size: transfer.size,
      path: transfer.path,
      kind: binaryFileKind(transfer.mime, transfer.encoding),
      modifiedAt: transfer.modifiedAt,
      revision: transfer.revision,
    });
    this.handleSessionMessage({
      type: "file.explorer.response",
      payload: {
        cwd: transfer.cwd,
        path: transfer.path,
        mode: "file",
        directory: null,
        file: null,
        error: null,
        requestId: frame.requestId,
      },
    });
  }

  private updateConnectionState(
    next: ConnectionState,
    metadata?: { event: string; reason?: string; reasonCode?: string },
  ): void {
    const previous = this.connectionState;
    this.connectionState = next;
    const reasonFromNext =
      next.status === "disconnected" && typeof next.reason === "string" ? next.reason : null;
    const reason = metadata?.reason ?? reasonFromNext;
    const reasonCode = metadata?.reasonCode ?? toReasonCode(reason);
    this.logger.debug(
      {
        serverId: this.logServerId,
        connectionIdHash: this.logConnectionIdHash,
        from: previous.status,
        to: next.status,
        event: metadata?.event ?? "STATE_UPDATE",
        connectionPath: this.logConnectionPath,
        generation: this.logGeneration,
        reasonCode,
        reason,
      },
      "DaemonConnectionTransition",
    );
    for (const listener of this.connectionListeners) {
      try {
        listener(next);
      } catch {
        // no-op
      }
    }
  }

  get hasScheduledReconnect(): boolean {
    return this.reconnectTimeout !== null;
  }

  setReconnectEnabled(enabled: boolean): void {
    this.config = { ...this.config, reconnect: { ...this.config.reconnect, enabled } };
    if (!enabled && this.reconnectTimeout) {
      clearTimeout(this.reconnectTimeout);
      this.reconnectTimeout = null;
    }
  }

  private updateFailureOnReconnect(
    reason: string,
    input?: { closeCode?: number; closeReason?: string },
  ): void {
    const previous = this.lastFailureValue;
    const next: Partial<DaemonConnectionFailureInfo> = previous ? { ...previous } : {};
    next.message = reason.trim();
    const transport = this.transportKind();
    if (transport) next.transport = transport;
    if (input?.closeCode !== undefined) next.closeCode = input.closeCode;
    if (input?.closeReason !== undefined) {
      next.closeReason = input.closeReason;
    } else if (previous?.closeReason) {
      next.closeReason = previous.closeReason;
    }
    this.lastFailureValue = {
      ...next,
      message: next.message ?? null,
    };
  }

  private clearReconnectTimeout(): void {
    if (!this.reconnectTimeout) return;
    clearTimeout(this.reconnectTimeout);
    this.reconnectTimeout = null;
  }

  private pausePendingWorkForReconnect(reason: string | undefined): void {
    this.providerSnapshotUpdates.pause();
    this.stopLivenessHeartbeat();
    // Clear all pending waiters and queued sends since the connection was lost
    // and responses from the previous connection will never arrive.
    this.clearWaiters(new Error(reason ?? "Connection lost"));
    this.rejectPendingSendQueue(new Error(reason ?? "Connection lost"));
    this.rejectPingProbe(new Error(reason ?? "Connection lost"));
    this.terminalStreams.clearSlots();
    this.lastServerInfoMessage = null;
    if (this.helloRejectionValue) {
      this.shouldReconnect = false;
    }
  }

  private rejectStoppedReconnect(reason: string | undefined): void {
    this.rejectConnect(
      this.helloRejectionValue
        ? new DaemonHelloRejectedError(this.helloRejectionValue)
        : new Error(reason ?? "Transport disconnected before connect"),
    );
  }

  private scheduleReconnect(input?: {
    reason?: string;
    event?: string;
    reasonCode?: string;
    closeCode?: number;
    closeReason?: string;
  }): void {
    this.clearReconnectTimeout();
    const wasDisposed = this.connectionState.status === "disposed";
    const reason = input?.reason;

    if (typeof reason === "string" && reason.trim().length > 0) {
      this.lastErrorValue = reason.trim();
      this.updateFailureOnReconnect(reason, input);
    }

    this.pausePendingWorkForReconnect(reason);

    if (wasDisposed) {
      this.rejectConnect(new Error(reason ?? "Daemon connection is disposed"));
      return;
    }
    this.emitDisconnectedStateForReconnect(reason, input);
    if (!this.shouldReconnect || this.config.reconnect?.enabled === false) {
      this.rejectStoppedReconnect(reason);
      return;
    }

    this.armReconnectTimer();
  }

  private emitDisconnectedStateForReconnect(
    reason: string | undefined,
    input:
      | {
          reason?: string;
          event?: string;
          reasonCode?: string;
          closeCode?: number;
          closeReason?: string;
        }
      | undefined,
  ): void {
    const failure = this.lastFailureValue;
    const closeCode = input?.closeCode ?? failure?.closeCode;
    const closeReason = input?.closeReason ?? failure?.closeReason;
    this.updateConnectionState(
      {
        status: "disconnected",
        ...(reason ? { reason } : {}),
        ...(closeCode !== undefined ? { closeCode } : {}),
        ...(closeCode !== undefined && closeReason ? { closeReason } : {}),
      },
      {
        event: input?.event ?? "TRANSPORT_CLOSE",
        ...(reason ? { reason } : {}),
        ...(input?.reasonCode ? { reasonCode: input.reasonCode } : {}),
      },
    );
  }

  private armReconnectTimer(): void {
    const attempt = this.reconnectAttempt;
    const baseDelay = this.config.reconnect?.baseDelayMs ?? DEFAULT_RECONNECT_BASE_DELAY_MS;
    const maxDelay = this.config.reconnect?.maxDelayMs ?? DEFAULT_RECONNECT_MAX_DELAY_MS;
    const delay = Math.min(baseDelay * 2 ** attempt, maxDelay);
    this.reconnectAttempt = attempt + 1;
    this.reconnectTimeout = setTimeout(() => {
      this.reconnectTimeout = null;
      if (!this.shouldReconnect) {
        return;
      }
      this.attemptConnect();
    }, delay);
  }

  private resolvePingProbe(): void {
    const probe = this.pingProbe;
    if (!probe) {
      return;
    }
    this.pingProbe = null;
    clearTimeout(probe.timeoutHandle);
    probe.resolve(perfNow() - probe.startedAt);
  }

  private clearPingProbe(): void {
    const probe = this.pingProbe;
    if (!probe) {
      return;
    }
    this.pingProbe = null;
    clearTimeout(probe.timeoutHandle);
  }

  private rejectPingProbe(error: Error): void {
    const probe = this.pingProbe;
    if (!probe) {
      return;
    }
    this.pingProbe = null;
    clearTimeout(probe.timeoutHandle);
    probe.reject(error);
  }

  private recordLivenessFailure(error: Error): void {
    // Teardown only once the socket has been silent for the full deadline, so a
    // burst of backlogged ping timeouts after a mobile tab unfreezes does not
    // reset a connection whose daemon is still alive.
    const silentForMs = this.lastInboundAtMs === null ? 0 : perfNow() - this.lastInboundAtMs;
    if (this.resumeProbeTimer !== null || silentForMs < LIVENESS_DEADLINE_MS) return;
    this.disconnectForLiveness(error);
  }

  private disconnectForLiveness(error: Error): void {
    this.recordFailure(error.message, { phase: "transport", closeReason: error.message });
    // Browser WebSocket.close rejects reserved status 1001 from application code.
    this.disposeTransport(4002, "Liveness check timed out");
    this.scheduleReconnect({
      reason: error.message,
      event: "LIVENESS_TIMEOUT",
      reasonCode: "liveness_timeout",
    });
  }

  private handleSessionMessage(msg: SessionOutboundMessage): void {
    if (
      msg.type === "providers_snapshot_update" &&
      this.config.providerSnapshots !== "wire" &&
      msg.payload.snapshotHash &&
      !msg.payload.compactSnapshot
    ) {
      if (this.messageHandlers.has(msg.type) || this.eventListeners.size > 0) {
        this.providerSnapshotUpdates.receive(msg);
      }
      return;
    }
    this.deliverSessionMessage(msg);
  }

  private deliverSessionMessage(msg: SessionOutboundMessage): void {
    const consumerMessage = normalizeProviderSnapshotUpdateMessage(
      msg,
      this.config.providerSnapshots !== "wire",
    );

    if (consumerMessage.type === "status") {
      const serverInfo = parseServerInfoStatusPayload(consumerMessage.payload);
      if (serverInfo) {
        const pinnedServerId = this.resolvePinnedServerId();
        if (pinnedServerId && serverInfo.serverId !== pinnedServerId) {
          this.failDeviceAuthHandshake("Daemon serverId mismatch");
          return;
        }
        this.lastServerInfoMessage = serverInfo;
        if (this.config.invite && serverInfo.currentAccount) {
          // A one-time invite token is consumed once admission proves it was redeemed.
          this.config = { ...this.config, invite: undefined };
        }
        if (this.connectionState.status === "connecting") {
          this.resetConnectTimeout();
          this.reconnectAttempt = 0;
          this.lastErrorValue = null;
          this.lastFailureValue = null;
          this.updateConnectionState({ status: "connected" }, { event: "HELLO_SERVER_INFO" });
          this.startLivenessHeartbeat();
          this.subscriptions.restore();
          this.providerSnapshotUpdates.resume();
          this.resubscribeCheckoutDiffSubscriptions();
          this.resubscribeTerminalDirectorySubscriptions();
          this.resubscribeFileSubscriptions();
          this.flushPendingSendQueue();
          this.resolveConnect();
        }
      }
    }

    if (consumerMessage.type === "terminal_stream_exit") {
      this.terminalStreams.removeTerminal(consumerMessage.payload.terminalId);
    }

    if (consumerMessage.type === "fs.file.update") {
      const { subscriptionId, version } = consumerMessage.payload;
      this.deliverFileUpdate(subscriptionId, version);
    }

    if (this.rawMessageListeners.size > 0) {
      for (const handler of this.rawMessageListeners) {
        try {
          handler(consumerMessage);
        } catch {
          // no-op
        }
      }
    }

    const handlers = this.messageHandlers.get(consumerMessage.type);
    if (handlers) {
      for (const handler of handlers) {
        try {
          handler(consumerMessage);
        } catch {
          // no-op
        }
      }
    }

    const event = this.toEvent(consumerMessage);
    if (event) {
      for (const handler of this.eventListeners) {
        handler(event);
      }
    }

    this.resolveWaiters(consumerMessage);
  }

  private resolveWaiters(msg: SessionOutboundMessage): void {
    for (const waiter of Array.from(this.waiters)) {
      const result = waiter.predicate(msg);
      if (result !== null) {
        this.waiters.delete(waiter);
        if (waiter.timeoutHandle) {
          clearTimeout(waiter.timeoutHandle);
        }
        waiter.resolve(result);
      }
    }
  }

  private rejectWaitersForRequestId(requestId: string, error: Error): void {
    for (const waiter of Array.from(this.waiters)) {
      if (waiter.requestId !== requestId) {
        continue;
      }
      this.waiters.delete(waiter);
      if (waiter.timeoutHandle) {
        clearTimeout(waiter.timeoutHandle);
      }
      waiter.reject(error);
    }
  }

  private clearWaiters(error: Error): void {
    for (const waiter of Array.from(this.waiters)) {
      if (waiter.timeoutHandle) {
        clearTimeout(waiter.timeoutHandle);
      }
      waiter.reject(error);
    }
    this.waiters.clear();
  }

  private toEvent(msg: SessionOutboundMessage): DaemonEvent | null {
    switch (msg.type) {
      case "agent_update":
        return {
          type: "agent_update",
          agentId: msg.payload.kind === "upsert" ? msg.payload.agent.id : msg.payload.agentId,
          payload: msg.payload,
        };
      case "workspace_update":
        return {
          type: "workspace_update",
          workspaceId: msg.payload.kind === "upsert" ? msg.payload.workspace.id : msg.payload.id,
          payload: msg.payload,
        };
      case "project.update":
        return { type: "project.update", payload: msg.payload };
      case "workspace_setup_progress":
        return {
          type: "workspace_setup_progress",
          workspaceId: msg.payload.workspaceId,
          payload: msg.payload,
        };
      case "agent_stream":
        return {
          type: "agent_stream",
          agentId: msg.payload.agentId,
          event: msg.payload.event,
          timestamp: msg.payload.timestamp,
          ...(typeof msg.payload.seq === "number" ? { seq: msg.payload.seq } : {}),
          ...(typeof msg.payload.epoch === "string" ? { epoch: msg.payload.epoch } : {}),
        };
      case "status":
        return { type: "status", payload: msg.payload };
      case "agent_deleted":
        return { type: "agent_deleted", agentId: msg.payload.agentId };
      case "agent.permission.requested":
        return {
          type: "agent.permission.requested",
          agentId: msg.payload.agentId,
          request: msg.payload.request,
        };
      case "agent_permission_resolved":
        return {
          type: "agent_permission_resolved",
          agentId: msg.payload.agentId,
          requestId: msg.payload.requestId,
          resolution: msg.payload.resolution,
        };
      case "providers_snapshot_update":
        return {
          type: "providers_snapshot_update",
          payload: msg.payload,
        };
      case "chief.status.update":
        return {
          type: "chief.status.update",
          payload: msg.payload,
        };
      default:
        return null;
    }
  }

  private waitForWithCancel<T>(
    predicate: (msg: SessionOutboundMessage) => T | null,
    timeout = 30000,
    options?: WaitOptions,
  ): WaitHandle<T> {
    // Capture stack trace at call site, not inside setTimeout
    const timeoutError = new Error(`Timeout waiting for message (${timeout}ms)`);

    let waiter: Waiter<T> | null = null;
    let settled = false;
    let rejectFn: ((error: Error) => void) | null = null;

    const promise = new Promise<T>((resolve, reject) => {
      const wrappedResolve = (value: T) => {
        if (settled) return;
        settled = true;
        resolve(value);
      };
      const wrappedReject = (error: Error) => {
        if (settled) return;
        settled = true;
        reject(error);
      };
      rejectFn = wrappedReject;

      const timeoutHandle =
        timeout > 0
          ? setTimeout(() => {
              if (waiter) {
                this.waiters.delete(waiter);
              }
              wrappedReject(timeoutError);
            }, timeout)
          : null;

      waiter = {
        predicate,
        resolve: wrappedResolve,
        reject: wrappedReject,
        timeoutHandle,
        requestId: options?.requestId,
      };
      this.waiters.add(waiter);
    });

    const cancel = (error: Error) => {
      if (settled) {
        return;
      }

      if (waiter) {
        this.waiters.delete(waiter);
        if (waiter.timeoutHandle) {
          clearTimeout(waiter.timeoutHandle);
        }
      }

      if (rejectFn) {
        rejectFn(error);
        return;
      }

      // Extremely unlikely: cancel called before the Promise executor ran.
      queueMicrotask(() => {
        if (!settled && rejectFn) {
          rejectFn(error);
        }
      });
    };

    return { promise, cancel };
  }
}

// The connection entry is the transport kernel plus non-domain entries (Access, Provider,
// daemon config, Chief, push tokens). Agent, Workspace/Git, Terminal, Host, Schedules and MCP
// are reached only through their narrow clients.
export class DaemonConnection {
  private readonly connection: DaemonConnectionImpl;
  private readonly agentClient: AgentClient;
  private readonly workspaceGitClient: WorkspaceGitClient;
  private readonly terminalClient: TerminalClient;
  private readonly hostClient: HostClient;
  private readonly schedulesClient: SchedulesClient;
  private readonly mcpClient: McpClient;

  constructor(config: DaemonConnectionConfig) {
    this.connection = new DaemonConnectionImpl(config);
    this.agentClient = createAgentClient(this.connection);
    this.workspaceGitClient = createWorkspaceGitClient(this.connection);
    this.terminalClient = createTerminalClient(this.connection);
    this.hostClient = createHostClient(this.connection);
    this.schedulesClient = createSchedulesClient(this.connection);
    this.mcpClient = createMcpClient(this.connection);
  }

  get agent(): AgentClient {
    return this.agentClient;
  }
  get workspaceGit(): WorkspaceGitClient {
    return this.workspaceGitClient;
  }
  get terminal(): TerminalClient {
    return this.terminalClient;
  }
  get host(): HostClient {
    return this.hostClient;
  }
  get schedules(): SchedulesClient {
    return this.schedulesClient;
  }
  get mcp(): McpClient {
    return this.mcpClient;
  }

  async connect(): Promise<void> {
    return this.connection.connect();
  }
  async close(): Promise<void> {
    return this.connection.close();
  }
  ensureConnected(options?: { verifyLiveness?: boolean }): void {
    this.connection.ensureConnected(options);
  }
  getConnectionState(): ConnectionState {
    return this.connection.getConnectionState();
  }
  subscribeConnectionStatus(listener: (status: ConnectionState) => void): () => void {
    return this.connection.subscribeConnectionStatus(listener);
  }
  get isConnected(): boolean {
    return this.connection.isConnected;
  }
  get isConnecting(): boolean {
    return this.connection.isConnecting;
  }
  get lastError(): string | null {
    return this.connection.lastError;
  }
  get lastFailure(): DaemonConnectionFailureInfo | null {
    return this.connection.lastFailure;
  }
  get helloRejection(): DaemonHelloRejection | null {
    return this.connection.helloRejection;
  }
  getLastLivenessRttMs(): number | null {
    return this.connection.getLastLivenessRttMs();
  }
  subscribe(handler: DaemonEventHandler): () => void {
    return this.connection.subscribe(handler);
  }
  subscribeRawMessages(handler: (message: SessionOutboundMessage) => void): () => void {
    return this.connection.subscribeRawMessages(handler);
  }
  on<TType extends SessionOutboundMessage["type"]>(
    type: TType,
    handler: (message: Extract<SessionOutboundMessage, { type: TType }>) => void,
  ): () => void;
  on(handler: DaemonEventHandler): () => void;
  on(
    arg1: SessionOutboundMessage["type"] | DaemonEventHandler,
    arg2?: (message: SessionOutboundMessage) => void,
  ): () => void {
    if (typeof arg1 === "function") return this.connection.on(arg1);
    return this.connection.on(arg1, arg2!);
  }
  sendHeartbeat(params: {
    focusedAgentId: string | null;
    focusedTerminalId?: string | null;
    lastActivityAt: string;
    appVisible: boolean;
  }): void {
    this.connection.sendHeartbeat(params);
  }
  async registerPushToken(
    token: string,
    preferences: NotificationPreferences,
    locale: SupportedLocale,
  ): Promise<void> {
    return this.connection.registerPushToken(token, preferences, locale);
  }
  async unregisterPushToken(token: string): Promise<void> {
    return this.connection.unregisterPushToken(token);
  }
  async ping(params?: { requestId?: string; timeoutMs?: number }): Promise<{
    requestId: string;
    connectionSentAt: number;
    serverReceivedAt: number;
    serverSentAt: number;
    rttMs: number;
  }> {
    return this.connection.ping(params);
  }
  measureLatency(params?: { timeoutMs?: number }): Promise<number> {
    return this.connection.measureLatency(params);
  }
  getAcpOnboardingPrompt() {
    return this.connection.getAcpOnboardingPrompt();
  }
  async restartServer(reason?: string, requestId?: string): Promise<RestartRequestedStatusPayload> {
    return this.connection.restartServer(reason, requestId);
  }
  async shutdownServer(options?: ShutdownServerOptions): Promise<ShutdownRequestedStatusPayload> {
    return this.connection.shutdownServer(options);
  }
  async getDaemonUpdateState(requestId?: string): Promise<DaemonUpdateState> {
    return this.connection.getDaemonUpdateState(requestId);
  }
  async checkAndInstallDaemonUpdate(
    requestId?: string,
  ): Promise<DaemonUpdateCheckAndInstallResult> {
    return this.connection.checkAndInstallDaemonUpdate(requestId);
  }
  async inspectProviderInstallation(options: ProviderInstallationInspectOptions) {
    return this.connection.inspectProviderInstallation(options);
  }
  async checkProviderInstallation(options: ProviderInstallationInspectOptions) {
    return this.connection.checkProviderInstallation(options);
  }
  async updateProviderInstallation(provider: string) {
    return this.connection.updateProviderInstallation(provider);
  }
  async getProviderInstallationUpdate(provider: string) {
    return this.connection.getProviderInstallationUpdate(provider);
  }
  async cancelProviderInstallationUpdate(provider: string, operationId: string) {
    return this.connection.cancelProviderInstallationUpdate(provider, operationId);
  }
  async listProviderAccountUsage(
    options: { sourceId?: string; refresh?: boolean; requestId?: string } = {},
  ): Promise<ProviderUsageListPayload> {
    return this.connection.listProviderAccountUsage(options);
  }
  async listProviderModels(
    provider: AgentProvider,
    options?: { cwd?: string; requestId?: string },
  ): Promise<ListProviderModelsPayload> {
    return this.connection.listProviderModels(provider, options);
  }
  async listProviderModes(
    provider: AgentProvider,
    options?: { cwd?: string; requestId?: string },
  ): Promise<ListProviderModesPayload> {
    return this.connection.listProviderModes(provider, options);
  }
  async listProviderFeatures(
    draftConfig: ListCommandsDraftConfig,
    options?: { requestId?: string },
  ): Promise<ListProviderFeaturesPayload> {
    return this.connection.listProviderFeatures(draftConfig, options);
  }
  async listAvailableProviders(options?: {
    requestId?: string;
  }): Promise<ListAvailableProvidersPayload> {
    return this.connection.listAvailableProviders(options);
  }
  async getProvidersSnapshot(options?: {
    cwd?: string;
    ifNoneMatch?: string;
    requestId?: string;
  }): Promise<GetProvidersSnapshotPayload> {
    return this.connection.getProvidersSnapshot(options);
  }
  async getDaemonConfig(
    requestId?: string,
  ): Promise<{ requestId: string; config: MutableDaemonConfig }> {
    return this.connection.getDaemonConfig(requestId);
  }
  async setTailscaleEnabled(
    enabled: boolean,
    confirmed = false,
    requestId?: string,
  ): Promise<DaemonTailscaleSetResponse["payload"]> {
    return this.connection.setTailscaleEnabled(enabled, confirmed, requestId);
  }
  async getDaemonStatus(options?: DaemonStatusOptions): Promise<DaemonStatusPayload> {
    return this.connection.getDaemonStatus(options);
  }
  async getDaemonPairingOffer(
    options?: DaemonPairingOfferOptions,
  ): Promise<DaemonPairingOfferPayload> {
    return this.connection.getDaemonPairingOffer(options);
  }
  async setDaemonPassword(
    input: SetDaemonPasswordInput,
    requestId?: string,
  ): Promise<SetDaemonPasswordResult> {
    return this.connection.setDaemonPassword(input, requestId);
  }
  async listConnectedClients(
    options?: DaemonClientsListOptions,
  ): Promise<DaemonClientsListPayload> {
    return this.connection.listConnectedClients(options);
  }
  async getAccessStatus(requestId?: string): Promise<AccessStatusPayload> {
    return this.connection.getAccessStatus(requestId);
  }
  async setAccessPolicy(
    input: { mode?: "open" | "protected"; relayRequiresAuth?: boolean },
    requestId?: string,
  ): Promise<AccessPolicyResult> {
    return this.connection.setAccessPolicy(input, requestId);
  }
  async listAccessAccounts(options?: {
    observe?: boolean;
    requestId?: string;
  }): Promise<AccessAccountsPayload> {
    return this.connection.listAccessAccounts(options);
  }
  async createAccessInvitation(
    input: AccessInvitationCreateInput,
    requestId?: string,
  ): Promise<{ invitation: AccessInvitationSummary; token: string }> {
    return this.connection.createAccessInvitation(input, requestId);
  }
  async listAccessInvitations(
    requestId?: string,
  ): Promise<{ invitations: AccessInvitationSummary[] }> {
    return this.connection.listAccessInvitations(requestId);
  }
  async revokeAccessInvitation(
    invitationId: string,
    requestId?: string,
  ): Promise<{ invitationId: string; revoked: boolean }> {
    return this.connection.revokeAccessInvitation(invitationId, requestId);
  }
  async updateAccessAccount(
    input: AccessAccountUpdate,
    requestId?: string,
  ): Promise<AccessAccountEntry> {
    return this.connection.updateAccessAccount(input, requestId);
  }
  async setAccessAccountAvatar(
    input: { accountId?: string; source: { type: "default" } | { type: "upload"; data: string } },
    requestId?: string,
  ): Promise<{ accountId: string; avatarRevision: string | null }> {
    return this.connection.setAccessAccountAvatar(input, requestId);
  }
  async getAccessAccountAvatar(
    accountId: string,
    requestId?: string,
  ): Promise<
    Extract<SessionOutboundMessage, { type: "access.account.avatar.get.response" }>["payload"]
  > {
    return this.connection.getAccessAccountAvatar(accountId, requestId);
  }
  async revokeAccessAccount(
    accountId: string,
    requestId?: string,
  ): Promise<{ accountId: string; revoked: boolean }> {
    return this.connection.revokeAccessAccount(accountId, requestId);
  }
  async upsertExternalAccessAccount(
    input: {
      provider: string;
      subject: string;
      label: string;
      service?: boolean;
      permissions: string[];
      metadata?: Record<string, unknown>;
      allowReactivate?: boolean;
    },
    requestId?: string,
  ): Promise<AccessAccountEntry> {
    return this.connection.upsertExternalAccessAccount(input, requestId);
  }
  async revokeAccessCredential(
    credentialId: string,
    requestId?: string,
  ): Promise<{ credentialId: string; revoked: boolean }> {
    return this.connection.revokeAccessCredential(credentialId, requestId);
  }
  async evictAccessSession(
    input: { sessionId?: string; accountId?: string },
    requestId?: string,
  ): Promise<{ evicted: number }> {
    return this.connection.evictAccessSession(input, requestId);
  }
  async setAccessSessionScope(
    input: { sessionId: string; scope: SessionScope | null },
    requestId?: string,
  ): Promise<{ sessionId: string; updated: boolean; scope: SessionScope | null }> {
    return this.connection.setAccessSessionScope(input, requestId);
  }
  async collectDiagnostics(requestId?: string): Promise<DiagnosticsPayload> {
    return this.connection.collectDiagnostics(requestId);
  }
  async patchDaemonConfig(
    config: MutableDaemonConfigPatch,
    requestId?: string,
    options?: ConfigWriteOptions,
  ): Promise<{ requestId: string; config: MutableDaemonConfig }> {
    return this.connection.patchDaemonConfig(config, requestId, options);
  }
  async refreshProvidersSnapshot(options?: {
    cwd?: string;
    providers?: AgentProvider[];
    requestId?: string;
  }): Promise<RefreshProvidersSnapshotPayload> {
    return this.connection.refreshProvidersSnapshot(options);
  }
  async getProviderDiagnostic(
    provider: AgentProvider,
    options?: { requestId?: string },
  ): Promise<ProviderDiagnosticPayload> {
    return this.connection.getProviderDiagnostic(provider, options);
  }
  async getChiefStatus(options?: ChiefGetStatusOptions): Promise<ChiefGetStatusPayload> {
    return this.connection.getChiefStatus(options);
  }
  async triggerChief(options: ChiefTriggerOptions): Promise<ChiefTriggerPayload> {
    return this.connection.triggerChief(options);
  }
  get hasScheduledReconnect(): boolean {
    return this.connection.hasScheduledReconnect;
  }
  setReconnectEnabled(enabled: boolean): void {
    this.connection.setReconnectEnabled(enabled);
  }
}

function createAgentClient(connection: DaemonConnectionImpl): AgentClient {
  return {
    onAgentAttentionRequired: (...args) => connection.onAgentAttentionRequired(...args),
    clearAgentAttention: (...args) => connection.clearAgentAttention(...args),
    fetchAgents: (...args) => connection.fetchAgents(...args),
    fetchAgentHistory: (...args) => connection.fetchAgentHistory(...args),
    fetchRecentProviderSessions: (...args) => connection.fetchRecentProviderSessions(...args),
    fetchAgent: (...args) => connection.fetchAgent(...args),
    createAgent: (...args) => connection.createAgent(...args),
    deleteAgent: (...args) => connection.deleteAgent(...args),
    getAgentSkillsStatus: (...args) => connection.getAgentSkillsStatus(...args),
    reconcileAgentSkills: (...args) => connection.reconcileAgentSkills(...args),
    uninstallAgentSkills: (...args) => connection.uninstallAgentSkills(...args),
    saveAgentSkillsSelection: (...args) => connection.saveAgentSkillsSelection(...args),
    archiveAgent: (...args) => connection.archiveAgent(...args),
    detachAgent: (...args) => connection.detachAgent(...args),
    resolveAgentRewind: (...args) => connection.resolveAgentRewind(...args),
    resolveAgentHandoff: (...args) => connection.resolveAgentHandoff(...args),
    setAgentMetadata: (...args) => connection.setAgentMetadata(...args),
    updateAgent: (...args) => connection.updateAgent(...args),
    resumeAgent: (...args) => connection.resumeAgent(...args),
    importAgent: (...args) => connection.importAgent(...args),
    refreshAgent: (...args) => connection.refreshAgent(...args),
    fetchAgentTimeline: (...args) => connection.fetchAgentTimeline(...args),
    listAgentTimelinePrompts: (...args) => connection.listAgentTimelinePrompts(...args),
    listAgentTimelineSearchText: (...args) => connection.listAgentTimelineSearchText(...args),
    managePiBackgroundTerminal: (...args) => connection.managePiBackgroundTerminal(...args),
    listProviderSubagents: (...args) => connection.listProviderSubagents(...args),
    fetchProviderSubagentTimeline: (...args) => connection.fetchProviderSubagentTimeline(...args),
    setAgentTimelineSubscription: (...args) => connection.setAgentTimelineSubscription(...args),
    subscribeAgentTimeline: (...args) => connection.subscribeAgentTimeline(...args),
    buildAgentForkContext: (...args) => connection.buildAgentForkContext(...args),
    getMessageReceipt: (...args) => connection.getMessageReceipt(...args),
    updateAgentSubscription: (...args) => connection.updateAgentSubscription(...args),
    switchAgentProvider: (...args) => connection.switchAgentProvider(...args),
    admitQueuedMessage: (...args) => connection.admitQueuedMessage(...args),
    setChangeWatch: (...args) => connection.setChangeWatch(...args),
    listAgentQueue: (...args) => connection.listAgentQueue(...args),
    withdrawQueuedMessage: (...args) => connection.withdrawQueuedMessage(...args),
    promoteQueuedMessage: (...args) => connection.promoteQueuedMessage(...args),
    reopenAgentQueue: (...args) => connection.reopenAgentQueue(...args),
    getMessageDelivery: (...args) => connection.getMessageDelivery(...args),
    sendAgentMessage: (...args) => connection.sendAgentMessage(...args),
    sendMessage: (...args) => connection.sendMessage(...args),
    rewindAgent: (...args) => connection.rewindAgent(...args),
    cancelAgent: (...args) => connection.cancelAgent(...args),
    setAgentMode: (...args) => connection.setAgentMode(...args),
    setAgentModel: (...args) => connection.setAgentModel(...args),
    setAgentFeature: (...args) => connection.setAgentFeature(...args),
    setAgentThinkingOption: (...args) => connection.setAgentThinkingOption(...args),
    applyAgentConfig: (...args) => connection.applyAgentConfig(...args),
    listCommands: (...args) => connection.listCommands(...args),
    respondToPermission: (...args) => connection.respondToPermission(...args),
    respondToPermissionAndWait: (...args) => connection.respondToPermissionAndWait(...args),
    waitForAgentUpsert: (...args) => connection.waitForAgentUpsert(...args),
    waitForFinish: (...args) => connection.waitForFinish(...args),
  };
}

function createWorkspaceGitClient(connection: DaemonConnectionImpl): WorkspaceGitClient {
  return {
    fetchWorkspaces: (...args) => connection.fetchWorkspaces(...args),
    listArchivedWorkspaces: (...args) => connection.listArchivedWorkspaces(...args),
    listProjects: (...args) => connection.listProjects(...args),
    openProject: (...args) => connection.openProject(...args),
    listProjectDirectories: (...args) => connection.listProjectDirectories(...args),
    discoverProjects: (...args) => connection.discoverProjects(...args),
    addProject: (...args) => connection.addProject(...args),
    createProjectDirectory: (...args) => connection.createProjectDirectory(...args),
    searchGithubRepositories: (...args) => connection.searchGithubRepositories(...args),
    cloneGithubProject: (...args) => connection.cloneGithubProject(...args),
    renameProject: (...args) => connection.renameProject(...args),
    setProjectIcon: (...args) => connection.setProjectIcon(...args),
    previewWorkspaceArchive: (id) => connection.previewWorkspaceArchive(id),
    previewProjectRemoval: (id) => connection.previewProjectRemoval(id),
    removeProject: (...args) => connection.removeProject(...args),
    getProjectIcon: (...args) => connection.getProjectIcon(...args),
    patchWorkspaceMetadata: (...args) => connection.patchWorkspaceMetadata(...args),
    setWorkspacePinned: (...args) => connection.setWorkspacePinned(...args),
    markWorkspaceUnread: (...args) => connection.markWorkspaceUnread(...args),
    clearWorkspaceAttention: (...args) => connection.clearWorkspaceAttention(...args),
    listWorkspaceLabels: (...args) => connection.listWorkspaceLabels(...args),
    setWorkspaceLabel: (...args) => connection.setWorkspaceLabel(...args),
    updateWorkspaceLabel: (...args) => connection.updateWorkspaceLabel(...args),
    deleteWorkspaceLabel: (...args) => connection.deleteWorkspaceLabel(...args),
    inspectWorkspaceLabelDelete: (...args) => connection.inspectWorkspaceLabelDelete(...args),
    startWorkspaceScript: (...args) => connection.startWorkspaceScript(...args),
    listWorkspaceScripts: (...args) => connection.listWorkspaceScripts(...args),
    startWorkspaceScriptWithStatus: (...args) => connection.startWorkspaceScriptWithStatus(...args),
    stopWorkspaceScript: (...args) => connection.stopWorkspaceScript(...args),
    openWorkspaceScriptTunnel: (...args) => connection.openWorkspaceScriptTunnel(...args),
    closeWorkspaceScriptTunnel: (...args) => connection.closeWorkspaceScriptTunnel(...args),
    archiveWorkspace: (...args) => connection.archiveWorkspace(...args),
    undoWorkspaceArchive: (...args) => connection.undoWorkspaceArchive(...args),
    fetchWorkspaceSetupStatus: (...args) => connection.fetchWorkspaceSetupStatus(...args),
    runWorkspaceSetup: (...args) => connection.runWorkspaceSetup(...args),
    inspectWorkspaceRecovery: (...args) => connection.inspectWorkspaceRecovery(...args),
    restoreWorkspace: (...args) => connection.restoreWorkspace(...args),
    createBySpaceWorktree: (...args) => connection.createBySpaceWorktree(...args),
    getBySpaceWorktreeList: (...args) => connection.getBySpaceWorktreeList(...args),
    archiveBySpaceWorktree: (...args) => connection.archiveBySpaceWorktree(...args),
    createWorkspace: (...args) => connection.createWorkspace(...args),
    readProjectConfig: (...args) => connection.readProjectConfig(...args),
    writeProjectConfig: (...args) => connection.writeProjectConfig(...args),
    getCheckoutStatus: (...args) => connection.getCheckoutStatus(...args),
    getCheckoutDiff: (...args) => connection.getCheckoutDiff(...args),
    subscribeCheckoutDiff: (...args) => connection.subscribeCheckoutDiff(...args),
    unsubscribeCheckoutDiff: (...args) => connection.unsubscribeCheckoutDiff(...args),
    checkoutCommit: (...args) => connection.checkoutCommit(...args),
    checkoutMerge: (...args) => connection.checkoutMerge(...args),
    checkoutMergeFromBase: (...args) => connection.checkoutMergeFromBase(...args),
    checkoutPull: (...args) => connection.checkoutPull(...args),
    checkoutPush: (...args) => connection.checkoutPush(...args),
    checkoutRefresh: (...args) => connection.checkoutRefresh(...args),
    listCheckoutCommits: (...args) => connection.listCheckoutCommits(...args),
    listCheckoutWorktrees: (...args) => connection.listCheckoutWorktrees(...args),
    getCommitFileDiff: (...args) => connection.getCommitFileDiff(...args),
    checkoutPrCreate: (...args) => connection.checkoutPrCreate(...args),
    checkoutPrMerge: (...args) => connection.checkoutPrMerge(...args),
    checkoutForgeSetAutoMerge: (...args) => connection.checkoutForgeSetAutoMerge(...args),
    checkoutForgeGetCheckDetails: (...args) => connection.checkoutForgeGetCheckDetails(...args),
    checkoutPrStatus: (...args) => connection.checkoutPrStatus(...args),
    pullRequestTimeline: (...args) => connection.pullRequestTimeline(...args),
    getWorkspaceBase: (...args) => connection.getWorkspaceBase(...args),
    setWorkspaceBase: (...args) => connection.setWorkspaceBase(...args),
    checkoutSwitchBranch: (...args) => connection.checkoutSwitchBranch(...args),
    renameBranch: (...args) => connection.renameBranch(...args),
    stashSave: (...args) => connection.stashSave(...args),
    stashPop: (...args) => connection.stashPop(...args),
    stashList: (...args) => connection.stashList(...args),
    checkoutDiscardChanges: (...args) => connection.checkoutDiscardChanges(...args),
    validateBranch: (...args) => connection.validateBranch(...args),
    getBranchSuggestions: (...args) => connection.getBranchSuggestions(...args),
    searchForge: (...args) => connection.searchForge(...args),
    getDirectorySuggestions: (...args) => connection.getDirectorySuggestions(...args),
    listDirectory: (...args) => connection.listDirectory(...args),
    readImage: (...args) => connection.readImage(...args),
    readFile: (...args) => connection.readFile(...args),
    subscribeFile: (...args) => connection.subscribeFile(...args),
    writeFile: (...args) => connection.writeFile(...args),
    createFileEntry: (...args) => connection.createFileEntry(...args),
    renameFileEntry: (...args) => connection.renameFileEntry(...args),
    duplicateFileEntry: (...args) => connection.duplicateFileEntry(...args),
    deleteFileEntry: (...args) => connection.deleteFileEntry(...args),
    uploadFile: (...args) => connection.uploadFile(...args),
    requestDownloadToken: (...args) => connection.requestDownloadToken(...args),
  };
}

function createTerminalClient(connection: DaemonConnectionImpl): TerminalClient {
  return {
    subscribeTerminals: (...args) => connection.subscribeTerminals(...args),
    unsubscribeTerminals: (...args) => connection.unsubscribeTerminals(...args),
    listTerminals: (...args) => connection.listTerminals(...args),
    createTerminal: (...args) => connection.createTerminal(...args),
    renameTerminal: (...args) => connection.renameTerminal(...args),
    detectTerminalShells: (...args) => connection.detectTerminalShells(...args),
    subscribeTerminal: (...args) => connection.subscribeTerminal(...args),
    unsubscribeTerminal: (...args) => connection.unsubscribeTerminal(...args),
    sendTerminalInput: (...args) => connection.sendTerminalInput(...args),
    killTerminal: (...args) => connection.killTerminal(...args),
    closeItems: (...args) => connection.closeItems(...args),
    captureTerminal: (...args) => connection.captureTerminal(...args),
    onTerminalStreamEvent: (...args) => connection.onTerminalStreamEvent(...args),
    waitForTerminalStreamEvent: (...args) => connection.waitForTerminalStreamEvent(...args),
  };
}

function createHostClient(connection: DaemonConnectionImpl): HostClient {
  return {
    on: (type, handler) => connection.on(type, handler),
    onHostRouteFrame: (...args) => connection.onHostRouteFrame(...args),
    onHostRouteClosed: (...args) => connection.onHostRouteClosed(...args),
    subscribeHostFrames: (...args) => connection.subscribeHostFrames(...args),
    subscribeConnectionStatus: (...args) => connection.subscribeConnectionStatus(...args),
    listHosts: (...args) => connection.listHosts(...args),
    observeHosts: (...args) => connection.observeHosts(...args),
    releaseHosts: (...args) => connection.releaseHosts(...args),
    addHost: (...args) => connection.addHost(...args),
    updateHost: (...args) => connection.updateHost(...args),
    removeHost: (...args) => connection.removeHost(...args),
    openHostRoute: (...args) => connection.openHostRoute(...args),
    openHostLink: (...args) => connection.openHostLink(...args),
    acknowledgeHostLink: (...args) => connection.acknowledgeHostLink(...args),
    sendHostFrame: (...args) => connection.sendHostFrame(...args),
    cancelHostRoute: (...args) => connection.cancelHostRoute(...args),
    closeHostRoute: (...args) => connection.closeHostRoute(...args),
    createNetworkTunnelTicket: (...args) => connection.createNetworkTunnelTicket(...args),
    listTunnelProviders: (...args) => connection.listTunnelProviders(...args),
    listTunnelExposures: (...args) => connection.listTunnelExposures(...args),
    openTunnelExposure: (...args) => connection.openTunnelExposure(...args),
    closeTunnelExposure: (...args) => connection.closeTunnelExposure(...args),
  };
}

function createSchedulesClient(connection: DaemonConnectionImpl): SchedulesClient {
  return {
    scheduleCreate: (...args) => connection.scheduleCreate(...args),
    scheduleList: (...args) => connection.scheduleList(...args),
    scheduleInspect: (...args) => connection.scheduleInspect(...args),
    scheduleLogs: (...args) => connection.scheduleLogs(...args),
    schedulePause: (...args) => connection.schedulePause(...args),
    scheduleResume: (...args) => connection.scheduleResume(...args),
    scheduleDelete: (...args) => connection.scheduleDelete(...args),
    scheduleRunOnce: (...args) => connection.scheduleRunOnce(...args),
    scheduleUpdate: (...args) => connection.scheduleUpdate(...args),
  };
}

function createMcpClient(connection: DaemonConnectionImpl): McpClient {
  return {
    getLastServerInfoMessage: (...args) => connection.getLastServerInfoMessage(...args),
    getMcpServerStatus: (...args) => connection.getMcpServerStatus(...args),
    observeMcpServerStatus: (...args) => connection.observeMcpServerStatus(...args),
    configureMcpServer: (...args) => connection.configureMcpServer(...args),
    getMcpServerAccess: (...args) => connection.getMcpServerAccess(...args),
    observeMcpServerAccess: (...args) => connection.observeMcpServerAccess(...args),
    createMcpServerToken: (...args) => connection.createMcpServerToken(...args),
    revokeMcpServerCredential: (...args) => connection.revokeMcpServerCredential(...args),
    decideMcpServerApproval: (...args) => connection.decideMcpServerApproval(...args),
    createMcpServerApprovalCode: (...args) => connection.createMcpServerApprovalCode(...args),
    getMcpHubConfig: (...args) => connection.getMcpHubConfig(...args),
    setMcpHubConfig: (...args) => connection.setMcpHubConfig(...args),
    listTunnelProviders: (...args) => connection.listTunnelProviders(...args),
  };
}

function resolveAgentConfig(
  options: CreateAgentRequestOptions,
  host: ServerInfoStatusPayload | null,
): AgentSessionConfig {
  const {
    config,
    provider,
    cwd,
    env: _env,
    workspaceId: _workspaceId,
    initialPrompt: _initialPrompt,
    images: _images,
    worktreeName: _worktreeName,
    requestId: _requestId,
    labels: _labels,
    ...overrides
  } = options;

  const baseConfig: Partial<AgentSessionConfig> = {
    ...(provider ? { provider } : {}),
    ...(cwd ? { cwd } : {}),
    ...overrides,
  };

  const merged = config ? { ...baseConfig, ...config } : baseConfig;

  if (options.toolPolicy !== undefined || merged.toolPolicy !== undefined) {
    if (host?.features?.piToolRestrictions !== true) {
      throw new Error("Host cannot enforce this tool policy");
    }
    if (options.outputSchema !== undefined || (config && options.toolPolicy !== undefined)) {
      throw new Error("Unsupported tool policy combination");
    }
  }

  if (!merged.provider || !merged.cwd) {
    throw new Error("createAgent requires provider and cwd");
  }

  return {
    ...merged,
    provider: merged.provider,
    cwd: merged.cwd,
  };
}
