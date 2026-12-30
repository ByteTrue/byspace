import { z } from "zod";
import type {
  ActiveTurnBehavior,
  AgentConfigApply,
  AgentSearchMatch,
  AgentSkillOperation,
  AgentSkillsConfirmation,
  CreateAgentWorktreeTarget,
  ProviderSubagentDescriptorPayload,
  ProviderSwitch,
} from "../generated/domains/agent-messages.gen.js";
import { AgentAttachmentsSchema, TextAttachmentSchema } from "../agent-attachments.js";
import { AgentPermissionResponseSchema } from "../agent-schemas.js";
import { ProjectPlacementPayloadSchema } from "../project-placement.js";
import { AgentProviderSchema } from "../provider-manifest.js";
import {
  AgentRewindRecoverySchema,
  AgentPermissionRequestPayloadSchema,
  AgentPersistenceHandleSchema,
  AgentProviderNoticeSchema,
  AgentSessionConfigSchema,
  AgentSnapshotPayloadSchema,
  AgentStatusSchema,
  AgentStreamEventPayloadSchema,
  AgentTimelineItemPayloadSchema,
  ProviderOptionsSchema,
  RecentProviderSessionDescriptorPayloadSchema,
} from "./agent-payloads.js";
import { AgentSkillSelectionSchema, AgentSkillTargetsSchema } from "./daemon-config.js";
import {
  AgentCreateFailedStatusPayloadSchema,
  AgentCreatedStatusPayloadSchema,
  AgentRefreshedStatusPayloadSchema,
  AgentResumedStatusPayloadSchema,
} from "./daemon-messages.js";

// ============================================================================
// Session Inbound Messages (Session receives these)
// ============================================================================

const AgentDirectoryFilterSchema = z.object({
  labels: z.record(z.string(), z.string()).optional(),
  statuses: z.array(AgentStatusSchema).optional(),
  includeArchived: z.boolean().optional(),
  requiresAttention: z.boolean().optional(),
  thinkingOptionId: z.string().nullable().optional(),
});

export const DeleteAgentRequestMessageSchema = z.object({
  type: z.literal("agent.delete.request"),
  agentId: z.string(),
  requestId: z.string(),
});

export const ArchiveAgentRequestMessageSchema = z.object({
  type: z.literal("agent.archive.request"),
  agentId: z.string(),
  requestId: z.string(),
});

export const CloseItemsRequestMessageSchema = z.object({
  type: z.literal("agent.close_items.request"),
  agentIds: z.array(z.string()).optional(),
  terminalIds: z.array(z.string()).optional(),
  requestId: z.string(),
});

export const AgentMetadataUpdateRequestSchema = z.object({
  type: z.literal("agent.metadata.update.request"),
  agentId: z.string(),
  patch: z.record(z.string(), z.unknown()),
  requestId: z.string(),
});

export const UpdateAgentRequestMessageSchema = z.object({
  type: z.literal("agent.update.request"),
  agentId: z.string(),
  name: z.string().optional(),
  labels: z.record(z.string(), z.string()).optional(),
  requestId: z.string(),
});

const ImageAttachmentSchema = z.object({
  data: z.string(), // base64 encoded image
  mimeType: z.string(), // e.g., "image/jpeg", "image/png"
});

export const ActiveTurnBehaviorSchema = z.enum(["interrupt", "steer"]);

export type { ActiveTurnBehavior };

export const SendAgentMessageSchema = z.object({
  type: z.literal("send_agent_message"),
  agentId: z.string(),
  text: z.string(),
  messageId: z.string().optional(), // Client-provided ID for deduplication
  activeTurnBehavior: ActiveTurnBehaviorSchema.optional(),
  images: z.array(ImageAttachmentSchema).optional(),
  attachments: AgentAttachmentsSchema.optional(),
});

// ============================================================================
// Agent RPCs (requestId-correlated)
// ============================================================================

export const DirectorySyncRequestSchema = z.object({
  generation: z.string().optional(),
  afterSeq: z.number().int().nonnegative().optional(),
});

const DirectorySyncRemovalSchema = z.object({
  id: z.string(),
  seq: z.number().int().positive(),
});

export const DirectorySyncMetadataSchema = z.object({
  generation: z.string(),
  headSeq: z.number().int().nonnegative(),
  mode: z.enum(["snapshot", "changes"]),
  reason: z
    .enum(["no_cursor", "generation_changed", "cursor_expired", "changes_too_large"])
    .optional(),
  removals: z.array(DirectorySyncRemovalSchema),
});

export const FetchAgentsRequestMessageSchema = z.object({
  type: z.literal("agent.list.request"),
  includeBackground: z.boolean().optional(),
  requestId: z.string(),
  scope: z.enum(["active"]).optional(),
  filter: AgentDirectoryFilterSchema.optional(),
  sort: z
    .array(
      z.object({
        key: z.enum(["status_priority", "created_at", "updated_at", "title"]),
        direction: z.enum(["asc", "desc"]),
      }),
    )
    .optional(),
  page: z
    .object({
      limit: z.number().int().positive().max(200),
      cursor: z.string().min(1).optional(),
    })
    .optional(),
  subscribe: z
    .object({
      subscriptionId: z.string().optional(),
    })
    .optional(),
  // Optional incremental-sync cursor; absent means a full snapshot.
  sync: DirectorySyncRequestSchema.optional(),
});

export const FetchAgentHistoryRequestMessageSchema = z.object({
  type: z.literal("agent.history.list.request"),
  requestId: z.string(),
  filter: AgentDirectoryFilterSchema.optional(),
  // A ranked free-text query over agent title, workspace name, branch, and
  // project name. Present only on history: agent subscriptions filter on
  // structure, not on relevance. Ranking replaces `sort` when it is set.
  search: z.string().optional(),
  sort: z
    .array(
      z.object({
        key: z.enum(["status_priority", "created_at", "updated_at", "title"]),
        direction: z.enum(["asc", "desc"]),
      }),
    )
    .optional(),
  page: z
    .object({
      limit: z.number().int().positive().max(200),
      cursor: z.string().min(1).optional(),
    })
    .optional(),
});

export const FetchRecentProviderSessionsRequestMessageSchema = z.object({
  type: z.literal("provider.session.list_recent.request"),
  requestId: z.string(),
  cwd: z.string().optional(),
  providers: z.array(z.string()).optional(),
  since: z.string().optional(),
  limit: z.number().int().positive().max(200).optional(),
  query: z.string().optional(),
});

export const FetchAgentRequestMessageSchema = z.object({
  type: z.literal("agent.get.request"),
  includeInputs: z.boolean().optional(),
  requestId: z.string(),
  /** Accepts full ID, unique prefix, or exact full title (server resolves). */
  agentId: z.string(),
});

export const SetChangeWatchRequestSchema = z
  .object({
    type: z.literal("agent.change_watch.set.request"),
    requestId: z.string(),
    agentId: z.string().min(1),
    number: z.number().int().positive(),
    enabled: z.boolean(),
  })
  .strict();

export const SetChangeWatchResponseSchema = z.object({
  type: z.literal("agent.change_watch.set.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    error: z.string().nullable(),
  }),
});

export const UpdateAgentSubscriptionRequestSchema = z
  .object({
    type: z.literal("agent.subscription.update.request"),
    requestId: z.string(),
    agentId: z.string().min(1),
    targetAgentId: z.string().min(1),
    targetServerId: z.string().min(1).optional(),
    action: z.enum(["add", "remove", "get"]),
  })
  .strict();

export const UpdateAgentSubscriptionResponseSchema = z.object({
  type: z.literal("agent.subscription.update.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    targetAgentId: z.string(),
    targetServerId: z.string().min(1).optional(),
    subscribed: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const ProviderSwitchSchema = z.object({
  provider: z.string().min(1),
  model: z.string().nullable().optional(),
  modeId: z.string().nullable().optional(),
  thinkingOptionId: z.string().nullable().optional(),
  featureValues: z.record(z.string(), z.json()).optional(),
  providerOptions: ProviderOptionsSchema.optional(),
});

export type { ProviderSwitch };

export const SwitchAgentProviderRequestSchema = z
  .object({
    type: z.literal("agent.provider.switch.request"),
    requestId: z.string(),
    agentId: z.string().min(1),
    messageId: z.string().min(1),
    providerSwitch: ProviderSwitchSchema,
    interrupt: z.boolean(),
  })
  .strict();

export const SwitchAgentProviderResponseSchema = z.object({
  type: z.literal("agent.provider.switch.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    messageId: z.string(),
    error: z.string().nullable(),
  }),
});

export const ReadAgentSubscriptionRequestSchema = z
  .object({
    type: z.literal("agent.subscription.read.request"),
    requestId: z.string(),
    agentId: z.string().min(1),
    after: z.string().optional(),
  })
  .strict();

export const ReadAgentSubscriptionResponseSchema = z.object({
  type: z.literal("agent.subscription.read.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    createdAt: z.string(),
    turn: z.string(),
    busy: z.boolean(),
    failure: z.boolean(),
    incomplete: z.boolean(),
    body: z.string(),
  }),
});

export const AdmitAgentQueueRequestSchema = z
  .object({
    type: z.literal("agent.queue.admit.request"),
    requestId: z.string(),
    agentId: z.string().min(1),
    messageId: z.string().min(1),
    providerSwitch: ProviderSwitchSchema.optional(),
    text: z.string(),
    images: z.array(ImageAttachmentSchema).optional(),
    attachments: AgentAttachmentsSchema.optional(),
  })
  .strict();

export const ListAgentQueueRequestSchema = z.object({
  type: z.literal("agent.queue.list.request"),
  requestId: z.string(),
  agentId: z.string().min(1),
});

export const WithdrawAgentQueueRequestSchema = z.object({
  type: z.literal("agent.queue.withdraw.request"),
  requestId: z.string(),
  agentId: z.string().min(1),
  messageId: z.string().min(1),
});

export const PromoteAgentQueueRequestSchema = z.object({
  type: z.literal("agent.queue.promote.request"),
  requestId: z.string(),
  agentId: z.string().min(1),
  messageId: z.string().min(1),
  activeTurnBehavior: ActiveTurnBehaviorSchema,
});

export const ReopenAgentQueueRequestSchema = z.object({
  type: z.literal("agent.queue.reopen.request"),
  requestId: z.string(),
  agentId: z.string().min(1),
  revision: z.number().int().nonnegative(),
});

export const GetMessageDeliveryRequestSchema = z.object({
  type: z.literal("agent.message.get_delivery.request"),
  requestId: z.string(),
  agentId: z.string(),
  messageId: z.string().min(1),
});

export const SendAgentMessageRequestSchema = z.object({
  type: z.literal("agent.message.send.request"),
  requestId: z.string(),
  /** Accepts full ID, unique prefix, or exact full title (server resolves). */
  agentId: z.string(),
  text: z.string(),
  messageId: z.string().optional(), // Client-provided ID for deduplication
  providerSwitch: ProviderSwitchSchema.optional(),
  activeTurnBehavior: ActiveTurnBehaviorSchema.optional(),
  images: z.array(ImageAttachmentSchema).optional(),
  attachments: AgentAttachmentsSchema.optional(),
});

export const WaitForFinishRequestSchema = z.object({
  turn: z.object({ messageId: z.string().optional(), turnId: z.string().optional() }).optional(),
  type: z.literal("agent.wait_for_finish.request"),
  requestId: z.string(),
  /** Accepts full ID, unique prefix, or exact full title (server resolves). */
  agentId: z.string(),
  timeoutMs: z.number().int().positive().optional(),
});

export const AgentSkillOperationSchema = z.discriminatedUnion("kind", [
  z.object({ kind: z.literal("add"), name: z.string() }).strict(),
  z.object({ kind: z.literal("update"), name: z.string() }).strict(),
  z.object({ kind: z.literal("delete"), name: z.string() }).strict(),
]);

export type { AgentSkillOperation };

export const AgentSkillsStatusSchema = z.object({
  error: z.string().nullable().optional(),
  state: z.enum(["not-installed", "up-to-date", "drift"]),
  ops: z.array(AgentSkillOperationSchema),
  available: z.array(z.string()),
  installed: z.array(z.string()),
  selection: AgentSkillSelectionSchema,
  // The default is also a valid saved value, so only this field distinguishes first install.
  selectionSaved: z.boolean(),
  // Every agent home this daemon can install into, so the picker's target list
  // is the daemon's answer rather than the app's assumption.
  targets: z.object({
    available: AgentSkillTargetsSchema,
    selected: AgentSkillTargetsSchema,
  }),
});

export type AgentSkillsStatus = z.infer<typeof AgentSkillsStatusSchema>;

export const AgentSkillsConfirmationSchema = z.object({ removals: z.array(z.string()) }).strict();

export type { AgentSkillsConfirmation };

export const AgentSkillsSaveResultSchema = AgentSkillsStatusSchema.extend({
  confirmationRequired: AgentSkillsConfirmationSchema.nullable(),
});

export type AgentSkillsSaveResult = z.infer<typeof AgentSkillsSaveResultSchema>;

function agentSkillsRequest<const Type extends string>(type: Type) {
  return z.object({ type: z.literal(type), requestId: z.string() }).strict();
}

export const AgentSkillsGetStatusRequestSchema = agentSkillsRequest(
  "agent.skills.get_status.request",
);

export const AgentSkillsReconcileRequestSchema = agentSkillsRequest(
  "agent.skills.reconcile.request",
);

export const AgentSkillsUninstallRequestSchema = agentSkillsRequest(
  "agent.skills.uninstall.request",
);

export const AgentSkillsSaveSelectionRequestSchema = z
  .object({
    type: z.literal("agent.skills.save_selection.request"),
    requestId: z.string(),
    selection: AgentSkillSelectionSchema,
    targets: AgentSkillTargetsSchema.min(1),
    confirmedRemovals: z.array(z.string()).optional(),
  })
  .strict();

export const CreateAgentWorktreeTargetSchema = z.discriminatedUnion("mode", [
  z.object({
    mode: z.literal("branch-off"),
    newBranch: z.string().min(1),
    base: z.string().min(1).optional(),
  }),
  z.object({
    mode: z.literal("checkout-branch"),
    branch: z.string().min(1),
  }),
  z.object({
    mode: z.literal("checkout-pr"),
    prNumber: z.number().int().positive(),
  }),
]);

export type { CreateAgentWorktreeTarget };

export const CreateAgentRequestMessageSchema = z.object({
  type: z.literal("agent.create.request"),
  background: z.boolean().optional(),
  // A creation key requires initialPrompt to be sent separately with a stable messageId.
  idempotencyKey: z.string().min(1).max(512).optional(),
  agentProfile: z.string().min(1).optional(),
  launchSelection: AgentSessionConfigSchema.pick({
    provider: true,
    model: true,
    modeId: true,
    thinkingOptionId: true,
    featureValues: true,
  })
    .partial({ provider: true })
    .optional(),
  config: AgentSessionConfigSchema.partial({ provider: true, cwd: true }),
  env: z.record(z.string(), z.string()).optional(),
  workspaceId: z.string().optional(),
  // Optional caller context lets managed CLI invocations use the same daemon-owned
  // workspace and parentage policy as agent-scoped MCP creation.
  callerAgentId: z.string().optional(),
  worktreeName: z.string().optional(),
  initialPrompt: z.string().optional(),
  // The identity the connection gives its optimistic message.
  messageId: z.string().optional(),
  outputSchema: z.record(z.string(), z.unknown()).optional(),
  images: z.array(ImageAttachmentSchema).optional(),
  attachments: AgentAttachmentsSchema.optional(),
  worktree: CreateAgentWorktreeTargetSchema.optional(),
  autoArchive: z.boolean().optional(),
  labels: z.record(z.string(), z.string()).optional(),
  requestId: z.string(),
});

export const ListProviderModelsRequestMessageSchema = z.object({
  type: z.literal("provider.models.list.request"),
  provider: AgentProviderSchema,
  cwd: z.string().optional(),
  requestId: z.string(),
});

export const ListProviderModesRequestMessageSchema = z.object({
  type: z.literal("provider.modes.list.request"),
  provider: AgentProviderSchema,
  cwd: z.string().optional(),
  requestId: z.string(),
});

export const ListAvailableProvidersRequestMessageSchema = z.object({
  type: z.literal("provider.availability.list.request"),
  requestId: z.string(),
});

export const GetProvidersSnapshotRequestMessageSchema = z.object({
  type: z.literal("provider.snapshot.get.request"),
  cwd: z.string().optional(),
  // Snapshot ETag; a matching daemon replies 304-style instead of a full snapshot.
  ifNoneMatch: z.string().optional(),
  requestId: z.string(),
});

export const RefreshProvidersSnapshotRequestMessageSchema = z.object({
  type: z.literal("provider.snapshot.refresh.request"),
  cwd: z.string().optional(),
  providers: z.array(AgentProviderSchema).optional(),
  requestId: z.string(),
});

export const ProviderUsageWindowSchema = z.object({
  id: z.string(),
  label: z.string(),
  shortLabel: z.string().optional(),
  usedPct: z.number().nullable().optional(),
  remainingPct: z.number().nullable().optional(),
  resetsAt: z.string().nullable().optional(),
  durationSeconds: z.number().optional(),
});

export const ProviderUsageBalanceSchema = z.object({
  id: z.string(),
  label: z.string(),
  unit: z.enum(["usd", "credits", "requests", "tokens"]),
  used: z.number().optional(),
  remaining: z.number().optional(),
  limit: z.number().optional(),
  resetsAt: z.string().optional(),
});

const ProviderAccountUsageReportSchema = z.object({
  accountId: z.string().optional(),
  accountLabel: z.string().optional(),
  agentId: z.string().optional(),
  providerId: z.string(),
  displayName: z.string(),
  status: z.enum(["available", "unavailable", "error", "missing", "unsupported", "not_fetched"]),
  planLabel: z.string().nullable(),
  sourceLabel: z.string().nullable().optional(),
  fetchedAt: z.string().nullable().optional(),
  windows: z.array(ProviderUsageWindowSchema),
  balances: z.array(ProviderUsageBalanceSchema).optional(),
  details: z.array(z.object({ id: z.string(), label: z.string(), value: z.string() })).optional(),
  error: z.string().nullable().optional(),
});

export const ProviderAccountUsageSchema = ProviderAccountUsageReportSchema.extend({
  id: z.string(),
  sourceId: z.string(),
  hostId: z.string(),
  refresh: z.enum(["manual", "observed", "unsupported"]),
  lastSuccessful: ProviderAccountUsageReportSchema.optional(),
});

export const ProviderUsageListRequestMessageSchema = z.object({
  type: z.literal("provider.usage.list.request"),
  sourceId: z.string().optional(),
  refresh: z.boolean().optional(),
  requestId: z.string(),
});

export const ProviderDiagnosticRequestMessageSchema = z.object({
  type: z.literal("provider.diagnostic.get.request"),
  provider: AgentProviderSchema,
  requestId: z.string(),
});

export const ResumeAgentRequestMessageSchema = z.object({
  type: z.literal("agent.resume.request"),
  handle: AgentPersistenceHandleSchema,
  overrides: AgentSessionConfigSchema.partial().optional(),
  requestId: z.string(),
});

export const ImportAgentRequestMessageSchema = z.object({
  type: z.literal("agent.import.request"),
  provider: AgentProviderSchema.optional(),
  providerId: z.string().optional(),
  sessionId: z.string().optional(),
  providerHandleId: z.string().optional(),
  cwd: z.string().optional(),
  workspaceId: z.string().optional(),
  labels: z.record(z.string(), z.string()).optional(),
  requestId: z.string(),
});

export const RefreshAgentRequestMessageSchema = z.object({
  type: z.literal("agent.refresh.request"),
  agentId: z.string(),
  requestId: z.string(),
});

export const CancelAgentRequestMessageSchema = z.object({
  type: z.literal("agent.cancel.request"),
  agentId: z.string(),
  requestId: z.string(),
});

export const RestartServerRequestMessageSchema = z.object({
  type: z.literal("daemon.restart.request"),
  reason: z.string().optional(),
  requestId: z.string(),
});

export const ShutdownServerRequestMessageSchema = z.object({
  type: z.literal("daemon.shutdown.request"),
  requestId: z.string(),
});

export const DaemonUpdateGetStateRequestMessageSchema = z.object({
  type: z.literal("daemon.update.get_state.request"),
  requestId: z.string(),
});

export const DaemonUpdateCheckRequestMessageSchema = z.object({
  type: z.literal("daemon.update.check.request"),
  requestId: z.string(),
});

export const DaemonUpdateInstallRequestMessageSchema = z.object({
  type: z.literal("daemon.update.install.request"),
  requestId: z.string(),
});

// The one operation the tray's and the web card's "Check for updates" trigger. What it does is
// the daemon's own auto-download preference, never the door's.
export const DaemonUpdateCheckAndInstallRequestMessageSchema = z.object({
  type: z.literal("daemon.update.check_and_install.request"),
  requestId: z.string(),
});

export const AgentTimelineCursorSchema = z.object({
  epoch: z.string(),
  seq: z.number().int().nonnegative(),
});

export const FetchAgentTimelineRequestMessageSchema = z.object({
  type: z.literal("agent.timeline.get.request"),
  agentId: z.string(),
  requestId: z.string(),
  direction: z.enum(["tail", "before", "after"]).optional(),
  cursor: AgentTimelineCursorSchema.optional(),
  // 0 means "all matching rows for this query window".
  limit: z.number().int().nonnegative().optional(),
  // Default should be projected for app timeline loading.
  projection: z.enum(["projected", "canonical"]).optional(),
  // Allow the client to merge this bounded page outside its contiguous loaded range.
  mergeWindow: z.boolean().optional(),
});

const AgentTimelineSearchTextCursorSchema = z.object({
  epoch: z.string(),
  nextSeq: z.number().int().nonnegative(),
  endSeq: z.number().int().nonnegative(),
  offset: z.number().int().nonnegative(),
});

export const AgentTimelineSearchTextListRequestMessageSchema = z.object({
  type: z.literal("agent.timeline.search_text.list.request"),
  agentId: z.string(),
  requestId: z.string(),
  cursor: AgentTimelineSearchTextCursorSchema.optional(),
});

export const AgentTimelineListPromptsRequestMessageSchema = z.object({
  type: z.literal("agent.timeline.list_prompts.request"),
  agentId: z.string(),
  requestId: z.string(),
});

export const AcpOnboardingPromptRequestMessageSchema = z.object({
  type: z.literal("provider.acp.get_onboarding_prompt.request"),
  requestId: z.string(),
});

export const PiManageBackgroundTerminalRequestMessageSchema = z.object({
  type: z.literal("agent.pi.manage_background_terminal.request"),
  agentId: z.string(),
  taskId: z.string().optional(),
  requestId: z.string(),
});

export const ProviderSubagentListRequestMessageSchema = z.object({
  type: z.literal("agent.provider_subagents.list.request"),
  parentAgentId: z.string(),
  requestId: z.string(),
});

export const ProviderSubagentTimelineRequestMessageSchema = z.object({
  type: z.literal("agent.provider_subagents.timeline.get.request"),
  parentAgentId: z.string(),
  subagentId: z.string(),
  requestId: z.string(),
  direction: z.enum(["tail", "before", "after"]).optional(),
  cursor: AgentTimelineCursorSchema.optional(),
  limit: z.number().int().nonnegative().optional(),
});

export const SetAgentTimelineSubscriptionRequestMessageSchema = z.object({
  type: z.literal("agent.timeline.set_subscription.request"),
  agentIds: z.array(z.string()),
  requestId: z.string(),
});

export const AgentForkContextRequestMessageSchema = z.object({
  type: z.literal("agent.fork_context.request"),
  agentId: z.string(),
  boundaryCursor: AgentTimelineCursorSchema.optional(),
  boundaryMessageId: z.string().optional(),
  requestId: z.string(),
});

export const SetAgentModeRequestMessageSchema = z.object({
  type: z.literal("agent.mode.set.request"),
  expectedProvider: z.string().optional(),
  agentId: z.string(),
  modeId: z.string(),
  requestId: z.string(),
});

const AgentActionResponsePayloadSchema = z.object({
  requestId: z.string(),
  agentId: z.string(),
  accepted: z.boolean(),
  error: z.string().nullable(),
  notice: AgentProviderNoticeSchema.nullable().optional(),
});

export const SetAgentModeResponseMessageSchema = z.object({
  type: z.literal("agent.mode.set.response"),
  payload: AgentActionResponsePayloadSchema,
});

export const SetAgentModelRequestMessageSchema = z.object({
  type: z.literal("agent.model.set.request"),
  expectedProvider: z.string().optional(),
  agentId: z.string(),
  modelId: z.string().nullable(),
  requestId: z.string(),
});

export const SetAgentModelResponseMessageSchema = z.object({
  type: z.literal("agent.model.set.response"),
  payload: AgentActionResponsePayloadSchema,
});

export const SetAgentThinkingRequestMessageSchema = z.object({
  type: z.literal("agent.thinking.set.request"),
  expectedProvider: z.string().optional(),
  agentId: z.string(),
  thinkingOptionId: z.string().nullable(),
  requestId: z.string(),
});

export const SetAgentThinkingResponseMessageSchema = z.object({
  type: z.literal("agent.thinking.set.response"),
  payload: AgentActionResponsePayloadSchema,
});

export const SetAgentFeatureRequestMessageSchema = z.object({
  type: z.literal("agent.feature.set.request"),
  expectedProvider: z.string().optional(),
  agentId: z.string(),
  featureId: z.string(),
  value: z.unknown(),
  requestId: z.string(),
});

export const SetAgentFeatureResponseMessageSchema = z.object({
  type: z.literal("agent.feature.set.response"),
  payload: AgentActionResponsePayloadSchema,
});

/**
 * Every agent-config value a client can change in one shot. Each field is
 * optional and an omitted field is left alone; `null` on model and thinking
 * clears them, matching the single-field RPCs above.
 */
export const AgentConfigApplySchema = z.object({
  modelId: z.string().nullable().optional(),
  modeId: z.string().optional(),
  thinkingOptionId: z.string().nullable().optional(),
  featureValues: z.record(z.string(), z.unknown()).optional(),
});

export type { AgentConfigApply };

/**
 * Applies a whole config bundle to one agent. The four single-field RPCs above
 * stay for individual control edits. One request prevents client interruption
 * and other mutations from interleaving between bundle steps; provider-level
 * rejection can still leave earlier steps applied.
 */
export const AgentConfigApplyRequestMessageSchema = z.object({
  type: z.literal("agent.config.apply.request"),
  agentId: z.string(),
  expectedProvider: z.string().optional(),
  config: AgentConfigApplySchema,
  requestId: z.string(),
});

export const AgentConfigApplyResponseMessageSchema = z.object({
  type: z.literal("agent.config.apply.response"),
  payload: AgentActionResponsePayloadSchema,
});

export const AgentHandoffResolveRequestMessageSchema = z.object({
  type: z.literal("agent.handoff.resolve.request"),
  agentId: z.string(),
  expectedProvider: z.string(),
  expectedSessionId: z.string(),
  expectedAttemptId: z.string(),
  resolution: z.literal("continue_without_resending_context"),
  requestId: z.string(),
});

export const AgentHandoffResolveResponseMessageSchema = z.object({
  type: z.literal("agent.handoff.resolve.response"),
  payload: AgentActionResponsePayloadSchema,
});

export const AgentDetachRequestMessageSchema = z.object({
  type: z.literal("agent.detach.request"),
  agentId: z.string(),
  requestId: z.string(),
});

export const AgentDetachResponseMessageSchema = z.object({
  type: z.literal("agent.detach.response"),
  payload: AgentActionResponsePayloadSchema,
});

export const AgentRewindResolveRequestMessageSchema = z.object({
  type: z.literal("agent.rewind.resolve.request"),
  agentId: z.string(),
  requestId: z.string(),
  attemptId: z.string(),
  serverId: z.string(),
  session: z.string(),
});
export const AgentRewindResolveResponseMessageSchema = z.object({
  type: z.literal("agent.rewind.resolve.response"),
  payload: AgentActionResponsePayloadSchema,
});
export const AgentRewindModeSchema = z.enum(["conversation", "files", "both"]);

export const AgentRewindRequestMessageSchema = z.object({
  type: z.literal("agent.rewind.request"),
  agentId: z.string(),
  messageId: z.string(),
  mode: AgentRewindModeSchema,
  requestId: z.string(),
});

export const AgentRewindResponseMessageSchema = z.object({
  type: z.literal("agent.rewind.response"),
  payload: z.object({
    recovery: AgentRewindRecoverySchema.nullable().optional(),
    requestId: z.string(),
    agentId: z.string(),
    ok: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const AgentMetadataUpdateResponseSchema = z.object({
  type: z.literal("agent.metadata.update.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    accepted: z.boolean(),
    metadata: z.record(z.string(), z.unknown()).nullable(),
    error: z.string().nullable(),
  }),
});

export const UpdateAgentResponseMessageSchema = z.object({
  type: z.literal("agent.update.response"),
  payload: AgentActionResponsePayloadSchema,
});

export const AgentPermissionResponseMessageSchema = z.object({
  type: z.literal("agent.permission.respond.request"),
  agentId: z.string(),
  requestId: z.string(),
  response: AgentPermissionResponseSchema,
});

export const ClearAgentAttentionMessageSchema = z.object({
  type: z.literal("agent.clear_attention.request"),
  agentId: z.union([z.string(), z.array(z.string())]),
  requestId: z.string(),
});

export const AgentUpdateMessageSchema = z.object({
  type: z.literal("agent_update"),
  payload: z.discriminatedUnion("kind", [
    z.object({
      kind: z.literal("upsert"),
      agent: AgentSnapshotPayloadSchema,
      project: ProjectPlacementPayloadSchema.nullable().optional(),
      generation: z.string().optional(),
      seq: z.number().int().positive().optional(),
    }),
    z.object({
      kind: z.literal("remove"),
      agentId: z.string(),
      generation: z.string().optional(),
      seq: z.number().int().positive().optional(),
    }),
  ]),
});

export const AgentStreamMessageSchema = z.object({
  type: z.literal("agent_stream"),
  payload: z.object({
    agentId: z.string(),
    event: AgentStreamEventPayloadSchema,
    timestamp: z.string(),
    // Present for timeline events. Maps 1:1 to canonical in-memory timeline rows.
    seq: z.number().int().nonnegative().optional(),
    epoch: z.string().optional(),
  }),
});

export const AgentListMessageSchema = z.object({
  type: z.literal("agent_list"),
  payload: z.object({
    agents: z.array(AgentSnapshotPayloadSchema),
  }),
});

export const AgentSearchMatchFieldSchema = z.enum(["workspace", "title", "branch", "project"]);

export const AgentSearchMatchSchema = z.object({
  field: AgentSearchMatchFieldSchema,
  ranges: z.array(
    z.object({
      start: z.number().int().nonnegative(),
      length: z.number().int().positive(),
    }),
  ),
});

export type { AgentSearchMatch };

const AgentDirectoryResponseEntrySchema = z.object({
  agent: AgentSnapshotPayloadSchema,
  project: ProjectPlacementPayloadSchema,
  // Relevance of this entry to the request's `search`, lower being better.
  // Set only when the request carried a query; a client merging results from
  // several hosts needs it to interleave their separately ranked pages.
  searchScore: z.number().optional(),
  // Where the query matched, so the row can mark it. The ranker computes this
  // anyway; sending it keeps the client from re-deriving a second opinion that
  // could disagree with the ranking it is explaining.
  searchMatches: z.array(AgentSearchMatchSchema).optional(),
  // Sequence of this latest directory projection.
  syncSeq: z.number().int().positive().optional(),
});

const AgentDirectoryPageInfoSchema = z.object({
  nextCursor: z.string().nullable(),
  prevCursor: z.string().nullable(),
  hasMore: z.boolean(),
});

export const FetchAgentsResponseMessageSchema = z.object({
  type: z.literal("agent.list.response"),
  payload: z.object({
    requestId: z.string(),
    subscriptionId: z.string().nullable().optional(),
    entries: z.array(AgentDirectoryResponseEntrySchema),
    pageInfo: AgentDirectoryPageInfoSchema,
    sync: DirectorySyncMetadataSchema.optional(),
  }),
});

export const FetchAgentHistoryResponseMessageSchema = z.object({
  type: z.literal("agent.history.list.response"),
  payload: z.object({
    requestId: z.string(),
    entries: z.array(AgentDirectoryResponseEntrySchema),
    pageInfo: AgentDirectoryPageInfoSchema,
    // More sessions matched the request's `search` than the page could hold.
    // Distinct from `pageInfo.hasMore`, which promises a fetchable next page —
    // a ranked result set has none, and the way on is a narrower query.
    searchTruncated: z.boolean().optional(),
  }),
});

export const FetchRecentProviderSessionsResponseMessageSchema = z.object({
  type: z.literal("provider.session.list_recent.response"),
  payload: z.object({
    requestId: z.string(),
    entries: z.array(RecentProviderSessionDescriptorPayloadSchema),
    filteredAlreadyImportedCount: z.number().int().nonnegative().optional(),
    providerErrors: z
      .array(
        z.object({
          provider: z.string(),
          message: z.string(),
        }),
      )
      .optional(),
  }),
});

const ForegroundTurnStateSchema = z.enum([
  "running",
  "completed",
  "waiting_input",
  "waiting_approval",
  "failed",
  "canceled",
  "timeout",
  "unknown",
]);

export const FetchAgentResponseMessageSchema = z.object({
  type: z.literal("agent.get.response"),
  payload: z.object({
    recentInputs: z
      .array(
        z.discriminatedUnion("kind", [
          z.object({
            kind: z.literal("message"),
            timestamp: z.string(),
            messageId: z.string(),
            text: z.string().optional(),
          }),
          z.object({
            kind: z.literal("response"),
            requestKind: z.enum(["tool", "plan", "question", "mode", "other"]),
            timestamp: z.string(),
            actorAgentId: z.string().optional(),
            requestId: z.string(),
            behavior: z.enum(["allow", "deny"]),
            answers: z.record(z.string(), z.unknown()).optional(),
            selectedActionId: z.string().optional(),
          }),
        ]),
      )
      .optional(),
    turnId: z.string().optional(),
    state: ForegroundTurnStateSchema.optional(),
    requestId: z.string(),
    agent: AgentSnapshotPayloadSchema.nullable(),
    project: ProjectPlacementPayloadSchema.nullable().optional(),
    error: z.string().nullable(),
  }),
});

const AgentTimelineSeqRangeSchema = z.object({
  startSeq: z.number().int().nonnegative(),
  endSeq: z.number().int().nonnegative(),
});

export const AgentTimelineEntryPayloadSchema = z.object({
  provider: AgentProviderSchema,
  item: AgentTimelineItemPayloadSchema,
  turnId: z.string().optional(),
  timestamp: z.string(),
  seqStart: z.number().int().nonnegative(),
  seqEnd: z.number().int().nonnegative(),
  sourceSeqRanges: z.array(AgentTimelineSeqRangeSchema),
  collapsed: z.array(z.enum(["assistant_merge", "reasoning_merge", "tool_lifecycle", "identity"])),
});

export const FetchAgentTimelineResponseMessageSchema = z.object({
  type: z.literal("agent.timeline.get.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    agent: AgentSnapshotPayloadSchema.nullable(),
    direction: z.enum(["tail", "before", "after"]),
    projection: z.enum(["projected", "canonical"]),
    epoch: z.string(),
    reset: z.boolean(),
    staleCursor: z.boolean(),
    gap: z.boolean(),
    window: z.object({
      minSeq: z.number().int().nonnegative(),
      maxSeq: z.number().int().nonnegative(),
      nextSeq: z.number().int().nonnegative(),
    }),
    startCursor: AgentTimelineCursorSchema.nullable(),
    endCursor: AgentTimelineCursorSchema.nullable(),
    hasOlder: z.boolean(),
    hasNewer: z.boolean(),
    mergeWindow: z.boolean().optional(),
    entries: z.array(AgentTimelineEntryPayloadSchema),
    error: z.string().nullable(),
  }),
});

export const AgentTimelineReplacementMessageSchema = z.object({
  type: z.literal("agent.timeline.replacement"),
  payload: z.object({
    agentId: z.string(),
    epoch: z.string(),
  }),
});

export const AgentTimelineSearchTextListResponseMessageSchema = z.object({
  type: z.literal("agent.timeline.search_text.list.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    epoch: z.string(),
    rows: z.array(
      z.object({
        seq: z.number().int().nonnegative(),
        kind: z.enum(["user_message", "assistant_message", "reasoning"]),
        text: z.string(),
      }),
    ),
    nextCursor: AgentTimelineSearchTextCursorSchema.nullable(),
    error: z.string().nullable(),
  }),
});

export const AgentTimelineListPromptsResponseMessageSchema = z.object({
  type: z.literal("agent.timeline.list_prompts.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    epoch: z.string(),
    prompts: z.array(
      z.object({
        seq: z.number().int().nonnegative(),
        timestamp: z.string(),
        preview: z.string(),
      }),
    ),
    error: z.string().nullable(),
  }),
});

export const ProviderSubagentDescriptorPayloadSchema = z.object({
  id: z.string(),
  parentAgentId: z.string(),
  // The subagent this one was spawned under; null for a top-level subagent.
  parentSubagentId: z.string().nullable().optional(),
  provider: AgentProviderSchema,
  title: z.string().nullable(),
  description: z.string().nullable(),
  status: z.enum(["running", "completed", "failed", "canceled"]),
  createdAt: z.string(),
  updatedAt: z.string(),
  toolCallId: z.string().nullable(),
  cwd: z.string().nullable().optional(),
  // Compact provider-owned context for the shared track. Providers choose what belongs here and
  // format it for display; clients must not parse provider-specific facts out of this string.
  subtitle: z.string().nullable().optional(),
});

export type { ProviderSubagentDescriptorPayload };

export const AcpOnboardingPromptResponseMessageSchema = z.object({
  type: z.literal("provider.acp.get_onboarding_prompt.response"),
  payload: z.object({
    requestId: z.string(),
    prompt: z.string().nullable(),
    error: z.string().nullable(),
  }),
});

export const PiManageBackgroundTerminalResponseMessageSchema = z.object({
  type: z.literal("agent.pi.manage_background_terminal.response"),
  payload: z.object({
    requestId: z.string(),
    tasks: z
      .array(
        z.object({
          id: z.string(),
          command: z.string(),
          description: z.string().nullable().optional(),
          kind: z.string().optional(),
          status: z.enum([
            "running",
            "exited",
            "failed",
            "timed_out",
            "killed",
            "completed",
            "canceled",
          ]),
          startedAt: z.string().nullable().optional(),
          canStop: z.boolean(),
          nativeSessionId: z.string().optional(),
        }),
      )
      .nullable(),
    error: z.string().nullable(),
  }),
});

export const ProviderSubagentListResponseMessageSchema = z.object({
  type: z.literal("agent.provider_subagents.list.response"),
  payload: z.object({
    requestId: z.string(),
    parentAgentId: z.string(),
    subagents: z.array(ProviderSubagentDescriptorPayloadSchema),
    error: z.string().nullable(),
  }),
});

export const ProviderSubagentTimelineResponseMessageSchema = z.object({
  type: z.literal("agent.provider_subagents.timeline.get.response"),
  payload: z.object({
    requestId: z.string(),
    parentAgentId: z.string(),
    subagentId: z.string(),
    provider: AgentProviderSchema.nullable(),
    direction: z.enum(["tail", "before", "after"]),
    epoch: z.string(),
    reset: z.boolean(),
    staleCursor: z.boolean(),
    gap: z.boolean(),
    window: z.object({
      minSeq: z.number().int().nonnegative(),
      maxSeq: z.number().int().nonnegative(),
      nextSeq: z.number().int().nonnegative(),
    }),
    hasOlder: z.boolean(),
    hasNewer: z.boolean(),
    rows: z.array(
      z.object({
        item: AgentTimelineItemPayloadSchema,
        timestamp: z.string(),
        seq: z.number().int().nonnegative(),
      }),
    ),
    error: z.string().nullable(),
  }),
});

export const ProviderSubagentUpdateMessageSchema = z.object({
  type: z.literal("agent.provider_subagents.update"),
  payload: z.discriminatedUnion("kind", [
    z.object({
      kind: z.literal("upsert"),
      subagent: ProviderSubagentDescriptorPayloadSchema,
    }),
    z.object({
      kind: z.literal("timeline"),
      parentAgentId: z.string(),
      subagentId: z.string(),
      provider: AgentProviderSchema,
      item: AgentTimelineItemPayloadSchema,
      timestamp: z.string(),
      seq: z.number().int().nonnegative(),
      epoch: z.string(),
    }),
    z.object({
      kind: z.literal("remove"),
      parentAgentId: z.string(),
      subagentId: z.string(),
    }),
  ]),
});

export const SetAgentTimelineSubscriptionResponseMessageSchema = z.object({
  type: z.literal("agent.timeline.set_subscription.response"),
  payload: z.object({
    agentIds: z.array(z.string()),
    requestId: z.string(),
  }),
});

export const AgentAttentionRequiredMessageSchema = z.object({
  type: z.literal("agent_attention_required"),
  payload: z.object({
    agentId: z.string(),
    reason: z.enum(["finished", "error", "permission"]),
    timestamp: z.string(),
    shouldNotify: z.boolean(),
    notification: z
      .object({
        title: z.string(),
        body: z.string(),
        data: z.object({
          serverId: z.string(),
          workspaceId: z.string().optional(),
          agentId: z.string(),
          reason: z.enum(["finished", "error", "permission"]),
        }),
      })
      .optional(),
  }),
});

export const AgentForkContextResponseMessageSchema = z.object({
  type: z.literal("agent.fork_context.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    attachment: TextAttachmentSchema.nullable(),
    itemCount: z.number().int().nonnegative(),
    boundaryMessageId: z.string().nullable(),
    boundaryCursor: AgentTimelineCursorSchema.nullable().optional(),
    error: z.string().nullable(),
  }),
});

export const CancelAgentResponseMessageSchema = z.object({
  type: z.literal("agent.cancel.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    agent: AgentSnapshotPayloadSchema.nullable(),
    error: z.string().nullable().optional(),
  }),
});

export const ClearAgentAttentionResponseMessageSchema = z.object({
  type: z.literal("agent.clear_attention.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string().or(z.array(z.string())),
    agents: z.array(AgentSnapshotPayloadSchema),
  }),
});

export const AdmitAgentQueueResponseSchema = z.object({
  type: z.literal("agent.queue.admit.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    messageId: z.string(),
    seq: z.number().int().positive().nullable(),
    error: z.string().nullable(),
  }),
});

export const ListAgentQueueResponseSchema = z.object({
  type: z.literal("agent.queue.list.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    revision: z.number().int().nonnegative(),
    held: z.boolean(),
    items: z.array(
      z.object({
        messageId: z.string(),
        seq: z.number().int().positive(),
        providerSwitch: ProviderSwitchSchema.optional(),
        text: z.string(),
        accountId: z.string(),
        author: z.string(),
        attachmentCount: z.number().int().nonnegative(),
        editable: z.boolean(),
        state: z.enum(["queued", "dispatching", "unknown"]),
      }),
    ),
    error: z.string().nullable(),
  }),
});

export const WithdrawAgentQueueResponseSchema = z.object({
  type: z.literal("agent.queue.withdraw.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string().min(1),
    messageId: z.string().min(1),
    providerSwitch: ProviderSwitchSchema.optional(),
    text: z.string(),
    images: z.array(ImageAttachmentSchema).optional(),
    attachments: AgentAttachmentsSchema.optional(),
    error: z.string().nullable(),
  }),
});

export const PromoteAgentQueueResponseSchema = z.object({
  type: z.literal("agent.queue.promote.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string().min(1),
    messageId: z.string().min(1),
    error: z.string().nullable(),
  }),
});

export const ReopenAgentQueueResponseSchema = z.object({
  type: z.literal("agent.queue.reopen.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    error: z.string().nullable(),
  }),
});

export const GetMessageDeliveryResponseSchema = z.object({
  type: z.literal("agent.message.get_delivery.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    messageId: z.string(),
    status: z.enum(["unknown", "pending", "accepted"]),
    seq: z.number().int().positive().optional(),
    error: z.string().nullable(),
  }),
});

export const SendAgentMessageResponseMessageSchema = z.object({
  type: z.literal("agent.message.send.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    accepted: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const WaitForFinishResponseMessageSchema = z.object({
  type: z.literal("agent.wait_for_finish.response"),
  payload: z.object({
    requestId: z.string(),
    status: z.enum(["idle", "error", "permission", "timeout"]),
    state: ForegroundTurnStateSchema.optional(),
    turnId: z.string().optional(),
    final: AgentSnapshotPayloadSchema.nullable(),
    error: z.string().nullable(),
    lastMessage: z.string().nullable(),
  }),
});

export const AgentPermissionRequestMessageSchema = z.object({
  type: z.literal("agent.permission.requested"),
  payload: z.object({
    agentId: z.string(),
    request: AgentPermissionRequestPayloadSchema,
  }),
});

// Admission is separate from the provider-owned permission settlement event.
export const AgentPermissionRespondResultSchema = z.object({
  type: z.literal("agent.permission.respond.response"),
  payload: z.object({
    agentId: z.string(),
    requestId: z.string(),
  }),
});

export const AgentPermissionResolvedMessageSchema = z.object({
  type: z.literal("agent_permission_resolved"),
  payload: z.object({
    agentId: z.string(),
    requestId: z.string(),
    resolution: AgentPermissionResponseSchema,
  }),
});

export const AgentDeletedMessageSchema = z.object({
  type: z.literal("agent_deleted"),
  payload: z.object({
    agentId: z.string(),
    requestId: z.string(),
  }),
});

export const AgentArchivedMessageSchema = z.object({
  type: z.literal("agent_archived"),
  payload: z.object({
    agentId: z.string(),
    archivedAt: z.string(),
    requestId: z.string(),
  }),
});

export const AgentCreateResponseSchema = z.object({
  type: z.literal("agent.create.response"),
  payload: z.discriminatedUnion("status", [
    AgentCreatedStatusPayloadSchema,
    AgentCreateFailedStatusPayloadSchema,
  ]),
});

export const AgentImportResponseSchema = z.object({
  type: z.literal("agent.import.response"),
  payload: z.discriminatedUnion("status", [
    AgentResumedStatusPayloadSchema,
    AgentCreateFailedStatusPayloadSchema,
  ]),
});

export const AgentResumeResponseSchema = z.object({
  type: z.literal("agent.resume.response"),
  payload: z.discriminatedUnion("status", [
    AgentResumedStatusPayloadSchema,
    AgentCreateFailedStatusPayloadSchema,
  ]),
});

export const AgentRefreshResponseSchema = z.object({
  type: z.literal("agent.refresh.response"),
  payload: AgentRefreshedStatusPayloadSchema,
});

export const AgentArchiveResponseSchema = z.object({
  type: z.literal("agent.archive.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    archivedAt: z.string(),
    error: z.string().nullable(),
  }),
});

export const AgentDeleteResponseSchema = z.object({
  type: z.literal("agent.delete.response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    error: z.string().nullable(),
  }),
});

const CloseItemsAgentResultSchema = z.object({
  agentId: z.string(),
  archivedAt: z.string(),
});

const CloseItemsTerminalResultSchema = z.object({
  terminalId: z.string(),
  success: z.boolean(),
});

export const CloseItemsResponseSchema = z.object({
  type: z.literal("agent.close_items.response"),
  payload: z.object({
    agents: z.array(CloseItemsAgentResultSchema),
    terminals: z.array(CloseItemsTerminalResultSchema),
    requestId: z.string(),
  }),
});

function agentSkillsStatusResponse<const Type extends string>(type: Type) {
  return z.object({
    type: z.literal(type),
    payload: AgentSkillsStatusSchema.extend({ requestId: z.string() }),
  });
}

export const AgentSkillsGetStatusResponseSchema = agentSkillsStatusResponse(
  "agent.skills.get_status.response",
);

export const AgentSkillsReconcileResponseSchema = agentSkillsStatusResponse(
  "agent.skills.reconcile.response",
);

export const AgentSkillsUninstallResponseSchema = agentSkillsStatusResponse(
  "agent.skills.uninstall.response",
);

export const AgentSkillsSaveSelectionResponseSchema = z.object({
  type: z.literal("agent.skills.save_selection.response"),
  payload: AgentSkillsSaveResultSchema.extend({ requestId: z.string() }),
});
