import { z } from "zod";
import { ChiefProviderSchema } from "./daemon-config.js";

export const ChiefCronJobSnapshotSchema = z.object({
  id: z.string(),
  sessionKey: z.string().optional(),
  cronExpr: z.string().nullable().optional(),
  runAt: z.string().nullable().optional(),
  prompt: z.string(),
  description: z.string().optional(),
  enabled: z.boolean(),
  mute: z.boolean().optional(),
  createdAt: z.string(),
  lastRun: z.string().nullable().optional(),
  lastError: z.string().nullable().optional(),
});

export type ChiefCronJobSnapshot = z.infer<typeof ChiefCronJobSnapshotSchema>;

export const ChiefTelegramRuntimeStatusSchema = z.object({
  configured: z.boolean(),
  connected: z.boolean(),
  botUsername: z.string().nullable().optional(),
  pairingUrl: z.string().nullable().optional(),
  allowFrom: z.string().nullable().optional(),
  defaultChatId: z.number().int().nullable().optional(),
  lastError: z.string().nullable().optional(),
});

export type ChiefTelegramRuntimeStatus = z.infer<typeof ChiefTelegramRuntimeStatusSchema>;

export const ChiefRuntimeStatusSchema = z.object({
  workspaceDir: z.string(),
  mainAgentId: z.string().nullable(),
  provider: ChiefProviderSchema,
  model: z.string().nullable(),
  thinkingOptionId: z.string().nullable(),
  modeId: z.string().nullable(),
  /** The zone Chief schedules in, which is the host zone unless a manual pin loaded. */
  timezone: z.string(),
  /** The mode in effect: the daemon reports `auto` for any mode it does not honour. */
  timezoneMode: z.enum(["auto", "manual"]),
  telegram: ChiefTelegramRuntimeStatusSchema,
  heartbeatEnabled: z.boolean(),
  heartbeatIntervalMins: z.number().int(),
  dreamEnabled: z.boolean(),
  dreamIntervalHours: z.number().int(),
  pendingJournalEntries: z.number().int(),
  cronJobs: z.array(ChiefCronJobSnapshotSchema),
});

export type ChiefRuntimeStatus = z.infer<typeof ChiefRuntimeStatusSchema>;

export const ChiefGetStatusRequestSchema = z.object({
  type: z.literal("chief.get_status.request"),
  requestId: z.string(),
});

export const ChiefTriggerActionSchema = z.enum([
  "heartbeat",
  "heartbeat_pause",
  "heartbeat_resume",
  "dream",
  "sync_context",
  "regenerate_pair_link",
  "reload",
]);

export type ChiefTriggerAction = z.infer<typeof ChiefTriggerActionSchema>;

export const ChiefTriggerRequestSchema = z.object({
  type: z.literal("chief.trigger.request"),
  requestId: z.string(),
  action: ChiefTriggerActionSchema,
  wait: z.boolean().optional(),
});

export const ChiefInventoryListRequestSchema = z.object({
  type: z.literal("chief.inventory.list.request"),
  requestId: z.string(),
  sessionKey: z.string().optional(),
});

export const ChiefInboxAckRequestSchema = z.object({
  type: z.literal("chief.inbox.ack.request"),
  requestId: z.string(),
  batchId: z.string().min(1),
});

export const ChiefInboxListRequestSchema = z.object({
  type: z.literal("chief.inbox.list.request"),
  requestId: z.string(),
});

export const ChiefSessionListRequestSchema = z.object({
  type: z.literal("chief.session.list.request"),
  requestId: z.string(),
  sessionKey: z.string().optional(),
  all: z.boolean().optional(),
});

export const ChiefSessionManageActionSchema = z.enum(["main", "switch", "archive", "unarchive"]);

export const ChiefSessionManageRequestSchema = z.object({
  type: z.literal("chief.session.manage.request"),
  requestId: z.string(),
  sessionKey: z.string().optional(),
  action: ChiefSessionManageActionSchema,
  target: z.string().optional(),
});

export const ChiefGetStatusResponseSchema = z.object({
  type: z.literal("chief.get_status.response"),
  payload: z.object({
    requestId: z.string(),
    status: ChiefRuntimeStatusSchema.nullable(),
    error: z.string().nullable().optional(),
  }),
});

export const ChiefTriggerResponseSchema = z.object({
  type: z.literal("chief.trigger.response"),
  payload: z.object({
    requestId: z.string(),
    accepted: z.boolean(),
    message: z.string().nullable().optional(),
    status: ChiefRuntimeStatusSchema.nullable().optional(),
    error: z.string().nullable().optional(),
  }),
});

export const ChiefInventoryCommandSchema = z.object({
  name: z.string(),
  description: z.string(),
  argumentHint: z.string(),
  kind: z.enum(["command", "skill"]),
  source: z.string(),
  scope: z.enum(["project", "user", ""]),
  path: z.string(),
});

export const ChiefInventoryListResponseSchema = z.object({
  type: z.literal("chief.inventory.list.response"),
  payload: z.object({
    requestId: z.string(),
    commands: z.array(ChiefInventoryCommandSchema),
    error: z.string().nullable().optional(),
  }),
});

export const ChiefNativeSessionSchema = z.object({
  id: z.string(),
  providerHandleId: z.string(),
  agentId: z.string().nullable(),
  title: z.string(),
  messageCount: z.number().int().nonnegative(),
  modifiedAt: z.string(),
  active: z.boolean(),
  main: z.boolean(),
  archived: z.boolean(),
});

export const ChiefInboxAckResponseSchema = z.object({
  type: z.literal("chief.inbox.ack.response"),
  payload: z.object({
    requestId: z.string(),
    batchId: z.string(),
    error: z.string().nullable(),
  }),
});

export const ChiefInboxListResponseSchema = z.object({
  type: z.literal("chief.inbox.list.response"),
  payload: z.object({
    requestId: z.string(),
    error: z.string().nullable(),
    items: z.array(
      z.object({
        chiefId: z.string(),
        agentId: z.string(),
        adoptionId: z.string().optional(),
        eventId: z.string(),
        at: z.string(),
        kind: z.enum(["completed", "failed", "permission", "canceled", "message", "interrupted"]),
        state: z.enum(["pending", "processing", "review"]),
        batchId: z.string().optional(),
        delivery: z.literal("unknown").optional(),
        invalidated: z.boolean().optional(),
        priorDraftWithheld: z.boolean().optional(),
        resultDigest: z.string().optional(),
        earlier: z.number().optional(),
        turnId: z.string().optional(),
        requestId: z.string().optional(),
        messageId: z.string().optional(),
      }),
    ),
  }),
});

export const ChiefSessionListResponseSchema = z.object({
  type: z.literal("chief.session.list.response"),
  payload: z.object({
    requestId: z.string(),
    provider: z.string(),
    sessions: z.array(ChiefNativeSessionSchema),
    archivedCount: z.number().int().nonnegative(),
    error: z.string().nullable().optional(),
  }),
});

export const ChiefSessionManageResponseSchema = z.object({
  type: z.literal("chief.session.manage.response"),
  payload: z.object({
    requestId: z.string(),
    action: ChiefSessionManageActionSchema,
    sessionKey: z.string(),
    sessionId: z.string().nullable().optional(),
    count: z.number().int().nonnegative(),
    error: z.string().nullable().optional(),
  }),
});

export const ChiefStatusUpdateMessageSchema = z.object({
  type: z.literal("chief.status.update"),
  payload: z.object({
    status: ChiefRuntimeStatusSchema,
  }),
});
