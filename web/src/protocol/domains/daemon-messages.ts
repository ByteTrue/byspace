import { z } from "zod";
import type {
  DaemonSessionSummary,
  DaemonTailscaleSetResponse,
  DaemonUpdateCheckAndInstallResponse,
  DaemonUpdateInstallResponse,
  DaemonUpdateProgressMessage,
  DaemonUpdateProgressPhase,
  DaemonUpdateRefusal,
  DaemonUpdateState,
  ExtraListenerStatus,
  TailscaleStatus,
} from "../generated/domains/daemon-messages.gen.js";
import {
  BySpaceConfigRawSchema,
  BySpaceConfigRevisionSchema,
  ProjectConfigRpcErrorSchema,
} from "../byspace-config-schema.js";
import { DaemonPermissionSchema } from "../daemon-permissions.js";
import { NotificationPreferencesSchema } from "../notification-preferences.js";
import { AgentSnapshotPayloadSchema } from "./agent-payloads.js";
import {
  AgentProfileSchema,
  CodexSetupSchema,
  DaemonPairingOfferSchema,
  MutableDaemonConfigPatchSchema,
  MutableDaemonConfigSchema,
  RelayEndpointStateSchema,
} from "./daemon-config.js";

export const DaemonGetStatusRequestSchema = z.object({
  type: z.literal("daemon.get_status.request"),
  requestId: z.string(),
  includeProviders: z.boolean().optional(),
  forceRefresh: z.boolean().optional(),
});

export const DaemonGetPairingOfferRequestSchema = z.object({
  type: z.literal("daemon.get_pairing_offer.request"),
  requestId: z.string(),
});

export const DaemonAuthPasswordSetRequestSchema = z.object({
  type: z.literal("daemon.auth.password.set.request"),
  requestId: z.string(),
  password: z.string().nullable(),
  currentPassword: z.string().optional(),
});

export const DaemonTailscaleSetRequestSchema = z.object({
  type: z.literal("daemon.tailscale.set.request"),
  requestId: z.string(),
  enabled: z.boolean(),
  confirmed: z.boolean().optional(),
});

export const DaemonClientsListRequestSchema = z.object({
  type: z.literal("daemon.clients.list.request"),
  requestId: z.string(),
  observe: z.boolean().optional(),
  includeInternal: z.boolean().optional(),
});

export const DaemonConfigReloadRequestSchema = z.object({
  type: z.literal("daemon.config.reload.request"),
  requestId: z.string(),
});

export const DiagnosticsRequestSchema = z.object({
  type: z.literal("diagnostics.request"),
  requestId: z.string(),
});

// --- Daemon tunnel (D2D port forwarding) -----------------------------------
// D1 (initiator daemon) opens an outbound client connection to D2 (target
// daemon) — direct or via relay with E2EE — and forwards local TCP bytes to
// ports on the D2 host. Control RPCs are plain session messages;
// byte streams ride dedicated binary frames (binary-frames/tunnel.ts).

export const NetworkTunnelCreateTicketRequestSchema = z.object({
  type: z.literal("network.tunnel.create_ticket.request"),
  requestId: z.string(),
});

export const NetworkTunnelCreateTicketResponseSchema = z.object({
  type: z.literal("network.tunnel.create_ticket.response"),
  payload: z.object({
    requestId: z.string(),
    ticket: z.string().min(1),
    expiresAtMs: z.number().int(),
  }),
});

export const GetDaemonConfigRequestMessageSchema = z.object({
  type: z.literal("daemon.config.get.request"),
  requestId: z.string(),
});

export const SetDaemonConfigRequestMessageSchema = z.object({
  type: z.literal("daemon.config.set.request"),
  requestId: z.string(),
  config: MutableDaemonConfigPatchSchema,
  previousAgentProfiles: z.array(AgentProfileSchema).optional(),
  providerEdit: z
    .object({
      serverId: z.string(),
      provider: z.string(),
      revision: z.string(),
      kind: z.enum(["duplicate", "rename", "command", "remove"]),
      id: z.string(),
    })
    .strict()
    .optional(),
  providerCredential: z
    .union([
      CodexSetupSchema.extend({
        value: z.string().optional(),
        clear: z.boolean().optional(),
      }).strict(),
      z
        .object({
          serverId: z.string(),
          provider: z.string(),
          field: z.literal("apiKey"),
          generation: z.string(),
          revision: z.string(),
          present: z.boolean(),
          kind: z.enum(["set", "clear"]),
          value: z.string().optional(),
        })
        .strict(),
    ])
    .optional(),
});

export const ReadProjectConfigRequestMessageSchema = z.object({
  type: z.literal("project.config.read.request"),
  requestId: z.string(),
  repoRoot: z.string(),
});

export const WriteProjectConfigRequestMessageSchema = z.object({
  type: z.literal("project.config.write.request"),
  requestId: z.string(),
  repoRoot: z.string(),
  config: BySpaceConfigRawSchema,
  expectedRevision: BySpaceConfigRevisionSchema.nullable(),
});

export const ConnectionHeartbeatMessageSchema = z.object({
  type: z.literal("connection_heartbeat"),
  focusedAgentId: z.string().nullable(),
  // Which terminal the client is focused on; null when none.
  focusedTerminalId: z.string().nullable().optional().default(null),
  lastActivityAt: z.string(),
  appVisible: z.boolean(),
});

export const PingMessageSchema = z.object({
  type: z.literal("ping"),
  requestId: z.string(),
  connectionSentAt: z.number().int().optional(),
});

export const RegisterPushTokenMessageSchema = z.object({
  type: z.literal("push.register.request"),
  requestId: z.string(),
  token: z.string(),
  preferences: NotificationPreferencesSchema,
  locale: z.enum(["en", "zh-CN"]),
});

export const PushRegisterResponseSchema = z.object({
  type: z.literal("push.register.response"),
  payload: z.object({ requestId: z.string(), error: z.string().nullable() }),
});

export const PushUnregisterRequestSchema = z.object({
  type: z.literal("push.unregister.request"),
  token: z.string(),
  requestId: z.string(),
});

export const PushUnregisterResponseSchema = z.object({
  type: z.literal("push.unregister.response"),
  payload: z.object({
    requestId: z.string(),
    error: z.string().nullable(),
  }),
});

// ============================================================================
// Session Outbound Messages (Session emits these)
// ============================================================================

export const StatusMessageSchema = z.object({
  type: z.literal("status"),
  payload: z
    .object({
      status: z.string(),
    })
    .passthrough(), // Allow additional fields
});

export const PongMessageSchema = z.object({
  type: z.literal("pong"),
  payload: z.object({
    requestId: z.string(),
    connectionSentAt: z.number().int().optional(),
    serverReceivedAt: z.number().int(),
    serverSentAt: z.number().int(),
  }),
});

export const RpcErrorMessageSchema = z.object({
  type: z.literal("rpc_error"),
  payload: z.object({
    requestId: z.string(),
    requestType: z.string().optional(),
    error: z.string(),
    code: z.string().optional(),
  }),
});

const AgentStatusWithRequestSchema = z.object({
  agentId: z.string(),
  requestId: z.string(),
});

const AgentStatusWithTimelineSchema = AgentStatusWithRequestSchema.extend({
  timelineSize: z.number().optional(),
});

export const AgentCreatedStatusPayloadSchema = z
  .object({
    status: z.literal("agent_created"),
    agent: AgentSnapshotPayloadSchema,
  })
  .extend(AgentStatusWithRequestSchema.shape);

export const AgentCreateFailedStatusPayloadSchema = z.object({
  status: z.literal("agent_create_failed"),
  requestId: z.string(),
  error: z.string(),
  errorCode: z.string().optional(),
});

export const AgentResumedStatusPayloadSchema = z
  .object({
    status: z.literal("agent_resumed"),
    agent: AgentSnapshotPayloadSchema,
  })
  .extend(AgentStatusWithTimelineSchema.shape);

export const AgentRefreshedStatusPayloadSchema = z
  .object({
    status: z.literal("agent_refreshed"),
  })
  .extend(AgentStatusWithTimelineSchema.shape);

export const RestartRequestedStatusPayloadSchema = z.object({
  status: z.literal("restart_requested"),
  connectionId: z.string(),
  reason: z.string().optional(),
  requestId: z.string(),
});

export const ShutdownRequestedStatusPayloadSchema = z.object({
  status: z.literal("shutdown_requested"),
  connectionId: z.string(),
  requestId: z.string(),
});

export const DaemonConfigChangedStatusPayloadSchema = z
  .object({
    status: z.literal("daemon_config_changed"),
    config: MutableDaemonConfigSchema,
  })
  .passthrough();

export const KnownStatusPayloadSchema = z.discriminatedUnion("status", [
  AgentCreatedStatusPayloadSchema,
  AgentCreateFailedStatusPayloadSchema,
  AgentResumedStatusPayloadSchema,
  AgentRefreshedStatusPayloadSchema,
  ShutdownRequestedStatusPayloadSchema,
  RestartRequestedStatusPayloadSchema,
  DaemonConfigChangedStatusPayloadSchema,
]);

export const DaemonRestartResponseSchema = z.object({
  type: z.literal("daemon.restart.response"),
  payload: RestartRequestedStatusPayloadSchema,
});

export const DaemonShutdownResponseSchema = z.object({
  type: z.literal("daemon.shutdown.response"),
  payload: ShutdownRequestedStatusPayloadSchema,
});

export type KnownStatusPayload = z.infer<typeof KnownStatusPayloadSchema>;

export const GetDaemonConfigResponseMessageSchema = z.object({
  type: z.literal("daemon.config.get.response"),
  payload: z
    .object({
      requestId: z.string(),
      config: MutableDaemonConfigSchema,
    })
    .passthrough(),
});

export const TailscaleStatusSchema = z.object({
  ip: z.string().nullable(),
  address: z.string().nullable(),
  state: z.enum(["unavailable", "off", "waiting", "on"]),
  lockedBy: z.enum(["main", "launch"]).optional(),
  mainIsSocket: z.literal(true).optional(),
  disconnectsCurrentConnection: z.boolean().optional(),
});

export type { TailscaleStatus };

export const ExtraListenerStatusSchema = z.object({
  address: z.string(),
  state: z.enum(["waiting", "listening"]),
});

export type { ExtraListenerStatus };

export const DaemonTailscaleSetResponseSchema = z.object({
  type: z.literal("daemon.tailscale.set.response"),
  payload: z.object({
    requestId: z.string(),
    confirmationRequired: z.boolean(),
    tailscale: TailscaleStatusSchema,
    extraListeners: z.array(ExtraListenerStatusSchema),
  }),
});

export type { DaemonTailscaleSetResponse };

export const DaemonGetStatusResponseSchema = z.object({
  type: z.literal("daemon.get_status.response"),
  payload: z
    .object({
      requestId: z.string(),
      serverId: z.string(),
      version: z.string().nullable().optional(),
      pid: z.number(),
      nodePath: z.string(),
      startedAt: z.string().nullable().optional(),
      listen: z.string().nullable(),
      tailscale: TailscaleStatusSchema.optional(),
      extraListeners: z.array(ExtraListenerStatusSchema).optional(),
      relayEndpoints: z.array(RelayEndpointStateSchema),
      providers: z.array(
        z.object({
          provider: z.string(),
          available: z.boolean(),
          error: z.string().nullable().optional(),
        }),
      ),
    })
    .passthrough(),
});

export const DaemonSessionSummarySchema = z.object({
  sessionId: z.string(),
  deviceKey: z.string().optional(),
  principalId: z.string(),
  accountId: z.string().optional(),
  accountLabel: z.string().optional(),
  credentialId: z.string().nullable().optional(),
  isCurrentSession: z.boolean(),
  name: z.string().nullable(),
  platform: z.string().nullable(),
  clientType: z.enum(["mobile", "browser", "cli", "mcp"]),
  appKind: z.string().nullable().optional(),
  osName: z.string().nullable().optional(),
  osVersion: z.string().nullable().optional(),
  deviceModel: z.string().nullable().optional(),
  browserName: z.string().nullable().optional(),
  appVersion: z.string().nullable(),
  transport: z.enum(["local_ipc", "local", "tailscale", "direct", "relay", "via"]),
  remoteIp: z.string().nullable().optional(),
  ipSource: z.enum(["direct", "relay"]).nullable().optional(),
  authMethod: z.string().nullable().optional(),
  viaSessionId: z.string().optional(),
  servesHostLink: z.boolean().optional(),
  permissions: z.array(DaemonPermissionSchema),
  connectedAt: z.string(),
  socketCount: z.number().int().nonnegative(),
});

export type { DaemonSessionSummary };

export const DaemonClientsListResponseSchema = z.object({
  type: z.literal("daemon.clients.list.response"),
  payload: z.object({
    requestId: z.string(),
    subscriptionId: z.string().optional(),
    sessions: z.array(DaemonSessionSummarySchema),
  }),
});

export const DaemonClientsChangedSchema = z.object({
  type: z.literal("daemon.clients.changed"),
  payload: z.object({
    subscriptionId: z.string(),
    sessions: z.array(DaemonSessionSummarySchema),
  }),
});

export const DaemonAuthPasswordSetResponseSchema = z.object({
  type: z.literal("daemon.auth.password.set.response"),
  payload: z.object({
    requestId: z.string(),
    passwordConfigured: z.boolean(),
    disconnectedSessionCount: z.number().int().nonnegative(),
  }),
});

export const DaemonGetPairingOfferResponseSchema = z.object({
  type: z.literal("daemon.get_pairing_offer.response"),
  payload: z
    .object({
      requestId: z.string(),
      offers: z.array(DaemonPairingOfferSchema),
    })
    .passthrough(),
});

const DaemonProviderConfigErrorSchema = z.object({
  provider: z.string(),
  code: z.literal("invalid_provider_config"),
  reason: z.string(),
});

const ChiefProviderErrorSchema = DaemonProviderConfigErrorSchema.extend({
  code: z.enum([
    "invalid_chief_config",
    "chief_provider_unavailable",
    "chief_provider_unsupported",
  ]),
});

export const DaemonConfigReloadResponseSchema = z.object({
  type: z.literal("daemon.config.reload.response"),
  payload: z
    .object({
      requestId: z.string(),
      appliedPaths: z.array(z.string()),
      restartRequiredPaths: z.array(z.string()),
      overrideControlledPaths: z.array(z.string()),
      providerConfigError: DaemonProviderConfigErrorSchema.optional(),
      chiefProviderError: ChiefProviderErrorSchema.extend({
        mainAgentRetained: z.boolean(),
      }).optional(),
    })
    .passthrough(),
});

export const DiagnosticsResponseSchema = z.object({
  type: z.literal("diagnostics.response"),
  payload: z
    .object({
      requestId: z.string(),
      diagnostic: z.string(),
    })
    .passthrough(),
});

export const SetDaemonConfigResponseMessageSchema = z.object({
  type: z.literal("daemon.config.set.response"),
  payload: z
    .object({
      requestId: z.string(),
      config: MutableDaemonConfigSchema,
      // Present when the daemon refused the write: the config is the unchanged one it still holds.
      error: z.string().optional(),
      providerError: z
        .discriminatedUnion("code", [DaemonProviderConfigErrorSchema, ChiefProviderErrorSchema])
        .optional(),
    })
    .passthrough(),
});

export const ReadProjectConfigResponseMessageSchema = z.object({
  type: z.literal("project.config.read.response"),
  // zod-aot 0.2.0 miscompiles boolean discriminators as string options
  // (`"true"`/`"false"`), so keep this sequential until upstream fixes it.
  payload: z.union([
    z.object({
      requestId: z.string(),
      repoRoot: z.string(),
      ok: z.literal(true),
      config: BySpaceConfigRawSchema.nullable(),
      revision: BySpaceConfigRevisionSchema.nullable(),
      hasUncommittedWorktreeSetupChanges: z.boolean().optional(),
    }),
    z.object({
      requestId: z.string(),
      repoRoot: z.string(),
      ok: z.literal(false),
      error: ProjectConfigRpcErrorSchema,
    }),
  ]),
});

export const WriteProjectConfigResponseMessageSchema = z.object({
  type: z.literal("project.config.write.response"),
  // zod-aot 0.2.0 miscompiles boolean discriminators as string options
  // (`"true"`/`"false"`), so keep this sequential until upstream fixes it.
  payload: z.union([
    z.object({
      requestId: z.string(),
      repoRoot: z.string(),
      ok: z.literal(true),
      config: BySpaceConfigRawSchema,
      revision: BySpaceConfigRevisionSchema,
      hasUncommittedWorktreeSetupChanges: z.boolean().optional(),
    }),
    z.object({
      requestId: z.string(),
      repoRoot: z.string(),
      ok: z.literal(false),
      error: ProjectConfigRpcErrorSchema,
    }),
  ]),
});

export const DaemonUpdatePhaseSchema = z.enum([
  "idle",
  "checking",
  "downloading",
  "installing",
  "complete",
]);

// A run in flight never reports "idle"; only the snapshot does.
export const DaemonUpdateProgressPhaseSchema = z.enum([
  "checking",
  "downloading",
  "installing",
  "complete",
]);

export const DaemonUpdateRefusalSchema = z.enum([
  "not_a_release_build",
  "not_newer",
  "checksum_missing",
  "already_updating",
]);

// The snapshot every door renders: what the daemon runs, what it has installed and is waiting to
// restart into, and what the last lookup found.
export const DaemonUpdateStateSchema = z.object({
  currentVersion: z.string(),
  installedVersion: z.string().nullable(),
  pendingRestart: z.boolean(),
  latestVersion: z.string().nullable(),
  updateAvailable: z.boolean(),
  phase: DaemonUpdatePhaseSchema,
  downloadedBytes: z.number().int().nonnegative(),
  totalBytes: z.number().int().nonnegative(),
  error: z.string().nullable(),
});

export type { DaemonUpdateState, DaemonUpdateRefusal, DaemonUpdateProgressPhase };

export const DaemonUpdateGetStateResponseSchema = z.object({
  type: z.literal("daemon.update.get_state.response"),
  payload: z.object({
    requestId: z.string(),
    state: DaemonUpdateStateSchema,
  }),
});

export const DaemonUpdateCheckResponseSchema = z.object({
  type: z.literal("daemon.update.check.response"),
  payload: z.object({
    requestId: z.string(),
    state: DaemonUpdateStateSchema,
  }),
});

export const DaemonUpdateInstallResponseSchema = z.object({
  type: z.literal("daemon.update.install.response"),
  payload: z.object({
    requestId: z.string(),
    installed: z.boolean(),
    refusal: DaemonUpdateRefusalSchema.nullable(),
    state: DaemonUpdateStateSchema,
  }),
});

export type { DaemonUpdateInstallResponse };

// The answer to the app doors' check: what was installed (nothing, when the daemon's auto-download
// preference is off), why an install was refused, and the snapshot every door renders.
export const DaemonUpdateCheckAndInstallResponseSchema = z.object({
  type: z.literal("daemon.update.check_and_install.response"),
  payload: z.object({
    requestId: z.string(),
    installed: z.boolean(),
    refusal: DaemonUpdateRefusalSchema.nullable(),
    state: DaemonUpdateStateSchema,
  }),
});

export type { DaemonUpdateCheckAndInstallResponse };

export const DaemonUpdateProgressMessageSchema = z.object({
  type: z.literal("daemon.update.progress"),
  payload: z.object({
    requestId: z.string(),
    phase: DaemonUpdateProgressPhaseSchema,
    downloadedBytes: z.number().int().nonnegative(),
    totalBytes: z.number().int().nonnegative(),
  }),
});

export type { DaemonUpdateProgressMessage };
