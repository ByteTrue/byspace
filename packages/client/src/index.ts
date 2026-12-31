export type { TerminalReplayEvent, TerminalStreamEvent } from "./terminal-stream-router.js";
import type { AgentAddress } from "@getpaseo/protocol/addresses";
import { parentAddressLabels } from "@getpaseo/protocol/agent-labels";
export type { AgentAddress } from "@getpaseo/protocol/addresses";
import { createHostActions, type BySpaceHostActions } from "./hosts/index.js";
import { requireHostFeature } from "./host-features/index.js";
import {
  assignWorkspaceLabel,
  createWorkspaceLabelActions,
  type BySpaceWorkspaceLabelActions,
  type BySpaceWorkspaceLabelColor,
} from "./workspace-labels/index.js";
import {
  inspectWorkspaceRecovery,
  listArchivedWorkspaces,
  restoreWorkspace,
  type BySpaceWorkspaceArchivedListOptions,
  type BySpaceWorkspaceArchivedListResult,
  type BySpaceWorkspaceRecoveryState,
} from "./workspace-recovery/index.js";
import {
  createWorkspaceScriptsHandle,
  type BySpaceWorkspaceScriptsHandle,
} from "./workspace-scripts/index.js";
export type {
  BySpaceWorkspaceLabel,
  BySpaceWorkspaceLabelActions,
  BySpaceWorkspaceLabelColor,
  BySpaceWorkspaceLabelsSubscription,
  BySpaceWorkspaceLabelUpdate,
} from "./workspace-labels/index.js";
export type {
  BySpaceArchivedWorkspace,
  BySpaceWorkspaceArchivedListOptions,
  BySpaceWorkspaceArchivedListResult,
  BySpaceWorkspaceRecoveryState,
} from "./workspace-recovery/index.js";
export type {
  BySpaceWorkspaceScript,
  BySpaceWorkspaceScriptsHandle,
} from "./workspace-scripts/index.js";
import {
  subscribeAgentAttention,
  type BySpaceAgentAttentionEvent,
  type BySpaceAgentAttentionSubscription,
} from "./agent-attention/index.js";
export type {
  BySpaceAgentAttentionEvent,
  BySpaceAgentAttentionSubscription,
} from "./agent-attention/index.js";
import {
  importAgentSession,
  listRecentProviderSessions,
  type BySpaceAgentImportOptions,
  type BySpaceRecentProviderSessionsOptions,
  type BySpaceRecentProviderSessionsResult,
} from "./agent-import/index.js";
export type {
  BySpaceAgentImportOptions,
  BySpaceRecentProviderSession,
  BySpaceRecentProviderSessionsOptions,
  BySpaceRecentProviderSessionsResult,
} from "./agent-import/index.js";
import { createProjectActions, type BySpaceProjectActions } from "./projects/index.js";
export type {
  BySpaceProject,
  BySpaceProjectActions,
  BySpaceProjectListOptions,
  BySpaceProjectListResult,
  BySpaceProjectRemoveBlockedWorkspace,
  BySpaceProjectRemoveOptions,
  BySpaceProjectRemoveResult,
  BySpaceProjectUpdate,
  BySpaceProjectUpdateHandler,
} from "./projects/index.js";
import { createUsageActions, type BySpaceUsageActions } from "./usage/index.js";
export type {
  BySpaceUsageActions,
  BySpaceUsageListOptions,
  BySpaceUsageReportEntry,
} from "./usage/index.js";
import { parseProviderModel } from "./provider-model/index.js";
import { createScheduleActions, type BySpaceScheduleActions } from "./schedules/index.js";
export type {
  BySpaceSchedule,
  BySpaceScheduleActions,
  BySpaceScheduleCadence,
  BySpaceScheduleCreateOptions,
  BySpaceScheduleRun,
  BySpaceScheduleSummary,
  BySpaceScheduleTarget,
  BySpaceScheduleUpdateOptions,
} from "./schedules/index.js";
import {
  createProviderSubagentsHandle,
  type BySpaceAgentProviderSubagentsHandle,
} from "./provider-subagents/index.js";
export type {
  BySpaceAgentProviderSubagentsHandle,
  BySpaceProviderSubagent,
  BySpaceProviderSubagentArchiveOptions,
  BySpaceProviderSubagentArchiveResult,
  BySpaceProviderSubagentEvent,
  BySpaceProviderSubagentListOptions,
  BySpaceProviderSubagentListResult,
  BySpaceProviderSubagentsSubscription,
  BySpaceProviderSubagentTimelineOptions,
  BySpaceProviderSubagentTimelineResult,
} from "./provider-subagents/index.js";
export type { BySpaceHostActions } from "./hosts/index.js";
export type { HostAdd, HostUpdate, HostSummary, HostDirectory } from "@getpaseo/protocol/hosts";
import type {
  DaemonClientsSnapshot,
  DaemonSessionSummary,
  DaemonSessionTransport,
  HelloClientInfo,
  HelloClientPlatform,
  WSClientType,
} from "@getpaseo/protocol/daemon-clients";
export type {
  DaemonClientsSnapshot,
  DaemonSessionSummary,
  DaemonSessionTransport,
  HelloClientInfo,
  HelloClientPlatform,
  WSClientType,
};
import {
  closable,
  observationResource,
  type Own,
  type OwnedResource,
  type OwnedSubscription,
} from "./connection/index.js";
import { subscribeTimeline } from "./timeline-subscription/index.js";
import {
  fetchAllAgentTimeline,
  iterateAgentTimelinePages,
  type BySpaceAgentTimelineFetchAllOptions,
  type BySpaceAgentTimelineFetchAllResult,
  type BySpaceAgentTimelinePagesOptions,
} from "./timeline-paging/index.js";
export type {
  BySpaceAgentTimelineFetchAllOptions,
  BySpaceAgentTimelineFetchAllResult,
  BySpaceAgentTimelinePagesOptions,
};
export type { OwnedSubscription, SubscriptionObserver } from "./connection/index.js";
import type { DaemonClientConfig } from "./daemon-client.js";
export type { FrameCodec } from "@getpaseo/protocol/frame-transport";
import type {
  AgentPermissionResponse,
  AgentProviderNotice,
  JsonValue,
} from "@getpaseo/protocol/agent-types";
import type {
  ActiveTurnBehavior,
  AgentSnapshotPayload,
  CreationSnapshot,
  CreateAgentRequestMessage,
  FetchWorkspacesRequestMessage,
  FetchWorkspacesResponseMessage,
  GetProvidersSnapshotResponseMessage,
  ListAvailableProvidersResponse,
  ListCommandsResponse,
  ListProviderFeaturesRequestMessage,
  ListProviderFeaturesResponseMessage,
  ProviderControlsListRequestMessage,
  ProviderControlsListResponseMessage,
  ListProviderModelsResponseMessage,
  ListProviderModesResponseMessage,
  MutableDaemonConfig,
  MutableDaemonConfigPatch,
  ProviderDiagnosticResponseMessage,
  ProviderUsageListResponseMessage,
  ProjectPlacementPayload,
  RefreshProvidersSnapshotResponseMessage,
  SessionOutboundMessage,
  WorkspaceDescriptorPayload,
  WorkspaceArchiveWarning,
  WorkspaceCreateRequest,
} from "@getpaseo/protocol/messages";
import type { DaemonPermission } from "@getpaseo/protocol/daemon-permissions";
export type { DaemonPermission } from "@getpaseo/protocol/daemon-permissions";
import type {
  AccessAccountEntry,
  AccessAccountSummary,
  AccessAccountUpsertExternalInput,
  AccessInvitationRequest,
  AccessInvitationSummary,
  AccessMode,
  AccessPolicy,
  SessionScope,
} from "@getpaseo/protocol/access";
import {
  AgentProviderSwitchError,
  attachAccessAccountsListener,
  DaemonClient,
  SDK_CLIENT_CAPABILITIES,
  type AccessAccountsSnapshot,
  type AccessSessionEvictTarget,
  type CreateAgentRequestOptions,
} from "./daemon-client.js";
import { toRequestOptions, type BySpaceRequestOptions } from "./request-options/index.js";
export type { BySpaceRequestOptions };
export {
  AgentProviderSwitchError,
  DaemonRpcError,
  DictationStreamError,
  HostFeatureUnsupportedError,
  buildDeviceAuthTranscript,
  createMemoryDeviceKeyStore,
  DEVICE_AUTH_TRANSCRIPT_PREFIX,
  deriveEd25519PublicKeyB64,
  generateDeviceKeypair,
  parseDeviceKeypairJson,
  serializeDeviceKeypairJson,
  signDeviceAuthChallenge,
  type AccessAccountsSnapshot,
  type AccessSessionEvictTarget,
  type DeviceKeypair,
  type DeviceKeyStore,
  type DictationStreamErrorOptions,
  type PerDaemonDeviceKeys,
  type SetRelayConfigInput,
  type SetRelayConfigResult,
  type StartDictationStreamOptions,
} from "./daemon-client.js";
export type { DaemonRelayStatus } from "@getpaseo/protocol/messages";
export type {
  AccessAccountAvatarGetResponse,
  AccessAccountAvatarSetResponse,
  AccessAccountEntry,
  AccessAccountRevokeResponse,
  AccessAccountSummary,
  AccessAccountUpdateResponse,
  AccessAccountUpsertExternalInput,
  AccessAccountUpsertExternalResponse,
  AccessAvatarPayload,
  AccessAvatarSource,
  AccessCredentialRevokeResponse,
  AccessCredentialSummary,
  AccessInvitationCreateResponse,
  AccessInvitationListResponse,
  AccessInvitationRequest,
  AccessInvitationRevokeResponse,
  AccessInvitationSummary,
  AccessInvitationTargetKind,
  AccessMode,
  AccessPolicy,
  AccessPolicySetResponse,
  AccessSessionEvictResponse,
  AccessSessionSetScopeResponse,
  AccessStatusGetResponse,
  SessionScope,
} from "@getpaseo/protocol/access";
export {
  AgentQueueCollection,
  ARCHIVE_HEAD_LIMIT,
  ArchivedAgentHead,
  ArchivedWorkspaceHead,
  LiveHeartbeatCollection,
} from "@getpaseo/protocol/sync/resources";
export type {
  SyncCollectionDescriptor,
  SyncCursor,
  SyncPageRequest,
  SyncResponseMeta,
  SyncStreamDescriptor,
  SyncUpdatePayload,
} from "@getpaseo/protocol/sync/descriptor";
export {
  type CollectionReducer,
  type CollectionState,
  createCollectionReducer,
  decodePersistedSyncState,
  encodePersistedSyncState,
  formatSyncPartitionKey,
  parseSyncPartitionKey,
  type PersistedSyncState,
  type SyncBackoff,
  type SyncOptimisticHandle,
  type SyncOptimisticOverlay,
  type SyncPersistence,
  type SyncReducer,
  type SyncRequestOptions,
  SyncRpcError,
  type SyncSnapshot,
  type SyncStatus,
  type SyncStore,
  type SyncStoreOptions,
  type SyncStreamStoreOptions,
} from "./sync/index.js";
import {
  createTerminalActions,
  type BySpaceTerminalActions,
  type BySpaceWorkspaceTerminalActions,
} from "./terminals/index.js";
export type {
  BySpaceTerminal,
  BySpaceTerminalActions,
  BySpaceTerminalHandle,
  BySpaceTerminalCreateOptions,
  BySpaceTerminalListOptions,
  BySpaceTerminalListResult,
  BySpaceTerminalCaptureOptions,
  BySpaceTerminalCaptureResult,
  BySpaceWorkspaceTerminalActions,
  BySpaceTerminalStreamEvent,
  BySpaceTerminalSubscribeOptions,
  BySpaceTerminalSubscription,
} from "./terminals/index.js";
import type {
  AgentBackgroundWorkItem,
  AgentProviderSwitchTarget,
  AgentQueueItem,
  AgentQueueListResult,
  AgentQueuePromoteResult,
  AgentQueueWithdrawResult,
  FetchAgentsEntry,
  FetchAgentsOptions,
  FetchAgentsPageInfo,
  AgentForkContextPayload,
  FetchAgentTimelineCursor,
  FetchAgentTimelineDirection,
  FetchAgentTimelineOptions,
  FetchAgentTimelinePayload,
  FetchAgentTimelineProjection,
  SendMessageOptions,
  WaitForFinishResult,
} from "./daemon-client.js";

/**
 * Coding turns routinely run for minutes, so the handle waits far longer than
 * the transport's own conservative default.
 */
const DEFAULT_WAIT_FOR_FINISH_MS = 10 * 60_000;

export type ConnectionState =
  | { status: "idle" }
  | { status: "connecting"; attempt: number }
  | { status: "connected" }
  | { status: "disconnected"; reason?: string }
  | { status: "disposed" };

export interface BySpaceLogger {
  debug(obj: object, msg?: string): void;
  info(obj: object, msg?: string): void;
  warn(obj: object, msg?: string): void;
  error(obj: object, msg?: string): void;
}

export interface BySpaceClientConfig {
  capabilities?: DaemonClientConfig["capabilities"];
  frameCodecs?: DaemonClientConfig["frameCodecs"];
  url: string;
  clientId?: string;
  appVersion?: string;
  runtimeGeneration?: number | null;
  password?: string;
  deviceKeyStore?: DaemonClientConfig["deviceKeyStore"];
  deviceLabel?: DaemonClientConfig["deviceLabel"];
  invite?: DaemonClientConfig["invite"];
  onInviteConsumed?: DaemonClientConfig["onInviteConsumed"];
  serverId?: DaemonClientConfig["serverId"];
  pinnedDaemonPublicKeyB64?: DaemonClientConfig["pinnedDaemonPublicKeyB64"];
  authHeader?: string;
  suppressSendErrors?: boolean;
  logger?: BySpaceLogger;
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
}

export type BySpaceWorkspace = WorkspaceDescriptorPayload;
export type BySpaceAgent = AgentSnapshotPayload;
export type BySpaceAgentListOptions = FetchAgentsOptions;
export interface BySpaceAgentListResult {
  subscription?: OwnedSubscription<BySpaceAgentListResult>;
  requestId: string;
  subscriptionId?: string | null;
  entries: FetchAgentsEntry[];
  pageInfo: FetchAgentsPageInfo;
}
export type BySpaceWorkspaceListOptions = Omit<
  FetchWorkspacesRequestMessage,
  "type" | "requestId"
> & {
  requestId?: string;
  signal?: AbortSignal;
};

export interface BySpaceWorkspaceListResult {
  subscription?: OwnedSubscription<BySpaceWorkspaceListResult>;
  requestId: string;
  subscriptionId?: string | null;
  entries: BySpaceWorkspace[];
  emptyProjects: FetchWorkspacesResponseMessage["payload"]["emptyProjects"];
  sync?: FetchWorkspacesResponseMessage["payload"]["sync"];
  pageInfo: FetchWorkspacesResponseMessage["payload"]["pageInfo"];
}

export interface BySpaceWorkspaceOpenOptions {
  cwd: string;
  requestId?: string;
}

export type BySpaceWorkspaceCreateOptions = Omit<
  WorkspaceCreateRequest,
  "type" | "requestId" | "agent" | "subscribe"
> & {
  requestId?: string;
  agent?: Omit<
    BySpaceAgentCreateOptions,
    "worktree" | "git" | "onEvent" | "idempotencyKey" | "requestId"
  >;
  onEvent?: (snapshot: CreationSnapshot) => void;
};

/** What archiving would destroy or interrupt. `plugin` is set when a plugin reported it. */
export type BySpaceArchiveWarning = WorkspaceArchiveWarning;

export interface BySpaceWorkspaceArchiveOptions {
  /** Archive even when BySpace or a plugin warns. Plugin checks do not run. */
  force?: boolean;
  requestId?: string;
}

export interface BySpaceWorkspaceArchiveResult {
  requestId: string;
  workspaceId: string;
  /** Null when the archive did not happen; `warnings` then says why when it was blocked. */
  archivedAt: string | null;
  error: string | null;
  /** Present when warnings blocked the archive. Nothing was changed; pass `force` to proceed. */
  warnings?: BySpaceArchiveWarning[];
}

export type BySpaceWorkspaceUpdate = Extract<
  SessionOutboundMessage,
  { type: "workspace_update" }
>["payload"];

export type BySpaceWorkspaceUpdateHandler = (update: BySpaceWorkspaceUpdate) => void;

export interface BySpaceWorkspaceHandle {
  readonly id: string;
  readonly projectId: string | null;
  readonly directory: string | null;
  readonly name: string | null;
  readonly status: BySpaceWorkspace["status"] | null;
  /** Data plugins stored on the workspace. BySpace never reads a key. */
  readonly metadata: NonNullable<BySpaceWorkspace["metadata"]> | null;
  readonly agents: {
    create(options: BySpaceWorkspaceAgentCreateOptions): Promise<BySpaceAgentHandle>;
  };
  readonly terminals: BySpaceWorkspaceTerminalActions;
  /** Scripts and services from the workspace's `byspace.json`. */
  readonly scripts: BySpaceWorkspaceScriptsHandle;
  current(): BySpaceWorkspace | null;
  refresh(options?: { requestId?: string }): Promise<BySpaceWorkspace | null>;
  setTitle(title: string | null, requestId?: string): Promise<{ title: string | null }>;
  /** Top-level keys replace; `null` removes the key. Requires workspace update support or `entityMetadata`. */
  setMetadata(patch: Record<string, JsonValue>): Promise<void>;
  setPinned(pinned: boolean): Promise<{ pinnedAt: string | null }>;
  /** `color` applies only when the label is new; an existing label keeps its own. */
  setLabel(
    name: string,
    options: { assigned: boolean; color?: BySpaceWorkspaceLabelColor },
  ): Promise<{ labels: string[] }>;
  /** Clears the attention state of the workspace's agents. */
  clearAttention(options?: BySpaceRequestOptions): Promise<void>;
  markUnread(options?: BySpaceRequestOptions): Promise<void>;
  /** Says whether this archived workspace can be restored. */
  inspectRecovery(options?: BySpaceRequestOptions): Promise<BySpaceWorkspaceRecoveryState>;
  /** Brings an archived workspace back. Waits without a deadline unless `timeoutMs` is set. */
  restore(options?: BySpaceRequestOptions): Promise<void>;
  setBaseBranch(options: {
    baseRef: string;
    requestId?: string;
  }): Promise<{ baseRef: string | null }>;
  archive(options?: BySpaceWorkspaceArchiveOptions): Promise<BySpaceWorkspaceArchiveResult>;
  // COMPAT(workspaceArchiveWarnings): added in v0.22.0, remove after 2027-06-15.
  /** @deprecated Pass `{ requestId }` instead. */
  archive(requestId: string | undefined): Promise<BySpaceWorkspaceArchiveResult>;
  /**
   * Subscribes to already-emitted daemon workspace_update events for this id.
   * This returns a local unsubscribe function; it does not own app cache state or
   * send a daemon unsubscribe RPC. Call `workspaces.list({ subscribe: {} })` when
   * the daemon should start streaming workspace directory updates.
   */
  subscribe(handler: (update: BySpaceWorkspaceUpdate) => void): () => void;
}

export interface BySpaceWorkspaceActions {
  /** The host's catalog of workspace labels. */
  readonly labels: BySpaceWorkspaceLabelActions;
  listArchived(
    options?: BySpaceWorkspaceArchivedListOptions,
  ): Promise<BySpaceWorkspaceArchivedListResult>;
  list(options: BySpaceWorkspaceListOptions & { subscribe: {} }): Promise<
    BySpaceWorkspaceListResult & {
      subscriptionId: string;
      subscription: OwnedSubscription<BySpaceWorkspaceListResult>;
    }
  >;
  list(options?: BySpaceWorkspaceListOptions): Promise<BySpaceWorkspaceListResult>;
  ref(workspace: string | BySpaceWorkspace): BySpaceWorkspaceHandle;
  open(
    input: string | BySpaceWorkspaceOpenOptions,
    requestId?: string,
  ): Promise<BySpaceWorkspaceHandle>;
  create(options: BySpaceWorkspaceCreateOptions): Promise<BySpaceWorkspaceHandle>;
  archive(
    workspace: string | BySpaceWorkspaceHandle,
    options?: BySpaceWorkspaceArchiveOptions,
  ): Promise<BySpaceWorkspaceArchiveResult>;
  // COMPAT(workspaceArchiveWarnings): added in v0.22.0, remove after 2027-06-15.
  /** @deprecated Pass `{ requestId }` instead. */
  archive(
    workspace: string | BySpaceWorkspaceHandle,
    requestId: string | undefined,
  ): Promise<BySpaceWorkspaceArchiveResult>;
  /**
   * Local event subscription over the low-level driver's workspace_update stream.
   * The returned function only removes this SDK listener.
   */
  subscribe(handler: BySpaceWorkspaceUpdateHandler): () => void;
}

type BySpaceAgentSessionConfig = CreateAgentRequestMessage["config"];
export type BySpaceAgentProvider = BySpaceAgentSessionConfig["provider"];

export type BySpaceProviderFeatureValues = Record<string, unknown>;

export interface BySpaceAgentConfig {
  /** Provider and model in `provider/model` format. */
  provider: string;
  modeId?: BySpaceAgentSessionConfig["modeId"];
  thinkingOptionId?: BySpaceAgentSessionConfig["thinkingOptionId"];
  /** @deprecated Put these in `options`; they are folded into it on send. */
  featureValues?: BySpaceProviderFeatureValues;
  /**
   * JSON-safe provider settings, validated by the selected provider. They include the settings the
   * provider offers a composer control for, such as `service_tier` or `fast_mode`.
   */
  options?: BySpaceAgentSessionConfig["providerOptions"];
  systemPrompt?: BySpaceAgentSessionConfig["systemPrompt"];
  toolPolicy?: BySpaceAgentSessionConfig["toolPolicy"];
  mcpServers?: BySpaceAgentSessionConfig["mcpServers"];
}

export interface BySpaceAgentCreateOptions {
  idempotencyKey?: string;
  agentId?: string;
  onEvent?: (snapshot: CreationSnapshot) => void;
  config: BySpaceAgentConfig;
  cwd: string;
  parent?: string | AgentAddress | BySpaceAgentHandle;
  title?: BySpaceAgentSessionConfig["title"];
  env?: CreateAgentRequestMessage["env"];
  prompt?: string;
  clientMessageId?: string;
  outputSchema?: Record<string, unknown>;
  images?: CreateAgentRequestMessage["images"];
  attachments?: CreateAgentRequestMessage["attachments"];
  git?: CreateAgentRequestMessage["git"];
  worktree?: CreateAgentRequestMessage["worktree"];
  autoArchive?: CreateAgentRequestMessage["autoArchive"];
  /**
   * Creates a background agent: hidden from default lists, tabs, the parent's subagent track
   * and notifications, and still addressable by id. A workspace this call creates is
   * background too. With a parent and no value, the parent's own background applies.
   */
  background?: CreateAgentRequestMessage["background"];
  requestId?: string;
  labels?: Record<string, string>;
  /** Data plugins store on the agent: JSON values under keys such as `"linear.issue"`. */
  metadata?: CreateAgentRequestMessage["metadata"];
}

export type BySpaceWorkspaceAgentCreateOptions = Omit<BySpaceAgentCreateOptions, "cwd">;

export interface BySpaceAgentRefetchResult {
  agent: BySpaceAgent;
  project: ProjectPlacementPayload | null;
}

export interface BySpaceAgentTimelineRefetchOptions {
  direction?: FetchAgentTimelineDirection;
  cursor?: FetchAgentTimelineCursor;
  /**
   * Maximum projected entries to return, capped at the host's page budget (200 rows / 512 KiB).
   * Omitted or `0` returns one default bounded page.
   */
  limit?: number;
  projection?: FetchAgentTimelineProjection;
  /**
   * Extends `tail` and `before` pages back toward the start of the oldest turn reached while
   * staying within the host's page budget. A large turn can span multiple pages; while `hasOlder`
   * is true, follow `startCursor` with `before` requests or use `pages()`.
   */
  wholeTurns?: boolean;
  requestId?: string;
  /** How long to wait for the host to answer. */
  timeoutMs?: number;
  /** Cancels the request if aborted before the host answers. */
  signal?: AbortSignal;
}

export interface BySpaceAgentTimelineSearchOptions extends BySpaceRequestOptions {
  /** `nextCursor` of the previous page. Omit for the first page. */
  cursor?: number;
}

export interface BySpaceAgentTimelineSearchLocation {
  /** Timeline position of the matching message. */
  readonly seq: number;
  readonly role: "user" | "assistant";
  /** Estimated number of matches in the message. Absent on hosts older than v0.9.0. */
  readonly count?: number;
}

export interface BySpaceAgentTimelineSearchResult {
  /** Timeline epoch the `seq` values belong to. */
  readonly epoch: string;
  readonly locations: readonly BySpaceAgentTimelineSearchLocation[];
  /** `null` on the last page. */
  readonly nextCursor: number | null;
}

export interface BySpaceAgentTimelinePrompt {
  readonly seq: number;
  readonly timestamp: string;
  readonly preview: string;
}

export interface BySpaceAgentTimelinePromptsResult {
  /** Timeline epoch the `seq` values belong to. */
  readonly epoch: string;
  readonly prompts: readonly BySpaceAgentTimelinePrompt[];
}

/** The provider and settings a chat moves to. Settings you leave out use the provider default. */
export interface BySpaceAgentProviderSwitchTarget {
  provider: BySpaceAgentProvider;
  /** Model ID. `null` or omitted uses the provider default. */
  model?: string | null;
  modeId?: string | null;
  thinkingOptionId?: string | null;
  /** Provider options for the new session. */
  options?: Record<string, unknown>;
}

export interface BySpaceAgentSendOptions extends Omit<SendMessageOptions, "providerSwitch"> {
  /**
   * Switches the chat to this provider when the message leaves the queue, then runs the message
   * there. Requires `activeTurnBehavior: "queue"`. Set the mode with `modeId`, not `sessionMode`.
   */
  providerSwitch?: BySpaceAgentProviderSwitchTarget;
}

export interface BySpaceAgentRunOptions extends BySpaceAgentSendOptions {
  timeoutMs?: number;
}

export type BySpaceAgentRunResult = WaitForFinishResult;
export type BySpaceAgentPermissionResponse = AgentPermissionResponse;

export interface BySpaceAgentRespondToPermissionOptions {
  requestId: string;
  response: BySpaceAgentPermissionResponse;
  /** Resolve once the host confirms the response instead of once it is sent. */
  wait?: boolean;
  /** How long to wait for that confirmation when `wait` is true. Defaults to 15 seconds. */
  timeoutMs?: number;
}

export interface BySpaceAgentUpdatePatch {
  /** New title. A blank title is ignored. */
  title?: string;
  /** Labels merged onto the agent; keys you leave out are kept. */
  labels?: Record<string, string>;
}

export interface BySpaceAgentConfigPatch {
  /** Model ID, or `null` to return to the provider default. */
  model?: string | null;
  modeId?: string;
  /** Thinking option ID, or `null` to return to the provider default. */
  thinkingOptionId?: string | null;
  /** Provider options: top-level keys replace, `null` removes the key. */
  options?: Record<string, unknown>;
}

export interface BySpaceAgentApplyConfigOptions extends BySpaceRequestOptions {
  /** Reject the change if the agent no longer runs on this provider. */
  expectedProvider?: BySpaceAgentProvider;
}

export type BySpaceAgentProviderNotice = AgentProviderNotice;

export interface BySpaceAgentApplyConfigResult {
  /** A message from the provider about how the change takes effect. */
  readonly notice: BySpaceAgentProviderNotice | null;
}

export type BySpaceAgentRewindMode = "conversation" | "files" | "both";

export interface BySpaceAgentRewindOptions extends BySpaceRequestOptions {
  /** The user message to rewind to. */
  messageId: string;
  /** `capabilities.supportsRewind*` says which modes the agent supports. */
  mode: BySpaceAgentRewindMode;
}

export interface BySpaceAgentForkContextOptions extends BySpaceRequestOptions {
  /** Take history up to this timeline position. */
  boundaryCursor?: FetchAgentTimelineCursor;
  /** Take history up to this message. */
  boundaryMessageId?: string;
}

export interface BySpaceAgentForkContextResult {
  /** Pass this in `attachments` when creating the new agent. `null` when there is no history. */
  readonly attachment: AgentForkContextPayload["attachment"];
  readonly itemCount: number;
  readonly boundaryMessageId: string | null;
  readonly boundaryCursor: FetchAgentTimelineCursor | null;
}

export interface BySpaceAgentSwitchProviderOptions
  extends BySpaceAgentProviderSwitchTarget, BySpaceRequestOptions {
  /**
   * What to do with a running turn. `"reject"` (the default) refuses the switch; `"interrupt"`
   * stops the turn once the new provider is known to be available. A turn waiting for a
   * permission answer always refuses the switch.
   */
  activeTurnBehavior?: "reject" | "interrupt";
}

export interface BySpaceAgentSwitchProviderResult {
  readonly agent: BySpaceAgent;
}

export interface BySpaceAgentCommandsOptions {
  requestId?: string;
}

export type BySpaceAgentCommandsResult = ListCommandsResponse["payload"];

export type BySpaceAgentUpdate = Extract<
  SessionOutboundMessage,
  { type: "agent_update" }
>["payload"];

export type BySpaceAgentStream = Extract<
  SessionOutboundMessage,
  { type: "agent_stream" }
>["payload"];

export type BySpaceAgentUpdateHandler = (update: BySpaceAgentUpdate) => void;

export type BySpaceAgentTimelineEvent =
  | BySpaceAgentStream
  | {
      agentId: string;
      event: { type: "replacement"; epoch: string };
    }
  | {
      /**
       * A conversation rewind removed the rows anchored in `[retireFromSeq, seq)` from the active
       * history. Rows after `seq` belong to the rewound conversation.
       */
      agentId: string;
      event: { type: "rewind"; epoch: string; seq: number; retireFromSeq: number };
    }
  | {
      agentId: string;
      subscriptionId: string;
      event: { type: "subscription_restored" };
    }
  | { agentId: string; event: { type: "error"; error: string } };

export type BySpaceAgentTimelineSubscription = ReturnType<DaemonClient["subscribeAgentTimeline"]>;

export interface BySpaceAgentTimelineHandle {
  /**
   * Fetches a fresh timeline page through the existing daemon RPC. If the daemon
   * includes an agent snapshot in the response, the parent handle is updated to
   * that value.
   */
  refetch(options?: BySpaceAgentTimelineRefetchOptions): Promise<FetchAgentTimelinePayload>;
  /**
   * Walks bounded timeline pages one RPC at a time (`tail` -> `before`, or `after` when starting
   * forward from a cursor). Validates monotonic cursors, honors `signal`, rejects if history resets
   * or changes epoch mid-walk, and never issues `limit: 0`.
   */
  pages(options?: BySpaceAgentTimelinePagesOptions): AsyncIterable<FetchAgentTimelinePayload>;
  /**
   * Fetches timeline history into memory in chronological order by walking bounded `pages()` RPCs.
   * Never issues an unbounded `limit: 0` request.
   *
   * Avoid on long chats: buffering an entire history uses memory proportional to chat length and
   * issues many round trips. Prefer `refetch()` for a single recent window or `pages()` to stream
   * and stop early. Pass `maxEntries` and `signal` when you must bound work.
   */
  fetchAll(
    options?: BySpaceAgentTimelineFetchAllOptions,
  ): Promise<BySpaceAgentTimelineFetchAllResult>;
  /**
   * Delivers live events only. After reconnect, subscription_restored precedes
   * subsequent updates. History may have been missed; use refetch() to request
   * the range you need. No history is fetched automatically. A replacement event
   * invalidates the previous epoch. A rewind event removes `[retireFromSeq, seq)`
   * from the active history without changing the epoch. Subscription errors
   * release this observation.
   * Await the returned unsubscribe function's `ready` promise before starting
   * work that must be observed. It rejects if establishment fails.
   */
  subscribe(handler: (event: BySpaceAgentTimelineEvent) => void): BySpaceAgentTimelineSubscription;
  /**
   * Searches the agent's whole history, one page at a time. Rejects when the history changes
   * between pages; search again from the first page.
   */
  search(
    query: string,
    options?: BySpaceAgentTimelineSearchOptions,
  ): Promise<BySpaceAgentTimelineSearchResult>;
  /** Every prompt in the agent's history, with its timeline position and a short preview. */
  listPrompts(options?: BySpaceRequestOptions): Promise<BySpaceAgentTimelinePromptsResult>;
}

export type BySpaceAgentBackgroundWorkItem = AgentBackgroundWorkItem;

export interface BySpaceAgentBackgroundWorkHandle {
  /** Stop one item and wait for provider confirmation. */
  stop(
    item: BySpaceAgentBackgroundWorkItem,
    options?: { requestId?: string; timeout?: number },
  ): Promise<void>;
  /** Reads the agent's current background work once. */
  list(options?: {
    requestId?: string;
    timeout?: number;
  }): Promise<BySpaceAgentBackgroundWorkItem[]>;
  /**
   * Calls `listener` with the agent's current list once the subscription is established, again
   * after each reconnect, then with the full list each time it changes. Returns the unsubscribe
   * function.
   *
   * When reading the current list fails, `options.onError` receives the error and `listener` is
   * not called; without `onError` the error is logged. The read is not retried: the next
   * reconnect reads the list again.
   */
  subscribe(
    listener: (items: BySpaceAgentBackgroundWorkItem[]) => void,
    options?: BySpaceAgentBackgroundWorkSubscribeOptions,
  ): () => void;
}

export interface BySpaceAgentBackgroundWorkSubscribeOptions {
  /** Receives the error when reading the agent's current list fails. */
  onError?: (error: unknown) => void;
}

export type BySpaceAgentQueueItem = AgentQueueItem;
export type BySpaceAgentQueueState = AgentQueueListResult;
export type BySpaceAgentQueueWithdrawResult = AgentQueueWithdrawResult;
export type BySpaceAgentQueuePromoteResult = AgentQueuePromoteResult;

export interface BySpaceAgentQueueSubscribeOptions {
  /** Receives the error when reading the agent's current queue fails. */
  onError?: (error: unknown) => void;
}

export interface BySpaceAgentQueueHandle {
  list(options?: { requestId?: string; timeout?: number }): Promise<BySpaceAgentQueueState>;
  withdraw(
    messageId: string,
    options?: { requestId?: string; timeout?: number },
  ): Promise<BySpaceAgentQueueWithdrawResult>;
  promote(
    messageId: string,
    activeTurnBehavior: ActiveTurnBehavior,
    options?: { requestId?: string; timeout?: number },
  ): Promise<BySpaceAgentQueuePromoteResult>;
  subscribe(
    listener: (state: BySpaceAgentQueueState) => void,
    options?: BySpaceAgentQueueSubscribeOptions,
  ): () => void;
}

export interface BySpaceAgentHandle {
  readonly id: string;
  readonly address: AgentAddress;
  /**
   * `workspaceId` through `background` mirror the last snapshot this handle
   * observed. A handle from `ref()` reads `null` for all of them until
   * `refresh()`, `run()`, `waitForFinish()`, a timeline refetch, or
   * `subscribe()` delivers a snapshot. Optional snapshot values also read as
   * `null`; use `current()` when you need to distinguish those states.
   */
  readonly workspaceId: string | null;
  readonly cwd: string | null;
  readonly status: BySpaceAgent["status"] | null;
  readonly capabilities: BySpaceAgent["capabilities"] | null;
  readonly availableModes: BySpaceAgent["availableModes"] | null;
  readonly pendingPermissions: BySpaceAgent["pendingPermissions"] | null;
  readonly activeTurn: NonNullable<BySpaceAgent["activeTurn"]> | null;
  readonly lastUsage: NonNullable<BySpaceAgent["lastUsage"]> | null;
  readonly lastError: NonNullable<BySpaceAgent["lastError"]> | null;
  /** @deprecated Use `controls` and `options`. */
  readonly features: NonNullable<BySpaceAgent["features"]> | null;
  /** The provider options the agent runs with: `config.json` defaults merged with its own. */
  readonly options: NonNullable<BySpaceAgent["options"]> | null;
  /** How the provider wants its options drawn. Controls hold no value; read `options`. */
  readonly controls: NonNullable<BySpaceAgent["controls"]> | null;
  /** Data plugins stored on the agent. BySpace never reads a key. */
  readonly metadata: NonNullable<BySpaceAgent["metadata"]> | null;
  readonly runtimeInfo: NonNullable<BySpaceAgent["runtimeInfo"]> | null;
  readonly archivedAt: NonNullable<BySpaceAgent["archivedAt"]> | null;
  readonly provider: BySpaceAgent["provider"] | null;
  readonly title: string | null;
  readonly labels: Readonly<BySpaceAgent["labels"]> | null;
  readonly model: string | null;
  readonly currentModeId: string | null;
  /** The configured thinking option; `null` also means the provider default. */
  readonly thinkingOptionId: string | null;
  /** The thinking option in use, including a provider default. */
  readonly effectiveThinkingOptionId: string | null;
  readonly requiresAttention: boolean | null;
  readonly attentionReason: NonNullable<BySpaceAgent["attentionReason"]> | null;
  readonly attentionTimestamp: string | null;
  readonly sessionMetrics: NonNullable<BySpaceAgent["sessionMetrics"]> | null;
  readonly createdAt: string | null;
  readonly updatedAt: string | null;
  readonly lastUserMessageAt: string | null;
  /** Hidden from default lists, tabs and notifications. */
  readonly background: boolean | null;
  readonly timeline: BySpaceAgentTimelineHandle;
  readonly backgroundWork: BySpaceAgentBackgroundWorkHandle;
  readonly queue: BySpaceAgentQueueHandle;
  /** Subagents the provider runs inside this agent's session, not BySpace child agents. */
  readonly providerSubagents: BySpaceAgentProviderSubagentsHandle;
  current(): BySpaceAgent | null;
  refresh(requestId?: string): Promise<BySpaceAgentRefetchResult | null>;
  /**
   * Reopens the provider session with current configuration, rerunning session-open hooks.
   * Interrupts a running turn and returns the refreshed snapshot.
   */
  reload(options?: { requestId?: string }): Promise<BySpaceAgentRefetchResult | null>;
  send(text: string, options?: BySpaceAgentSendOptions): Promise<void>;
  /** Stops the running turn. */
  cancel(options?: BySpaceRequestOptions): Promise<void>;
  /** Permanently deletes the agent and its history. Use `archive()` to keep them. */
  delete(options?: BySpaceRequestOptions): Promise<void>;
  unarchive(options?: BySpaceRequestOptions): Promise<void>;
  clearAttention(options?: BySpaceRequestOptions): Promise<void>;
  update(patch: BySpaceAgentUpdatePatch, options?: BySpaceRequestOptions): Promise<void>;
  /**
   * Changes model, mode, thinking and provider options in one request, so nothing else can
   * interleave between them. A provider rejection can still leave some of them applied.
   */
  applyConfig(
    patch: BySpaceAgentConfigPatch,
    options?: BySpaceAgentApplyConfigOptions,
  ): Promise<BySpaceAgentApplyConfigResult>;
  /** Returns the conversation, the files, or both to an earlier user message. */
  rewind(options: BySpaceAgentRewindOptions): Promise<void>;
  /** Packages the agent's history as an attachment for a new agent. */
  buildForkContext(
    options?: BySpaceAgentForkContextOptions,
  ): Promise<BySpaceAgentForkContextResult>;
  /**
   * Moves the chat to another provider without sending a prompt. The next prompt you send runs
   * there and carries the earlier conversation. Throws `AgentProviderSwitchError` when the host
   * rejects the switch.
   */
  switchProvider(
    options: BySpaceAgentSwitchProviderOptions,
  ): Promise<BySpaceAgentSwitchProviderResult>;
  respondToPermission(options: BySpaceAgentRespondToPermissionOptions): Promise<void>;
  /**
   * Changes the agent's own options: top-level keys replace, `null` removes the key so the
   * `config.json` default (or the provider's own default) applies again. Resolves once the
   * provider has applied the patch; a provider that cannot apply a key live rejects it.
   */
  setOptions(patch: Record<string, unknown>): Promise<void>;
  /** Top-level keys replace; `null` removes the key. Needs a host with `entityMetadata`. */
  setMetadata(patch: Record<string, JsonValue>): Promise<void>;
  /** Sends a prompt and resolves when that turn finishes or needs attention. */
  run(text: string, options?: BySpaceAgentRunOptions): Promise<BySpaceAgentRunResult>;
  /** Waits for the current turn, including one started with `prompt`. */
  waitForFinish(timeoutMs?: number): Promise<BySpaceAgentRunResult>;
  /**
   * Asks the running session for the slash commands and skills it actually
   * loaded. Providers answer from the live session, so this sees built-in and
   * bundled entries that no directory scan can find. The payload carries its own
   * `error` string; a provider that cannot answer reports it there rather than
   * rejecting.
   */
  commands(options?: BySpaceAgentCommandsOptions): Promise<BySpaceAgentCommandsResult>;
  archive(): Promise<{ archivedAt: string }>;
  detach(): Promise<void>;
  subscribe(handler: (update: BySpaceAgentUpdate) => void): () => void;
}

export interface BySpaceAgentActions {
  list(options: BySpaceAgentListOptions & { subscribe: {} }): Promise<
    BySpaceAgentListResult & {
      subscriptionId: string;
      subscription: OwnedSubscription<BySpaceAgentListResult>;
    }
  >;
  list(options?: BySpaceAgentListOptions): Promise<BySpaceAgentListResult>;
  ref(agent: string | BySpaceAgent): BySpaceAgentHandle;
  create(options: BySpaceAgentCreateOptions): Promise<BySpaceAgentHandle>;
  /** Lists provider sessions that no agent holds and `import` can bring in. */
  listRecentProviderSessions(
    options?: BySpaceRecentProviderSessionsOptions,
  ): Promise<BySpaceRecentProviderSessionsResult>;
  /** Imports a provider session as an agent. */
  import(options: BySpaceAgentImportOptions): Promise<BySpaceAgentHandle>;
  /**
   * Local event subscription over the low-level driver's agent_update stream.
   * The returned function only removes this SDK listener.
   */
  subscribe(handler: BySpaceAgentUpdateHandler): () => void;
  /**
   * Calls `listener` with the host's attention alerts: an agent finished, failed or asks for
   * permission. Not every turn raises one. Delivers live events only: await `ready` before starting work whose outcome you must hear about. Release it by
   * calling it, with `release()`, or by disposing the API.
   */
  subscribeAttention(
    listener: (event: BySpaceAgentAttentionEvent) => void,
  ): BySpaceAgentAttentionSubscription;
}

export type BySpaceProviderModelsResult = ListProviderModelsResponseMessage["payload"];
export type BySpaceProviderModesResult = ListProviderModesResponseMessage["payload"];
type BySpaceProviderControlsDraft = ProviderControlsListRequestMessage["draftConfig"];
export interface BySpaceProviderControlsInput extends Omit<
  BySpaceProviderControlsDraft,
  "provider" | "model"
> {
  /** Provider and model in `provider/model` format. */
  provider: string;
}
export type BySpaceProviderControlsResult = ProviderControlsListResponseMessage["payload"];
/** @deprecated Use `BySpaceProviderControlsInput`. */
export type BySpaceProviderFeaturesInput = Omit<
  ListProviderFeaturesRequestMessage["draftConfig"],
  "provider" | "model"
> & { provider: string };
/** @deprecated Use `BySpaceProviderControlsResult`. */
export type BySpaceProviderFeaturesResult = ListProviderFeaturesResponseMessage["payload"];
export type BySpaceProviderAvailabilityResult = ListAvailableProvidersResponse["payload"];
export type BySpaceProviderSnapshotResult = GetProvidersSnapshotResponseMessage["payload"];
export type BySpaceProviderSnapshotUpdate = Extract<
  SessionOutboundMessage,
  { type: "providers_snapshot_update" }
>["payload"];
export type BySpaceProviderRefreshResult = RefreshProvidersSnapshotResponseMessage["payload"];
export type BySpaceProviderDiagnosticResult = ProviderDiagnosticResponseMessage["payload"];
export type BySpaceProviderUsageResult = ProviderUsageListResponseMessage["payload"];
export interface BySpaceProviderUsageOptions {
  requestId?: string;
}

export interface BySpaceProviderListOptions {
  cwd?: string;
  requestId?: string;
}

export interface BySpaceProviderRefreshOptions {
  cwd?: string;
  providers?: BySpaceAgentProvider[];
  requestId?: string;
}

export interface BySpaceProviderWaitOptions extends BySpaceProviderListOptions {
  timeoutMs?: number;
}

export interface BySpaceProviderActions {
  listModels(
    provider: BySpaceAgentProvider,
    options?: BySpaceProviderListOptions,
  ): Promise<BySpaceProviderModelsResult>;
  listModes(
    provider: BySpaceAgentProvider,
    options?: BySpaceProviderListOptions,
  ): Promise<BySpaceProviderModesResult>;
  /**
   * The controls a draft agent would show and the options it would run with, resolved by the
   * daemon from `config.json` defaults and the draft's own `providerOptions`.
   */
  listControls(
    draftConfig: BySpaceProviderControlsInput,
    options?: { requestId?: string },
  ): Promise<BySpaceProviderControlsResult>;
  /** @deprecated Use `listControls`. */
  listFeatures(
    draftConfig: BySpaceProviderFeaturesInput,
    options?: { requestId?: string },
  ): Promise<BySpaceProviderFeaturesResult>;
  listAvailable(options?: { requestId?: string }): Promise<BySpaceProviderAvailabilityResult>;
  snapshot(options?: BySpaceProviderListOptions): Promise<BySpaceProviderSnapshotResult>;
  /** Resolves after the daemon's lazy provider discovery has finished. */
  waitForReady(options?: BySpaceProviderWaitOptions): Promise<BySpaceProviderSnapshotResult>;
  refresh(options?: BySpaceProviderRefreshOptions): Promise<BySpaceProviderRefreshResult>;
  diagnostic(
    provider: BySpaceAgentProvider,
    options?: { requestId?: string },
  ): Promise<BySpaceProviderDiagnosticResult>;
  /** @deprecated Use `byspace.usage.list()`. */
  listUsage(options?: BySpaceProviderUsageOptions): Promise<BySpaceProviderUsageResult>;
  subscribe(handler: (update: BySpaceProviderSnapshotUpdate) => void): () => void;
}

export interface BySpaceConfigActions {
  /**
   * Reads daemon config through the existing config RPC. Provider profiles,
   * custom provider entries, keys/env, custom binaries, and provider enablement
   * are currently config-file-shaped daemon state, so the SDK exposes this raw
   * typed surface instead of pretending there are higher-level provider-settings
   * RPCs.
   */
  get(requestId?: string): Promise<{ requestId: string; config: MutableDaemonConfig }>;
  /**
   * Patches daemon config through the existing config RPC. The daemon validates
   * and persists supported fields; unsupported provider/settings workflows remain
   * daemon gaps until first-class RPCs exist.
   */
  patch(
    config: MutableDaemonConfigPatch & { pluginsEnabled?: never; plugins?: never; hub?: never },
    requestId?: string,
  ): Promise<{ requestId: string; config: MutableDaemonConfig }>;
}

export interface AccessStatus {
  policy: AccessPolicy;
  currentAccount: AccessAccountSummary & { permissions: DaemonPermission[] };
}

export interface BySpaceAccessActions {
  status(): Promise<AccessStatus>;
  setPolicy(input: { mode?: AccessMode; relayRequiresAuth?: true }): Promise<AccessPolicy>;
  accounts: {
    list(): Promise<AccessAccountsSnapshot>;
    observe(listener: (snapshot: AccessAccountsSnapshot) => void): () => void;
    upsertExternal(input: AccessAccountUpsertExternalInput): Promise<AccessAccountEntry>;
    update(
      accountId: string,
      patch: {
        label?: string;
        permissions?: readonly DaemonPermission[];
        metadata?: Record<string, JsonValue>;
      },
    ): Promise<AccessAccountEntry>;
    revoke(accountId: string): Promise<{ revoked: boolean }>;
  };
  credentials: {
    revoke(credentialId: string): Promise<{ revoked: boolean }>;
  };
  invitations: {
    create(
      input: AccessInvitationRequest,
    ): Promise<{ invitation: AccessInvitationSummary; token: string }>;
    list(): Promise<AccessInvitationSummary[]>;
    revoke(invitationId: string): Promise<{ revoked: boolean }>;
  };
  sessions: {
    list(options?: { includeInternal?: boolean }): Promise<DaemonSessionSummary[]>;
    evict(target: AccessSessionEvictTarget): Promise<{ evicted: number }>;
    setScope(
      sessionId: string,
      scope: SessionScope | null,
    ): Promise<{ sessionId: string; updated: boolean; scope: SessionScope | null }>;
  };
}

export interface BySpaceApi {
  readonly hosts: BySpaceHostActions;
  readonly authentication: DaemonClient["authentication"];
  readonly access: BySpaceAccessActions;
  dispose(): Promise<void>;
  observeEvents: DaemonClient["observeEvents"];
  readonly terminals: BySpaceTerminalActions;
  readonly workspaces: BySpaceWorkspaceActions;
  readonly projects: BySpaceProjectActions;
  readonly agents: BySpaceAgentActions;
  readonly providers: BySpaceProviderActions;
  /** Quota and balance reports for the accounts on the host. Needs the `daemon.read` permission. */
  readonly usage: BySpaceUsageActions;
  /** Prompts the host runs on a cron cadence. Needs the `automation.manage` permission. */
  readonly schedules: BySpaceScheduleActions;
  readonly config: BySpaceConfigActions;
}

export interface BySpaceClient extends BySpaceApi {
  connect(): Promise<void>;
  close(): Promise<void>;
  ensureConnected(): void;
  getConnectionState(): ConnectionState;
}

function toProviderSwitchTarget({
  options,
  ...target
}: BySpaceAgentProviderSwitchTarget): AgentProviderSwitchTarget {
  return { ...target, ...(options !== undefined ? { providerOptions: options } : {}) };
}

function toSendMessageOptions({
  providerSwitch,
  ...options
}: BySpaceAgentSendOptions = {}): SendMessageOptions {
  return {
    ...options,
    ...(providerSwitch ? { providerSwitch: toProviderSwitchTarget(providerSwitch) } : {}),
  };
}

export function createBySpaceClient(config: BySpaceClientConfig): BySpaceClient {
  const daemonClient = new DaemonClient({
    ...config,
    capabilities: { ...SDK_CLIENT_CAPABILITIES, ...config.capabilities },
    clientId: config.clientId ?? createGeneratedClientId(),
    clientType: "cli",
  });
  const api = createBySpaceApi(daemonClient);
  return {
    ...api,
    connect: () => daemonClient.connect(),
    close: async () => {
      try {
        await api.dispose();
      } finally {
        await daemonClient.close();
      }
    },
    ensureConnected: () => daemonClient.ensureConnected(),
    getConnectionState: () => daemonClient.getConnectionState(),
  };
}

function toDaemonAgentCreateOptions(
  options: BySpaceAgentCreateOptions,
  placement?: { workspaceId: string; cwd: string },
  serverId?: string,
): CreateAgentRequestOptions {
  const { config: agentConfig, cwd, parent, title, prompt, ...requestOptions } = options;
  const {
    provider: providerModel,
    options: ownOptions,
    featureValues,
    ...runtimeConfig
  } = agentConfig;
  // COMPAT(featureValues): added in v0.15.0, remove after 2027-05-01. An explicit option wins.
  const providerOptions = featureValues ? { ...featureValues, ...ownOptions } : ownOptions;
  const { provider, model } = parseProviderModel(providerModel);
  const relationship = parent ? encodeParent(parent, serverId) : {};
  return {
    ...requestOptions,
    config: {
      ...runtimeConfig,
      provider,
      model,
      cwd: placement?.cwd ?? cwd,
      ...(title !== undefined ? { title } : {}),
      ...(providerOptions !== undefined ? { providerOptions } : {}),
    },
    ...(placement ? { workspaceId: placement.workspaceId } : {}),
    ...(parent
      ? {
          ...relationship,
          labels: { ...requestOptions.labels, ...relationship.labels },
        }
      : {}),
    ...(prompt !== undefined ? { initialPrompt: prompt } : {}),
  };
}

export function createBySpaceApi(
  daemonClient: DaemonClient,
  scopeOptions?: { signal?: AbortSignal },
): BySpaceApi {
  const resources = new Set<OwnedResource<unknown>>();
  const agentListeners = new Set<BySpaceAgentUpdateHandler>();
  const workspaceListeners = new Set<BySpaceWorkspaceUpdateHandler>();
  const lifetime = new AbortController();
  const assertActive = () => {
    if (!lifetime.signal.aborted) return;
    // A closed client says why, which explains more than this API's own state.
    daemonClient.assertOpen();
    throw new Error("BySpace API is disposed");
  };
  // dispose() releases what is still open. `closed` forgets the rest, however each one ended.
  const own: Own = (create) => {
    assertActive();
    const resource = create();
    resources.add(resource);
    void resource.closed.then(() => resources.delete(resource));
    return resource.handle;
  };
  const ownObservation = <T extends OwnedSubscription<unknown>>(create: () => T): T =>
    own(() => observationResource(create()));
  const listenAgents = (handler: BySpaceAgentUpdateHandler) => {
    assertActive();
    agentListeners.add(handler);
    return () => {
      agentListeners.delete(handler);
    };
  };
  const listenWorkspaces = (handler: BySpaceWorkspaceUpdateHandler) => {
    assertActive();
    workspaceListeners.add(handler);
    return () => {
      workspaceListeners.delete(handler);
    };
  };
  const createAgentHandle = createAgentHandleFactory(
    daemonClient,
    listenAgents,
    (agentId, handler) =>
      own(() =>
        subscribeTimeline(agentId, daemonClient.observeTimeline([agentId]), handler, (error) =>
          console.error("Timeline subscription cleanup failed", error),
        ),
      ),
    () => ownObservation(() => daemonClient.observeAgentBackgroundWork()),
    own,
  );
  const createAgent = async (
    options: BySpaceAgentCreateOptions,
    placement?: { workspaceId: string; cwd: string },
  ) => {
    const serverId = daemonClient.getLastServerInfoMessage()?.serverId;
    const foreignParent =
      options.background === undefined ? foreignParentHandle(options.parent, serverId) : null;
    const resolved = foreignParent
      ? await inheritParentBackground(options, foreignParent)
      : options;
    const agent = await daemonClient.createAgent(
      toDaemonAgentCreateOptions(resolved, placement, serverId),
    );
    return createAgentHandle(agent);
  };
  const terminals = createTerminalActions(
    daemonClient,
    async (workspaceId) => {
      const workspace = await createWorkspaceHandle(workspaceId).refresh();
      if (!workspace?.workspaceDirectory) {
        throw new Error(`Workspace ${workspaceId} is not active or has no available directory`);
      }
      return workspace.workspaceDirectory;
    },
    own,
  );
  const createWorkspaceHandle = createWorkspaceHandleFactory(
    daemonClient,
    createAgent,
    terminals,
    listenWorkspaces,
  );

  let disposal: Promise<void> | null = null;
  const dispose = (): Promise<void> => {
    if (disposal) return disposal;
    lifetime.abort();
    scopeOptions?.signal?.removeEventListener("abort", abort);
    agentListeners.clear();
    workspaceListeners.clear();
    disposal = Promise.allSettled([...resources].map((resource) => resource.release())).then(
      (results) => {
        resources.clear();
        const failures = results.flatMap((result) =>
          result.status === "rejected" ? [result.reason] : [],
        );
        if (failures.length)
          throw new AggregateError(failures, "Failed to release API subscriptions");
        return undefined;
      },
    );
    return disposal;
  };
  const abort = () => {
    void dispose().catch((error) => console.error("API subscription cleanup failed", error));
  };
  if (scopeOptions?.signal?.aborted) abort();
  else scopeOptions?.signal?.addEventListener("abort", abort, { once: true });

  const observeEvents: DaemonClient["observeEvents"] = (events, options) =>
    ownObservation(() => daemonClient.observeEvents(events, options));

  const subscribeEvent = (
    event: "project.update" | "providers_snapshot_update",
    update: (message: SessionOutboundMessage) => void,
  ): (() => void) => {
    const observation = observeEvents([event]);
    observation.subscribe({ snapshot: () => {}, update });
    return () => {
      void observation
        .release()
        .catch((error) => console.error("Event subscription cleanup failed", error));
    };
  };

  function listWorkspaces(options: BySpaceWorkspaceListOptions & { subscribe: {} }): Promise<
    BySpaceWorkspaceListResult & {
      subscriptionId: string;
      subscription: OwnedSubscription<BySpaceWorkspaceListResult>;
    }
  >;
  function listWorkspaces(
    options?: BySpaceWorkspaceListOptions,
  ): Promise<BySpaceWorkspaceListResult>;
  async function listWorkspaces(
    options?: BySpaceWorkspaceListOptions,
  ): Promise<BySpaceWorkspaceListResult> {
    if (!options?.subscribe) return daemonClient.fetchWorkspaces(options);
    if (options.subscribe.subscriptionId !== undefined)
      throw new Error("Subscription IDs are assigned by the host");
    const subscription = ownObservation(() => daemonClient.observeWorkspaces(options));
    subscription.subscribe({
      snapshot: () => {},
      update: (message) => {
        if (message.type === "workspace_update")
          for (const listener of workspaceListeners) listener(message.payload);
      },
    });
    return { ...(await subscription.ready), subscription };
  }

  function listAgents(options: BySpaceAgentListOptions & { subscribe: {} }): Promise<
    BySpaceAgentListResult & {
      subscriptionId: string;
      subscription: OwnedSubscription<BySpaceAgentListResult>;
    }
  >;
  function listAgents(options?: BySpaceAgentListOptions): Promise<BySpaceAgentListResult>;
  async function listAgents(options?: BySpaceAgentListOptions): Promise<BySpaceAgentListResult> {
    if (!options?.subscribe) return daemonClient.fetchAgents(options);
    if (options.subscribe.subscriptionId !== undefined)
      throw new Error("Subscription IDs are assigned by the host");
    const subscription = ownObservation(() => daemonClient.observeAgents(options));
    subscription.subscribe({
      snapshot: () => {},
      update: (message) => {
        if (message.type === "agent_update")
          for (const listener of agentListeners) listener(message.payload);
      },
    });
    return { ...(await subscription.ready), subscription };
  }

  return {
    dispose,
    hosts: createHostActions(daemonClient, {
      own,
      assertActive,
      signal: lifetime.signal,
      api: createBySpaceApi,
    }),
    observeEvents,
    terminals,
    projects: createProjectActions({ client: daemonClient, subscribeEvent }),
    workspaces: {
      labels: createWorkspaceLabelActions({ client: daemonClient, own }),
      listArchived: (options) => listArchivedWorkspaces(daemonClient, options),
      list: listWorkspaces,
      ref: (workspace) => createWorkspaceHandle(workspace),
      open: (input, requestId) =>
        openWorkspace(daemonClient, createWorkspaceHandle, input, requestId),
      create: async ({ requestId, agent, ...options }) => {
        const result = await daemonClient.createWorkspace(
          {
            ...options,
            ...(agent
              ? {
                  agent: toDaemonAgentCreateOptions(
                    agent,
                    undefined,
                    daemonClient.getLastServerInfoMessage()?.serverId,
                  ),
                }
              : {}),
          },
          requestId,
        );
        if (result.error || !result.workspace) {
          throw new Error(result.error ?? "The daemon did not create a workspace");
        }
        return createWorkspaceHandle(result.workspace);
      },
      archive: (
        workspace: string | BySpaceWorkspaceHandle,
        options?: BySpaceWorkspaceArchiveOptions | string,
      ) => archiveWorkspace(daemonClient, resolveWorkspaceId(workspace), options),
      subscribe: listenWorkspaces,
    },
    agents: {
      list: listAgents,
      ref: (agent) => createAgentHandle(agent),
      create: (options) => createAgent(options),
      listRecentProviderSessions: (options) => listRecentProviderSessions(daemonClient, options),
      import: async (options) => createAgentHandle(await importAgentSession(daemonClient, options)),
      subscribe: listenAgents,
      subscribeAttention: (listener) =>
        subscribeAgentAttention({ client: daemonClient, own, listener }),
    },
    authentication: {
      ...daemonClient.authentication,
      observeSources: (options) =>
        ownObservation(() =>
          daemonClient.authentication.observeSources({
            signal: options?.signal
              ? AbortSignal.any([lifetime.signal, options.signal])
              : lifetime.signal,
          }),
        ),
      observeAttempt: (id, options) =>
        ownObservation(() =>
          daemonClient.authentication.observeAttempt(id, {
            signal: options?.signal
              ? AbortSignal.any([lifetime.signal, options.signal])
              : lifetime.signal,
          }),
        ),
    },
    providers: {
      listModels: (provider, options) => daemonClient.listProviderModels(provider, options),
      listModes: (provider, options) => daemonClient.listProviderModes(provider, options),
      listFeatures: ({ provider: providerModel, ...draftConfig }, options) => {
        const { provider, model } = parseProviderModel(providerModel);
        return daemonClient.listProviderFeatures({ ...draftConfig, provider, model }, options);
      },
      listControls: ({ provider: providerModel, ...draftConfig }, options) => {
        const { provider, model } = parseProviderModel(providerModel);
        return daemonClient.listProviderControls({ ...draftConfig, provider, model }, options);
      },
      listAvailable: (options) => daemonClient.listAvailableProviders(options),
      snapshot: (options) => daemonClient.getProvidersSnapshot(options),
      waitForReady: (options) =>
        waitForProvidersReady(
          daemonClient,
          observeEvents(["providers_snapshot_update"]),
          lifetime.signal,
          options,
        ),
      refresh: (options) => daemonClient.refreshProvidersSnapshot(options),
      diagnostic: (provider, options) => daemonClient.getProviderDiagnostic(provider, options),
      listUsage: (options) => listProviderUsage(daemonClient, options),
      subscribe: (handler) => {
        return subscribeEvent("providers_snapshot_update", (message) => {
          if (message.type === "providers_snapshot_update") handler(message.payload);
        });
      },
    },
    usage: createUsageActions(daemonClient),
    schedules: createScheduleActions(daemonClient),
    config: {
      get: (requestId) => daemonClient.getDaemonConfig(requestId),
      patch: (patch, requestId) => daemonClient.patchDaemonConfig(patch, requestId),
    },
    access: {
      status: async () => {
        const result = await daemonClient.getAccessStatus();
        return { policy: result.policy, currentAccount: result.currentAccount };
      },
      setPolicy: async (input) => (await daemonClient.setAccessPolicy(input)).policy,
      accounts: {
        list: () => daemonClient.listAccessAccounts(),
        observe: (listener) => {
          const subscription = ownObservation(() => daemonClient.observeAccessAccounts());
          attachAccessAccountsListener(subscription, listener);
          return () => {
            void subscription
              .release()
              .catch((error) =>
                console.error("Access accounts subscription cleanup failed", error),
              );
          };
        },
        upsertExternal: async (input) =>
          (await daemonClient.upsertExternalAccessAccount(input)).account,
        update: async (accountId, { permissions, ...patch }) =>
          (
            await daemonClient.updateAccessAccount({
              accountId,
              ...patch,
              ...(permissions !== undefined ? { permissions: [...permissions] } : {}),
            })
          ).account,
        revoke: async (accountId) => ({
          revoked: (await daemonClient.revokeAccessAccount(accountId)).revoked,
        }),
      },
      credentials: {
        revoke: async (credentialId) => ({
          revoked: (await daemonClient.revokeAccessCredential(credentialId)).revoked,
        }),
      },
      invitations: {
        create: async (input) => {
          const created = await daemonClient.createAccessInvitation(input);
          return { invitation: created.invitation, token: created.token };
        },
        list: async () => (await daemonClient.listAccessInvitations()).invitations,
        revoke: async (invitationId) => ({
          revoked: (await daemonClient.revokeAccessInvitation(invitationId)).revoked,
        }),
      },
      sessions: {
        list: async (options) => (await daemonClient.listConnectedClients(options)).sessions,
        evict: async (target) => ({
          evicted: (await daemonClient.evictAccessSessions(target)).evicted,
        }),
        setScope: async (sessionId, scope) => {
          const result = await daemonClient.setAccessSessionScope(sessionId, scope);
          return { sessionId: result.sessionId, updated: result.updated, scope: result.scope };
        },
      },
    },
  };
}

type WorkspaceHandleFactory = (workspace: string | BySpaceWorkspace) => BySpaceWorkspaceHandle;
type AgentHandleFactory = (agent: string | BySpaceAgent) => BySpaceAgentHandle;
type CreateAgent = (
  options: BySpaceAgentCreateOptions,
  placement?: { workspaceId: string; cwd: string },
) => Promise<BySpaceAgentHandle>;

function createWorkspaceHandleFactory(
  daemonClient: DaemonClient,
  createAgent: CreateAgent,
  terminals: BySpaceTerminalActions,
  listen: (handler: BySpaceWorkspaceUpdateHandler) => () => void,
): WorkspaceHandleFactory {
  return (workspace) => {
    const id = typeof workspace === "string" ? workspace : workspace.id;
    let current = typeof workspace === "string" ? null : workspace;

    const refresh = async (options?: { requestId?: string }) => {
      current = await daemonClient.findWorkspace(id, options);
      return current;
    };

    return {
      id,
      get projectId() {
        return current?.projectId ?? null;
      },
      get directory() {
        return current?.workspaceDirectory ?? null;
      },
      get name() {
        return current?.name ?? null;
      },
      get status() {
        return current?.status ?? null;
      },
      get metadata() {
        return current?.metadata ?? null;
      },
      agents: {
        create: async (options) => {
          const snapshot = current ?? (await refresh());
          if (!snapshot?.workspaceDirectory) {
            throw new Error(`Workspace ${id} has no available directory`);
          }
          return createAgent(
            { ...options, cwd: snapshot.workspaceDirectory },
            { workspaceId: id, cwd: snapshot.workspaceDirectory },
          );
        },
      },
      terminals: {
        create: (options) => terminals.create({ ...options, workspaceId: id }),
        list: (options) => terminals.list({ ...options, workspaceId: id }),
      },
      scripts: createWorkspaceScriptsHandle({ client: daemonClient, workspaceId: id }),
      current: () => current,
      refresh,
      setTitle: (title, requestId) => daemonClient.setWorkspaceTitle(id, title, requestId),
      setMetadata: async (patch) => {
        const metadata = await daemonClient.setWorkspaceMetadata(id, patch);
        if (current) current = { ...current, metadata };
      },
      setPinned: (pinned) => daemonClient.setWorkspacePinned(id, pinned),
      setLabel: (name, options) =>
        assignWorkspaceLabel({
          client: daemonClient,
          workspaceId: id,
          name,
          assigned: options.assigned,
          color: options.color,
        }),
      clearAttention: (options) =>
        daemonClient.clearWorkspaceAttention(id, toRequestOptions(options)),
      markUnread: async (options) => {
        // COMPAT(workspaceMarkUnread): added in v0.5.0, remove gate after 2027-08-20.
        requireHostFeature(
          daemonClient,
          "workspaceMarkUnread",
          "Update the host to mark workspaces unread.",
        );
        const { requestId, timeout } = toRequestOptions(options);
        await daemonClient.markWorkspaceUnread(id, requestId, timeout);
      },
      inspectRecovery: (options) => inspectWorkspaceRecovery(daemonClient, id, options),
      restore: async (options) => {
        await restoreWorkspace(daemonClient, id, options);
        if (current) current = { ...current, archivingAt: null };
      },
      setBaseBranch: (options) =>
        daemonClient.setWorkspaceBaseBranch({ ...options, workspaceId: id }),
      archive: async (options?: BySpaceWorkspaceArchiveOptions | string) => {
        const result = await archiveWorkspace(daemonClient, id, options);
        if (current) {
          current = { ...current, archivingAt: result.archivedAt };
        }
        return result;
      },
      subscribe: (handler) =>
        listen((update) => {
          if (update.kind === "upsert" && update.workspace.id === id) {
            current = update.workspace;
            handler(update);
          }
          if (update.kind === "remove" && update.id === id) {
            handler(update);
          }
        }),
    };
  };
}

function subscribeAgentObservation<T>(
  createObservation: () => OwnedSubscription<unknown>,
  fetchSnapshot: () => Promise<T>,
  extractUpdate: (message: SessionOutboundMessage) => T | null,
  listener: (value: T) => void,
  options: { onError?: (error: unknown) => void; label: string },
): () => void {
  const observation = createObservation();
  // Bumped by every delivery so a list answered after a newer update is dropped.
  let sequence = 0;
  let released = false;
  const reportError = (error: unknown) => {
    if (released) return;
    if (options.onError) options.onError(error);
    else console.error(`${options.label} subscription failed`, error);
  };
  observation.subscribe({
    error: reportError,
    snapshot: () => {
      const listed = ++sequence;
      void fetchSnapshot()
        .then((value) => {
          if (!released && listed === sequence) listener(value);
          return undefined;
        })
        .catch(reportError);
    },
    update: (message) => {
      const value = extractUpdate(message);
      if (value === null) return;
      sequence++;
      listener(value);
    },
  });
  return () => {
    released = true;
    void observation
      .release()
      .catch((error) => console.error(`${options.label} subscription cleanup failed`, error));
  };
}

function createAgentHandleFactory(
  daemonClient: DaemonClient,
  listen: (handler: BySpaceAgentUpdateHandler) => () => void,
  subscribeAgentTimeline: DaemonClient["subscribeAgentTimeline"],
  observeBackgroundWork: () => ReturnType<DaemonClient["observeAgentBackgroundWork"]>,
  own: Own,
): AgentHandleFactory {
  return (agent) => {
    const id = typeof agent === "string" ? agent : agent.id;
    let current = typeof agent === "string" ? null : agent;

    // The host decides what an update or config change resolves to, so read it back.
    const readBackSnapshot = async (options: BySpaceRequestOptions | undefined) => {
      if (!current) return;
      try {
        const result = await daemonClient.fetchAgent({ agentId: id, timeout: options?.timeoutMs });
        current = result?.agent ?? null;
      } catch {
        // The change already happened; rejecting would report it as failed.
      }
    };

    const fetchTimelinePageWithSnapshot = async (options: FetchAgentTimelineOptions = {}) => {
      const result = await daemonClient.fetchAgentTimeline(id, options);
      if (result.agent) {
        current = result.agent;
      }
      return result;
    };

    let serverId = daemonClient.getLastServerInfoMessage()?.serverId;
    const handle: BySpaceAgentHandle = {
      id,
      get address() {
        serverId ??= daemonClient.getLastServerInfoMessage()?.serverId;
        if (!serverId) throw new Error("Connect to a host before obtaining an agent address");
        return { serverId, agentId: id };
      },
      timeline: {
        refetch: ({ requestId, timeoutMs, ...options } = {}) =>
          fetchTimelinePageWithSnapshot({
            ...options,
            ...toRequestOptions({ requestId, timeoutMs }),
          }),
        pages: (options) => iterateAgentTimelinePages(fetchTimelinePageWithSnapshot, options),
        fetchAll: (options) => fetchAllAgentTimeline(fetchTimelinePageWithSnapshot, options),
        subscribe: (handler) =>
          subscribeAgentTimeline(id, (message) => {
            switch (message.type) {
              case "agent_stream":
                return handler(message.payload);
              case "agent.timeline.subscription_restored":
                return handler({
                  agentId: id,
                  subscriptionId: message.payload.subscriptionId,
                  event: { type: "subscription_restored" },
                });
              case "agent.timeline.error":
                return handler({
                  agentId: id,
                  event: { type: "error", error: message.payload.error },
                });
              case "agent.timeline.replacement":
                return handler({
                  agentId: id,
                  event: { type: "replacement", epoch: message.payload.epoch },
                });
              case "agent.timeline.rewind":
                return handler({
                  agentId: id,
                  event: {
                    type: "rewind",
                    epoch: message.payload.epoch,
                    seq: message.payload.seq,
                    retireFromSeq: message.payload.retireFromSeq,
                  },
                });
            }
          }),
        search: async (query, options) => {
          const { epoch, locations, nextCursor } = await daemonClient.searchAgentTimeline({
            agentId: id,
            query,
            cursor: options?.cursor,
            ...toRequestOptions(options),
          });
          return { epoch, locations, nextCursor };
        },
        listPrompts: async (options) => {
          const { epoch, prompts } = await daemonClient.listAgentTimelinePrompts(
            id,
            toRequestOptions(options),
          );
          return { epoch, prompts };
        },
      },
      backgroundWork: {
        stop: (item, options) => daemonClient.stopAgentBackgroundWork(id, item, options),
        list: (options) => daemonClient.listAgentBackgroundWork(id, options),
        subscribe: (listener, options) =>
          subscribeAgentObservation(
            observeBackgroundWork,
            () => daemonClient.listAgentBackgroundWork(id),
            (message) =>
              message.type === "agent.background_work.update" && message.payload.agentId === id
                ? message.payload.items
                : null,
            listener,
            { onError: options?.onError, label: "Background work" },
          ),
      },
      queue: {
        list: (options) => daemonClient.listAgentQueue(id, options),
        withdraw: (messageId, options) =>
          daemonClient.withdrawAgentQueueItem(id, messageId, options),
        promote: (messageId, activeTurnBehavior, options) =>
          daemonClient.promoteAgentQueueItem(id, messageId, activeTurnBehavior, options),
        subscribe: (listener, options) => {
          const store = daemonClient.agentQueue(id);
          let lastDelivered: unknown = null;
          let lastReportedError: Error | null = null;
          const deliver = () => {
            const snapshot = store.getSnapshot();
            if (snapshot.error) {
              if (snapshot.error !== lastReportedError) {
                lastReportedError = snapshot.error;
                if (options?.onError) options.onError(snapshot.error);
                else console.error("Agent queue subscription failed", snapshot.error);
              }
              return;
            }
            lastReportedError = null;
            if (snapshot.status !== "ready" || !snapshot.data || snapshot.data === lastDelivered) {
              return;
            }
            lastDelivered = snapshot.data;
            listener({ held: snapshot.data.meta.held, items: [...snapshot.data.items] });
          };
          const release = own(() => closable(store.subscribe(deliver)));
          deliver();
          return () => {
            void release();
          };
        },
      },
      providerSubagents: createProviderSubagentsHandle({
        client: daemonClient,
        parentAgentId: id,
        own,
      }),
      get workspaceId() {
        return current?.workspaceId ?? null;
      },
      get cwd() {
        return current?.cwd ?? null;
      },
      get status() {
        return current?.status ?? null;
      },
      get capabilities() {
        return current?.capabilities ?? null;
      },
      get availableModes() {
        return current?.availableModes ?? null;
      },
      get pendingPermissions() {
        return current?.pendingPermissions ?? null;
      },
      get activeTurn() {
        return current?.activeTurn ?? null;
      },
      get lastUsage() {
        return current?.lastUsage ?? null;
      },
      get lastError() {
        return current?.lastError ?? null;
      },
      get features() {
        return current?.features ?? null;
      },
      get options() {
        return current?.options ?? null;
      },
      get controls() {
        return current?.controls ?? null;
      },
      get metadata() {
        return current?.metadata ?? null;
      },
      get runtimeInfo() {
        return current?.runtimeInfo ?? null;
      },
      get archivedAt() {
        return current?.archivedAt ?? null;
      },
      get provider() {
        return current?.provider ?? null;
      },
      get title() {
        return current?.title ?? null;
      },
      get labels() {
        return current?.labels ?? null;
      },
      get model() {
        return current?.model ?? null;
      },
      get currentModeId() {
        return current?.currentModeId ?? null;
      },
      get thinkingOptionId() {
        return current?.thinkingOptionId ?? null;
      },
      get effectiveThinkingOptionId() {
        return current?.effectiveThinkingOptionId ?? null;
      },
      get requiresAttention() {
        return current ? (current.requiresAttention ?? false) : null;
      },
      get attentionReason() {
        return current?.attentionReason ?? null;
      },
      get attentionTimestamp() {
        return current?.attentionTimestamp ?? null;
      },
      get sessionMetrics() {
        return current?.sessionMetrics ?? null;
      },
      get createdAt() {
        return current?.createdAt ?? null;
      },
      get updatedAt() {
        return current?.updatedAt ?? null;
      },
      get lastUserMessageAt() {
        return current?.lastUserMessageAt ?? null;
      },
      get background() {
        return current ? (current.background ?? false) : null;
      },
      current: () => current,
      refresh: async (requestId) => {
        const result = await daemonClient.fetchAgent({ agentId: id, requestId });
        current = result?.agent ?? null;
        return result;
      },
      reload: async (options) => {
        await daemonClient.refreshAgent(id, options?.requestId);
        const result = await daemonClient.fetchAgent({ agentId: id });
        current = result?.agent ?? null;
        return result;
      },
      send: async (text, options) => {
        await daemonClient.sendAgentMessage(id, text, toSendMessageOptions(options));
      },
      setOptions: async (patch) => {
        await daemonClient.setAgentOptions(id, patch);
      },
      setMetadata: async (patch) => {
        const metadata = await daemonClient.setAgentMetadata(id, patch);
        if (current) current = { ...current, metadata };
      },
      respondToPermission: async ({ requestId, response, wait, timeoutMs }) => {
        if (!wait) {
          await daemonClient.respondToPermission(id, requestId, response);
          return;
        }
        daemonClient.assertPermissionConfirmationSupported();
        await daemonClient.respondToPermissionAndWait(id, requestId, response, timeoutMs);
      },
      cancel: async (options) => {
        const result = await daemonClient.cancelAgentRun(id, toRequestOptions(options));
        if (result.agent) current = result.agent;
      },
      delete: async (options) => {
        await daemonClient.deleteAgent(id, toRequestOptions(options));
        current = null;
      },
      unarchive: async (options) => {
        await daemonClient.unarchiveAgent(id, toRequestOptions(options));
        if (current) current = { ...current, archivedAt: null };
      },
      clearAttention: async (options) => {
        const { agents } = await daemonClient.clearAgentAttentionWithSnapshots(
          id,
          toRequestOptions(options),
        );
        const cleared = agents.find((snapshot) => snapshot.id === id);
        if (cleared) {
          current = cleared;
        } else if (current) {
          current = {
            ...current,
            requiresAttention: false,
            attentionReason: null,
            attentionTimestamp: null,
          };
        }
      },
      update: async ({ title, labels }, options) => {
        await daemonClient.updateAgent(id, { name: title, labels }, toRequestOptions(options));
        await readBackSnapshot(options);
      },
      applyConfig: async ({ model, ...patch }, options) => {
        const notice = await daemonClient.applyAgentConfig(
          id,
          { ...patch, ...(model !== undefined ? { modelId: model } : {}) },
          { ...toRequestOptions(options), expectedProvider: options?.expectedProvider },
        );
        await readBackSnapshot(options);
        return { notice };
      },
      rewind: async ({ messageId, mode, ...options }) => {
        await daemonClient.rewindAgent(id, messageId, mode, toRequestOptions(options));
      },
      buildForkContext: async ({ boundaryCursor, boundaryMessageId, ...options } = {}) => {
        const result = await daemonClient.buildAgentForkContext(id, {
          boundaryCursor,
          boundaryMessageId,
          ...toRequestOptions(options),
        });
        return {
          attachment: result.attachment,
          itemCount: result.itemCount,
          boundaryMessageId: result.boundaryMessageId,
          boundaryCursor: result.boundaryCursor ?? null,
        };
      },
      switchProvider: async ({ activeTurnBehavior, requestId, timeoutMs, ...target }) => {
        try {
          const switched = await daemonClient.switchAgentProvider(
            id,
            { ...toProviderSwitchTarget(target), activeTurnBehavior },
            toRequestOptions({ requestId, timeoutMs }),
          );
          current = switched.agent;
          return switched;
        } catch (error) {
          if (error instanceof AgentProviderSwitchError && error.agent) current = error.agent;
          throw error;
        }
      },
      run: async (text, options) => {
        const { timeoutMs, ...sendOptions } = options ?? {};
        await daemonClient.sendAgentMessage(id, text, toSendMessageOptions(sendOptions));
        const result = await daemonClient.waitForFinish(
          id,
          timeoutMs ?? DEFAULT_WAIT_FOR_FINISH_MS,
        );
        if (result.final) {
          current = result.final;
        }
        return result;
      },
      waitForFinish: async (timeoutMs) => {
        const result = await daemonClient.waitForFinish(
          id,
          timeoutMs ?? DEFAULT_WAIT_FOR_FINISH_MS,
        );
        if (result.final) {
          current = result.final;
        }
        return result;
      },
      commands: (options) => daemonClient.listCommands({ agentId: id, ...options }),
      archive: async () => {
        const result = await daemonClient.archiveAgent(id);
        if (current) {
          current = { ...current, archivedAt: result.archivedAt };
        }
        return result;
      },
      detach: async () => {
        await daemonClient.detachAgent(id);
      },
      subscribe: (handler) =>
        listen((update) => {
          if (update.kind === "upsert" && update.agent.id === id) {
            current = update.agent;
            handler(update);
          }
          if (update.kind === "remove" && update.agentId === id) {
            handler(update);
          }
        }),
    };

    return handle;
  };
}

async function openWorkspace(
  daemonClient: DaemonClient,
  createWorkspaceHandle: WorkspaceHandleFactory,
  input: string | BySpaceWorkspaceOpenOptions,
  requestId?: string,
): Promise<BySpaceWorkspaceHandle> {
  const options = typeof input === "string" ? { cwd: input, requestId } : input;
  const result = await daemonClient.openProject(options.cwd, options.requestId);
  if (result.error || !result.workspace) {
    throw new Error(result.error ?? `The daemon did not open a workspace for ${options.cwd}`);
  }
  return createWorkspaceHandle(result.workspace);
}

function archiveWorkspace(
  daemonClient: DaemonClient,
  workspaceId: string,
  options: BySpaceWorkspaceArchiveOptions | string | undefined,
): Promise<BySpaceWorkspaceArchiveResult> {
  // COMPAT(workspaceArchiveWarnings): added in v0.22.0, remove after 2027-06-15. A string is the
  // deprecated positional request id.
  const resolved = typeof options === "string" ? { requestId: options } : (options ?? {});
  return daemonClient.archiveWorkspace(workspaceId, resolved.requestId, { force: resolved.force });
}

function resolveWorkspaceId(workspace: string | BySpaceWorkspaceHandle): string {
  return typeof workspace === "string" ? workspace : workspace.id;
}

function foreignParentHandle(
  parent: BySpaceAgentCreateOptions["parent"],
  serverId: string | undefined,
): BySpaceAgentHandle | null {
  if (!parent || typeof parent === "string" || !("address" in parent)) return null;
  return parent.address.serverId === serverId ? null : parent;
}

// A host inherits background from a caller it can see. A parent on another host is invisible to
// it, so a handle passes its own value on. A bare foreign address can't; pass background then.
async function inheritParentBackground(
  options: BySpaceAgentCreateOptions,
  parent: BySpaceAgentHandle,
): Promise<BySpaceAgentCreateOptions> {
  const snapshot = parent.current() ?? (await parent.refresh())?.agent;
  return snapshot?.background ? { ...options, background: true } : options;
}

function encodeParent(
  parent: string | AgentAddress | BySpaceAgentHandle,
  serverId?: string,
): Pick<CreateAgentRequestOptions, "callerAgentId" | "labels"> {
  if (typeof parent === "string") return { callerAgentId: parent };
  const address = "address" in parent ? parent.address : parent;
  if (!serverId) throw new Error("Connect to a host before creating a child");
  return address.serverId === serverId
    ? { callerAgentId: address.agentId, labels: parentAddressLabels(address) }
    : { labels: parentAddressLabels(address) };
}

async function listProviderUsage(
  daemonClient: DaemonClient,
  options?: BySpaceProviderUsageOptions,
): Promise<BySpaceProviderUsageResult> {
  daemonClient.ensureConnected();
  // COMPAT(providerUsageList): added in v0.1.98, remove after 2027-02-28 once daemon floor >= v0.1.98.
  if (daemonClient.hostFeatures()?.providerUsageList !== true) {
    throw new Error("Update the host to list provider usage.");
  }
  return daemonClient.listProviderUsage(options);
}

async function waitForProvidersReady(
  daemonClient: DaemonClient,
  observation: ReturnType<DaemonClient["observeEvents"]>,
  signal: AbortSignal,
  options: BySpaceProviderWaitOptions = {},
): Promise<BySpaceProviderSnapshotResult> {
  const { timeoutMs = 60_000, ...snapshotOptions } = options;

  try {
    await observation.ready;
    if (signal.aborted) throw new Error("BySpace API is disposed");
    return await new Promise<BySpaceProviderSnapshotResult>((resolve, reject) => {
      let settled = false;
      let requestId: string | null = null;
      let snapshotCwd: string | undefined;
      const pendingUpdates = new Map<string | undefined, BySpaceProviderSnapshotUpdate>();
      let latestEntries: BySpaceProviderSnapshotResult["entries"] = [];

      const cleanup = () => {
        clearTimeout(timeout);
        unsubscribe();
        signal.removeEventListener("abort", abort);
      };
      const finish = (snapshot: BySpaceProviderSnapshotResult) => {
        if (settled) return;
        settled = true;
        cleanup();
        resolve(snapshot);
      };
      const fail = (error: unknown) => {
        if (settled) return;
        settled = true;
        cleanup();
        reject(error instanceof Error ? error : new Error(String(error)));
      };
      const updateMatches = (update: BySpaceProviderSnapshotUpdate) => update.cwd === snapshotCwd;

      const unsubscribe = observation.subscribe({
        snapshot: () => {},
        update: (message) => {
          if (message.type !== "providers_snapshot_update") return;
          const update = message.payload;
          if (!requestId) {
            pendingUpdates.set(update.cwd, update);
            return;
          }
          if (!updateMatches(update)) return;
          latestEntries = update.entries;
          if (update.entries.some((entry) => entry.status === "loading")) return;
          finish({ ...update, requestId });
        },
      });
      const abort = () => fail(new Error("BySpace API is disposed"));
      signal.addEventListener("abort", abort, { once: true });

      const timeout = setTimeout(() => {
        const loading = latestEntries
          .filter((entry) => entry.status === "loading")
          .map((entry) => entry.provider)
          .join(", ");
        fail(
          new Error(
            loading
              ? `Timed out waiting for providers: ${loading}`
              : "Timed out waiting for provider discovery",
          ),
        );
      }, timeoutMs);

      void daemonClient
        .getProvidersSnapshot(snapshotOptions)
        .then((snapshot) => {
          requestId = snapshot.requestId;
          snapshotCwd = snapshot.cwd;
          latestEntries = snapshot.entries;
          if (!snapshot.entries.some((entry) => entry.status === "loading")) {
            finish(snapshot);
            return;
          }
          const pendingUpdate = pendingUpdates.get(snapshotCwd);
          if (pendingUpdate && !pendingUpdate.entries.some((entry) => entry.status === "loading")) {
            finish({ ...pendingUpdate, requestId });
          }
          return undefined;
        })
        .catch(fail);
    });
  } finally {
    await observation.release();
  }
}

function createGeneratedClientId(): string {
  const randomId =
    typeof globalThis.crypto?.randomUUID === "function"
      ? globalThis.crypto.randomUUID()
      : Math.random().toString(36).slice(2);
  return `byspace-sdk-${randomId}`;
}

export type { DiffCompare, DiffState, DiffEntry, ResolvedShas } from "./diff/index.js";
