import { z } from "zod";
import {
  WorkspaceScriptTunnelSchema,
  TunnelExposureStateSchema,
  TunnelStabilitySchema,
  TunnelExposureChangedSchema,
  TunnelExposureCloseRequestSchema,
  TunnelExposureCloseResponseSchema,
  TunnelExposureOpenRequestSchema,
  TunnelExposureOpenResponseSchema,
  TunnelExposuresListRequestSchema,
  TunnelExposuresListResponseSchema,
  TunnelProvidersListRequestSchema,
  TunnelProvidersListResponseSchema,
} from "./tunnels";
export * from "./tunnels";

import { NotificationPreferencesSchema } from "./notification-preferences.js";
import { TerminalActivitySchema } from "./terminal-activity.js";
import { AGENT_LIFECYCLE_STATUSES } from "./agent-lifecycle.js";
import { MAX_EXPLICIT_AGENT_TITLE_CHARS } from "./agent-title-limits.js";
import { AgentProviderSchema } from "./provider-manifest.js";
import { TOOL_CALL_ICON_NAMES } from "./agent-types.js";
import { WORKSPACE_LABEL_COLORS } from "./workspace-labels.js";
import {
  ScheduleCreateRequestSchema,
  ScheduleListRequestSchema,
  ScheduleInspectRequestSchema,
  ScheduleLogsRequestSchema,
  SchedulePauseRequestSchema,
  ScheduleResumeRequestSchema,
  ScheduleDeleteRequestSchema,
  ScheduleRunOnceRequestSchema,
  ScheduleUpdateRequestSchema,
  ScheduleCreateResponseSchema,
  ScheduleListResponseSchema,
  ScheduleInspectResponseSchema,
  ScheduleLogsResponseSchema,
  SchedulePauseResponseSchema,
  ScheduleResumeResponseSchema,
  ScheduleDeleteResponseSchema,
  ScheduleRunOnceResponseSchema,
  ScheduleUpdateResponseSchema,
} from "./schedule/rpc-schemas.js";
import {
  McpHubConfigGetRequestSchema,
  McpHubConfigGetResponseSchema,
  McpHubConfigSetRequestSchema,
  McpHubConfigSetResponseSchema,
} from "./mcp-hub/rpc-schemas.js";
import {
  BySpaceConfigRawSchema,
  BySpaceLifecycleCommandRawSchema,
  BySpaceMetadataGenerationEntrySchema,
  BySpaceMetadataGenerationSchema,
  BySpaceScriptEntryRawSchema,
  BySpaceWorktreeConfigRawSchema,
  BySpaceConfigRevisionSchema,
  ProjectConfigRpcErrorSchema,
  type BySpaceConfigRaw,
  type BySpaceConfigRevision,
  type BySpaceMetadataGeneration,
  type BySpaceMetadataGenerationEntry,
  type BySpaceScriptEntryRaw,
  type ProjectConfigRpcError,
} from "./byspace-config-schema.js";
export {
  BySpaceConfigRawSchema,
  BySpaceLifecycleCommandRawSchema,
  BySpaceMetadataGenerationEntrySchema,
  BySpaceMetadataGenerationSchema,
  BySpaceScriptEntryRawSchema,
  BySpaceWorktreeConfigRawSchema,
  type BySpaceConfigRaw,
  type BySpaceConfigRevision,
  type BySpaceMetadataGeneration,
  type BySpaceMetadataGenerationEntry,
  type BySpaceScriptEntryRaw,
  type ProjectConfigRpcError,
};
// ---------------------------------------------------------------------------
// Mutable daemon config schemas (shared between server store and client)
// ---------------------------------------------------------------------------

export const DAEMON_PERMISSIONS = [
  "daemon.read",
  "daemon.manage",
  "tunnel.manage",
  "access.manage",
  "workspace.read",
  "workspace.write",
  "workspace.manage",
  "automation.manage",
] as const;
export const DaemonPermissionSchema = z.enum(DAEMON_PERMISSIONS);
export type DaemonPermission = z.infer<typeof DaemonPermissionSchema>;

export const McpServerTunnelStatusSchema = z.object({
  providerId: z.string(),
  state: TunnelExposureStateSchema,
  url: z.string().nullable(),
  stability: TunnelStabilitySchema.nullable(),
  detail: z.string().nullable(),
  error: z.string().nullable(),
});

export const McpServerAuthSettingsSchema = z.object({
  bearerTokens: z.boolean(),
  oauth: z.boolean(),
  defaultPermissions: z.array(DaemonPermissionSchema),
});

export const McpServerStatusSchema = z.object({
  enabled: z.boolean(),
  tunnel: McpServerTunnelStatusSchema.nullable(),
  publicUrl: z.string().nullable(),
  mcpUrls: z.array(z.string()),
  auth: McpServerAuthSettingsSchema,
});

export const McpServerAuthKindSchema = z.enum(["token", "oauth"]);

export const McpServerCredentialSchema = z.object({
  id: z.string(),
  label: z.string(),
  authKind: McpServerAuthKindSchema,
  redirectHost: z.string().nullable(),
  permissions: z.array(DaemonPermissionSchema),
  createdAt: z.string(),
  lastUsedAt: z.string().nullable(),
  expiresAt: z.string().nullable(),
});

export const McpServerApprovalSchema = z.object({
  id: z.string(),
  clientName: z.string(),
  redirectHost: z.string(),
  verificationCode: z.string(),
  createdAt: z.string(),
  expiresAt: z.string(),
});

const McpServerPermissionsSchema = z.array(DaemonPermissionSchema).min(1).max(32);
const McpServerDefaultPermissionsSchema = z.array(DaemonPermissionSchema).max(32);

export const McpServerGetStatusRequestSchema = z.object({
  type: z.literal("mcp_server.get_status.request"),
  requestId: z.string(),
  observe: z.boolean().optional(),
});

export const McpServerGetStatusResponseSchema = z.object({
  type: z.literal("mcp_server.get_status.response"),
  payload: z.object({
    requestId: z.string(),
    status: McpServerStatusSchema,
    subscriptionId: z.string().optional(),
  }),
});

export const McpServerStatusChangedSchema = z.object({
  type: z.literal("mcp_server.status.changed"),
  payload: z.object({ subscriptionId: z.string(), status: McpServerStatusSchema }),
});

export const McpServerConfigureAuthPatchSchema = z.object({
  bearerTokens: z.boolean().optional(),
  oauth: z.boolean().optional(),
  defaultPermissions: McpServerDefaultPermissionsSchema.optional(),
});

export const McpServerConfigureRequestSchema = z.object({
  type: z.literal("mcp_server.configure.request"),
  requestId: z.string(),
  enabled: z.boolean().optional(),
  tunnelProviderId: z.string().min(1).max(256).nullable().optional(),
  publicUrl: z.string().min(1).max(2048).nullable().optional(),
  auth: McpServerConfigureAuthPatchSchema.optional(),
});

export const McpServerConfigureResponseSchema = z.object({
  type: z.literal("mcp_server.configure.response"),
  payload: z.object({ requestId: z.string(), status: McpServerStatusSchema }),
});

export const McpServerAccessListRequestSchema = z.object({
  type: z.literal("mcp_server.access.list.request"),
  requestId: z.string(),
  observe: z.boolean().optional(),
});

const McpServerAccessSchema = z.object({
  credentials: z.array(McpServerCredentialSchema),
  approvals: z.array(McpServerApprovalSchema),
});

export const McpServerAccessListResponseSchema = z.object({
  type: z.literal("mcp_server.access.list.response"),
  payload: McpServerAccessSchema.extend({
    requestId: z.string(),
    subscriptionId: z.string().optional(),
  }),
});

export const McpServerAccessChangedSchema = z.object({
  type: z.literal("mcp_server.access.changed"),
  payload: McpServerAccessSchema.extend({ subscriptionId: z.string() }),
});

export const McpServerTokensCreateRequestSchema = z.object({
  type: z.literal("mcp_server.tokens.create.request"),
  requestId: z.string(),
  label: z.string().trim().min(1).max(100),
  permissions: McpServerPermissionsSchema,
  expiresAt: z.string().optional(),
});

export const McpServerTokensCreateResponseSchema = z.object({
  type: z.literal("mcp_server.tokens.create.response"),
  payload: z.object({
    requestId: z.string(),
    credential: McpServerCredentialSchema,
    token: z.string(),
  }),
});

export const McpServerCredentialsRevokeRequestSchema = z.object({
  type: z.literal("mcp_server.credentials.revoke.request"),
  requestId: z.string(),
  credentialId: z.string().min(1).max(256),
});

export const McpServerCredentialsRevokeResponseSchema = z.object({
  type: z.literal("mcp_server.credentials.revoke.response"),
  payload: z.object({ requestId: z.string(), credentialId: z.string(), revoked: z.boolean() }),
});

export const McpServerApprovalsDecideRequestSchema = z.object({
  type: z.literal("mcp_server.approvals.decide.request"),
  requestId: z.string(),
  approvalId: z.string().min(1).max(256),
  decision: z.enum(["approve", "deny"]),
  permissions: McpServerPermissionsSchema.optional(),
});

export const McpServerApprovalsDecideResponseSchema = z.object({
  type: z.literal("mcp_server.approvals.decide.response"),
  payload: z.object({ requestId: z.string(), approvalId: z.string() }),
});

export const McpServerApprovalCodesCreateRequestSchema = z.object({
  type: z.literal("mcp_server.approval_codes.create.request"),
  requestId: z.string(),
  permissions: McpServerPermissionsSchema,
});

export const McpServerApprovalCodesCreateResponseSchema = z.object({
  type: z.literal("mcp_server.approval_codes.create.response"),
  payload: z.object({ requestId: z.string(), code: z.string(), expiresAt: z.string() }),
});

export type McpServerTunnelStatus = z.infer<typeof McpServerTunnelStatusSchema>;
export type McpServerAuthSettings = z.infer<typeof McpServerAuthSettingsSchema>;
export type McpServerConfigureAuthPatch = z.infer<typeof McpServerConfigureAuthPatchSchema>;
export type McpServerStatus = z.infer<typeof McpServerStatusSchema>;
export type McpServerCredential = z.infer<typeof McpServerCredentialSchema>;
export type McpServerAccess = z.infer<typeof McpServerAccessSchema>;
export type McpServerAuthKind = z.infer<typeof McpServerAuthKindSchema>;
export type McpServerApproval = z.infer<typeof McpServerApprovalSchema>;

export const MCP_SERVER_PERMISSION_PRESETS = {
  read: ["daemon.read", "workspace.read"],
  orchestrate: ["daemon.read", "workspace.read", "workspace.write"],
  full: [
    "daemon.read",
    "workspace.read",
    "workspace.write",
    "workspace.manage",
    "automation.manage",
  ],
} as const satisfies Record<string, readonly DaemonPermission[]>;

export type McpServerPermissionPreset = keyof typeof MCP_SERVER_PERMISSION_PRESETS;

export const MCP_SERVER_PERMISSION_PRESET_ORDER: readonly McpServerPermissionPreset[] = [
  "read",
  "orchestrate",
  "full",
];

export function matchMcpServerPermissionPreset(
  permissions: readonly DaemonPermission[],
): McpServerPermissionPreset | null {
  const granted = new Set(permissions);
  for (const preset of MCP_SERVER_PERMISSION_PRESET_ORDER) {
    const expected = MCP_SERVER_PERMISSION_PRESETS[preset];
    if (expected.length === granted.size && expected.every((p) => granted.has(p))) return preset;
  }
  return null;
}
export const ACCESS_PERMISSION_PRESETS = {
  owner: [...DAEMON_PERMISSIONS],
  collaborator: DAEMON_PERMISSIONS.filter(
    (permission) =>
      permission !== "daemon.manage" &&
      permission !== "access.manage" &&
      permission !== "tunnel.manage",
  ),
} as const satisfies Record<string, readonly DaemonPermission[]>;
export type AccessPermissionPreset = keyof typeof ACCESS_PERMISSION_PRESETS;

const MutableDaemonProviderModelSchema = z
  .object({
    id: z.string().min(1),
    label: z.string().min(1),
    description: z.string().optional(),
    isDefault: z.boolean().optional(),
  })
  .passthrough();

const MutableDaemonProviderConfigSchema = z
  .object({
    enabled: z.boolean().optional(),
    additionalModels: z.array(MutableDaemonProviderModelSchema).optional(),
    shownModels: z.array(z.string().min(1)).optional(),
  })
  .passthrough();

const MutableStructuredGenerationProviderSchema = z
  .object({
    provider: z.string().min(1),
    model: z.string().min(1).optional(),
    thinkingOptionId: z.string().min(1).optional(),
  })
  .passthrough();

const MutableMetadataGenerationConfigSchema = z
  .object({
    providers: z.array(MutableStructuredGenerationProviderSchema).default([]),
    instructions: z.string().optional(),
  })
  .passthrough();

// A patch carries only the fields the user touched: metadataGeneration.providers has a default
// in the config view, and letting that default apply to a patch would wipe the provider list
// whenever the instructions sheet saved.
const MutableMetadataGenerationConfigPatchSchema = z
  .object({
    providers: z.array(MutableStructuredGenerationProviderSchema).optional(),
    instructions: z.string().optional(),
  })
  .passthrough();

export const AGENT_PROFILE_TIERS = ["fast", "standard", "strong"] as const;
export const AgentProfileTierSchema = z.enum(AGENT_PROFILE_TIERS);
export type AgentProfileTier = z.infer<typeof AgentProfileTierSchema>;
export const DEFAULT_AGENT_PROFILE_TIER: AgentProfileTier = "standard";

export const AGENT_PROFILE_TIER_RANKS: Record<AgentProfileTier, number> = {
  fast: 1,
  standard: 2,
  strong: 3,
};

export function resolveAgentProfileTier(
  profile: { tier?: AgentProfileTier } | null | undefined,
): AgentProfileTier {
  return profile?.tier ?? DEFAULT_AGENT_PROFILE_TIER;
}

export const CHIEF_PROVIDERS = ["pi", "opencode"] as const;
// Chief accepts derived profiles whose resolved protocol is Pi RPC or OpenCode HTTP.
export const ChiefProviderSchema = z.string().min(1);
export type ChiefProvider = z.infer<typeof ChiefProviderSchema>;

export const ChiefTelegramConfigSchema = z
  .object({
    enabled: z.boolean().default(false),
    token: z.string().optional(),
    allowFrom: z.string().optional(),
    defaultChatId: z.number().int().optional(),
    defaultSessionKey: z.string().optional(),
    groupReplyAll: z.boolean().default(false),
    showThinking: z.boolean().default(false),
    showTools: z.boolean().default(true),
  })
  .passthrough();

export type ChiefTelegramConfig = z.infer<typeof ChiefTelegramConfigSchema>;

export const ChiefTelegramPatchConfigSchema = z
  .object({
    enabled: z.boolean().optional(),
    token: z.string().nullable().optional(),
    allowFrom: z.string().nullable().optional(),
    defaultChatId: z.number().int().nullable().optional(),
    defaultSessionKey: z.string().nullable().optional(),
    groupReplyAll: z.boolean().optional(),
    showThinking: z.boolean().optional(),
    showTools: z.boolean().optional(),
  })
  .passthrough();

export const ChiefHeartbeatConfigSchema = z
  .object({
    enabled: z.boolean().default(false),
    intervalMins: z.number().int().positive().default(30),
  })
  .passthrough();

export type ChiefHeartbeatConfig = z.infer<typeof ChiefHeartbeatConfigSchema>;

export const ChiefHeartbeatPatchConfigSchema = z
  .object({
    enabled: z.boolean().optional(),
    intervalMins: z.number().int().positive().optional(),
  })
  .passthrough();

export const ChiefDreamConfigSchema = z
  .object({
    enabled: z.boolean().default(false),
    intervalHours: z.number().int().positive().default(6),
    /** Five-field cron in the Chief timezone; empty falls back to intervalHours. */
    cron: z.string().optional(),
    /** Model id for the Dream run; empty uses the Chief model. */
    modelOverride: z.string().optional(),
  })
  .passthrough();

export type ChiefDreamConfig = z.infer<typeof ChiefDreamConfigSchema>;

export const ChiefDreamPatchConfigSchema = z
  .object({
    enabled: z.boolean().optional(),
    intervalHours: z.number().int().positive().optional(),
    // The patch side stays deliberately loose: the daemon validates the cron expression and the
    // settings card shows its message, so a bad expression must reach the daemon, not fail here.
    cron: z.string().optional(),
    modelOverride: z.string().optional(),
  })
  .passthrough();

export const ChiefProviderOptionsSchema = z.record(z.string(), z.json());

export const ChiefConfigSchema = z
  .object({
    // Clearing a patch persists null, which the daemon returns on subsequent reads.
    workspace: z.string().nullish(),
    provider: ChiefProviderSchema.default("pi"),
    providerOptions: ChiefProviderOptionsSchema.nullish(),
    model: z.string().nullish(),
    thinkingOptionId: z.string().nullish(),
    modeId: z.string().nullish(),
    /** Minutes an idle session is kept before it is archived; 0 turns idle archiving off. */
    sessionTtlMinutes: z.number().optional(),
    /** IANA zone name; empty means not pinned. */
    timezone: z.string().optional(),
    /** `auto` follows the host zone, `manual` pins `timezone`; absent means the daemon infers it. */
    timezoneMode: z.string().optional(),
    telegram: ChiefTelegramConfigSchema.nullish(),
    heartbeat: ChiefHeartbeatConfigSchema.nullish(),
    dream: ChiefDreamConfigSchema.nullish(),
  })
  .passthrough();

export type ChiefConfig = z.infer<typeof ChiefConfigSchema>;

export const ChiefConfigPatchSchema = z
  .object({
    workspace: z.string().nullable().optional(),
    provider: ChiefProviderSchema.optional(),
    providerOptions: ChiefProviderOptionsSchema.nullable().optional(),
    model: z.string().nullable().optional(),
    thinkingOptionId: z.string().nullable().optional(),
    modeId: z.string().nullable().optional(),
    // Loose on purpose: an unknown zone, a negative window, or a mode the daemon rejects has to
    // reach set_daemon_config_request so the card can show the daemon's validation message.
    sessionTtlMinutes: z.number().optional(),
    timezone: z.string().optional(),
    timezoneMode: z.string().optional(),
    telegram: ChiefTelegramPatchConfigSchema.nullable().optional(),
    heartbeat: ChiefHeartbeatPatchConfigSchema.nullable().optional(),
    dream: ChiefDreamPatchConfigSchema.nullable().optional(),
  })
  .passthrough();

export type ChiefConfigPatch = z.infer<typeof ChiefConfigPatchSchema>;

/**
 * A named launch bundle: a provider plus the agent-config values a client would
 * otherwise set one control at a time. Field names mirror `AgentSessionConfig`
 * so applying a profile is a copy rather than a translation table.
 *
 * There is deliberately no system prompt here. `AgentSessionConfig.systemPrompt`
 * is creation-only, so a profile carrying one would apply when starting a new
 * agent and silently do nothing when applied to a running one.
 */
export const AgentProfileSchema = z
  .object({
    id: z.string(),
    name: z.string(),
    /** A key into the client's icon registry, not a glyph. Unknown keys draw the default. */
    icon: z.string().optional(),
    /** An identity colour name shared with host badges. Unknown values draw unthemed. */
    color: z.string().optional(),
    provider: z.string(),
    model: z.string().optional(),
    modeId: z.string().optional(),
    thinkingOptionId: z.string().optional(),
    featureValues: z.record(z.string(), z.unknown()).optional(),
    /** Optional creation-only prompt appended to the host system prompt when starting a new agent. */
    systemPrompt: z.string().optional(),
    /** Explicit capability tier used by Chief routing; omitted resolves to "standard". */
    tier: AgentProfileTierSchema.optional(),
    /** Free text, surfaced to orchestrating agents by the `list_profiles` MCP tool. */
    notes: z.string().optional(),
  })
  .passthrough();

export type AgentProfile = z.infer<typeof AgentProfileSchema>;

// Workspace callers can choose a launch bundle without reading host configuration.
const AgentProfileListRequestMessageSchema = z.object({
  type: z.literal("agent.profile.list.request"),
  target: z.string().optional(),
  requestId: z.string(),
});

const AgentProfileListResponseMessageSchema = z.object({
  type: z.literal("agent.profile.list.response"),
  payload: z.object({
    requestId: z.string(),
    profiles: z.array(
      AgentProfileSchema.omit({ systemPrompt: true })
        .extend({ hasSystemPrompt: z.boolean() })
        .strict(),
    ),
    error: z.string().optional(),
  }),
});

export const RELAY_ENDPOINT_STATUSES = ["disabled", "reconnecting", "connected", "error"] as const;
export const RelayEndpointStatusSchema = z.enum(RELAY_ENDPOINT_STATUSES);
export type RelayEndpointStatus = z.infer<typeof RelayEndpointStatusSchema>;

/**
 * One daemon-wide Relay server the daemon attaches to. Address is the client-facing address
 * pairing links use; internalAddress is the optional address the daemon itself dials.
 */
export const RelayEndpointSchema = z.object({
  id: z.string().min(1),
  label: z.string().min(1),
  address: z.string().min(1),
  useTls: z.boolean(),
  internalAddress: z.string().nullable(),
  internalUseTls: z.boolean().nullable(),
  enabled: z.boolean(),
});
export type RelayEndpoint = z.infer<typeof RelayEndpointSchema>;

/** One endpoint's configuration plus its live outbound state. */
export const RelayEndpointStateSchema = RelayEndpointSchema.extend({
  status: RelayEndpointStatusSchema,
  lastError: z.string().nullable(),
  connectedSince: z.string().nullable(),
});
export type RelayEndpointState = z.infer<typeof RelayEndpointStateSchema>;

export const DaemonPairingOfferSchema = z.object({
  endpointId: z.string().min(1),
  label: z.string(),
  address: z.string().min(1),
  useTls: z.boolean(),
  url: z.string().min(1),
});
export type DaemonPairingOffer = z.infer<typeof DaemonPairingOfferSchema>;

export const AgentSkillSelectionSchema = z.discriminatedUnion("mode", [
  z.object({ mode: z.literal("all") }).strict(),
  z.object({ mode: z.literal("custom"), skills: z.array(z.string()) }).strict(),
]);
export type AgentSkillSelection = z.infer<typeof AgentSkillSelectionSchema>;

/**
 * Agent homes a selection may target. `agents` is `~/.agents/skills`, which Codex
 * and Pi also read as a skill root; `claude` is `~/.claude/skills`. Both are
 * always advertised by a daemon that supports picking them.
 */
export const AGENT_SKILL_TARGET_IDS = ["agents", "claude"] as const;
export const AgentSkillTargetIdSchema = z.enum(AGENT_SKILL_TARGET_IDS);
export type AgentSkillTargetId = z.infer<typeof AgentSkillTargetIdSchema>;
export const AgentSkillTargetsSchema = z.array(AgentSkillTargetIdSchema);
export type AgentSkillTargets = z.infer<typeof AgentSkillTargetsSchema>;

export const TERMINAL_AGENT_HOOK_PROVIDER_IDS = ["claude", "codex", "opencode", "pi"] as const;
export const TerminalAgentHookProviderIdSchema = z.enum(TERMINAL_AGENT_HOOK_PROVIDER_IDS);
export type TerminalAgentHookProviderId = z.infer<typeof TerminalAgentHookProviderIdSchema>;

// Provider keys stay open so old clients can parse settings added by a future daemon.
export const TerminalAgentHookSettingsSchema = z.record(z.string().min(1), z.boolean());
export type TerminalAgentHookSettings = z.infer<typeof TerminalAgentHookSettingsSchema>;

/** How much sleep the daemon holds off and whether the policy applies continuously. */
export const KeepAwakeLevelSchema = z.enum([
  "off",
  "system",
  "display",
  "always-system",
  "always-display",
]);
export type KeepAwakeLevel = z.infer<typeof KeepAwakeLevelSchema>;

/**
 * The daemon's own update preferences, as its configuration reports them: every preference
 * resolved, so a door renders the daemon's answer instead of resolving defaults of its own.
 */
export const DaemonUpdatePreferencesSchema = z.object({
  autoCheck: z.boolean(),
  autoDownload: z.boolean(),
  idleAutoRestart: z.boolean(),
  checkIntervalMinutes: z.number().positive(),
});

export const MutableDaemonConfigSchema = z
  .object({
    relayEndpoints: z.array(RelayEndpointSchema),
    hostnames: z.union([z.literal(true), z.array(z.string())]).optional(),
    cors: z
      .object({
        allowedOrigins: z.array(z.string()),
      })
      .passthrough()
      .optional(),
    trustedProxies: z.union([z.literal(true), z.array(z.string())]).optional(),
    git: z
      .object({
        maxProcessesPerSecond: z.number().int().positive(),
        maxProcessConcurrency: z.number().int().positive(),
      })
      .optional(),
    app: z.object({ baseUrl: z.string() }).optional(),
    providers: z.record(z.string(), MutableDaemonProviderConfigSchema).default({}),
    metadataGeneration: MutableMetadataGenerationConfigSchema.default({ providers: [] }),
    autoArchiveAfterMerge: z.boolean().default(false),
    // Flat on the wire; the daemon nests it under `agents` on disk. Required:
    // the daemon always sends it, defaulting to true, so a view without the key
    // is a malformed config rather than a daemon that predates the setting.
    idleRuntimeCleanup: z.boolean(),
    terminalAgentHooks: TerminalAgentHookSettingsSchema.optional(),
    appendSystemPrompt: z.string().default(""),
    // Path of the shell the daemon spawns for new terminals. Absent (or null,
    // after a client patch clears it) means auto: $SHELL / ComSpec, the
    // pre-config behavior.
    terminalDefaultShell: z.string().min(1).nullish(),
    agentProfiles: z.array(AgentProfileSchema).optional(),
    chief: ChiefConfigSchema.optional(),
    skills: z.object({ selection: AgentSkillSelectionSchema.optional() }).strict().optional(),
    // Which agent homes a convergence writes. Top-level rather than a sibling of
    // `skills.selection`, because that object is `.strict()`: a nested field would
    // make a client reject the whole daemon config message.
    skillTargets: AgentSkillTargetsSchema.optional(),
    network: z
      .object({
        allowLanAccess: z.boolean(),
        // Bound TCP port, or null when the daemon listens on a unix socket or
        // named pipe (LAN access does not apply there).
        tcpPort: z.number().int().positive().nullable(),
      })
      .passthrough()
      .optional(),
    // Derived view only: never the password itself, never its hash.
    auth: z
      .object({
        passwordSet: z.boolean(),
      })
      .passthrough()
      .optional(),
    // The daemon's own lifecycle settings: its update preferences, keep-awake and start-at-login.
    // Every view reports them resolved — the daemon writes all three on each one — so they are
    // part of the shape rather than something a view may leave out.
    update: DaemonUpdatePreferencesSchema,
    keepAwake: KeepAwakeLevelSchema,
    startAtLogin: z.boolean(),
  })
  .passthrough();

export const MutableDaemonConfigPatchSchema = z
  .object({
    relayEndpoints: z.array(RelayEndpointSchema).optional(),
    providers: z
      .record(z.string(), MutableDaemonProviderConfigSchema.partial().passthrough())
      .optional(),
    removeProviders: z.array(z.string().min(1)).optional(),
    metadataGeneration: MutableMetadataGenerationConfigPatchSchema.optional(),
    autoArchiveAfterMerge: z.boolean().optional(),
    idleRuntimeCleanup: z.boolean().optional(),
    terminalAgentHooks: TerminalAgentHookSettingsSchema.optional(),
    appendSystemPrompt: z.string().optional(),
    terminalDefaultShell: z.string().min(1).nullish(),
    agentProfiles: z.array(AgentProfileSchema).optional(),
    chief: ChiefConfigPatchSchema.optional(),
    skillTargets: AgentSkillTargetsSchema.optional(),
    network: z
      .object({
        allowLanAccess: z.boolean().optional(),
      })
      .passthrough()
      .optional(),
    // Canonical Web base URL that Pairing links open. `byspace onboard --web-origin`
    // writes it and allowlists the origin for WebSocket upgrades.
    app: z.object({ baseUrl: z.string().optional() }).passthrough().optional(),
    // The daemon's own lifecycle settings. A patch carries only what the user touched, so the
    // preferences inside `update` stay partial.
    update: DaemonUpdatePreferencesSchema.partial().optional(),
    keepAwake: KeepAwakeLevelSchema.optional(),
    startAtLogin: z.boolean().optional(),
    cors: z
      .object({
        allowedOrigins: z.array(z.string()).optional(),
      })
      .passthrough()
      .optional(),
  })
  .partial()
  .passthrough();

export type MutableDaemonConfig = z.infer<typeof MutableDaemonConfigSchema>;
export type MutableDaemonConfigPatch = z.infer<typeof MutableDaemonConfigPatchSchema>;
import type {
  AgentCapabilityFlags,
  AgentModelDefinition,
  AgentPermissionRequest,
  AgentPersistenceHandle,
  ProviderStatus,
  AgentRuntimeInfo,
  AgentTimelineItem,
  AgentProviderNotice,
  ToolCallDetail,
  ToolCallTimelineItem,
  AgentUsage,
  JsonValue,
} from "./agent-types.js";

// WebSocket payloads have already crossed JSON serialization. Keeping this as
// unknown avoids zod-aot's recursive z.json() object-codegen regression.
const JsonWireValueSchema = z.unknown() as z.ZodType<JsonValue>;

export const AgentModeSchema = z.object({
  id: z.string(),
  label: z.string(),
  description: z.string().optional(),
  icon: z.string().optional(),
  colorTier: z.string().optional(),
  permissionTier: z.enum(["planning", "safe", "moderate", "dangerous"]).optional(),
  isUnattended: z.boolean().optional(),
});

export const AgentPermissionUpdateSchema = z.record(z.string(), z.unknown());

export const AgentPermissionResponseSchema = z.discriminatedUnion("behavior", [
  z.object({
    behavior: z.literal("allow"),
    metadata: z.record(z.string(), z.unknown()).optional(),
    selectedActionId: z.string().optional(),
    updatedInput: z.record(z.string(), z.unknown()).optional(),
    updatedPermissions: z.array(AgentPermissionUpdateSchema).optional(),
  }),
  z.object({
    behavior: z.literal("deny"),
    metadata: z.record(z.string(), z.unknown()).optional(),
    selectedActionId: z.string().optional(),
    message: z.string().optional(),
    interrupt: z.boolean().optional(),
  }),
]);

export const ProviderInstallationSchema = z.object({
  status: z.enum(["installed", "not_installed", "unsupported", "error"]),
  version: z.string(),
  installUrl: z.string(),
  updateUrl: z.string(),
  canUpdate: z.boolean(),
  message: z.string(),
});
export const ProviderInstallationCheckSchema = z.object({
  status: z.enum(["current", "available", "unknown", "unsupported", "error"]),
  versions: z.array(z.string()),
  message: z.string(),
});
export const ProviderInstallationOperationSchema = z.object({
  id: z.string(),
  status: z.enum(["running", "succeeded", "failed", "cancelled"]),
  output: z.string(),
  truncated: z.boolean(),
  message: z.string(),
  startedAt: z.string(),
  finishedAt: z.string(),
});
const providerInstallationIdentity = { provider: z.string().min(1), requestId: z.string() };
export const ProviderInstallationInspectRequestSchema = z
  .object({
    type: z.literal("provider.installation.inspect.request"),
    ...providerInstallationIdentity,
    refresh: z.boolean(),
  })
  .strict();
export const ProviderInstallationCheckRequestSchema = z
  .object({
    type: z.literal("provider.installation.check.request"),
    ...providerInstallationIdentity,
    refresh: z.boolean(),
  })
  .strict();
export const ProviderInstallationUpdateRequestSchema = z
  .object({
    type: z.literal("provider.installation.update.request"),
    ...providerInstallationIdentity,
  })
  .strict();
export const ProviderInstallationGetUpdateRequestSchema = z
  .object({
    type: z.literal("provider.installation.get_update.request"),
    ...providerInstallationIdentity,
  })
  .strict();
export const ProviderInstallationCancelUpdateRequestSchema = z
  .object({
    type: z.literal("provider.installation.cancel_update.request"),
    ...providerInstallationIdentity,
    operationId: z.string(),
  })
  .strict();
const providerInstallationResponse = {
  ...providerInstallationIdentity,
  error: z.string().nullable(),
};
export const ProviderInstallationInspectResponseSchema = z.object({
  type: z.literal("provider.installation.inspect.response"),
  payload: z.object({
    ...providerInstallationResponse,
    installation: ProviderInstallationSchema.optional(),
  }),
});
export const ProviderInstallationCheckResponseSchema = z.object({
  type: z.literal("provider.installation.check.response"),
  payload: z.object({
    ...providerInstallationResponse,
    check: ProviderInstallationCheckSchema.optional(),
  }),
});
export const ProviderInstallationUpdateResponseSchema = z.object({
  type: z.literal("provider.installation.update.response"),
  payload: z.object({
    ...providerInstallationResponse,
    operation: ProviderInstallationOperationSchema.nullable().optional(),
  }),
});
export const ProviderInstallationGetUpdateResponseSchema = z.object({
  type: z.literal("provider.installation.get_update.response"),
  payload: z.object({
    ...providerInstallationResponse,
    operation: ProviderInstallationOperationSchema.nullable().optional(),
  }),
});
export const ProviderInstallationCancelUpdateResponseSchema = z.object({
  type: z.literal("provider.installation.cancel_update.response"),
  payload: z.object({
    ...providerInstallationResponse,
    operation: ProviderInstallationOperationSchema.nullable().optional(),
  }),
});

export const AgentStatusSchema = z.enum(AGENT_LIFECYCLE_STATUSES);

const ProviderStatusSchema: z.ZodType<ProviderStatus> = z.enum([
  "ready",
  "loading",
  "error",
  "unavailable",
]);

const AgentSelectOptionSchema = z.object({
  id: z.string(),
  label: z.string(),
  description: z.string().optional(),
  isDefault: z.boolean().optional(),
  metadata: z.record(z.string(), z.unknown()).optional(),
});

const AgentProviderNoticeSchema: z.ZodType<AgentProviderNotice> = z.discriminatedUnion("type", [
  z.object({ type: z.literal("info"), message: z.string() }),
  z.object({ type: z.literal("warning"), message: z.string() }),
  z.object({ type: z.literal("error"), message: z.string() }),
]);

export const AgentFeatureToggleSchema = z.object({
  type: z.literal("toggle"),
  id: z.string(),
  label: z.string(),
  description: z.string().optional(),
  tooltip: z.string().optional(),
  icon: z.string().optional(),
  value: z.boolean(),
});

export const AgentFeatureSelectSchema = z.object({
  type: z.literal("select"),
  id: z.string(),
  label: z.string(),
  description: z.string().optional(),
  tooltip: z.string().optional(),
  icon: z.string().optional(),
  value: z.string().nullable(),
  options: z.array(AgentSelectOptionSchema),
});

export const AgentFeatureSchema = z.discriminatedUnion("type", [
  AgentFeatureToggleSchema,
  AgentFeatureSelectSchema,
]);

const AgentModelDefinitionSchema = z.object({
  provider: AgentProviderSchema,
  id: z.string(),
  aliases: z.array(z.string()).optional(),
  isSelectable: z.boolean().optional(),
  label: z.string(),
  description: z.string().optional(),
  isDefault: z.boolean().optional(),
  metadata: z.record(z.string(), z.unknown()).optional(),
  contextWindowMaxTokens: z.number().optional(),
  thinkingOptions: z.array(AgentSelectOptionSchema).optional(),
  defaultThinkingOptionId: z.string().optional(),
  legacy: z.boolean().optional(),
}) satisfies z.ZodType<AgentModelDefinition>;

export const ProviderSnapshotEntrySchema = z.object({
  provider: AgentProviderSchema,
  status: ProviderStatusSchema,
  enabled: z.boolean().optional().default(true),
  source: z.enum(["builtin", "custom"]).optional(),
  error: z.string().optional(),
  models: z.array(AgentModelDefinitionSchema).optional(),
  modes: z.array(AgentModeSchema).optional(),
  fetchedAt: z.string().optional(),
  label: z.string().optional(),
  description: z.string().optional(),
  iconSvg: z.string().optional(),
  defaultModeId: z.string().nullable().optional(),
  shownModels: z.array(z.string()).optional(),
});

export const CompactProviderSnapshotModelSchema = AgentModelDefinitionSchema.omit({
  provider: true,
  thinkingOptions: true,
}).extend({
  thinkingSet: z.number().int().nonnegative().optional(),
});

export const ProviderSnapshotThinkingSetSchema = z.object({
  options: z.array(AgentSelectOptionSchema),
  defaultOptionId: z.string().optional(),
});

export const CompactProviderSnapshotEntrySchema = ProviderSnapshotEntrySchema.omit({
  models: true,
}).extend({
  models: z.array(CompactProviderSnapshotModelSchema).optional(),
});

export const CompactProviderSnapshotSchema = z.object({
  entries: z.array(CompactProviderSnapshotEntrySchema),
  thinkingSets: z.array(ProviderSnapshotThinkingSetSchema),
});

const AgentCapabilityFlagsSchema: z.ZodType<AgentCapabilityFlags> = z
  .object({
    supportsStreaming: z.boolean(),
    supportsSessionPersistence: z.boolean(),
    supportsSessionListing: z.boolean().optional(),
    supportsDynamicModes: z.boolean(),
    supportsMcpServers: z.boolean(),
    supportsReasoningStream: z.boolean(),
    supportsToolInvocations: z.boolean(),
    supportsRewindConversation: z.boolean(),
    supportsRewindFiles: z.boolean(),
    supportsRewindBoth: z.boolean(),
  })
  .catchall(z.boolean());

const AgentUsageSchema: z.ZodType<AgentUsage> = z.object({
  inputTokens: z.number().optional(),
  cachedInputTokens: z.number().optional(),
  outputTokens: z.number().optional(),
  totalCostUsd: z.number().optional(),
  contextWindowMaxTokens: z.number().optional(),
  contextWindowUsedTokens: z.number().optional(),
});

const McpStdioServerConfigSchema = z.object({
  type: z.literal("stdio"),
  command: z.string(),
  args: z.array(z.string()).optional(),
  env: z.record(z.string(), z.string()).optional(),
  alwaysLoad: z.boolean().optional(),
});

const McpHttpServerConfigSchema = z.object({
  type: z.literal("http"),
  url: z.string(),
  headers: z.record(z.string(), z.string()).optional(),
  alwaysLoad: z.boolean().optional(),
});

const McpSseServerConfigSchema = z.object({
  type: z.literal("sse"),
  url: z.string(),
  headers: z.record(z.string(), z.string()).optional(),
  alwaysLoad: z.boolean().optional(),
});

const McpServerConfigSchema = z.discriminatedUnion("type", [
  McpStdioServerConfigSchema,
  McpHttpServerConfigSchema,
  McpSseServerConfigSchema,
]);

const ProviderOptionsSchema = z.record(z.string(), z.json());

const McpToolRefSchema = z
  .object({
    kind: z.literal("mcp"),
    server: z.string().trim().min(1),
    tool: z.string().trim().min(1),
  })
  .strict();

const ToolPolicySchema = z
  .object({
    preapproved: z.array(McpToolRefSchema),
  })
  .strict();

const AgentSessionConfigSchema = z.object({
  provider: AgentProviderSchema,
  cwd: z.string(),
  modeId: z.string().optional(),
  model: z.string().optional(),
  thinkingOptionId: z.string().optional(),
  featureValues: z.record(z.string(), z.unknown()).optional(),
  title: z.string().trim().min(1).max(MAX_EXPLICIT_AGENT_TITLE_CHARS).optional().nullable(),
  providerOptions: ProviderOptionsSchema.optional(),
  toolPolicy: ToolPolicySchema.optional(),
  systemPrompt: z.string().optional(),
  mcpServers: z.record(z.string(), McpServerConfigSchema).optional(),
});

const AgentPermissionActionSchema = z.object({
  id: z.string(),
  label: z.string(),
  behavior: z.enum(["allow", "deny"]),
  variant: z.enum(["primary", "secondary", "danger"]).optional(),
  intent: z.enum(["implement", "implement_resume", "dismiss"]).optional(),
});

export const AgentPermissionRequestPayloadSchema: z.ZodType<AgentPermissionRequest, unknown> =
  z.object({
    id: z.string(),
    provider: AgentProviderSchema,
    name: z.string(),
    kind: z.enum(["tool", "plan", "question", "mode", "other"]),
    title: z.string().optional(),
    description: z.string().optional(),
    input: z.record(z.string(), z.unknown()).optional(),
    detail: z.lazy(() => ToolCallDetailPayloadSchema).optional(),
    suggestions: z.array(AgentPermissionUpdateSchema).optional(),
    actions: z.array(AgentPermissionActionSchema).optional(),
    metadata: z.record(z.string(), z.unknown()).optional(),
  });

const UnknownValueSchema = z.union([
  z.null(),
  z.boolean(),
  z.number(),
  z.string(),
  z.array(z.unknown()),
  z.object({}).passthrough(),
]);

const NonNullUnknownSchema = z.union([
  z.boolean(),
  z.number(),
  z.string(),
  z.array(z.unknown()),
  z.object({}).passthrough(),
]);

const WorktreeSetupCommandSnapshotSchema = z.object({
  index: z.number().int().positive(),
  command: z.string(),
  cwd: z.string(),
  log: z.string().optional().default(""),
  status: z.enum(["running", "completed", "failed"]),
  exitCode: z.number().nullable(),
  durationMs: z.number().nonnegative().optional(),
});

const WorktreeSetupDetailPayloadSchema = z.object({
  type: z.literal("worktree_setup"),
  worktreePath: z.string(),
  branchName: z.string(),
  log: z.string(),
  commands: z.array(WorktreeSetupCommandSnapshotSchema),
  truncated: z.boolean().optional(),
});

const ToolCallDetailPayloadSchema: z.ZodType<ToolCallDetail, unknown> = z.discriminatedUnion(
  "type",
  [
    WorktreeSetupDetailPayloadSchema,
    z.object({
      type: z.literal("shell"),
      command: z.string(),
      cwd: z.string().optional(),
      output: z.string().optional(),
      exitCode: z.number().nullable().optional(),
    }),
    z.object({
      type: z.literal("read"),
      filePath: z.string(),
      content: z.string().optional(),
      offset: z.number().optional(),
      limit: z.number().optional(),
    }),
    z.object({
      type: z.literal("edit"),
      filePath: z.string(),
      oldString: z.string().optional(),
      newString: z.string().optional(),
      unifiedDiff: z.string().optional(),
    }),
    z.object({
      type: z.literal("write"),
      filePath: z.string(),
      content: z.string().optional(),
    }),
    z.object({
      type: z.literal("search"),
      query: z.string(),
      toolName: z.enum(["search", "grep", "glob", "web_search"]).optional(),
      content: z.string().optional(),
      filePaths: z.array(z.string()).optional(),
      webResults: z
        .array(
          z.object({
            title: z.string(),
            url: z.string(),
          }),
        )
        .optional(),
      annotations: z.array(z.string()).optional(),
      numFiles: z.number().optional(),
      numMatches: z.number().optional(),
      durationMs: z.number().optional(),
      durationSeconds: z.number().optional(),
      truncated: z.boolean().optional(),
      mode: z.enum(["content", "files_with_matches", "count"]).optional(),
    }),
    z.object({
      type: z.literal("fetch"),
      url: z.string(),
      prompt: z.string().optional(),
      result: z.string().optional(),
      code: z.number().optional(),
      codeText: z.string().optional(),
      bytes: z.number().optional(),
      durationMs: z.number().optional(),
    }),
    z.object({
      type: z.literal("sub_agent"),
      subAgentType: z.string().optional(),
      description: z.string().optional(),
      childSessionId: z.string().optional(),
      log: z.string(),
    }),
    z.object({
      type: z.literal("plain_text"),
      label: z.string().optional(),
      text: z.string().optional(),
      icon: z.enum(TOOL_CALL_ICON_NAMES).optional(),
    }),
    z.object({
      type: z.literal("plan"),
      text: z.string(),
    }),
    z.object({
      type: z.literal("unknown"),
      input: UnknownValueSchema,
      output: UnknownValueSchema,
    }),
  ],
);

const ToolCallBasePayloadSchema = z.object({
  type: z.literal("tool_call"),
  callId: z.string(),
  name: z.string(),
  detail: ToolCallDetailPayloadSchema,
  metadata: z.record(z.string(), z.unknown()).optional(),
});

const ToolCallRunningPayloadSchema = ToolCallBasePayloadSchema.extend({
  status: z.literal("running"),
  error: z.null(),
});

const ToolCallCompletedPayloadSchema = ToolCallBasePayloadSchema.extend({
  status: z.literal("completed"),
  error: z.null(),
});

const ToolCallFailedPayloadSchema = ToolCallBasePayloadSchema.extend({
  status: z.literal("failed"),
  error: NonNullUnknownSchema,
});

const ToolCallCanceledPayloadSchema = ToolCallBasePayloadSchema.extend({
  status: z.literal("canceled"),
  error: z.null(),
});

const ToolCallTimelineItemPayloadSchema: z.ZodType<ToolCallTimelineItem, unknown> =
  z.discriminatedUnion("status", [
    ToolCallRunningPayloadSchema,
    ToolCallCompletedPayloadSchema,
    ToolCallFailedPayloadSchema,
    ToolCallCanceledPayloadSchema,
  ]);

// zod-aot 0.20.4 miscompiles this as a nested discriminated union by omitting
// the inner tool_call branch from the generated outer dispatch.
export const AgentTimelineItemPayloadSchema: z.ZodType<AgentTimelineItem, unknown> = z.union([
  z.object({
    type: z.literal("user_message"),
    text: z.string(),
    messageId: z.string().optional(),
    // The identity the connection gave its optimistic message; the row's own messageId is the
    // canonical one a rewind targets.
    optimisticMessageId: z.string().optional(),
  }),
  z.object({
    type: z.literal("assistant_message"),
    text: z.string(),
    messageId: z.string().optional(),
  }),
  z.object({
    type: z.literal("reasoning"),
    text: z.string(),
    durationMs: z.number().optional(),
  }),
  ToolCallTimelineItemPayloadSchema,
  z.object({
    type: z.literal("todo"),
    items: z.array(
      z.object({
        text: z.string(),
        completed: z.boolean(),
        id: z.string().optional(),
        status: z.enum(["pending", "in_progress", "completed"]).optional(),
        activeForm: z.string().optional(),
      }),
    ),
  }),
  z.object({
    type: z.literal("error"),
    message: z.string(),
  }),
  z.object({
    type: z.literal("notification"),
    level: z.enum(["info", "warning", "error"]),
    message: z.string(),
  }),
  z.object({
    type: z.literal("custom_message"),
    customType: z.string(),
    display: z.boolean(),
    content: z.string(),
    details: JsonWireValueSchema.optional(),
  }),
  z.object({
    type: z.literal("compaction"),
    status: z.enum(["loading", "completed"]),
    trigger: z.enum(["auto", "manual"]).optional(),
    preTokens: z.number().optional(),
  }),
]);

export const AgentStreamEventPayloadSchema = z.discriminatedUnion("type", [
  z.object({
    type: z.literal("thread_started"),
    sessionId: z.string(),
    provider: AgentProviderSchema,
  }),
  z.object({
    type: z.literal("turn_started"),
    provider: AgentProviderSchema,
    turnId: z.string().optional(),
  }),
  z.object({
    type: z.literal("turn_completed"),
    timelineEndSeq: z.number().int().nonnegative().optional(),
    provider: AgentProviderSchema,
    turnId: z.string().optional(),
    usage: AgentUsageSchema.optional(),
  }),
  z.object({
    type: z.literal("turn_failed"),
    timelineEndSeq: z.number().int().nonnegative().optional(),
    provider: AgentProviderSchema,
    turnId: z.string().optional(),
    error: z.string(),
    code: z.string().optional(),
    diagnostic: z.string().optional(),
  }),
  z.object({
    type: z.literal("turn_canceled"),
    timelineEndSeq: z.number().int().nonnegative().optional(),
    provider: AgentProviderSchema,
    turnId: z.string().optional(),
    reason: z.string(),
  }),
  z.object({
    type: z.literal("timeline"),
    provider: AgentProviderSchema,
    item: AgentTimelineItemPayloadSchema,
    turnId: z.string().optional(),
    replace: z.boolean().optional(),
  }),
  z.object({
    type: z.literal("permission_requested"),
    provider: AgentProviderSchema,
    request: AgentPermissionRequestPayloadSchema,
  }),
  z.object({
    type: z.literal("permission_resolved"),
    provider: AgentProviderSchema,
    requestId: z.string(),
    resolution: AgentPermissionResponseSchema,
  }),
]);

const AgentPersistenceHandleSchema: z.ZodType<AgentPersistenceHandle | null> = z
  .object({
    provider: AgentProviderSchema,
    sessionId: z.string(),
    nativeHandle: z.string().optional(),
    metadata: z.record(z.string(), z.unknown()).optional(),
  })
  .nullable();

const AgentRuntimeInfoSchema: z.ZodType<AgentRuntimeInfo> = z.object({
  provider: AgentProviderSchema,
  sessionId: z.string().nullable(),
  model: z.string().nullable().optional(),
  thinkingOptionId: z.string().nullable().optional(),
  modeId: z.string().nullable().optional(),
  extra: z.record(z.string(), z.unknown()).optional(),
});

const AgentActiveTurnPayloadSchema = z.object({
  turnId: z.string(),
  startedAt: z.string().nullable(),
});

const AgentHandoffRecoverySchema = z.object({
  attemptId: z.string(),
  provider: AgentProviderSchema,
  sessionId: z.string(),
});

export const AgentSnapshotPayloadSchema = z.object({
  id: z.string(),
  provider: AgentProviderSchema,
  cwd: z.string(),
  workspaceId: z.string().optional(),
  model: z.string().nullable(),
  features: z.array(AgentFeatureSchema).optional(),
  thinkingOptionId: z.string().nullable().optional(),
  effectiveThinkingOptionId: z.string().nullable().optional(),
  createdAt: z.string(),
  updatedAt: z.string(),
  lastUserMessageAt: z.string().nullable(),
  status: AgentStatusSchema,
  activeTurn: AgentActiveTurnPayloadSchema.nullable().optional(),
  capabilities: AgentCapabilityFlagsSchema,
  currentModeId: z.string().nullable(),
  availableModes: z.array(AgentModeSchema),
  pendingPermissions: z.array(AgentPermissionRequestPayloadSchema),
  persistence: AgentPersistenceHandleSchema.nullable(),
  runtimeInfo: AgentRuntimeInfoSchema.optional(),
  lastUsage: AgentUsageSchema.optional(),
  lastError: z.string().optional(),
  handoffRecovery: AgentHandoffRecoverySchema.optional(),
  title: z.string().nullable(),
  labels: z.record(z.string(), z.string()).default({}),
  requiresAttention: z.boolean().optional(),
  attentionReason: z.enum(["finished", "error", "permission"]).nullable().optional(),
  attentionTimestamp: z.string().nullable().optional(),
  archivedAt: z.string().nullable().optional(),
});

export type AgentSnapshotPayload = z.infer<typeof AgentSnapshotPayloadSchema>;

export type AgentStreamEventPayload = z.infer<typeof AgentStreamEventPayloadSchema>;

export const RecentProviderSessionDescriptorPayloadSchema = z.object({
  providerId: z.string(),
  providerLabel: z.string(),
  providerHandleId: z.string(),
  cwd: z.string(),
  title: z.string().nullable(),
  firstPromptPreview: z.string().nullable(),
  lastPromptPreview: z.string().nullable(),
  lastActivityAt: z.string(),
});

export type RecentProviderSessionDescriptorPayload = z.infer<
  typeof RecentProviderSessionDescriptorPayloadSchema
>;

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
  type: z.literal("delete_agent_request"),
  agentId: z.string(),
  requestId: z.string(),
});

export const ArchiveAgentRequestMessageSchema = z.object({
  type: z.literal("archive_agent_request"),
  agentId: z.string(),
  requestId: z.string(),
});

export const CloseItemsRequestMessageSchema = z.object({
  type: z.literal("close_items_request"),
  agentIds: z.array(z.string()).default([]),
  terminalIds: z.array(z.string()).default([]),
  requestId: z.string(),
});

export const UpdateAgentRequestMessageSchema = z.object({
  type: z.literal("update_agent_request"),
  agentId: z.string(),
  name: z.string().optional(),
  labels: z.record(z.string(), z.string()).optional(),
  requestId: z.string(),
});

// The daemon accepts only image bytes chosen or acquired by the client. It must
// never fetch a user-provided URL on the host's network.
export const ProjectIconSourceSchema = z.discriminatedUnion("type", [
  z.object({ type: z.literal("automatic") }),
  z.object({ type: z.literal("upload"), data: z.string() }),
]);

export const ProjectRenameRequestSchema = z.object({
  type: z.literal("project.rename.request"),
  projectId: z.string(),
  // Null or empty string clears the override and reverts to the derived name.
  customName: z.string().nullable(),
  requestId: z.string(),
});

export const ProjectIconSetRequestSchema = z.object({
  type: z.literal("project.icon.set.request"),
  projectId: z.string(),
  source: ProjectIconSourceSchema,
  requestId: z.string(),
});

export const ProjectRemoveRequestSchema = z.object({
  type: z.literal("project.remove.request"),
  projectId: z.string(),
  requestId: z.string(),
});

export const WorkspacePinSetRequestSchema = z.object({
  type: z.literal("workspace.pin.set.request"),
  workspaceId: z.string(),
  pinned: z.boolean(),
  requestId: z.string(),
});

export const WorkspaceLabelColorSchema = z.enum(WORKSPACE_LABEL_COLORS);
export const WorkspaceLabelDefinitionSchema = z.object({
  name: z.string(),
  color: WorkspaceLabelColorSchema,
});
const WorkspaceLabelSyncCursorSchema = z.object({
  generation: z.string(),
  afterSeq: z.number().int().nonnegative(),
});

export const WorkspaceLabelListRequestSchema = z.object({
  type: z.literal("workspace.label.list.request"),
  requestId: z.string(),
  subscribe: z.object({ subscriptionId: z.string() }),
  sync: WorkspaceLabelSyncCursorSchema.optional(),
});
export const WorkspaceLabelAssignmentSetRequestSchema = z.object({
  type: z.literal("workspace.label.assignment.set.request"),
  requestId: z.string(),
  workspaceId: z.string(),
  label: WorkspaceLabelDefinitionSchema,
  assigned: z.boolean(),
});
/**
 * Editing a label is one operation. A name and a colour are two fields of one thing, and two
 * RPCs can land half-applied — leaving the catalog in a state the user never asked for and the
 * UI with nothing true to say. Both fields are optional; omitting one leaves it alone.
 */
export const WorkspaceLabelUpdateRequestSchema = z.object({
  type: z.literal("workspace.label.update.request"),
  requestId: z.string(),
  name: z.string(),
  newName: z.string().optional(),
  color: WorkspaceLabelColorSchema.optional(),
});
export const WorkspaceLabelDeleteRequestSchema = z.object({
  type: z.literal("workspace.label.delete.request"),
  requestId: z.string(),
  name: z.string(),
});
export const WorkspaceLabelDeleteInspectRequestSchema = z.object({
  type: z.literal("workspace.label.delete.inspect.request"),
  requestId: z.string(),
  name: z.string(),
});

export const WorkspaceRecoveryInspectRequestSchema = z.object({
  type: z.literal("workspace.recovery.inspect.request"),
  workspaceId: z.string(),
  requestId: z.string(),
});

export const WorkspaceRecoveryRestoreRequestSchema = z.object({
  type: z.literal("workspace.recovery.restore.request"),
  workspaceId: z.string(),
  requestId: z.string(),
});

export const ForgeChangeRequestAttachmentSchema = z.object({
  type: z.literal("forge_change_request"),
  mimeType: z.literal("application/byspace-forge-change-request"),
  forge: z.string().optional().default("github"),
  number: z.number().int().positive(),
  title: z.string(),
  url: z.string(),
  body: z.string().nullable().optional(),
  projectPath: z.string().optional(),
  baseRefName: z.string().nullable().optional(),
  headRefName: z.string().nullable().optional(),
});

export const ForgeIssueAttachmentSchema = z.object({
  type: z.literal("forge_issue"),
  mimeType: z.literal("application/byspace-forge-issue"),
  forge: z.string().optional().default("github"),
  number: z.number().int().positive(),
  title: z.string(),
  url: z.string(),
  body: z.string().nullable().optional(),
  projectPath: z.string().optional(),
});

export const ExternalResourceAttachmentMetadataSchema = z.object({
  provider: z.string(),
  providerLabel: z.string(),
  resourceType: z.string(),
  id: z.string(),
  identifier: z.string(),
  title: z.string(),
  url: z.string(),
});

export const TextAttachmentSchema = z
  .object({
    type: z.literal("text"),
    mimeType: z.literal("text/plain"),
    contextKind: z.string().optional(),
    title: z.string().nullable().optional(),
    text: z.string(),
    externalResource: ExternalResourceAttachmentMetadataSchema.optional(),
  })
  .transform(({ contextKind, ...attachment }) => ({
    ...attachment,
    ...(contextKind === "chat_history" ? { contextKind } : {}),
  }));

export const ReviewAttachmentContextLineSchema = z.object({
  oldLineNumber: z.number().int().positive().nullable(),
  newLineNumber: z.number().int().positive().nullable(),
  type: z.enum(["add", "remove", "context"]),
  content: z.string(),
});

export const ReviewAttachmentCommentSchema = z.object({
  filePath: z.string(),
  side: z.enum(["old", "new"]),
  lineNumber: z.number().int().positive(),
  body: z.string(),
  context: z.object({
    hunkHeader: z.string(),
    targetLine: ReviewAttachmentContextLineSchema,
    lines: z.array(ReviewAttachmentContextLineSchema),
  }),
});

export const ReviewAttachmentSchema = z.object({
  type: z.literal("review"),
  mimeType: z.literal("application/byspace-review"),
  cwd: z.string(),
  mode: z.enum(["uncommitted", "base"]),
  baseRef: z.string().nullable().optional(),
  comments: z.array(ReviewAttachmentCommentSchema),
});

export const UploadedFileAttachmentSchema = z.object({
  type: z.literal("uploaded_file"),
  id: z.string(),
  fileName: z.string(),
  mimeType: z.string(),
  size: z.number().int().nonnegative(),
  path: z.string(),
});

export const AgentAttachmentSchema = z.discriminatedUnion("type", [
  ForgeChangeRequestAttachmentSchema,
  ForgeIssueAttachmentSchema,
  TextAttachmentSchema,
  ReviewAttachmentSchema,
  UploadedFileAttachmentSchema,
]);

function normalizeAgentAttachments(input: unknown): AgentAttachment[] {
  if (!Array.isArray(input)) {
    return [];
  }
  const normalized: AgentAttachment[] = [];
  for (const item of input) {
    const parsed = AgentAttachmentSchema.safeParse(item);
    if (parsed.success) {
      normalized.push(parsed.data);
    }
  }
  return normalized;
}

const AgentAttachmentsSchema = z.unknown().transform(normalizeAgentAttachments).optional();

export const ChangeRequestCheckoutSourceSchema = z.object({
  kind: z.literal("change_request"),
  forge: z.string().optional(),
  number: z.number().int().positive(),
  projectPath: z.string().optional(),
});

const ImageAttachmentSchema = z.object({
  data: z.string(), // base64 encoded image
  mimeType: z.string(), // e.g., "image/jpeg", "image/png"
});

export const ActiveTurnBehaviorSchema = z.enum(["interrupt", "steer"]);
export type ActiveTurnBehavior = z.infer<typeof ActiveTurnBehaviorSchema>;

export const SendAgentMessageSchema = z.object({
  type: z.literal("send_agent_message"),
  agentId: z.string(),
  text: z.string(),
  messageId: z.string().optional(), // Client-provided ID for deduplication
  activeTurnBehavior: ActiveTurnBehaviorSchema.optional(),
  images: z.array(ImageAttachmentSchema).optional(),
  attachments: AgentAttachmentsSchema,
});

// ============================================================================
// Agent RPCs (requestId-correlated)
// ============================================================================

const DirectorySyncRequestSchema = z.object({
  generation: z.string().optional(),
  afterSeq: z.number().int().nonnegative().optional(),
});

const DirectorySyncRemovalSchema = z.object({
  id: z.string(),
  seq: z.number().int().positive(),
});

const DirectorySyncMetadataSchema = z.object({
  generation: z.string(),
  headSeq: z.number().int().nonnegative(),
  mode: z.enum(["snapshot", "changes"]),
  reason: z
    .enum(["no_cursor", "generation_changed", "cursor_expired", "changes_too_large"])
    .optional(),
  removals: z.array(DirectorySyncRemovalSchema),
});

export const FetchAgentsRequestMessageSchema = z.object({
  type: z.literal("fetch_agents_request"),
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

const WorkspaceStateBucketSchema = z.enum([
  "needs_input",
  "failed",
  "running",
  "attention",
  "done",
]);

export const FetchWorkspacesRequestMessageSchema = z.object({
  type: z.literal("fetch_workspaces_request"),
  requestId: z.string(),
  filter: z
    .object({
      query: z.string().optional(),
      projectId: z.string().optional(),
    })
    .optional(),
  sort: z
    .array(
      z.object({
        key: z.enum(["status_priority", "activity_at", "name", "project_id"]),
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

export const ProjectListRequestMessageSchema = z.object({
  type: z.literal("project.list.request"),
  requestId: z.string(),
  // Optional incremental-sync cursor; absent means a full snapshot.
  sync: DirectorySyncRequestSchema.optional(),
});

export const FetchAgentHistoryRequestMessageSchema = z.object({
  type: z.literal("fetch_agent_history_request"),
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
  type: z.literal("fetch_recent_provider_sessions_request"),
  requestId: z.string(),
  cwd: z.string().optional(),
  providers: z.array(z.string()).optional(),
  since: z.string().optional(),
  limit: z.number().int().positive().max(200).optional(),
  query: z.string().optional(),
});

export const FetchAgentRequestMessageSchema = z.object({
  type: z.literal("fetch_agent_request"),
  includeInputs: z.boolean().optional(),
  requestId: z.string(),
  /** Accepts full ID, unique prefix, or exact full title (server resolves). */
  agentId: z.string(),
});

export const GetMessageDeliveryRequestSchema = z.object({
  type: z.literal("agent.message.get_delivery.request"),
  requestId: z.string(),
  agentId: z.string(),
  messageId: z.string().min(1),
});

export const ProviderSwitchSchema = z.object({
  provider: z.string().min(1),
  model: z.string().nullable().optional(),
  modeId: z.string().nullable().optional(),
  thinkingOptionId: z.string().nullable().optional(),
  featureValues: z.record(z.string(), z.json()).optional(),
  providerOptions: ProviderOptionsSchema.optional(),
});
export type ProviderSwitch = z.infer<typeof ProviderSwitchSchema>;

export const SendAgentMessageRequestSchema = z.object({
  type: z.literal("send_agent_message_request"),
  requestId: z.string(),
  /** Accepts full ID, unique prefix, or exact full title (server resolves). */
  agentId: z.string(),
  text: z.string(),
  messageId: z.string().optional(), // Client-provided ID for deduplication
  providerSwitch: ProviderSwitchSchema.optional(),
  activeTurnBehavior: ActiveTurnBehaviorSchema.optional(),
  images: z.array(ImageAttachmentSchema).optional(),
  attachments: AgentAttachmentsSchema,
});

export const WaitForFinishRequestSchema = z.object({
  turn: z.object({ messageId: z.string().optional(), turnId: z.string().optional() }).optional(),
  type: z.literal("wait_for_finish_request"),
  requestId: z.string(),
  /** Accepts full ID, unique prefix, or exact full title (server resolves). */
  agentId: z.string(),
  timeoutMs: z.number().int().positive().optional(),
});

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

export const SessionScopeSchema = z.object({
  projectIds: z.array(z.string().min(1)).optional(),
  workspaceIds: z.array(z.string().min(1)).optional(),
  pathPrefixes: z.array(z.string().min(1)).optional(),
});
export type SessionScope = z.infer<typeof SessionScopeSchema>;

export const AccessPolicySchema = z.object({
  mode: z.enum(["open", "protected"]),
  relayRequiresAuth: z.boolean(),
  updatedAt: z.string(),
});
export const AccessAccountSummarySchema = z.object({
  id: z.string(),
  service: z.boolean(),
  label: z.string(),
  avatarRevision: z.string().nullable(),
});
export const AccessCredentialSummarySchema = z.object({
  id: z.string(),
  accountId: z.string(),
  alg: z.literal("ed25519"),
  publicKeyB64: z.string(),
  label: z.string(),
  clientType: z.string(),
  createdAt: z.string(),
  lastUsedAt: z.string(),
  revokedAt: z.string().nullable(),
});
export const AccessAccountEntrySchema = AccessAccountSummarySchema.extend({
  permissions: z.array(DaemonPermissionSchema).optional(),
  metadata: z.record(z.string(), z.unknown()).optional(),
  createdAt: z.string().optional(),
  credentials: z.array(AccessCredentialSummarySchema).optional(),
});
export const AccessInvitationTargetKindSchema = z.enum(["existing_account", "new_account"]);
export const AccessInvitationSummarySchema = z.object({
  id: z.string(),
  targetKind: AccessInvitationTargetKindSchema,
  targetAccountId: z.string().nullable(),
  targetLabel: z.string().nullable(),
  targetPermissions: z.array(DaemonPermissionSchema).nullable(),
  expiresAt: z.string(),
  createdByAccountId: z.string(),
  createdAt: z.string(),
});
export type AccessInvitationSummary = z.infer<typeof AccessInvitationSummarySchema>;
export const AccessAvatarSourceSchema = z.discriminatedUnion("type", [
  z.object({ type: z.literal("default") }),
  z.object({ type: z.literal("upload"), data: z.string().min(1).max(720_000) }),
]);
export const AccessAvatarPayloadSchema = z.object({
  data: z.string(),
  mimeType: z.string(),
});
export const AccessStatusGetRequestSchema = z.object({
  type: z.literal("access.status.get.request"),
  requestId: z.string(),
});
export const AccessStatusGetResponseSchema = z.object({
  type: z.literal("access.status.get.response"),
  payload: z.object({
    requestId: z.string(),
    policy: AccessPolicySchema,
    currentAccount: AccessAccountSummarySchema.extend({
      permissions: z.array(DaemonPermissionSchema),
    }),
  }),
});
export const AccessPolicySetRequestSchema = z.object({
  type: z.literal("access.policy.set.request"),
  requestId: z.string(),
  mode: z.enum(["open", "protected"]).optional(),
  relayRequiresAuth: z.boolean().optional(),
});
export const AccessPolicySetResponseSchema = z.object({
  type: z.literal("access.policy.set.response"),
  payload: z.object({
    requestId: z.string(),
    policy: AccessPolicySchema,
    enrolledCredentialId: z.string().nullable().optional(),
    disconnectedSessionCount: z.number().int().nonnegative(),
  }),
});
export const AccessAccountsListRequestSchema = z.object({
  type: z.literal("access.accounts.list.request"),
  requestId: z.string(),
  observe: z.boolean().optional(),
});
export const AccessAccountsListResponseSchema = z.object({
  type: z.literal("access.accounts.list.response"),
  payload: z.object({
    requestId: z.string(),
    subscriptionId: z.string().optional(),
    accounts: z.array(AccessAccountEntrySchema),
    invitations: z.array(AccessInvitationSummarySchema).optional(),
  }),
});
export const AccessAccountsChangedSchema = z.object({
  type: z.literal("access.accounts.changed"),
  payload: z.object({
    subscriptionId: z.string(),
    accounts: z.array(AccessAccountEntrySchema),
    invitations: z.array(AccessInvitationSummarySchema).optional(),
  }),
});
export const AccessAccountUpdateRequestSchema = z.object({
  type: z.literal("access.account.update.request"),
  requestId: z.string(),
  accountId: z.string().min(1).optional(),
  label: z.string().trim().min(1).max(128).optional(),
  permissions: z.array(DaemonPermissionSchema).min(1).max(32).optional(),
  metadata: z.record(z.string(), z.unknown()).optional(),
});
export const AccessAccountUpdateResponseSchema = z.object({
  type: z.literal("access.account.update.response"),
  payload: z.object({
    requestId: z.string(),
    account: AccessAccountEntrySchema,
  }),
});
export const AccessAccountAvatarSetRequestSchema = z.object({
  type: z.literal("access.account.avatar.set.request"),
  requestId: z.string(),
  accountId: z.string().min(1).optional(),
  source: AccessAvatarSourceSchema,
});
export const AccessAccountAvatarSetResponseSchema = z.object({
  type: z.literal("access.account.avatar.set.response"),
  payload: z.object({
    requestId: z.string(),
    accountId: z.string(),
    avatarRevision: z.string().nullable(),
  }),
});
export const AccessAccountAvatarGetRequestSchema = z.object({
  type: z.literal("access.account.avatar.get.request"),
  requestId: z.string(),
  accountId: z.string().min(1),
});
export const AccessAccountAvatarGetResponseSchema = z.object({
  type: z.literal("access.account.avatar.get.response"),
  payload: z.object({
    requestId: z.string(),
    accountId: z.string(),
    avatarRevision: z.string().nullable(),
    avatar: AccessAvatarPayloadSchema.nullable(),
  }),
});
export const AccessAccountRevokeRequestSchema = z.object({
  type: z.literal("access.account.revoke.request"),
  requestId: z.string(),
  accountId: z.string().min(1),
});
export const AccessAccountRevokeResponseSchema = z.object({
  type: z.literal("access.account.revoke.response"),
  payload: z.object({
    requestId: z.string(),
    accountId: z.string(),
    revoked: z.boolean(),
  }),
});
export const AccessAccountUpsertExternalRequestSchema = z.object({
  type: z.literal("access.account.upsert_external.request"),
  requestId: z.string(),
  provider: z.string().trim().min(1).max(128),
  subject: z.string().trim().min(1).max(256),
  label: z.string().trim().min(1).max(128),
  service: z.boolean().optional(),
  permissions: z.array(DaemonPermissionSchema).min(1).max(32),
  metadata: z.record(z.string(), z.unknown()).optional(),
  allowReactivate: z.boolean().optional(),
});
export const AccessAccountUpsertExternalResponseSchema = z.object({
  type: z.literal("access.account.upsert_external.response"),
  payload: z.object({
    requestId: z.string(),
    account: AccessAccountEntrySchema,
  }),
});
export const AccessSessionEvictRequestSchema = z.object({
  type: z.literal("access.session.evict.request"),
  requestId: z.string(),
  sessionId: z.string().min(1).optional(),
  accountId: z.string().min(1).optional(),
});
export const AccessSessionEvictResponseSchema = z.object({
  type: z.literal("access.session.evict.response"),
  payload: z.object({
    requestId: z.string(),
    evicted: z.number().int().nonnegative(),
  }),
});
export const AccessSessionSetScopeRequestSchema = z.object({
  type: z.literal("access.session.set_scope.request"),
  requestId: z.string(),
  sessionId: z.string().min(1),
  scope: SessionScopeSchema.nullable(),
});
export const AccessSessionSetScopeResponseSchema = z.object({
  type: z.literal("access.session.set_scope.response"),
  payload: z.object({
    requestId: z.string(),
    sessionId: z.string(),
    updated: z.boolean(),
    scope: SessionScopeSchema.nullable(),
  }),
});
export const AccessCredentialRevokeRequestSchema = z.object({
  type: z.literal("access.credential.revoke.request"),
  requestId: z.string(),
  credentialId: z.string().min(1),
});
export const AccessCredentialRevokeResponseSchema = z.object({
  type: z.literal("access.credential.revoke.response"),
  payload: z.object({
    requestId: z.string(),
    credentialId: z.string(),
    revoked: z.boolean(),
  }),
});

export const AccessInvitationCreateRequestSchema = z.object({
  type: z.literal("access.invitation.create.request"),
  requestId: z.string(),
  targetKind: AccessInvitationTargetKindSchema,
  targetAccountId: z.string().min(1).optional(),
  targetLabel: z.string().trim().min(1).max(128).optional(),
  targetPermissions: z.array(DaemonPermissionSchema).min(1).max(32).optional(),
  expiresInMs: z.number().int().positive().optional(),
});
export type AccessInvitationCreateRequest = z.infer<typeof AccessInvitationCreateRequestSchema>;
export const AccessInvitationCreateResponseSchema = z.object({
  type: z.literal("access.invitation.create.response"),
  payload: z.object({
    requestId: z.string(),
    invitation: AccessInvitationSummarySchema,
    token: z.string(),
  }),
});
export const AccessInvitationListRequestSchema = z.object({
  type: z.literal("access.invitation.list.request"),
  requestId: z.string(),
});
export const AccessInvitationListResponseSchema = z.object({
  type: z.literal("access.invitation.list.response"),
  payload: z.object({
    requestId: z.string(),
    invitations: z.array(AccessInvitationSummarySchema),
  }),
});
export const AccessInvitationRevokeRequestSchema = z.object({
  type: z.literal("access.invitation.revoke.request"),
  requestId: z.string(),
  invitationId: z.string().min(1),
});
export const AccessInvitationRevokeResponseSchema = z.object({
  type: z.literal("access.invitation.revoke.response"),
  payload: z.object({
    requestId: z.string(),
    invitationId: z.string(),
    revoked: z.boolean(),
  }),
});

export const HostMetadataSchema = z.record(z.string().max(256), z.string().max(4096));
export const HostAddSchema = z.object({
  connection: z.string().min(1).max(16384),
  label: z.string().max(256).optional(),
  metadata: HostMetadataSchema.optional(),
  sourceKey: z.string().min(1).max(256).optional(),
});
export const HostUpdateSchema = z.object({
  label: z.string().max(256).nullable().optional(),
  metadata: HostMetadataSchema.optional(),
  enabled: z.boolean().optional(),
  connection: z.string().min(1).max(16384).optional(),
  replaceIdentity: z.boolean().optional(),
});
export const HostSummarySchema = z.object({
  registrationId: z.string(),
  serverId: z.string().nullable(),
  label: z.string().nullable(),
  source: z.object({ id: z.string(), key: z.string() }),
  metadata: HostMetadataSchema,
  enabled: z.boolean(),
  status: z.enum(["connecting", "online", "offline", "error", "disabled"]),
  targetDescription: z.string(),
  lastOnlineAt: z.string().nullable(),
  nextRetryAt: z.string().nullable(),
  error: z.object({ code: z.string(), message: z.string() }).nullable(),
  version: z.string().nullable().optional(),
  permissions: z.array(DaemonPermissionSchema).optional(),
  connectedAt: z.string().nullable().optional(),
});
export const HostDirectorySchema = z.object({
  self: z.object({ serverId: z.string(), label: z.string() }),
  hosts: z.array(HostSummarySchema),
});
export type HostAdd = z.infer<typeof HostAddSchema>;
export type HostUpdate = z.infer<typeof HostUpdateSchema>;
export type HostSummary = z.infer<typeof HostSummarySchema>;
export type HostDirectory = z.infer<typeof HostDirectorySchema>;

export const HostsListRequestSchema = z.object({
  type: z.literal("hosts.list.request"),
  requestId: z.string(),
  observe: z.boolean().optional(),
});
export const HostsAddRequestSchema = z.object({
  type: z.literal("hosts.add.request"),
  requestId: z.string(),
  input: HostAddSchema,
});
export const HostsUpdateRequestSchema = z.object({
  type: z.literal("hosts.update.request"),
  requestId: z.string(),
  registrationId: z.string(),
  patch: HostUpdateSchema,
});
export const HostsRemoveRequestSchema = z.object({
  type: z.literal("hosts.remove.request"),
  requestId: z.string(),
  registrationId: z.string(),
});
export const HostsRouteOpenRequestSchema = z.object({
  type: z.literal("hosts.route.open.request"),
  requestId: z.string(),
  serverId: z.string(),
  scopeId: z.string().min(1).max(256),
});
export const HostsRouteFrameRequestSchema = z.object({
  type: z.literal("hosts.route.frame.request"),
  routeId: z.string(),
  data: z.string().max(100 * 1024 * 1024),
  binary: z.literal(false),
});
export const HostsRouteCloseRequestSchema = z.object({
  type: z.literal("hosts.route.close.request"),
  routeId: z.string().optional(),
  scopeId: z.string().optional(),
});
export const HostsListResponseSchema = z.object({
  type: z.literal("hosts.list.response"),
  payload: z.object({
    requestId: z.string(),
    directory: HostDirectorySchema,
    subscriptionId: z.string().optional(),
  }),
});
export const HostsChangedSchema = z.object({
  type: z.literal("hosts.changed"),
  payload: z.object({ subscriptionId: z.string(), directory: HostDirectorySchema }),
});
export const HostsAddResponseSchema = z.object({
  type: z.literal("hosts.add.response"),
  payload: z.object({ requestId: z.string(), host: HostSummarySchema }),
});
export const HostsUpdateResponseSchema = z.object({
  type: z.literal("hosts.update.response"),
  payload: z.object({ requestId: z.string(), host: HostSummarySchema }),
});
export const HostsRemoveResponseSchema = z.object({
  type: z.literal("hosts.remove.response"),
  payload: z.object({ requestId: z.string() }),
});
export const HostsRouteOpenResponseSchema = z.object({
  type: z.literal("hosts.route.open.response"),
  payload: z.object({ requestId: z.string(), routeId: z.string() }),
});
export const HostsRouteFrameSchema = z.object({
  type: z.literal("hosts.route.frame"),
  payload: z.object({ subscriptionId: z.string(), data: z.string(), binary: z.literal(false) }),
});
export const HostsRouteClosedSchema = z.object({
  type: z.literal("hosts.route.closed"),
  payload: z.object({ subscriptionId: z.string(), code: z.string(), message: z.string() }),
});
export const HostsLinkOpenRequestSchema = z.object({
  type: z.literal("hosts.link.open.request"),
  requestId: z.string(),
  channelId: z.string().min(1).max(256),
  flowControl: z.boolean().optional(),
});
export const HostsLinkOpenResponseSchema = z.object({
  type: z.literal("hosts.link.open.response"),
  payload: z.object({
    requestId: z.string(),
    routeId: z.string(),
    flowControl: z.boolean().optional(),
  }),
});
export const HostsLinkAckSchema = z.object({
  type: z.literal("hosts.link.ack.request"),
  routeId: z.string(),
  sequence: z.number().int().positive(),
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

export const AgentSkillOperationSchema = z.discriminatedUnion("kind", [
  z.object({ kind: z.literal("add"), name: z.string() }).strict(),
  z.object({ kind: z.literal("update"), name: z.string() }).strict(),
  z.object({ kind: z.literal("delete"), name: z.string() }).strict(),
]);
export type AgentSkillOperation = z.infer<typeof AgentSkillOperationSchema>;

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
export type AgentSkillsConfirmation = z.infer<typeof AgentSkillsConfirmationSchema>;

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
export const GetDaemonConfigRequestMessageSchema = z.object({
  type: z.literal("get_daemon_config_request"),
  requestId: z.string(),
});

export const SetDaemonConfigRequestMessageSchema = z.object({
  type: z.literal("set_daemon_config_request"),
  requestId: z.string(),
  config: MutableDaemonConfigPatchSchema,
});

export const ReadProjectConfigRequestMessageSchema = z.object({
  type: z.literal("read_project_config_request"),
  requestId: z.string(),
  repoRoot: z.string(),
});

export const WriteProjectConfigRequestMessageSchema = z.object({
  type: z.literal("write_project_config_request"),
  requestId: z.string(),
  repoRoot: z.string(),
  config: BySpaceConfigRawSchema,
  expectedRevision: BySpaceConfigRevisionSchema.nullable(),
});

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

export type CreateAgentWorktreeTarget = z.infer<typeof CreateAgentWorktreeTargetSchema>;

export const CreateAgentRequestMessageSchema = z.object({
  type: z.literal("create_agent_request"),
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
  attachments: AgentAttachmentsSchema,
  worktree: CreateAgentWorktreeTargetSchema.optional(),
  autoArchive: z.boolean().optional(),
  labels: z.record(z.string(), z.string()).default({}),
  requestId: z.string(),
});

export const ListProviderModelsRequestMessageSchema = z.object({
  type: z.literal("list_provider_models_request"),
  provider: AgentProviderSchema,
  cwd: z.string().optional(),
  requestId: z.string(),
});

export const ListProviderModesRequestMessageSchema = z.object({
  type: z.literal("list_provider_modes_request"),
  provider: AgentProviderSchema,
  cwd: z.string().optional(),
  requestId: z.string(),
});

export const ListAvailableProvidersRequestMessageSchema = z.object({
  type: z.literal("list_available_providers_request"),
  requestId: z.string(),
});

export const GetProvidersSnapshotRequestMessageSchema = z.object({
  type: z.literal("get_providers_snapshot_request"),
  cwd: z.string().optional(),
  // Snapshot ETag; a matching daemon replies 304-style instead of a full snapshot.
  ifNoneMatch: z.string().optional(),
  requestId: z.string(),
});

export const RefreshProvidersSnapshotRequestMessageSchema = z.object({
  type: z.literal("refresh_providers_snapshot_request"),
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
  type: z.literal("provider_diagnostic_request"),
  provider: AgentProviderSchema,
  requestId: z.string(),
});

export const ResumeAgentRequestMessageSchema = z.object({
  type: z.literal("resume_agent_request"),
  handle: AgentPersistenceHandleSchema,
  overrides: AgentSessionConfigSchema.partial().optional(),
  requestId: z.string(),
});

export const ImportAgentRequestMessageSchema = z.object({
  type: z.literal("import_agent_request"),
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
  type: z.literal("refresh_agent_request"),
  agentId: z.string(),
  requestId: z.string(),
});

export const CancelAgentRequestMessageSchema = z.object({
  type: z.literal("cancel_agent_request"),
  agentId: z.string(),
  requestId: z.string().optional(),
});

export const RestartServerRequestMessageSchema = z.object({
  type: z.literal("restart_server_request"),
  reason: z.string().optional(),
  requestId: z.string(),
});

export const ShutdownServerRequestMessageSchema = z.object({
  type: z.literal("shutdown_server_request"),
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
  type: z.literal("fetch_agent_timeline_request"),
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
  type: z.literal("set_agent_mode_request"),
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
  type: z.literal("set_agent_mode_response"),
  payload: AgentActionResponsePayloadSchema,
});

export const SetAgentModelRequestMessageSchema = z.object({
  type: z.literal("set_agent_model_request"),
  expectedProvider: z.string().optional(),
  agentId: z.string(),
  modelId: z.string().nullable(),
  requestId: z.string(),
});

export const SetAgentModelResponseMessageSchema = z.object({
  type: z.literal("set_agent_model_response"),
  payload: AgentActionResponsePayloadSchema,
});

export const SetAgentThinkingRequestMessageSchema = z.object({
  type: z.literal("set_agent_thinking_request"),
  expectedProvider: z.string().optional(),
  agentId: z.string(),
  thinkingOptionId: z.string().nullable(),
  requestId: z.string(),
});

export const SetAgentThinkingResponseMessageSchema = z.object({
  type: z.literal("set_agent_thinking_response"),
  payload: AgentActionResponsePayloadSchema,
});

export const SetAgentFeatureRequestMessageSchema = z.object({
  type: z.literal("set_agent_feature_request"),
  expectedProvider: z.string().optional(),
  agentId: z.string(),
  featureId: z.string(),
  value: z.unknown(),
  requestId: z.string(),
});

export const SetAgentFeatureResponseMessageSchema = z.object({
  type: z.literal("set_agent_feature_response"),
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

export type AgentConfigApply = z.infer<typeof AgentConfigApplySchema>;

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
    requestId: z.string(),
    agentId: z.string(),
    ok: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const UpdateAgentResponseMessageSchema = z.object({
  type: z.literal("update_agent_response"),
  payload: AgentActionResponsePayloadSchema,
});

export const ProjectRenameResponsePayloadSchema = z.object({
  requestId: z.string(),
  projectId: z.string(),
  accepted: z.boolean(),
  customName: z.string().nullable(),
  error: z.string().nullable(),
});

export const ProjectRenameResponseSchema = z.object({
  type: z.literal("project.rename.response"),
  payload: ProjectRenameResponsePayloadSchema,
});

export const ProjectIconSetResponseSchema = z.object({
  type: z.literal("project.icon.set.response"),
  payload: z.object({
    requestId: z.string(),
    projectId: z.string(),
    accepted: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const ProjectRemoveResponsePayloadSchema = z.object({
  requestId: z.string(),
  projectId: z.string(),
  accepted: z.boolean(),
  removedWorkspaceIds: z.array(z.string()).default([]),
  error: z.string().nullable(),
});

export const ProjectRemoveResponseSchema = z.object({
  type: z.literal("project.remove.response"),
  payload: ProjectRemoveResponsePayloadSchema,
});

export const WorkspacePinSetResponsePayloadSchema = z.object({
  requestId: z.string(),
  workspaceId: z.string(),
  accepted: z.boolean(),
  pinnedAt: z.string().nullable(),
  error: z.string().nullable(),
});

export const WorkspacePinSetResponseSchema = z.object({
  type: z.literal("workspace.pin.set.response"),
  payload: WorkspacePinSetResponsePayloadSchema,
});

export const WorkspaceRecoveryStateSchema = z.discriminatedUnion("kind", [
  z.object({
    kind: z.literal("recoverable"),
    workspaceId: z.string(),
    workspaceName: z.string(),
    action: z.string(),
    branch: z.string().nullable(),
  }),
  z.object({
    kind: z.literal("unavailable"),
    workspaceId: z.string(),
    reason: z.string(),
    message: z.string(),
    conflictingWorkspaceId: z.string().optional(),
  }),
]);

export const WorkspaceRecoveryInspectResponseSchema = z.object({
  type: z.literal("workspace.recovery.inspect.response"),
  payload: z.object({
    requestId: z.string(),
    state: WorkspaceRecoveryStateSchema,
  }),
});

export const WorkspaceRecoveryRestoreResponseSchema = z.object({
  type: z.literal("workspace.recovery.restore.response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.string(),
    accepted: z.boolean(),
    error: z.string().nullable(),
    conflictingWorkspaceId: z.string().optional(),
  }),
});

export const AgentPermissionResponseMessageSchema = z.object({
  type: z.literal("agent.permission.respond.request"),
  agentId: z.string(),
  requestId: z.string(),
  response: AgentPermissionResponseSchema,
});

const CheckoutErrorCodeSchema = z.enum([
  "NOT_GIT_REPO",
  "NOT_ALLOWED",
  "MERGE_CONFLICT",
  "UNKNOWN",
]);

const CheckoutErrorSchema = z.object({
  code: CheckoutErrorCodeSchema,
  message: z.string(),
});

const CheckoutDiffCompareSchema = z.object({
  mode: z.enum(["uncommitted", "base"]),
  baseRef: z.string().optional(),
  ignoreWhitespace: z.boolean().optional(),
});

export const CheckoutStatusRequestSchema = z.object({
  type: z.literal("checkout_status_request"),
  cwd: z.string(),
  requestId: z.string(),
});

export const SubscribeCheckoutDiffRequestSchema = z.object({
  type: z.literal("subscribe_checkout_diff_request"),
  subscriptionId: z.string(),
  cwd: z.string(),
  compare: CheckoutDiffCompareSchema,
  requestId: z.string(),
});

export const UnsubscribeCheckoutDiffRequestSchema = z.object({
  type: z.literal("unsubscribe_checkout_diff_request"),
  subscriptionId: z.string(),
});

export const CheckoutCommitRequestSchema = z.object({
  type: z.literal("checkout_commit_request"),
  cwd: z.string(),
  message: z.string().optional(),
  addAll: z.boolean().optional(),
  requestId: z.string(),
});

export const CheckoutMergeRequestSchema = z.object({
  type: z.literal("checkout_merge_request"),
  cwd: z.string(),
  baseRef: z.string().optional(),
  strategy: z.enum(["merge", "squash"]).optional(),
  requireCleanTarget: z.boolean().optional(),
  requestId: z.string(),
});

export const CheckoutMergeFromBaseRequestSchema = z.object({
  type: z.literal("checkout_merge_from_base_request"),
  cwd: z.string(),
  baseRef: z.string().optional(),
  requireCleanTarget: z.boolean().optional(),
  requestId: z.string(),
});

export const CheckoutPullRequestSchema = z.object({
  type: z.literal("checkout_pull_request"),
  cwd: z.string(),
  requestId: z.string(),
});

export const CheckoutPushRequestSchema = z.object({
  type: z.literal("checkout_push_request"),
  cwd: z.string(),
  requestId: z.string(),
});

export const CheckoutRefreshRequestSchema = z.object({
  type: z.literal("checkout.refresh.request"),
  cwd: z.string(),
  requestId: z.string(),
});

export const CheckoutDiscardChangesRequestSchema = z.object({
  type: z.literal("checkout.discard_changes.request"),
  cwd: z.string(),
  paths: z.array(z.string()).min(1),
  requestId: z.string(),
});

export const CheckoutPrCreateRequestSchema = z.object({
  type: z.literal("checkout_pr_create_request"),
  cwd: z.string(),
  title: z.string().optional(),
  body: z.string().optional(),
  baseRef: z.string().optional(),
  requestId: z.string(),
});

export const CheckoutPrMergeRequestSchema = z.object({
  type: z.literal("checkout_pr_merge_request"),
  cwd: z.string(),
  mergeMethod: z.enum(["merge", "squash", "rebase"]),
  requestId: z.string(),
});

export const CheckoutForgeSetAutoMergeRequestSchema = z.object({
  type: z.literal("checkout.forge.set_auto_merge.request"),
  cwd: z.string(),
  enabled: z.boolean(),
  mergeMethod: z.enum(["merge", "squash", "rebase"]).optional(),
  requestId: z.string(),
});

const CheckoutCommitFileSchema = z.object({
  path: z.string(),
  additions: z.number(),
  deletions: z.number(),
  status: z.enum(["added", "modified", "deleted", "renamed"]).optional(),
});

const CheckoutCommitSchema = z.object({
  sha: z.string(),
  shortSha: z.string(),
  subject: z.string(),
  authorName: z.string(),
  authorDate: z.string(), // ISO 8601
  isOnRemote: z.boolean(), // false = local-only (unpushed)
  // Whether the commit is reachable from the base ref; absent means not classified.
  isOnBase: z.boolean().optional(),
  files: z.array(CheckoutCommitFileSchema),
});

export const CheckoutCommitsListRequestSchema = z.object({
  type: z.literal("checkout.commits.list.request"),
  cwd: z.string(),
  requestId: z.string(),
});

export const CheckoutWorktreesListRequestSchema = z.object({
  type: z.literal("checkout.worktrees.list.request"),
  cwd: z.string(),
  requestId: z.string(),
});

export const CheckoutCommitFileDiffRequestSchema = z.object({
  type: z.literal("checkout.commits.file_diff.request"),
  cwd: z.string(),
  sha: z.string(),
  path: z.string(),
  requestId: z.string(),
});

const GitHubRepoSegmentSchema = z.string().regex(/^[A-Za-z0-9._-]+$/);

const CheckoutCheckDetailsRequestPayloadSchema = z.object({
  cwd: z.string(),
  // GitHub addresses check runs by owner/name. GitLab resolves the project from
  // cwd and omits these GitHub-only single-segment fields.
  repoOwner: GitHubRepoSegmentSchema.optional(),
  repoName: GitHubRepoSegmentSchema.optional(),
  // Permanently optional: a check addressed only by workflowRunId (Gitea
  // Actions runs carry no check-run id) is fetchable. Callers send at least one
  // of checkRunId/workflowRunId; the gated forge RPC only reaches daemons that
  // understand this.
  checkRunId: z.number().int().positive().optional(),
  workflowRunId: z.number().int().positive().optional(),
  // Permanent forge-routing field, optional because only some forges need it:
  // GitLab routes check details to the MR's head pipeline; Gitea-family adapters
  // resolve the PR head SHA by number, including after merge/close. GitHub
  // ignores it.
  changeRequestNumber: z.number().int().positive().optional(),
  requestId: z.string(),
});

export const CheckoutForgeGetCheckDetailsRequestSchema =
  CheckoutCheckDetailsRequestPayloadSchema.extend({
    type: z.literal("checkout.forge.get_check_details.request"),
  });

export const CheckoutPrStatusRequestSchema = z.object({
  type: z.literal("checkout_pr_status_request"),
  cwd: z.string(),
  requestId: z.string(),
});

export const PullRequestTimelineRequestSchema = z.object({
  type: z.literal("pull_request_timeline_request"),
  cwd: z.string(),
  prNumber: z.number(),
  repoOwner: z.string(),
  repoName: z.string(),
  requestId: z.string(),
});

export const ValidateBranchRequestSchema = z.object({
  type: z.literal("validate_branch_request"),
  cwd: z.string(),
  branchName: z.string(),
  requestId: z.string(),
});

export const CheckoutSwitchBranchRequestSchema = z.object({
  type: z.literal("checkout_switch_branch_request"),
  cwd: z.string(),
  branch: z.string(),
  requestId: z.string(),
});

export const CheckoutRenameBranchRequestSchema = z.object({
  type: z.literal("checkout.rename_branch.request"),
  cwd: z.string(),
  branch: z.string(),
  requestId: z.string(),
});

export const StashSaveRequestSchema = z.object({
  type: z.literal("stash_save_request"),
  cwd: z.string(),
  /** Branch name to tag the stash with for later identification. */
  branch: z.string().optional(),
  requestId: z.string(),
});

export const StashPopRequestSchema = z.object({
  type: z.literal("stash_pop_request"),
  cwd: z.string(),
  /** Zero-based index from stash_list_response. */
  stashIndex: z.number().int().min(0),
  requestId: z.string(),
});

export const StashListRequestSchema = z.object({
  type: z.literal("stash_list_request"),
  cwd: z.string(),
  /** If true, only return byspace-created stashes. Default true. */
  byspaceOnly: z.boolean().optional(),
  requestId: z.string(),
});

export const BranchSuggestionsRequestSchema = z.object({
  type: z.literal("branch_suggestions_request"),
  cwd: z.string(),
  query: z.string().optional(),
  limit: z.number().int().min(1).max(200).optional(),
  requestId: z.string(),
});

export const ForgeSearchItemSchema = z.object({
  kind: z.enum(["issue", "change_request"]),
  forge: z.string().optional(),
  number: z.number(),
  title: z.string(),
  url: z.string(),
  state: z.string(),
  body: z.string().nullable(),
  labels: z.array(z.string()),
  projectPath: z.string().optional(),
  baseRefName: z.string().nullable().optional(),
  headRefName: z.string().nullable().optional(),
  updatedAt: z.string().optional(),
});

export const ForgeSearchKindSchema = z.enum(["issue", "change_request"]);

export const ForgeSearchRequestSchema = z.object({
  type: z.literal("forge.search.request"),
  cwd: z.string(),
  query: z.string(),
  limit: z.number().int().min(1).max(50).optional(),
  kinds: z.array(ForgeSearchKindSchema).optional(),
  requestId: z.string(),
});

export const DirectorySuggestionsRequestSchema = z.object({
  type: z.literal("directory_suggestions_request"),
  query: z.string(),
  cwd: z.string().optional(),
  includeFiles: z.boolean().optional(),
  includeDirectories: z.boolean().optional(),
  matchMode: z.enum(["fuzzy", "suffix"]).optional(),
  limit: z.number().int().min(1).max(100).optional(),
  requestId: z.string(),
});

export const BySpaceWorktreeListRequestSchema = z.object({
  type: z.literal("byspace_worktree_list_request"),
  cwd: z.string().optional(),
  repoRoot: z.string().optional(),
  requestId: z.string(),
});

export const BySpaceWorktreeArchiveRequestSchema = z.object({
  type: z.literal("byspace_worktree_archive_request"),
  force: z.boolean().optional(),
  worktreePath: z.string().optional(),
  repoRoot: z.string().optional(),
  branchName: z.string().optional(),
  // Explicit workspace record to archive. A directory can back multiple workspaces
  // (Model B), so resolving the target by cwd alone picks the wrong record. When
  // present the daemon archives this exact workspace; when absent it falls back to
  // resolving by worktreePath, preferring the worktree-kind record on a cwd tie.
  workspaceId: z.string().optional(),
  // Scope of the archive operation. "workspace" archives a single workspace record.
  // "worktree" archives every active workspace whose cwd resolves to the target
  // directory, then removes the directory if it is BySpace-owned. Defaults to "workspace".
  scope: z.enum(["workspace", "worktree"]).optional().default("workspace"),
  requestId: z.string(),
});

export const FirstAgentContextSchema = z.object({
  prompt: z.string().optional(),
  attachments: AgentAttachmentsSchema,
});

export const CreateBySpaceWorktreeRequestSchema = z.object({
  type: z.literal("create_byspace_worktree_request"),
  cwd: z.string(),
  projectId: z.string().optional(),
  worktreeSlug: z.string().optional(),
  nameContext: z.string().optional(),
  attachments: AgentAttachmentsSchema.optional(),
  firstAgentContext: FirstAgentContextSchema.optional(),
  refName: z.string().min(1).optional(),
  action: z.enum(["branch-off", "checkout"]).optional(),
  checkoutSource: ChangeRequestCheckoutSourceSchema.optional(),
  requestId: z.string(),
});

export const WorkspaceSetupStatusRequestSchema = z.object({
  type: z.literal("workspace_setup_status_request"),
  workspaceId: z.string(),
  requestId: z.string(),
});

export const WorkspaceSetupRunRequestSchema = z.object({
  type: z.literal("workspace.setup.run.request"),
  workspaceId: z.string(),
  requestId: z.string(),
});

export const OpenProjectRequestSchema = z.object({
  type: z.literal("open_project_request"),
  // Path used only for workspace lookup/creation. Use the returned workspace.id for all subsequent references.
  cwd: z.string(),
  requestId: z.string(),
});

// Smallest shorthand repo path is "a/b": owner, slash, repository.
const MIN_REPOSITORY_PATH_LENGTH = 3;

export const ProjectDirectoryListRequestSchema = z.object({
  type: z.literal("project.directory.list.request"),
  path: z.string().min(1),
  requestId: z.string(),
});

export const ProjectAddRequestSchema = z.object({
  type: z.literal("project.add.request"),
  cwd: z.string(),
  requestId: z.string(),
});

export const ProjectCreateDirectoryRequestSchema = z.object({
  type: z.literal("project.create_directory.request"),
  parentPath: z.string(),
  name: z.string(),
  requestId: z.string(),
});

export const GithubRepositorySchema = z.object({
  id: z.string().min(1),
  name: z.string().min(1),
  nameWithOwner: z.string().min(MIN_REPOSITORY_PATH_LENGTH),
  description: z.string().nullable(),
  visibility: z.enum(["public", "private", "internal"]),
  updatedAt: z.string(),
  cloneUrl: z.string().min(MIN_REPOSITORY_PATH_LENGTH),
});

export const WorkspaceGithubSearchRepositoriesRequestSchema = z.object({
  type: z.literal("workspace.github.search_repositories.request"),
  query: z.string(),
  limit: z.number().int().min(1).max(50).optional(),
  requestId: z.string(),
});

export const ProjectGithubCloneProtocolSchema = z.enum(["https", "ssh"]);

export const ProjectGithubCloneRequestSchema = z.object({
  type: z.literal("project.github.clone.request"),
  repo: z.string().trim().min(MIN_REPOSITORY_PATH_LENGTH),
  cloneProtocol: ProjectGithubCloneProtocolSchema.optional(),
  targetDirectory: z.string().trim().min(1),
  requestId: z.string(),
});

export const WorkspaceArchiveUndoRequestSchema = z.object({
  type: z.literal("workspace.archive.undo.request"),
  archiveRequestId: z.string().min(1),
  workspaceId: z.string(),
  requestId: z.string(),
});

export const ArchiveWorkspaceRequestSchema = z.object({
  type: z.literal("archive_workspace_request"),
  force: z.boolean().optional(),
  workspaceId: z.string(),
  requestId: z.string(),
});

// Create a new workspace record (enforcing one active workspace per branch/directory
// per host). The source discriminates between an existing local directory and a newly
// created BySpace worktree.
export const WorkspaceCreateRequestSchema = z.object({
  type: z.literal("workspace.create.request"),
  requestId: z.string(),
  // Optional structured workspace fields persisted with the new record.
  title: z.string().min(1).optional(),
  metadata: z.record(z.string(), z.unknown()).optional(),
  background: z.boolean().optional(),
  // Optional prompt context for workspace-level branch/tab naming.
  firstAgentContext: FirstAgentContextSchema.optional(),
  source: z.discriminatedUnion("kind", [
    z.object({
      kind: z.literal("directory"),
      // Path of the existing checkout/directory to back the workspace.
      path: z.string(),
      projectId: z.string().optional(),
    }),
    z.object({
      kind: z.literal("worktree"),
      // The project whose repo the worktree is cut from.
      cwd: z.string().optional(),
      projectId: z.string().optional(),
      action: z.enum(["branch-off", "checkout"]).optional(),
      // Target branch for checkout, or base ref for branch-off.
      refName: z.string().min(1).optional(),
      baseBranch: z.string().optional(),
      // New branch name for branch-off. The worktree path may use a different slug.
      branchName: z.string().min(1).optional(),
      checkoutSource: ChangeRequestCheckoutSourceSchema.optional(),
      worktreeSlug: z.string().optional(),
    }),
  ]),
});

export const WorkspaceClearAttentionRequestSchema = z.object({
  type: z.literal("workspace.clear_attention.request"),
  workspaceId: z.union([z.string(), z.array(z.string())]),
  requestId: z.string(),
});

export const WorkspaceMarkUnreadRequestSchema = z.object({
  type: z.literal("workspace.mark_unread.request"),
  workspaceId: z.string(),
  requestId: z.string(),
});

// Highlighted diff token schema
// Note: style can be a compound class name (e.g., "heading meta") from the syntax highlighter
const HighlightTokenSchema = z.object({
  text: z.string(),
  style: z.string().nullable(),
});

const DiffLineSchema = z.object({
  type: z.enum(["add", "remove", "context", "header"]),
  content: z.string(),
  tokens: z.array(HighlightTokenSchema).optional(),
});

const DiffHunkSchema = z.object({
  oldStart: z.number(),
  oldCount: z.number(),
  newStart: z.number(),
  newCount: z.number(),
  lines: z.array(DiffLineSchema),
});

const ParsedDiffFileSchema = z.object({
  path: z.string(),
  // Rename source path; absent when the entry was not renamed.
  oldPath: z.string().optional(),
  isNew: z.boolean(),
  isDeleted: z.boolean(),
  additions: z.number(),
  deletions: z.number(),
  hunks: z.array(DiffHunkSchema),
  status: z.enum(["ok", "too_large", "binary"]).optional(),
});

const FileExplorerEntrySchema = z.object({
  name: z.string(),
  path: z.string(),
  kind: z.enum(["file", "directory"]),
  size: z.number(),
  modifiedAt: z.string(),
});

const FileExplorerFileSchema = z.object({
  path: z.string(),
  kind: z.enum(["text", "image", "binary"]),
  encoding: z.enum(["utf-8", "base64", "none"]),
  content: z.string().optional(),
  mimeType: z.string().optional(),
  size: z.number(),
  modifiedAt: z.string(),
  revision: z.string().optional(),
  imageDigest: z
    .string()
    .regex(/^[0-9a-f]{64}$/)
    .optional(),
});

const FileExplorerDirectorySchema = z.object({
  path: z.string(),
  entries: z.array(FileExplorerEntrySchema),
});

export const FileExplorerRequestSchema = z.object({
  type: z.literal("file_explorer_request"),
  cwd: z.string(),
  path: z.string().optional(),
  mode: z.enum(["list", "file"]),
  requestId: z.string(),
  acceptBinary: z.boolean().optional(),
  ifImageDigest: z
    .string()
    .regex(/^[0-9a-f]{64}$/)
    .optional(),
  maxBytes: z.number().int().positive().optional(),
});

export const FileVersionSchema = z.discriminatedUnion("status", [
  z.object({
    status: z.literal("ready"),
    cwd: z.string(),
    path: z.string(),
    size: z.number().int().nonnegative(),
    modifiedAt: z.string(),
    revision: z.string().optional(),
  }),
  z.object({
    status: z.literal("missing"),
    cwd: z.string(),
    path: z.string(),
  }),
  z.object({
    status: z.literal("error"),
    cwd: z.string(),
    path: z.string(),
    error: z.string(),
  }),
]);

export const FileSubscribeRequestSchema = z.object({
  type: z.literal("fs.file.subscribe.request"),
  cwd: z.string(),
  path: z.string(),
  subscriptionId: z.string(),
  requestId: z.string(),
});

export const FileUnsubscribeRequestSchema = z.object({
  type: z.literal("fs.file.unsubscribe.request"),
  subscriptionId: z.string(),
  requestId: z.string(),
});

export const FileWriteRequestSchema = z.object({
  type: z.literal("fs.file.write.request"),
  cwd: z.string(),
  path: z.string(),
  content: z.string(),
  expectedModifiedAt: z.string(),
  expectedRevision: z.string().optional(),
  requestId: z.string(),
});

export const FileEntryCreateRequestSchema = z.object({
  type: z.literal("fs.entry.create.request"),
  cwd: z.string(),
  parentPath: z.string(),
  name: z.string(),
  kind: z.enum(["file", "directory"]),
  requestId: z.string(),
});

export const FileEntryRenameRequestSchema = z.object({
  type: z.literal("fs.entry.rename.request"),
  cwd: z.string(),
  path: z.string(),
  name: z.string(),
  requestId: z.string(),
});

export const FileEntryDuplicateRequestSchema = z.object({
  type: z.literal("fs.entry.duplicate.request"),
  cwd: z.string(),
  path: z.string(),
  requestId: z.string(),
});

export const FileEntryDeleteRequestSchema = z.object({
  type: z.literal("fs.entry.delete.request"),
  cwd: z.string(),
  path: z.string(),
  requestId: z.string(),
});

export const ProjectIconGetRequestSchema = z.object({
  type: z.literal("project.icon.get.request"),
  projectId: z.string(),
  requestId: z.string(),
});

export const FileDownloadTokenRequestSchema = z.object({
  type: z.literal("file_download_token_request"),
  cwd: z.string(),
  path: z.string(),
  requestId: z.string(),
});

export const FileUploadRequestSchema = z.object({
  type: z.literal("file.upload.request"),
  fileName: z.string().min(1),
  mimeType: z.string().min(1),
  size: z.number().int().nonnegative(),
  modifiedAt: z.string(),
  requestId: z.string(),
});

export const ClearAgentAttentionMessageSchema = z.object({
  type: z.literal("clear_agent_attention"),
  agentId: z.union([z.string(), z.array(z.string())]),
  requestId: z.string().optional(),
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

const ListCommandsDraftConfigSchema = z.object({
  provider: AgentProviderSchema,
  cwd: z.string(),
  modeId: z.string().optional(),
  model: z.string().optional(),
  thinkingOptionId: z.string().optional(),
  featureValues: z.record(z.string(), z.unknown()).optional(),
});

export const ListProviderFeaturesRequestMessageSchema = z.object({
  type: z.literal("list_provider_features_request"),
  draftConfig: ListCommandsDraftConfigSchema,
  requestId: z.string(),
});

export const ListCommandsRequestSchema = z.object({
  type: z.literal("list_commands_request"),
  agentId: z.string(),
  draftConfig: ListCommandsDraftConfigSchema.optional(),
  requestId: z.string(),
});

export const RegisterPushTokenMessageSchema = z.object({
  type: z.literal("register_push_token"),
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
// Terminal Messages
// ============================================================================

export const ListTerminalsRequestSchema = z.object({
  type: z.literal("list_terminals_request"),
  cwd: z.string().optional(),
  workspaceId: z.string().optional(),
  requestId: z.string(),
});

export const SubscribeTerminalsRequestSchema = z.object({
  type: z.literal("subscribe_terminals_request"),
  cwd: z.string(),
  workspaceId: z.string().optional(),
});

export const UnsubscribeTerminalsRequestSchema = z.object({
  type: z.literal("unsubscribe_terminals_request"),
  cwd: z.string(),
  workspaceId: z.string().optional(),
});

export const CreateTerminalRequestSchema = z.object({
  type: z.literal("create_terminal_request"),
  cwd: z.string(),
  workspaceId: z.string().optional(),
  name: z.string().optional(),
  agentId: z.string().optional(),
  command: z.string().optional(),
  args: z.array(z.string()).optional(),
  // Optional initial PTY size for programmatic callers. The app uses the pane-focus resize claim
  // instead; without an initial size the daemon starts at 80x24.
  size: z
    .object({
      rows: z.number().int().positive(),
      cols: z.number().int().positive(),
    })
    .optional(),
  requestId: z.string(),
});

export const RenameTerminalRequestSchema = z.object({
  type: z.literal("terminal.rename.request"),
  terminalId: z.string(),
  title: z.string(),
  requestId: z.string(),
});

export const TerminalShellDetectRequestSchema = z.object({
  type: z.literal("terminal.shell.detect.request"),
  requestId: z.string(),
});

/** A shell executable the daemon found installed on the host machine. */
export const DetectedShellSchema = z.object({
  path: z.string(),
  name: z.string(),
});

export type DetectedShell = z.infer<typeof DetectedShellSchema>;

export const TerminalShellDetectResponseSchema = z.object({
  type: z.literal("terminal.shell.detect.response"),
  payload: z.object({
    /** Installed shells on the host, deduped by path. */
    shells: z.array(DetectedShellSchema),
    /** What the daemon would use right now with no configured shell. */
    resolvedDefault: z.string(),
    /** The configured `daemon.terminalDefaultShell`, absent in auto mode. */
    configured: z.string().optional(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const StartWorkspaceScriptRequestSchema = z.object({
  type: z.literal("start_workspace_script_request"),
  workspaceId: z.string(),
  scriptName: z.string(),
  requestId: z.string(),
});

export const WorkspaceScriptListRequestSchema = z.object({
  type: z.literal("workspace.script.list.request"),
  workspaceId: z.string(),
  requestId: z.string(),
});

export const WorkspaceScriptStartRequestSchema = z.object({
  type: z.literal("workspace.script.start.request"),
  workspaceId: z.string(),
  scriptName: z.string(),
  requestId: z.string(),
});

export const WorkspaceScriptStopRequestSchema = z.object({
  type: z.literal("workspace.script.stop.request"),
  workspaceId: z.string(),
  scriptName: z.string(),
  requestId: z.string(),
});

export const WorkspaceScriptTunnelOpenRequestSchema = z.object({
  type: z.literal("workspace.script.tunnel.open.request"),
  workspaceId: z.string(),
  scriptName: z.string(),
  providerId: z.string().min(1).max(256),
  requestId: z.string(),
});

export const WorkspaceScriptTunnelCloseRequestSchema = z.object({
  type: z.literal("workspace.script.tunnel.close.request"),
  workspaceId: z.string(),
  scriptName: z.string(),
  requestId: z.string(),
});

export const SubscribeTerminalRequestSchema = z.object({
  type: z.literal("subscribe_terminal_request"),
  terminalId: z.string(),
  requestId: z.string(),
  restore: z
    .object({
      mode: z.enum(["live", "visible-snapshot", "full-snapshot"]),
      // Resume the PTY session rather than replaying a snapshot; absent means snapshot.
      resume: z.boolean().optional(),
      scrollbackLines: z.number().int().nonnegative().optional(),
      size: z
        .object({
          rows: z.number().int().positive(),
          cols: z.number().int().positive(),
        })
        .optional(),
    })
    .optional(),
});

export const UnsubscribeTerminalRequestSchema = z.object({
  type: z.literal("unsubscribe_terminal_request"),
  terminalId: z.string(),
});

const TerminalAppMessageSchema = z.discriminatedUnion("type", [
  z.object({ type: z.literal("input"), data: z.string() }),
  z.object({
    type: z.literal("resize"),
    rows: z.number(),
    cols: z.number(),
    intent: z.enum(["claim", "update"]),
  }),
  z.object({
    type: z.literal("mouse"),
    row: z.number(),
    col: z.number(),
    button: z.number(),
    action: z.enum(["down", "up", "move"]),
  }),
]);

export const TerminalInputSchema = z.object({
  type: z.literal("terminal_input"),
  terminalId: z.string(),
  message: TerminalAppMessageSchema,
});

export const KillTerminalRequestSchema = z.object({
  type: z.literal("kill_terminal_request"),
  terminalId: z.string(),
  requestId: z.string(),
});

export const CaptureTerminalRequestSchema = z.object({
  type: z.literal("capture_terminal_request"),
  terminalId: z.string(),
  start: z.number().int().optional(),
  end: z.number().int().optional(),
  stripAnsi: z.boolean().default(true),
  requestId: z.string(),
});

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
  force: z.boolean().optional(),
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

export const SessionInboundMessageSchema = z.discriminatedUnion("type", [
  FetchAgentsRequestMessageSchema,
  FetchAgentHistoryRequestMessageSchema,
  FetchRecentProviderSessionsRequestMessageSchema,
  FetchWorkspacesRequestMessageSchema,
  ProjectListRequestMessageSchema,
  FetchAgentRequestMessageSchema,
  DeleteAgentRequestMessageSchema,
  ArchiveAgentRequestMessageSchema,
  CloseItemsRequestMessageSchema,
  UpdateAgentRequestMessageSchema,
  ProjectRenameRequestSchema,
  ProjectIconSetRequestSchema,
  ProjectRemoveRequestSchema,
  WorkspacePinSetRequestSchema,
  WorkspaceLabelListRequestSchema,
  WorkspaceLabelAssignmentSetRequestSchema,
  WorkspaceLabelUpdateRequestSchema,
  WorkspaceLabelDeleteRequestSchema,
  WorkspaceLabelDeleteInspectRequestSchema,
  WorkspaceRecoveryInspectRequestSchema,
  WorkspaceRecoveryRestoreRequestSchema,
  GetMessageDeliveryRequestSchema,
  SendAgentMessageRequestSchema,
  WaitForFinishRequestSchema,
  DaemonGetStatusRequestSchema,
  DaemonGetPairingOfferRequestSchema,
  AccessStatusGetRequestSchema,
  AccessPolicySetRequestSchema,
  AccessAccountsListRequestSchema,
  AccessAccountUpdateRequestSchema,
  AccessAccountAvatarSetRequestSchema,
  AccessAccountAvatarGetRequestSchema,
  AccessAccountRevokeRequestSchema,
  AccessAccountUpsertExternalRequestSchema,
  AccessSessionEvictRequestSchema,
  AccessSessionSetScopeRequestSchema,
  AccessCredentialRevokeRequestSchema,
  AccessInvitationCreateRequestSchema,
  AccessInvitationListRequestSchema,
  AccessInvitationRevokeRequestSchema,
  HostsListRequestSchema,
  HostsAddRequestSchema,
  HostsUpdateRequestSchema,
  HostsRemoveRequestSchema,
  HostsRouteOpenRequestSchema,
  HostsRouteFrameRequestSchema,
  HostsRouteCloseRequestSchema,
  HostsLinkOpenRequestSchema,
  HostsLinkAckSchema,
  NetworkTunnelCreateTicketRequestSchema,
  TunnelProvidersListRequestSchema,
  TunnelExposuresListRequestSchema,
  TunnelExposureOpenRequestSchema,
  TunnelExposureCloseRequestSchema,
  McpServerGetStatusRequestSchema,
  McpServerConfigureRequestSchema,
  McpServerAccessListRequestSchema,
  McpServerTokensCreateRequestSchema,
  McpServerCredentialsRevokeRequestSchema,
  McpServerApprovalsDecideRequestSchema,
  McpServerApprovalCodesCreateRequestSchema,
  DaemonAuthPasswordSetRequestSchema,
  DaemonTailscaleSetRequestSchema,
  DaemonClientsListRequestSchema,
  DaemonConfigReloadRequestSchema,
  DiagnosticsRequestSchema,
  AgentSkillsGetStatusRequestSchema,
  AgentSkillsReconcileRequestSchema,
  AgentSkillsUninstallRequestSchema,
  AgentSkillsSaveSelectionRequestSchema,
  GetDaemonConfigRequestMessageSchema,
  SetDaemonConfigRequestMessageSchema,
  ReadProjectConfigRequestMessageSchema,
  WriteProjectConfigRequestMessageSchema,
  CreateAgentRequestMessageSchema,
  ListProviderModelsRequestMessageSchema,
  ListProviderModesRequestMessageSchema,
  ListProviderFeaturesRequestMessageSchema,
  ListAvailableProvidersRequestMessageSchema,
  GetProvidersSnapshotRequestMessageSchema,
  RefreshProvidersSnapshotRequestMessageSchema,
  ProviderDiagnosticRequestMessageSchema,
  ProviderUsageListRequestMessageSchema,
  ProviderInstallationInspectRequestSchema,
  ProviderInstallationCheckRequestSchema,
  ProviderInstallationUpdateRequestSchema,
  ProviderInstallationGetUpdateRequestSchema,
  ProviderInstallationCancelUpdateRequestSchema,
  ResumeAgentRequestMessageSchema,
  ImportAgentRequestMessageSchema,
  RefreshAgentRequestMessageSchema,
  CancelAgentRequestMessageSchema,
  ShutdownServerRequestMessageSchema,
  RestartServerRequestMessageSchema,
  DaemonUpdateGetStateRequestMessageSchema,
  DaemonUpdateCheckRequestMessageSchema,
  DaemonUpdateInstallRequestMessageSchema,
  DaemonUpdateCheckAndInstallRequestMessageSchema,
  FetchAgentTimelineRequestMessageSchema,
  AgentTimelineListPromptsRequestMessageSchema,
  AcpOnboardingPromptRequestMessageSchema,
  McpHubConfigGetRequestSchema,
  McpHubConfigSetRequestSchema,
  PiManageBackgroundTerminalRequestMessageSchema,
  ProviderSubagentListRequestMessageSchema,
  ProviderSubagentTimelineRequestMessageSchema,
  SetAgentTimelineSubscriptionRequestMessageSchema,
  AgentForkContextRequestMessageSchema,
  SetAgentModeRequestMessageSchema,
  SetAgentModelRequestMessageSchema,
  SetAgentThinkingRequestMessageSchema,
  SetAgentFeatureRequestMessageSchema,
  AgentProfileListRequestMessageSchema,
  AgentConfigApplyRequestMessageSchema,
  AgentHandoffResolveRequestMessageSchema,
  AgentDetachRequestMessageSchema,
  AgentRewindRequestMessageSchema,
  AgentPermissionResponseMessageSchema,
  CheckoutStatusRequestSchema,
  SubscribeCheckoutDiffRequestSchema,
  UnsubscribeCheckoutDiffRequestSchema,
  CheckoutCommitRequestSchema,
  CheckoutMergeRequestSchema,
  CheckoutMergeFromBaseRequestSchema,
  CheckoutPullRequestSchema,
  CheckoutPushRequestSchema,
  CheckoutRefreshRequestSchema,
  CheckoutDiscardChangesRequestSchema,
  CheckoutPrCreateRequestSchema,
  CheckoutPrMergeRequestSchema,
  CheckoutForgeSetAutoMergeRequestSchema,
  CheckoutCommitsListRequestSchema,
  CheckoutWorktreesListRequestSchema,
  CheckoutCommitFileDiffRequestSchema,
  CheckoutForgeGetCheckDetailsRequestSchema,
  CheckoutPrStatusRequestSchema,
  PullRequestTimelineRequestSchema,
  CheckoutSwitchBranchRequestSchema,
  CheckoutRenameBranchRequestSchema,
  StashSaveRequestSchema,
  StashPopRequestSchema,
  StashListRequestSchema,
  ValidateBranchRequestSchema,
  BranchSuggestionsRequestSchema,
  ForgeSearchRequestSchema,
  DirectorySuggestionsRequestSchema,
  BySpaceWorktreeListRequestSchema,
  BySpaceWorktreeArchiveRequestSchema,
  CreateBySpaceWorktreeRequestSchema,
  WorkspaceSetupStatusRequestSchema,
  WorkspaceSetupRunRequestSchema,
  OpenProjectRequestSchema,
  ProjectDirectoryListRequestSchema,
  ProjectAddRequestSchema,
  ProjectCreateDirectoryRequestSchema,
  WorkspaceGithubSearchRepositoriesRequestSchema,
  ProjectGithubCloneRequestSchema,
  ArchiveWorkspaceRequestSchema,
  WorkspaceArchiveUndoRequestSchema,
  WorkspaceCreateRequestSchema,
  WorkspaceClearAttentionRequestSchema,
  WorkspaceMarkUnreadRequestSchema,
  FileExplorerRequestSchema,
  FileSubscribeRequestSchema,
  FileUnsubscribeRequestSchema,
  FileWriteRequestSchema,
  FileEntryCreateRequestSchema,
  FileEntryRenameRequestSchema,
  FileEntryDuplicateRequestSchema,
  FileEntryDeleteRequestSchema,
  ProjectIconGetRequestSchema,
  FileDownloadTokenRequestSchema,
  FileUploadRequestSchema,
  ClearAgentAttentionMessageSchema,
  ConnectionHeartbeatMessageSchema,
  PingMessageSchema,
  ListCommandsRequestSchema,
  RegisterPushTokenMessageSchema,
  PushUnregisterRequestSchema,
  ListTerminalsRequestSchema,
  SubscribeTerminalsRequestSchema,
  UnsubscribeTerminalsRequestSchema,
  CreateTerminalRequestSchema,
  RenameTerminalRequestSchema,
  TerminalShellDetectRequestSchema,
  StartWorkspaceScriptRequestSchema,
  WorkspaceScriptListRequestSchema,
  WorkspaceScriptStartRequestSchema,
  WorkspaceScriptStopRequestSchema,
  WorkspaceScriptTunnelOpenRequestSchema,
  WorkspaceScriptTunnelCloseRequestSchema,
  SubscribeTerminalRequestSchema,
  UnsubscribeTerminalRequestSchema,
  TerminalInputSchema,
  KillTerminalRequestSchema,
  CaptureTerminalRequestSchema,
  ScheduleCreateRequestSchema,
  ScheduleListRequestSchema,
  ScheduleInspectRequestSchema,
  ScheduleLogsRequestSchema,
  SchedulePauseRequestSchema,
  ScheduleResumeRequestSchema,
  ScheduleDeleteRequestSchema,
  ScheduleRunOnceRequestSchema,
  ScheduleUpdateRequestSchema,
  ChiefGetStatusRequestSchema,
  ChiefTriggerRequestSchema,
  ChiefInventoryListRequestSchema,
  ChiefInboxAckRequestSchema,
  ChiefInboxListRequestSchema,
  ChiefSessionListRequestSchema,
  ChiefSessionManageRequestSchema,
]);

export type SessionInboundMessage = z.infer<typeof SessionInboundMessageSchema>;

// ============================================================================
// Session Outbound Messages (Session emits these)
// ============================================================================

const ServerInfoHostnameSchema = z.unknown().transform((value): string | null => {
  if (typeof value !== "string") {
    return null;
  }
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
});

const ServerInfoVersionSchema = z.unknown().transform((value): string | null => {
  if (typeof value !== "string") {
    return null;
  }
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
});

export const ServerInfoStatusPayloadSchema = z
  .object({
    status: z.literal("server_info"),
    serverId: z.string().trim().min(1),
    hostname: ServerInfoHostnameSchema.optional(),
    version: ServerInfoVersionSchema.optional(),
    // Best-effort machine kind detected by the daemon (e.g. "laptop", "mini", "cloud").
    // Loose string so unknown future kinds stay parseable across versions.
    machineKind: z.string().nullable().optional(),
    // VAPID application server public key (base64url, uncompressed P-256 point).
    // Only meaningful when features.webPush is true.
    webPushPublicKey: z.string().trim().min(1).optional(),
    protocolVersion: z.number().int().optional(),
    permissions: z.array(DaemonPermissionSchema).optional(),
    passwordConfigured: z.boolean().optional(),
    passwordManagedByEnv: z.boolean().optional(),
    localCredentialAuth: z.boolean().optional(),
    currentAccount: z
      .object({
        id: z.string(),
        label: z.string(),
        avatarRevision: z.string().nullable(),
      })
      .optional(),
    // Runtime-state gates only — not version gates. App and daemon
    // ship together, so every always-on capability is unconditional.
    features: z
      .object({
        // Gates browser push: clients only subscribe when this is true and
        // webPushPublicKey is present. False when the daemon has no VAPID keys.
        webPush: z.boolean().optional(),
        connectedClients: z.boolean().optional(),
        daemonPasswordManagement: z.boolean().optional(),
        daemonAccounts: z.boolean().optional(),
        connectedHosts: z.boolean().optional(),
        hostMultiplexing: z.boolean().optional(),
        networkTunnel: z.boolean().optional(),
        routedNetworkTunnel: z.boolean().optional(),
        tailscale: z.boolean().optional(),
        mcpServer: z.boolean().optional(),
        mcpServerOAuth: z.boolean().optional(),
        workspaceScriptTunnels: z.boolean().optional(),
        tunnelProviders: z.boolean().optional(),
        daemonDiagnostics: z.boolean().optional(),
      })
      .optional(),
  })
  .passthrough()
  .transform((payload) => ({
    ...payload,
    hostname: payload.hostname ?? null,
    version: payload.version ?? null,
  }));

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

export type KnownStatusPayload = z.infer<typeof KnownStatusPayloadSchema>;

export const ProjectCheckoutLiteNotGitPayloadSchema = z
  .object({
    cwd: z.string(),
    isGit: z.literal(false),
    currentBranch: z.null(),
    remoteUrl: z.null(),
    worktreeRoot: z.null().optional(),
    isBySpaceOwnedWorktree: z.literal(false),
    mainRepoRoot: z.null(),
  })
  .transform((value) => ({
    ...value,
    worktreeRoot: null,
  }));

export const ProjectCheckoutLiteGitNonBySpacePayloadSchema = z
  .object({
    cwd: z.string(),
    isGit: z.literal(true),
    currentBranch: z.string().nullable(),
    remoteUrl: z.string().nullable(),
    worktreeRoot: z.string().optional(),
    isBySpaceOwnedWorktree: z.literal(false),
    mainRepoRoot: z.string().nullable().optional().default(null),
  })
  .transform((value) => ({
    ...value,
    worktreeRoot: value.worktreeRoot ?? value.cwd,
  }));

export const ProjectCheckoutLiteGitBySpacePayloadSchema = z
  .object({
    cwd: z.string(),
    isGit: z.literal(true),
    currentBranch: z.string().nullable(),
    remoteUrl: z.string().nullable(),
    worktreeRoot: z.string().optional(),
    isBySpaceOwnedWorktree: z.literal(true),
    mainRepoRoot: z.string(),
  })
  .transform((value) => ({
    ...value,
    worktreeRoot: value.worktreeRoot ?? value.cwd,
  }));

export const ProjectCheckoutLitePayloadSchema = z.union([
  ProjectCheckoutLiteNotGitPayloadSchema,
  ProjectCheckoutLiteGitNonBySpacePayloadSchema,
  ProjectCheckoutLiteGitBySpacePayloadSchema,
]);

export const ProjectPlacementPayloadSchema = z.object({
  projectKey: z.string(),
  projectName: z.string(),
  workspaceName: z.string().nullable().optional(),
  checkout: ProjectCheckoutLitePayloadSchema,
});

export const WorkspaceScriptLifecycleSchema = z.enum(["running", "stopped"]);
export const WorkspaceScriptHealthSchema = z.enum(["healthy", "unhealthy"]);

export const WorkspaceScriptPayloadSchema = z.object({
  scriptName: z.string(),
  type: z.enum(["script", "service"]).optional().default("service"),
  port: z.number().int().positive().nullable(),
  lifecycle: WorkspaceScriptLifecycleSchema,
  health: WorkspaceScriptHealthSchema.nullable(),
  exitCode: z.number().nullable().optional().default(null),
  terminalId: z.string().nullable().optional().default(null),
  tunnel: WorkspaceScriptTunnelSchema.nullable().optional(),
});

const WorkspaceGitRuntimePayloadSchema = z
  .object({
    currentBranch: z.string().nullable().optional(),
    defaultBranch: z.string().nullable().optional(),
    upstreamRef: z.string().nullable().optional(),
    remoteUrl: z.string().nullable().optional(),
    isBySpaceOwnedWorktree: z.boolean().optional(),
    isDirty: z.boolean().nullable().optional(),
    aheadBehind: z
      .object({
        ahead: z.number(),
        behind: z.number(),
      })
      .nullable()
      .optional(),
    aheadOfOrigin: z.number().nullable().optional(),
    behindOfOrigin: z.number().nullable().optional(),
  })
  .optional()
  .nullable();

export const WorkspaceGitHubRuntimePayloadSchema = z
  .object({
    featuresEnabled: z.boolean().optional(),
    pullRequest: z
      .object({
        number: z.number().optional(),
        url: z.string(),
        title: z.string(),
        state: z.string(),
        baseRefName: z.string(),
        headRefName: z.string(),
        isMerged: z.boolean(),
        isDraft: z.boolean().optional(),
        mergeable: z.enum(["MERGEABLE", "CONFLICTING", "UNKNOWN"]).catch("UNKNOWN").optional(),
        checks: z
          .array(
            z.object({
              name: z.string(),
              status: z.enum(["success", "failure", "pending", "skipped", "cancelled"]),
              url: z.string().nullable(),
              workflow: z.string().optional(),
              duration: z.string().optional(),
              // Open so future forge-neutral refinements remain parse-compatible.
              traits: z.array(z.string()).optional(),
            }),
          )
          .optional(),
        checksStatus: z.enum(["none", "pending", "success", "failure"]).optional(),
        reviewDecision: z.enum(["approved", "changes_requested", "pending"]).nullable().optional(),
        repoOwner: z.string().optional(),
        repoName: z.string().optional(),
        github: z.unknown().optional(),
      })
      .nullable()
      .optional(),
    error: z
      .object({
        message: z.string(),
      })
      .nullable()
      .optional(),
  })
  .optional()
  .nullable();

export const WorkspaceDescriptorPayloadSchema = z.object({
  id: z.string(),
  projectId: z.string(),
  projectDisplayName: z.string(),
  // When the user has renamed a project, projectDisplayName carries the resolved
  // value (customName) and projectCustomName mirrors the raw override so the
  // settings UI can prefill its input and offer a "reset" action.
  projectCustomName: z.string().nullable().optional(),
  // Identifies the project's stored custom icon; null means automatic.
  projectCustomIconRevision: z.string().nullable().optional(),
  projectRootPath: z.string(),
  workspaceDirectory: z.string(),
  // Present only for BySpace-owned worktrees; this is the basename of their root directory.
  worktreeSlug: z.string().optional(),
  projectKind: z.enum(["git", "non_git", "directory"]),
  workspaceKind: z.enum(["directory", "local_checkout", "worktree"]),
  name: z.string(),
  pinnedAt: z.string().nullable().optional(),
  labels: z.array(z.string()).optional(),
  archivingAt: z.string().nullable().optional().default(null),
  status: WorkspaceStateBucketSchema,
  statusEnteredAt: z.string().nullable(),
  activityAt: z.string().nullable(),
  diffStat: z
    .object({
      additions: z.number(),
      deletions: z.number(),
    })
    .nullable()
    .optional(),
  scripts: z.array(WorkspaceScriptPayloadSchema).default([]),
  gitRuntime: WorkspaceGitRuntimePayloadSchema,
  // Forge-neutral runtime data; the field name is historical.
  githubRuntime: WorkspaceGitHubRuntimePayloadSchema,
  // The forge brand (github/gitlab/gitea/…); absent defaults to GitHub because the
  // Gitea family omits the top-level brand.
  forge: z.string().optional(),
  project: ProjectPlacementPayloadSchema.optional(),
  // Sequence of this latest directory projection.
  syncSeq: z.number().int().positive().optional(),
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

export type AgentSearchMatch = z.infer<typeof AgentSearchMatchSchema>;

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
  type: z.literal("fetch_agents_response"),
  payload: z.object({
    requestId: z.string(),
    subscriptionId: z.string().nullable().optional(),
    entries: z.array(AgentDirectoryResponseEntrySchema),
    pageInfo: AgentDirectoryPageInfoSchema,
    sync: DirectorySyncMetadataSchema.optional(),
  }),
});

export const FetchAgentHistoryResponseMessageSchema = z.object({
  type: z.literal("fetch_agent_history_response"),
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
  type: z.literal("fetch_recent_provider_sessions_response"),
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

// A project parent that has zero active workspaces. The sidebar renders the
// project row with a new-workspace child so projects persist after their last
// workspace is archived.
export const WorkspaceProjectDescriptorPayloadSchema = z.object({
  projectId: z.string(),
  projectKey: z.string().optional(),
  projectDisplayName: z.string(),
  projectCustomName: z.string().nullable().optional(),
  projectCustomIconRevision: z.string().nullable().optional(),
  // Fingerprints the effective icon, including automatic discovery and the
  // absence of an icon. Clients may persist icon results against this value.
  projectIconRevision: z.string().optional(),
  projectRootPath: z.string(),
  projectKind: z.enum(["git", "non_git", "directory"]),
  // Sequence of this latest directory projection.
  syncSeq: z.number().int().positive().optional(),
});

export const FetchWorkspacesResponseMessageSchema = z.object({
  type: z.literal("fetch_workspaces_response"),
  payload: z.object({
    requestId: z.string(),
    subscriptionId: z.string().nullable().optional(),
    entries: z.array(WorkspaceDescriptorPayloadSchema),
    // Project parents with no active workspaces. Only populated on the first page (no cursor).
    emptyProjects: z.array(WorkspaceProjectDescriptorPayloadSchema).optional().default([]),
    pageInfo: z.object({
      nextCursor: z.string().nullable(),
      prevCursor: z.string().nullable(),
      hasMore: z.boolean(),
    }),
    sync: DirectorySyncMetadataSchema.optional(),
  }),
});

export const WorkspaceUpdateMessageSchema = z.object({
  type: z.literal("workspace_update"),
  payload: z.discriminatedUnion("kind", [
    z.object({
      kind: z.literal("upsert"),
      workspace: WorkspaceDescriptorPayloadSchema,
      generation: z.string().optional(),
      seq: z.number().int().positive().optional(),
    }),
    z.object({
      kind: z.literal("remove"),
      id: z.string(),
      // When archiving this workspace leaves its project with no active
      // workspaces, the daemon includes the project parent so the sidebar keeps
      // rendering it without waiting for a full re-hydration.
      emptyProject: WorkspaceProjectDescriptorPayloadSchema.optional(),
      // Project removal rides the existing workspace update channel.
      removedProjectId: z.string().optional(),
      generation: z.string().optional(),
      seq: z.number().int().positive().optional(),
    }),
  ]),
});

const WorkspaceLabelSyncMetadataSchema = z.object({
  mode: z.enum(["snapshot", "changes"]),
  generation: z.string(),
  headSeq: z.number().int().nonnegative(),
  removals: z.array(z.object({ name: z.string(), seq: z.number().int().positive() })),
});
export const WorkspaceLabelListResponseSchema = z.object({
  type: z.literal("workspace.label.list.response"),
  payload: z.object({
    requestId: z.string(),
    labels: z.array(WorkspaceLabelDefinitionSchema),
    sync: WorkspaceLabelSyncMetadataSchema,
  }),
});
export const WorkspaceLabelUpdateSchema = z.object({
  type: z.literal("workspace.label.update"),
  payload: z.discriminatedUnion("kind", [
    z.object({
      kind: z.literal("upsert"),
      label: WorkspaceLabelDefinitionSchema,
      previousName: z.string().optional(),
      generation: z.string(),
      seq: z.number().int().positive(),
    }),
    z.object({
      kind: z.literal("remove"),
      name: z.string(),
      generation: z.string(),
      seq: z.number().int().positive(),
    }),
  ]),
});
export const WorkspaceLabelAssignmentSetResponseSchema = z.object({
  type: z.literal("workspace.label.assignment.set.response"),
  payload: z.object({
    requestId: z.string(),
    label: WorkspaceLabelDefinitionSchema,
    workspaceLabels: z.array(z.string()),
  }),
});
export const WorkspaceLabelUpdateResponseSchema = z.object({
  type: z.literal("workspace.label.update.response"),
  payload: z.object({
    requestId: z.string(),
    label: WorkspaceLabelDefinitionSchema,
    affectedWorkspaceCount: z.number().int().nonnegative(),
  }),
});
export const WorkspaceLabelDeleteResponseSchema = z.object({
  type: z.literal("workspace.label.delete.response"),
  payload: z.object({
    requestId: z.string(),
    affectedWorkspaceCount: z.number().int().nonnegative(),
  }),
});
export const WorkspaceLabelDeleteInspectResponseSchema = z.object({
  type: z.literal("workspace.label.delete.inspect.response"),
  payload: z.object({
    requestId: z.string(),
    affectedWorkspaceCount: z.number().int().nonnegative(),
  }),
});

export const ProjectUpdateMessageSchema = z.object({
  type: z.literal("project.update"),
  payload: z.discriminatedUnion("kind", [
    z.object({
      kind: z.literal("upsert"),
      project: WorkspaceProjectDescriptorPayloadSchema,
      generation: z.string().optional(),
      seq: z.number().int().positive().optional(),
    }),
    z.object({
      kind: z.literal("remove"),
      projectId: z.string(),
      generation: z.string().optional(),
      seq: z.number().int().positive().optional(),
    }),
  ]),
});

export const ProjectListResponseMessageSchema = z.object({
  type: z.literal("project.list.response"),
  payload: z.object({
    requestId: z.string(),
    projects: z.array(WorkspaceProjectDescriptorPayloadSchema),
    sync: DirectorySyncMetadataSchema.optional(),
  }),
});

export const ScriptStatusUpdateMessageSchema = z.object({
  type: z.literal("script_status_update"),
  payload: z.object({
    workspaceId: z.string(),
    scripts: z.array(WorkspaceScriptPayloadSchema),
  }),
});

export const WorkspaceSetupProgressMessageSchema = z.object({
  type: z.literal("workspace_setup_progress"),
  payload: z.object({
    workspaceId: z.string(),
    status: z.enum(["running", "completed", "failed", "blocked"]),
    detail: WorktreeSetupDetailPayloadSchema,
    error: z.string().nullable(),
    blockedSource: z
      .object({
        kind: z.literal("change_request"),
        forge: z.string(),
        number: z.number().int().positive(),
        headRepository: z.string(),
      })
      .optional(),
  }),
});

export const WorkspaceSetupSnapshotSchema = z.object({
  status: z.enum(["running", "completed", "failed", "blocked"]),
  detail: WorktreeSetupDetailPayloadSchema,
  error: z.string().nullable(),
  blockedSource: z
    .object({
      kind: z.literal("change_request"),
      forge: z.string(),
      number: z.number().int().positive(),
      headRepository: z.string(),
    })
    .optional(),
});

export const WorkspaceSetupRunResponseMessageSchema = z.object({
  type: z.literal("workspace.setup.run.response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.string(),
    started: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const WorkspaceSetupStatusResponseMessageSchema = z.object({
  type: z.literal("workspace_setup_status_response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.string(),
    snapshot: WorkspaceSetupSnapshotSchema.nullable(),
  }),
});

export const OpenProjectResponseMessageSchema = z.object({
  type: z.literal("open_project_response"),
  payload: z.object({
    requestId: z.string(),
    workspace: WorkspaceDescriptorPayloadSchema.nullable(),
    error: z.string().nullable(),
    // Unknown codes from newer daemons degrade to null; clients fall back to `error`.
    errorCode: z.enum(["directory_not_found"]).nullish().catch(null),
  }),
});

export const ProjectDirectoryListResponseSchema = z.object({
  type: z.literal("project.directory.list.response"),
  payload: z.object({
    path: z.string(),
    directories: z.array(z.string()),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const ProjectAddResponseSchema = z.object({
  type: z.literal("project.add.response"),
  payload: z.object({
    requestId: z.string(),
    project: WorkspaceProjectDescriptorPayloadSchema.nullable(),
    error: z.string().nullable(),
    errorCode: z.enum(["directory_not_found"]).nullish().catch(null),
  }),
});

export const ProjectCreateDirectoryErrorCodeSchema = z.enum([
  "invalid_name",
  "parent_directory_not_found",
  "directory_exists",
  "permission_denied",
  "registration_failed",
  "filesystem_error",
]);

export const ProjectCreateDirectoryResponseSchema = z.object({
  type: z.literal("project.create_directory.response"),
  payload: z.object({
    requestId: z.string(),
    directoryPath: z.string().nullable(),
    project: WorkspaceProjectDescriptorPayloadSchema.nullable(),
    error: z.string().nullable(),
    // Error codes are open-ended on the wire so older clients can still parse
    // responses after a newer daemon learns another failure reason.
    errorCode: z.string().nullable(),
  }),
});

export const WorkspaceGithubSearchRepositoriesResponseSchema = z.object({
  type: z.literal("workspace.github.search_repositories.response"),
  payload: z.discriminatedUnion("status", [
    z.object({
      status: z.literal("success"),
      requestId: z.string(),
      repositories: z.array(GithubRepositorySchema),
      available: z.literal(true),
      error: z.null(),
    }),
    z.object({
      status: z.literal("unavailable"),
      requestId: z.string(),
      repositories: z.array(GithubRepositorySchema),
      reason: z.literal("gh_missing"),
      available: z.literal(false),
      error: z.string(),
    }),
    z.object({
      status: z.literal("unauthenticated"),
      requestId: z.string(),
      repositories: z.array(GithubRepositorySchema),
      available: z.literal(false),
      error: z.string(),
    }),
    z.object({
      status: z.literal("error"),
      requestId: z.string(),
      repositories: z.array(GithubRepositorySchema),
      available: z.literal(true),
      error: z.string(),
    }),
  ]),
});

export const ProjectGithubCloneResponseSchema = z.object({
  type: z.literal("project.github.clone.response"),
  payload: z.object({
    requestId: z.string(),
    repo: z.string().trim().min(MIN_REPOSITORY_PATH_LENGTH),
    checkoutPath: z.string().nullable(),
    project: WorkspaceProjectDescriptorPayloadSchema.nullable(),
    error: z.string().nullable(),
  }),
});

export const StartWorkspaceScriptResponseMessageSchema = z.object({
  type: z.literal("start_workspace_script_response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.string(),
    scriptName: z.string(),
    terminalId: z.string().nullable(),
    error: z.string().nullable(),
  }),
});

const WorkspaceScriptOperationPayloadSchema = z.object({
  requestId: z.string(),
  workspaceId: z.string(),
  scriptName: z.string().optional(),
  script: WorkspaceScriptPayloadSchema.nullable().optional(),
  scripts: z.array(WorkspaceScriptPayloadSchema).optional(),
  error: z.string().nullable(),
});

export const WorkspaceScriptListResponseMessageSchema = z.object({
  type: z.literal("workspace.script.list.response"),
  payload: WorkspaceScriptOperationPayloadSchema,
});

export const WorkspaceScriptStartResponseMessageSchema = z.object({
  type: z.literal("workspace.script.start.response"),
  payload: WorkspaceScriptOperationPayloadSchema,
});

export const WorkspaceScriptStopResponseMessageSchema = z.object({
  type: z.literal("workspace.script.stop.response"),
  payload: WorkspaceScriptOperationPayloadSchema,
});

export const WorkspaceScriptTunnelOpenResponseSchema = z.object({
  type: z.literal("workspace.script.tunnel.open.response"),
  payload: WorkspaceScriptOperationPayloadSchema,
});

export const WorkspaceScriptTunnelCloseResponseSchema = z.object({
  type: z.literal("workspace.script.tunnel.close.response"),
  payload: WorkspaceScriptOperationPayloadSchema,
});

const DirectoryLeftBehindSchema = z.object({ path: z.string(), reason: z.string() });

export const WorkspaceArchiveUndoResponseMessageSchema = z.object({
  type: z.literal("workspace.archive.undo.response"),
  payload: z.object({
    workspaceId: z.string(),
    requestId: z.string(),
    accepted: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const ArchiveWorkspaceResponseMessageSchema = z.object({
  type: z.literal("archive_workspace_response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.string(),
    archivedAt: z.string().nullable(),
    error: z.string().nullable(),
    requiresConfirmation: z.boolean(),
    canceled: z.boolean().optional(),
    directoryLeftBehind: DirectoryLeftBehindSchema.nullable(),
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
  type: z.literal("fetch_agent_response"),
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
  type: z.literal("fetch_agent_timeline_response"),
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

export type ProviderSubagentDescriptorPayload = z.infer<
  typeof ProviderSubagentDescriptorPayloadSchema
>;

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
  type: z.literal("cancel_agent_response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    agent: AgentSnapshotPayloadSchema.nullable(),
    error: z.string().nullable().optional(),
  }),
});

export const ClearAgentAttentionResponseMessageSchema = z.object({
  type: z.literal("clear_agent_attention_response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string().or(z.array(z.string())),
    agents: z.array(AgentSnapshotPayloadSchema),
  }),
});

export const WorkspaceCreateResponseSchema = z.object({
  type: z.literal("workspace.create.response"),
  payload: z.object({
    workspace: WorkspaceDescriptorPayloadSchema.nullable(),
    setupTerminalId: z.string().nullable(),
    setupSkippedReason: z.string().optional(),
    error: z.string().nullable(),
    errorCode: z.string().optional(),
    existingWorkspaceId: z.string().optional(),
    requestId: z.string(),
  }),
});

export const WorkspaceClearAttentionResponseSchema = z.object({
  type: z.literal("workspace.clear_attention.response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.union([z.string(), z.array(z.string())]),
    clearedAgentIds: z.array(z.string()),
    results: z.array(
      z.object({
        workspaceId: z.string(),
        clearedAgentIds: z.array(z.string()),
        success: z.boolean(),
        error: z.string().nullable(),
      }),
    ),
    success: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const WorkspaceMarkUnreadResponseSchema = z.object({
  type: z.literal("workspace.mark_unread.response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.string(),
    markedAgentId: z.string().nullable(),
    success: z.boolean(),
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
    error: z.string().nullable(),
  }),
});

export const SendAgentMessageResponseMessageSchema = z.object({
  type: z.literal("send_agent_message_response"),
  payload: z.object({
    requestId: z.string(),
    agentId: z.string(),
    accepted: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const WaitForFinishResponseMessageSchema = z.object({
  type: z.literal("wait_for_finish_response"),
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

export const GetDaemonConfigResponseMessageSchema = z.object({
  type: z.literal("get_daemon_config_response"),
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
export type TailscaleStatus = z.infer<typeof TailscaleStatusSchema>;

export const ExtraListenerStatusSchema = z.object({
  address: z.string(),
  state: z.enum(["waiting", "listening"]),
});
export type ExtraListenerStatus = z.infer<typeof ExtraListenerStatusSchema>;

export const DaemonTailscaleSetResponseSchema = z.object({
  type: z.literal("daemon.tailscale.set.response"),
  payload: z.object({
    requestId: z.string(),
    confirmationRequired: z.boolean(),
    tailscale: TailscaleStatusSchema,
    extraListeners: z.array(ExtraListenerStatusSchema),
  }),
});
export type DaemonTailscaleSetResponse = z.infer<typeof DaemonTailscaleSetResponseSchema>;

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
  clientType: z.enum(["mobile", "browser", "cli", "mcp", "hub"]),
  appKind: z.string().nullable().optional(),
  osName: z.string().nullable().optional(),
  osVersion: z.string().nullable().optional(),
  deviceModel: z.string().nullable().optional(),
  browserName: z.string().nullable().optional(),
  appVersion: z.string().nullable(),
  transport: z.enum(["local_ipc", "local", "tailscale", "direct", "relay", "via", "hub"]),
  remoteIp: z.string().nullable().optional(),
  ipSource: z.enum(["direct", "relay"]).nullable().optional(),
  authMethod: z.string().nullable().optional(),
  viaSessionId: z.string().optional(),
  servesHostLink: z.boolean().optional(),
  permissions: z.array(DaemonPermissionSchema),
  connectedAt: z.string(),
  socketCount: z.number().int().nonnegative(),
});
export type DaemonSessionSummary = z.infer<typeof DaemonSessionSummarySchema>;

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

export const DaemonConfigReloadResponseSchema = z.object({
  type: z.literal("daemon.config.reload.response"),
  payload: z
    .object({
      requestId: z.string(),
      appliedPaths: z.array(z.string()),
      restartRequiredPaths: z.array(z.string()),
      overrideControlledPaths: z.array(z.string()),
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
  type: z.literal("set_daemon_config_response"),
  payload: z
    .object({
      requestId: z.string(),
      config: MutableDaemonConfigSchema,
      // Present when the daemon refused the write: the config is the unchanged one it still holds.
      error: z.string().optional(),
    })
    .passthrough(),
});

export const ReadProjectConfigResponseMessageSchema = z.object({
  type: z.literal("read_project_config_response"),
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
  type: z.literal("write_project_config_response"),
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

export const AgentPermissionRequestMessageSchema = z.object({
  type: z.literal("agent_permission_request"),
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

const CloseItemsAgentResultSchema = z.object({
  agentId: z.string(),
  archivedAt: z.string(),
});

const CloseItemsTerminalResultSchema = z.object({
  terminalId: z.string(),
  success: z.boolean(),
});

export const CloseItemsResponseSchema = z.object({
  type: z.literal("close_items_response"),
  payload: z.object({
    agents: z.array(CloseItemsAgentResultSchema),
    terminals: z.array(CloseItemsTerminalResultSchema),
    requestId: z.string(),
  }),
});

const AheadBehindSchema = z.object({
  ahead: z.number(),
  behind: z.number(),
});

const CheckoutStatusCommonSchema = z.object({
  cwd: z.string(),
  error: CheckoutErrorSchema.nullable(),
  requestId: z.string(),
  defaultBranch: z.string().nullable().optional(),
  // The full ref currentBranch tracks, as git resolves `<branch>@{upstream}`:
  // "refs/remotes/origin/main", "refs/remotes/upstream/main" on a fork, or a
  // "refs/heads/..." ref for a branch tracking a local branch. Null when there is no
  // upstream. Clients use it verbatim — the remote is not necessarily origin and the
  // upstream branch name is not necessarily currentBranch, so composing one is wrong.
  // aheadOfOrigin/behindOfOrigin are measured against exactly this ref.
  upstreamRef: z.string().nullable().optional(),
});

const CheckoutStatusNotGitSchema = CheckoutStatusCommonSchema.extend({
  isGit: z.literal(false),
  isBySpaceOwnedWorktree: z.literal(false),
  repoRoot: z.null(),
  currentBranch: z.null(),
  isDirty: z.null(),
  baseRef: z.null(),
  aheadBehind: z.null(),
  aheadOfOrigin: z.null(),
  behindOfOrigin: z.null(),
  hasRemote: z.boolean(),
  remoteUrl: z.null(),
});

const CheckoutStatusGitNonBySpaceSchema = CheckoutStatusCommonSchema.extend({
  isGit: z.literal(true),
  isBySpaceOwnedWorktree: z.literal(false),
  repoRoot: z.string(),
  mainRepoRoot: z.string().nullable().optional().default(null),
  currentBranch: z.string().nullable(),
  isDirty: z.boolean(),
  baseRef: z.string().nullable(),
  aheadBehind: AheadBehindSchema.nullable(),
  aheadOfOrigin: z.number().nullable(),
  behindOfOrigin: z.number().nullable(),
  hasRemote: z.boolean(),
  remoteUrl: z.string().nullable(),
});

const CheckoutStatusGitBySpaceSchema = CheckoutStatusCommonSchema.extend({
  isGit: z.literal(true),
  isBySpaceOwnedWorktree: z.literal(true),
  repoRoot: z.string(),
  mainRepoRoot: z.string(),
  currentBranch: z.string().nullable(),
  isDirty: z.boolean(),
  baseRef: z.string(),
  aheadBehind: AheadBehindSchema.nullable(),
  aheadOfOrigin: z.number().nullable(),
  behindOfOrigin: z.number().nullable(),
  hasRemote: z.boolean(),
  remoteUrl: z.string().nullable(),
});

export const CheckoutStatusResponseSchema = z.object({
  type: z.literal("checkout_status_response"),
  payload: z.union([
    CheckoutStatusNotGitSchema,
    CheckoutStatusGitNonBySpaceSchema,
    CheckoutStatusGitBySpaceSchema,
  ]),
});

// The open facts envelope for forge-specific PR facts. Permanent — every forge
// delivers its native merge facts through it.
//
// NOTE: `forgeSpecific.forge` is a FACTS-FAMILY tag, not the workspace brand id.
// The whole Gitea family (gitea, forgejo, codeberg) emits `forge: "gitea"` here
// because they share one facts shape, while the top-level `forge` above carries
// the specific brand. Validation of family-specific payloads happens at runtime
// in the consumer that knows that forge family.
const CheckoutPrForgeSpecificSchema = z.unknown().optional();

export const CheckoutPrStatusSchema = z.object({
  // Permanent default: the Gitea family omits the top-level brand and is
  // resolved from the remote; GitHub/GitLab emit it explicitly.
  forge: z.string().optional().default("github"),
  projectPath: z.string().optional(),
  number: z.number().optional(),
  url: z.string(),
  title: z.string(),
  state: z.string(),
  baseRefName: z.string(),
  headRefName: z.string(),
  isMerged: z.boolean(),
  isDraft: z.boolean().optional().default(false),
  mergeable: z
    .enum(["MERGEABLE", "CONFLICTING", "UNKNOWN"])
    .catch("UNKNOWN")
    .optional()
    .default("UNKNOWN"),
  checks: z
    .array(
      z.object({
        name: z.string(),
        status: z.string(),
        url: z.string().nullable(),
        workflow: z.string().optional(),
        /**
         * Formatted by the forge adapter: how long a finished check took, or how long a
         * running one has been going. Raw timestamps stay off the wire.
         */
        duration: z.string().optional(),
        checkRunId: z.number().optional(),
        workflowRunId: z.number().optional(),
        // Open so future forge-neutral refinements remain parse-compatible.
        traits: z.array(z.string()).optional(),
      }),
    )
    .optional()
    .default([]),
  checksStatus: z.string().optional(),
  reviewDecision: z.string().nullable().optional(),
  repoOwner: z.string().optional(),
  repoName: z.string().optional(),
  forgeSpecific: CheckoutPrForgeSpecificSchema,
});

// Why a forge's PR/MR features are (un)available, so the client can offer the
// precise next step instead of a generic dead-end. Kept open on the wire so
// feature consumers can ignore values introduced by newer daemons.
export type ForgeAuthState =
  | "authenticated"
  | "unauthenticated"
  | "cli_missing"
  | "no_remote"
  | "error";

export const ForgeAuthStateSchema = z.unknown().optional();

const CheckoutPrStatusPayloadSchema = z.object({
  cwd: z.string(),
  status: CheckoutPrStatusSchema.nullable(),
  authState: ForgeAuthStateSchema,
  // Permanent default: the Gitea family omits the top-level brand.
  forge: z.string().optional().default("github"),
  error: CheckoutErrorSchema.nullable(),
  requestId: z.string(),
});

const CheckoutStatusUpdateMetadataSchema = z.object({
  prStatus: CheckoutPrStatusPayloadSchema.optional(),
});

export const CheckoutStatusUpdateSchema = z.object({
  type: z.literal("checkout_status_update"),
  payload: z
    .union([
      CheckoutStatusNotGitSchema,
      CheckoutStatusGitNonBySpaceSchema,
      CheckoutStatusGitBySpaceSchema,
    ])
    .and(CheckoutStatusUpdateMetadataSchema),
});

const CheckoutDiffSubscriptionPayloadSchema = z.object({
  subscriptionId: z.string(),
  cwd: z.string(),
  files: z.array(ParsedDiffFileSchema),
  error: CheckoutErrorSchema.nullable(),
  // Set when the diff exceeded the size budget and was truncated.
  diffTooLarge: z.boolean().optional(),
});

export const SubscribeCheckoutDiffResponseSchema = z.object({
  type: z.literal("subscribe_checkout_diff_response"),
  payload: CheckoutDiffSubscriptionPayloadSchema.extend({
    requestId: z.string(),
  }),
});

export const CheckoutDiffUpdateSchema = z.object({
  type: z.literal("checkout_diff_update"),
  payload: CheckoutDiffSubscriptionPayloadSchema,
});

export const CheckoutCommitResponseSchema = z.object({
  type: z.literal("checkout_commit_response"),
  payload: z.object({
    cwd: z.string(),
    success: z.boolean(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutMergeResponseSchema = z.object({
  type: z.literal("checkout_merge_response"),
  payload: z.object({
    cwd: z.string(),
    success: z.boolean(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutMergeFromBaseResponseSchema = z.object({
  type: z.literal("checkout_merge_from_base_response"),
  payload: z.object({
    cwd: z.string(),
    success: z.boolean(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutPullResponseSchema = z.object({
  type: z.literal("checkout_pull_response"),
  payload: z.object({
    cwd: z.string(),
    success: z.boolean(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutPushResponseSchema = z.object({
  type: z.literal("checkout_push_response"),
  payload: z.object({
    cwd: z.string(),
    success: z.boolean(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutRefreshResponseSchema = z.object({
  type: z.literal("checkout.refresh.response"),
  payload: z.object({
    cwd: z.string(),
    success: z.boolean(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutPrCreateResponseSchema = z.object({
  type: z.literal("checkout_pr_create_response"),
  payload: z.object({
    cwd: z.string(),
    url: z.string().nullable(),
    number: z.number().nullable(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutPrMergeResponseSchema = z.object({
  type: z.literal("checkout_pr_merge_response"),
  payload: z.object({
    cwd: z.string(),
    success: z.boolean(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutForgeSetAutoMergeResponseSchema = z.object({
  type: z.literal("checkout.forge.set_auto_merge.response"),
  payload: z.object({
    cwd: z.string(),
    enabled: z.boolean(),
    success: z.boolean(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutDiscardChangesResponseSchema = z.object({
  type: z.literal("checkout.discard_changes.response"),
  payload: z.object({
    cwd: z.string(),
    success: z.boolean(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutCommitsListResponseSchema = z.object({
  type: z.literal("checkout.commits.list.response"),
  payload: z.object({
    cwd: z.string(),
    baseRef: z.string().nullable(),
    commits: z.array(CheckoutCommitSchema),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutWorktreeSchema = z.object({
  path: z.string(),
  branchName: z.string().nullable(),
  head: z.string().nullable(),
  createdAt: z.string(),
  containsCwd: z.boolean(),
});

export const CheckoutWorktreesListResponseSchema = z.object({
  type: z.literal("checkout.worktrees.list.response"),
  payload: z.object({
    cwd: z.string(),
    worktrees: z.array(CheckoutWorktreeSchema),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutCommitFileDiffResponseSchema = z.object({
  type: z.literal("checkout.commits.file_diff.response"),
  payload: z.object({
    cwd: z.string(),
    sha: z.string(),
    path: z.string(),
    // null when the file is absent from the commit or carries no textual diff
    // (e.g. binary-only changes).
    file: ParsedDiffFileSchema.nullable(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

const CheckoutGithubCheckAnnotationSchema = z.object({
  path: z.string().optional(),
  startLine: z.number().optional(),
  endLine: z.number().optional(),
  annotationLevel: z.string().optional(),
  message: z.string().optional(),
  title: z.string().optional(),
});

const CheckoutGithubCheckJobSchema = z.object({
  jobId: z.number(),
  name: z.string(),
  status: z.string().nullable().optional(),
  conclusion: z.string().nullable().optional(),
  url: z.string().nullable().optional(),
  logTail: z.string().optional(),
  logTruncated: z.boolean().optional(),
});

// Statuses stay open strings so future forge values cannot break parsing.
const CheckoutPipelineJobSchema = z.object({
  id: z.number(),
  name: z.string(),
  stage: z.string(),
  status: z.string(),
  url: z.string().nullable().optional().default(null),
  allowFailure: z.boolean().optional().default(false),
  durationSeconds: z.number().nullable().optional().default(null),
});

const CheckoutPipelineStageSchema = z.object({
  name: z.string(),
  status: z.string(),
  jobs: z.array(CheckoutPipelineJobSchema).optional().default([]),
});

const CheckoutPipelineSchema = z.object({
  id: z.number(),
  status: z.string(),
  url: z.string().nullable().optional().default(null),
  ref: z.string().nullable().optional().default(null),
  sha: z.string().nullable().optional().default(null),
  stages: z.array(CheckoutPipelineStageSchema).optional().default([]),
});

export const CheckoutGithubCheckDetailsSchema = z.object({
  checkRunId: z.number(),
  workflowRunId: z.number().nullable().optional(),
  name: z.string(),
  status: z.string().nullable().optional(),
  conclusion: z.string().nullable().optional(),
  url: z.string().nullable().optional(),
  detailsUrl: z.string().nullable().optional(),
  output: z
    .object({
      title: z.string().nullable().optional(),
      summary: z.string().nullable().optional(),
      text: z.string().nullable().optional(),
    })
    .nullable()
    .optional(),
  annotations: z.array(CheckoutGithubCheckAnnotationSchema).optional().default([]),
  failedJobs: z.array(CheckoutGithubCheckJobSchema).optional().default([]),
  truncated: z.boolean().optional().default(false),
  // No default: server CheckDetails keeps this optional and GitHub leaves it absent.
  pipeline: CheckoutPipelineSchema.nullable().optional(),
});

export const CheckoutCheckDetailsSchema = CheckoutGithubCheckDetailsSchema;

export const CheckoutForgeGetCheckDetailsResponseSchema = z.object({
  type: z.literal("checkout.forge.get_check_details.response"),
  payload: z.object({
    cwd: z.string(),
    success: z.boolean(),
    details: CheckoutCheckDetailsSchema.nullable().optional().default(null),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutPrStatusResponseSchema = z.object({
  type: z.literal("checkout_pr_status_response"),
  payload: CheckoutPrStatusPayloadSchema,
});

const PullRequestTimelineKnownErrorSchema = z.discriminatedUnion("kind", [
  z.object({
    kind: z.literal("not_found"),
    message: z.string().optional().default(""),
  }),
  z.object({
    kind: z.literal("forbidden"),
    message: z.string().optional().default(""),
  }),
  z.object({
    kind: z.literal("unknown"),
    message: z.string().optional().default(""),
  }),
]);

const PullRequestTimelineErrorSchema = z.preprocess((value) => {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    return { kind: "unknown", message: "" };
  }
  const error = value as Record<string, unknown>;
  if (error.kind === "not_found" || error.kind === "forbidden" || error.kind === "unknown") {
    return error;
  }
  return { ...error, kind: "unknown" };
}, PullRequestTimelineKnownErrorSchema);

const PullRequestTimelineReviewItemSchema = z.object({
  id: z.string().optional().default(""),
  kind: z.literal("review"),
  author: z.string().optional().default("unknown"),
  authorUrl: z.string().nullable().optional(),
  avatarUrl: z.string().nullable().optional(),
  body: z.string().optional().default(""),
  createdAt: z.number().optional().default(0),
  url: z.string().optional().default(""),
  reviewState: z
    .enum(["approved", "changes_requested", "commented"])
    .optional()
    .default("commented"),
});

const PullRequestTimelineCommentItemSchema = z.object({
  id: z.string().optional().default(""),
  kind: z.literal("comment"),
  author: z.string().optional().default("unknown"),
  authorUrl: z.string().nullable().optional(),
  avatarUrl: z.string().nullable().optional(),
  body: z.string().optional().default(""),
  createdAt: z.number().optional().default(0),
  url: z.string().optional().default(""),
  // GitHub review id this inline comment belongs to; lets clients nest review
  // threads under their parent review. Absent on issue comments and on
  // timelines from daemons that predate the field.
  reviewId: z.string().optional(),
  // Forge-neutral discussion/thread id this comment belongs to, independent of a
  // file position. GitLab maps its discussion id here so general (non-file)
  // reply chains group into one thread; file-position threads also carry it.
  // Absent on standalone comments and on timelines from daemons that predate it.
  threadId: z.string().optional(),
  // Forge-neutral resolution state for a thread that has no file position, e.g. a
  // GitLab general (non-file) discussion that is resolvable. File-position threads
  // carry their resolution under `location.isResolved` instead. Absent on ordinary
  // comments, on forges that expose no thread resolution, and on older timelines.
  threadIsResolved: z.boolean().optional(),
  location: z
    .object({
      path: z.string(),
      line: z.number().optional(),
      startLine: z.number().optional(),
      threadId: z.string().optional(),
      isResolved: z.boolean().optional(),
      isOutdated: z.boolean().optional(),
    })
    .optional(),
});

export const PullRequestTimelineItemSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) {
      return value;
    }
    const item = value as Record<string, unknown>;
    if (item.kind === "review" || item.kind === "comment") {
      return item;
    }
    return { ...item, kind: "comment" };
  },
  z.discriminatedUnion("kind", [
    PullRequestTimelineReviewItemSchema,
    PullRequestTimelineCommentItemSchema,
  ]),
);

export const PullRequestTimelineResponseSchema = z.object({
  type: z.literal("pull_request_timeline_response"),
  payload: z
    .object({
      cwd: z.string().optional().default(""),
      prNumber: z.number().nullable().optional().default(null),
      items: z.array(PullRequestTimelineItemSchema).optional().default([]),
      truncated: z.boolean().optional().default(false),
      error: PullRequestTimelineErrorSchema.nullable().optional().default(null),
      requestId: z.string().optional().default(""),
      authState: ForgeAuthStateSchema,
    })
    .optional()
    .prefault({}),
});

export const CheckoutSwitchBranchResponseSchema = z.object({
  type: z.literal("checkout_switch_branch_response"),
  payload: z.object({
    cwd: z.string(),
    success: z.boolean(),
    branch: z.string(),
    source: z.enum(["local", "remote"]).optional(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CheckoutRenameBranchResponseSchema = z.object({
  type: z.literal("checkout.rename_branch.response"),
  payload: z.object({
    requestId: z.string(),
    success: z.boolean(),
    cwd: z.string(),
    currentBranch: z.string().nullable(),
    error: CheckoutErrorSchema.nullable(),
  }),
});

const StashEntrySchema = z.object({
  index: z.number().int().min(0),
  message: z.string(),
  branch: z.string().nullable(),
  isBySpace: z.boolean(),
});

export const StashSaveResponseSchema = z.object({
  type: z.literal("stash_save_response"),
  payload: z.object({
    cwd: z.string(),
    success: z.boolean(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const StashPopResponseSchema = z.object({
  type: z.literal("stash_pop_response"),
  payload: z.object({
    cwd: z.string(),
    success: z.boolean(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const StashListResponseSchema = z.object({
  type: z.literal("stash_list_response"),
  payload: z.object({
    cwd: z.string(),
    entries: z.array(StashEntrySchema),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const ValidateBranchResponseSchema = z.object({
  type: z.literal("validate_branch_response"),
  payload: z.object({
    exists: z.boolean(),
    resolvedRef: z.string().nullable(),
    isRemote: z.boolean(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const BranchSuggestionsResponseSchema = z.object({
  type: z.literal("branch_suggestions_response"),
  payload: z.object({
    branches: z.array(z.string()),
    branchDetails: z
      .array(
        z.object({
          name: z.string(),
          committerDate: z.number(),
          hasLocal: z.boolean().optional(),
          hasRemote: z.boolean().optional(),
          localAhead: z.number().int().nonnegative().optional(),
          localBehind: z.number().int().nonnegative().optional(),
        }),
      )
      .optional(),
    occupiedBranches: z.array(z.string()).optional(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

const ForgeSearchResponsePayloadSchema = z.object({
  items: z.array(z.unknown()),
  authState: z.unknown().optional(),
  error: z.string().nullable(),
  requestId: z.string(),
});

export const ForgeSearchResponseSchema = z.object({
  type: z.literal("forge.search.response"),
  payload: ForgeSearchResponsePayloadSchema,
});

export const DirectorySuggestionsResponseSchema = z.object({
  type: z.literal("directory_suggestions_response"),
  payload: z.object({
    directories: z.array(z.string()),
    entries: z
      .array(
        z.object({
          path: z.string(),
          kind: z.enum(["file", "directory"]),
        }),
      )
      .optional()
      .default([]),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

const BySpaceWorktreeSchema = z.object({
  worktreePath: z.string(),
  createdAt: z.string(),
  branchName: z.string().nullable().optional(),
  head: z.string().nullable().optional(),
});

export const BySpaceWorktreeListResponseSchema = z.object({
  type: z.literal("byspace_worktree_list_response"),
  payload: z.object({
    worktrees: z.array(BySpaceWorktreeSchema),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const BySpaceWorktreeArchiveResponseSchema = z.object({
  type: z.literal("byspace_worktree_archive_response"),
  payload: z.object({
    success: z.boolean(),
    removedAgents: z.array(z.string()).optional(),
    directoryLeftBehind: DirectoryLeftBehindSchema.nullable(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CreateBySpaceWorktreeResponseSchema = z.object({
  type: z.literal("create_byspace_worktree_response"),
  payload: z.object({
    workspace: WorkspaceDescriptorPayloadSchema.nullable(),
    error: z.string().nullable(),
    errorCode: z.string().optional(),
    setupTerminalId: z.string().nullable(),
    setupSkippedReason: z.string().optional(),
    requestId: z.string(),
  }),
});

export const FileExplorerResponseSchema = z.object({
  type: z.literal("file_explorer_response"),
  payload: z.object({
    cwd: z.string(),
    path: z.string(),
    mode: z.enum(["list", "file"]),
    directory: FileExplorerDirectorySchema.nullable(),
    file: FileExplorerFileSchema.nullable(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const FileSubscribeResponseSchema = z.object({
  type: z.literal("fs.file.subscribe.response"),
  payload: z.object({
    subscriptionId: z.string(),
    initial: FileVersionSchema,
    requestId: z.string(),
  }),
});

export const FileUnsubscribeResponseSchema = z.object({
  type: z.literal("fs.file.unsubscribe.response"),
  payload: z.object({
    subscriptionId: z.string(),
    requestId: z.string(),
  }),
});

export const FileWriteResultSchema = z.discriminatedUnion("status", [
  z.object({
    status: z.literal("written"),
    modifiedAt: z.string(),
    size: z.number(),
    revision: z.string().optional(),
  }),
  z.object({ status: z.literal("conflict"), version: FileVersionSchema }),
  z.object({ status: z.literal("error"), error: z.string() }),
]);

export const FileWriteResponseSchema = z.object({
  type: z.literal("fs.file.write.response"),
  payload: z.object({
    result: FileWriteResultSchema,
    requestId: z.string(),
  }),
});

export const FileEntryCreateResponseSchema = z.object({
  type: z.literal("fs.entry.create.response"),
  payload: z.object({
    cwd: z.string(),
    parentPath: z.string(),
    path: z.string().nullable(),
    success: z.boolean(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const FileEntryRenameResponseSchema = z.object({
  type: z.literal("fs.entry.rename.response"),
  payload: z.object({
    cwd: z.string(),
    path: z.string(),
    renamedPath: z.string().nullable(),
    success: z.boolean(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const FileEntryDuplicateResponseSchema = z.object({
  type: z.literal("fs.entry.duplicate.response"),
  payload: z.object({
    cwd: z.string(),
    path: z.string(),
    duplicatedPath: z.string().nullable(),
    success: z.boolean(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const FileEntryDeleteResponseSchema = z.object({
  type: z.literal("fs.entry.delete.response"),
  payload: z.object({
    cwd: z.string(),
    path: z.string(),
    success: z.boolean(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const FileUpdateSchema = z.object({
  type: z.literal("fs.file.update"),
  payload: z.object({
    subscriptionId: z.string(),
    version: FileVersionSchema,
  }),
});

const ProjectIconSchema = z.object({
  data: z.string(),
  mimeType: z.string(),
});

export const ProjectIconGetResponseSchema = z.object({
  type: z.literal("project.icon.get.response"),
  payload: z.object({
    projectId: z.string(),
    icon: ProjectIconSchema.nullable(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const FileDownloadTokenResponseSchema = z.object({
  type: z.literal("file_download_token_response"),
  payload: z.object({
    cwd: z.string(),
    path: z.string(),
    token: z.string().nullable(),
    fileName: z.string().nullable(),
    mimeType: z.string().nullable(),
    size: z.number().nullable(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const FileUploadResponseSchema = z.object({
  type: z.literal("file.upload.response"),
  payload: z.object({
    requestId: z.string(),
    file: UploadedFileAttachmentSchema.nullable(),
    error: z.string().nullable(),
  }),
});

export const ListProviderModelsResponseMessageSchema = z.object({
  type: z.literal("list_provider_models_response"),
  payload: z.object({
    provider: AgentProviderSchema,
    models: z.array(AgentModelDefinitionSchema).optional(),
    error: z.string().nullable().optional(),
    fetchedAt: z.string(),
    requestId: z.string(),
  }),
});

export const ListProviderModesResponseMessageSchema = z.object({
  type: z.literal("list_provider_modes_response"),
  payload: z.object({
    provider: AgentProviderSchema,
    modes: z.array(AgentModeSchema).optional(),
    error: z.string().nullable().optional(),
    fetchedAt: z.string(),
    requestId: z.string(),
  }),
});

export const ListProviderFeaturesResponseMessageSchema = z.object({
  type: z.literal("list_provider_features_response"),
  payload: z.object({
    provider: AgentProviderSchema,
    features: z.array(AgentFeatureSchema).optional(),
    error: z.string().nullable().optional(),
    fetchedAt: z.string(),
    requestId: z.string(),
  }),
});

const ProviderAvailabilitySchema = z.object({
  provider: AgentProviderSchema,
  available: z.boolean(),
  error: z.string().nullable().optional(),
});

export const ListAvailableProvidersResponseSchema = z.object({
  type: z.literal("list_available_providers_response"),
  payload: z.object({
    providers: z.array(ProviderAvailabilitySchema),
    error: z.string().nullable().optional(),
    fetchedAt: z.string(),
    requestId: z.string(),
  }),
});

export const GetProvidersSnapshotResponseMessageSchema = z.object({
  type: z.literal("get_providers_snapshot_response"),
  payload: z.object({
    cwd: z.string().optional(),
    entries: z.array(ProviderSnapshotEntrySchema),
    compactSnapshot: CompactProviderSnapshotSchema.optional(),
    snapshotHash: z.string().optional(),
    fetchedAt: z.record(z.string(), z.string()).optional(),
    notModified: z.boolean().optional(),
    generatedAt: z.string(),
    requestId: z.string(),
  }),
});

export const ProvidersSnapshotUpdateMessageSchema = z.object({
  type: z.literal("providers_snapshot_update"),
  payload: z.object({
    cwd: z.string().optional(),
    entries: z.array(ProviderSnapshotEntrySchema),
    compactSnapshot: CompactProviderSnapshotSchema.optional(),
    snapshotHash: z.string().optional(),
    fetchedAt: z.record(z.string(), z.string()).optional(),
    generatedAt: z.string(),
  }),
});

export const RefreshProvidersSnapshotResponseMessageSchema = z.object({
  type: z.literal("refresh_providers_snapshot_response"),
  payload: z.object({
    requestId: z.string(),
    acknowledged: z.boolean(),
  }),
});

export const ProviderUsageListResponseMessageSchema = z.object({
  type: z.literal("provider.usage.list.response"),
  payload: z.object({
    requestId: z.string(),
    fetchedAt: z.string(),
    providers: z.array(ProviderAccountUsageSchema),
  }),
});

export const ProviderDiagnosticResponseMessageSchema = z.object({
  type: z.literal("provider_diagnostic_response"),
  payload: z.object({
    provider: AgentProviderSchema,
    diagnostic: z.string(),
    requestId: z.string(),
  }),
});

const AgentSlashCommandSchema = z.object({
  name: z.string(),
  description: z.string(),
  argumentHint: z.string(),
  kind: z.enum(["command", "skill"]).optional().catch("command"),
});

export const ListCommandsResponseSchema = z.object({
  type: z.literal("list_commands_response"),
  payload: z.object({
    agentId: z.string(),
    commands: z.array(AgentSlashCommandSchema),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

// ============================================================================
// Terminal Outbound Messages
// ============================================================================

const TerminalInfoSchema = z.object({
  id: z.string(),
  name: z.string(),
  cwd: z.string(),
  workspaceId: z.string().optional(),
  title: z.string().optional(),
  activity: TerminalActivitySchema.nullable().optional(),
});

export const TerminalCellSchema = z.object({
  char: z.string(),
  fg: z.number().optional(),
  bg: z.number().optional(),
  fgMode: z.number().optional(),
  bgMode: z.number().optional(),
  bold: z.boolean().optional(),
  italic: z.boolean().optional(),
  underline: z.boolean().optional(),
  dim: z.boolean().optional(),
  inverse: z.boolean().optional(),
  strikethrough: z.boolean().optional(),
});

export const TerminalCursorStyleSchema = z.enum(["block", "underline", "bar"]);

export const TerminalCursorSchema = z.object({
  row: z.number(),
  col: z.number(),
  hidden: z.boolean().optional(),
  style: TerminalCursorStyleSchema.optional(),
  blink: z.boolean().optional(),
});

export const TerminalStateSchema = z.object({
  rows: z.number(),
  cols: z.number(),
  grid: z.array(z.array(TerminalCellSchema)),
  scrollback: z.array(z.array(TerminalCellSchema)),
  cursor: TerminalCursorSchema,
  title: z.string().optional(),
  // Per-row soft-wrap flags aligned 1:1 with `grid` / `scrollback`. `true` means
  // the row continued onto the next row (xterm's GRID_LINE_WRAPPED equivalent),
  // so the client can re-wrap the logical line on resize instead of freezing it
  // at the snapshot width. Snapshots without this metadata use verbatim per-row replay.
  gridWrapped: z.array(z.boolean()).optional(),
  scrollbackWrapped: z.array(z.boolean()).optional(),
});

export const ListTerminalsResponseSchema = z.object({
  type: z.literal("list_terminals_response"),
  payload: z.object({
    cwd: z.string().optional(),
    terminals: z.array(TerminalInfoSchema.partial({ cwd: true })),
    requestId: z.string(),
  }),
});

export const TerminalsChangedSchema = z.object({
  type: z.literal("terminals_changed"),
  payload: z.object({
    cwd: z.string(),
    terminals: z.array(TerminalInfoSchema.omit({ cwd: true })),
  }),
});

export const CreateTerminalResponseSchema = z.object({
  type: z.literal("create_terminal_response"),
  payload: z.object({
    terminal: TerminalInfoSchema.nullable(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const RenameTerminalResponseSchema = z.object({
  type: z.literal("terminal.rename.response"),
  payload: z.object({
    requestId: z.string(),
    success: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const SubscribeTerminalResponseSchema = z.object({
  type: z.literal("subscribe_terminal_response"),
  payload: z.union([
    z.object({
      terminalId: z.string(),
      slot: z.number().int().min(0).max(255),
      error: z.null(),
      requestId: z.string(),
    }),
    z.object({
      terminalId: z.string(),
      error: z.string(),
      requestId: z.string(),
    }),
  ]),
});

export const KillTerminalResponseSchema = z.object({
  type: z.literal("kill_terminal_response"),
  payload: z.object({
    terminalId: z.string(),
    success: z.boolean(),
    requestId: z.string(),
  }),
});

export const CaptureTerminalResponseSchema = z.object({
  type: z.literal("capture_terminal_response"),
  payload: z.object({
    terminalId: z.string(),
    lines: z.array(z.string()),
    totalLines: z.number().int().nonnegative(),
    requestId: z.string(),
  }),
});

export const TerminalStreamExitSchema = z.object({
  type: z.literal("terminal_stream_exit"),
  payload: z.object({
    terminalId: z.string(),
  }),
});

export const TerminalAttentionRequiredSchema = z.object({
  type: z.literal("terminal_attention_required"),
  payload: z.object({
    serverId: z.string().optional(),
    terminalId: z.string(),
    cwd: z.string(),
    workspaceId: z.string().optional(),
    reason: z.enum(["finished", "needs_input"]),
    timestamp: z.string(),
    title: z.string(),
    body: z.string(),
    shouldNotify: z.boolean(),
  }),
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

export type DaemonUpdateState = z.infer<typeof DaemonUpdateStateSchema>;
export type DaemonUpdateRefusal = z.infer<typeof DaemonUpdateRefusalSchema>;
export type DaemonUpdateProgressPhase = z.infer<typeof DaemonUpdateProgressPhaseSchema>;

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

export type DaemonUpdateInstallResponse = z.infer<typeof DaemonUpdateInstallResponseSchema>;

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

export type DaemonUpdateCheckAndInstallResponse = z.infer<
  typeof DaemonUpdateCheckAndInstallResponseSchema
>;

export const DaemonUpdateProgressMessageSchema = z.object({
  type: z.literal("daemon.update.progress"),
  payload: z.object({
    requestId: z.string(),
    phase: DaemonUpdateProgressPhaseSchema,
    downloadedBytes: z.number().int().nonnegative(),
    totalBytes: z.number().int().nonnegative(),
  }),
});

export type DaemonUpdateProgressMessage = z.infer<typeof DaemonUpdateProgressMessageSchema>;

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

export const SessionOutboundMessageSchema = z.discriminatedUnion("type", [
  AgentSkillsGetStatusResponseSchema,
  AgentSkillsReconcileResponseSchema,
  AgentSkillsUninstallResponseSchema,
  AgentSkillsSaveSelectionResponseSchema,
  StatusMessageSchema,
  PongMessageSchema,
  PushRegisterResponseSchema,
  PushUnregisterResponseSchema,
  RpcErrorMessageSchema,
  AgentUpdateMessageSchema,
  WorkspaceUpdateMessageSchema,
  WorkspaceLabelListResponseSchema,
  WorkspaceLabelUpdateSchema,
  WorkspaceLabelAssignmentSetResponseSchema,
  WorkspaceLabelUpdateResponseSchema,
  WorkspaceLabelDeleteResponseSchema,
  WorkspaceLabelDeleteInspectResponseSchema,
  ProjectUpdateMessageSchema,
  ProjectListResponseMessageSchema,
  ScriptStatusUpdateMessageSchema,
  WorkspaceSetupProgressMessageSchema,
  WorkspaceSetupStatusResponseMessageSchema,
  WorkspaceSetupRunResponseMessageSchema,
  AgentStreamMessageSchema,
  FetchAgentsResponseMessageSchema,
  FetchAgentHistoryResponseMessageSchema,
  FetchRecentProviderSessionsResponseMessageSchema,
  FetchWorkspacesResponseMessageSchema,
  ProjectDirectoryListResponseSchema,
  ProjectAddResponseSchema,
  ProjectCreateDirectoryResponseSchema,
  OpenProjectResponseMessageSchema,
  WorkspaceGithubSearchRepositoriesResponseSchema,
  ProjectGithubCloneResponseSchema,
  StartWorkspaceScriptResponseMessageSchema,
  WorkspaceScriptListResponseMessageSchema,
  WorkspaceScriptStartResponseMessageSchema,
  WorkspaceScriptStopResponseMessageSchema,
  WorkspaceScriptTunnelOpenResponseSchema,
  WorkspaceScriptTunnelCloseResponseSchema,
  ArchiveWorkspaceResponseMessageSchema,
  WorkspaceArchiveUndoResponseMessageSchema,
  FetchAgentResponseMessageSchema,
  FetchAgentTimelineResponseMessageSchema,
  AgentTimelineReplacementMessageSchema,
  AgentTimelineListPromptsResponseMessageSchema,
  AcpOnboardingPromptResponseMessageSchema,
  McpHubConfigGetResponseSchema,
  McpHubConfigSetResponseSchema,
  PiManageBackgroundTerminalResponseMessageSchema,
  ProviderSubagentListResponseMessageSchema,
  ProviderSubagentTimelineResponseMessageSchema,
  ProviderSubagentUpdateMessageSchema,
  SetAgentTimelineSubscriptionResponseMessageSchema,
  AgentAttentionRequiredMessageSchema,
  AgentForkContextResponseMessageSchema,
  CancelAgentResponseMessageSchema,
  ClearAgentAttentionResponseMessageSchema,
  WorkspaceCreateResponseSchema,
  WorkspaceClearAttentionResponseSchema,
  WorkspaceMarkUnreadResponseSchema,
  GetMessageDeliveryResponseSchema,
  SendAgentMessageResponseMessageSchema,
  DaemonGetStatusResponseSchema,
  DaemonGetPairingOfferResponseSchema,
  AccessStatusGetResponseSchema,
  AccessPolicySetResponseSchema,
  AccessAccountsListResponseSchema,
  AccessAccountsChangedSchema,
  AccessAccountUpdateResponseSchema,
  AccessAccountAvatarSetResponseSchema,
  AccessAccountAvatarGetResponseSchema,
  AccessAccountRevokeResponseSchema,
  AccessAccountUpsertExternalResponseSchema,
  AccessSessionEvictResponseSchema,
  AccessSessionSetScopeResponseSchema,
  AccessCredentialRevokeResponseSchema,
  AccessInvitationCreateResponseSchema,
  AccessInvitationListResponseSchema,
  AccessInvitationRevokeResponseSchema,
  HostsListResponseSchema,
  HostsChangedSchema,
  HostsAddResponseSchema,
  HostsUpdateResponseSchema,
  HostsRemoveResponseSchema,
  HostsRouteOpenResponseSchema,
  HostsRouteFrameSchema,
  HostsRouteClosedSchema,
  HostsLinkOpenResponseSchema,
  NetworkTunnelCreateTicketResponseSchema,
  TunnelProvidersListResponseSchema,
  TunnelExposuresListResponseSchema,
  TunnelExposureChangedSchema,
  TunnelExposureOpenResponseSchema,
  TunnelExposureCloseResponseSchema,
  McpServerGetStatusResponseSchema,
  McpServerStatusChangedSchema,
  McpServerConfigureResponseSchema,
  McpServerAccessListResponseSchema,
  McpServerAccessChangedSchema,
  McpServerTokensCreateResponseSchema,
  McpServerCredentialsRevokeResponseSchema,
  McpServerApprovalsDecideResponseSchema,
  McpServerApprovalCodesCreateResponseSchema,
  DaemonAuthPasswordSetResponseSchema,
  DaemonTailscaleSetResponseSchema,
  DaemonClientsListResponseSchema,
  DaemonClientsChangedSchema,
  DaemonConfigReloadResponseSchema,
  DiagnosticsResponseSchema,
  GetDaemonConfigResponseMessageSchema,
  SetDaemonConfigResponseMessageSchema,
  ReadProjectConfigResponseMessageSchema,
  WriteProjectConfigResponseMessageSchema,
  SetAgentModeResponseMessageSchema,
  SetAgentModelResponseMessageSchema,
  SetAgentThinkingResponseMessageSchema,
  SetAgentFeatureResponseMessageSchema,
  AgentProfileListResponseMessageSchema,
  AgentConfigApplyResponseMessageSchema,
  AgentHandoffResolveResponseMessageSchema,
  AgentDetachResponseMessageSchema,
  AgentRewindResponseMessageSchema,
  UpdateAgentResponseMessageSchema,
  ProjectRenameResponseSchema,
  ProjectIconSetResponseSchema,
  ProjectRemoveResponseSchema,
  WorkspacePinSetResponseSchema,
  WorkspaceRecoveryInspectResponseSchema,
  WorkspaceRecoveryRestoreResponseSchema,
  WaitForFinishResponseMessageSchema,
  AgentPermissionRequestMessageSchema,
  AgentPermissionResolvedMessageSchema,
  AgentPermissionRespondResultSchema,
  AgentDeletedMessageSchema,
  AgentArchivedMessageSchema,
  CloseItemsResponseSchema,
  CheckoutStatusResponseSchema,
  CheckoutStatusUpdateSchema,
  SubscribeCheckoutDiffResponseSchema,
  CheckoutDiffUpdateSchema,
  CheckoutCommitResponseSchema,
  CheckoutMergeResponseSchema,
  CheckoutMergeFromBaseResponseSchema,
  CheckoutPullResponseSchema,
  CheckoutPushResponseSchema,
  CheckoutRefreshResponseSchema,
  CheckoutDiscardChangesResponseSchema,
  CheckoutPrCreateResponseSchema,
  CheckoutPrMergeResponseSchema,
  CheckoutForgeSetAutoMergeResponseSchema,
  CheckoutCommitsListResponseSchema,
  CheckoutWorktreesListResponseSchema,
  CheckoutCommitFileDiffResponseSchema,
  CheckoutForgeGetCheckDetailsResponseSchema,
  CheckoutPrStatusResponseSchema,
  PullRequestTimelineResponseSchema,
  CheckoutSwitchBranchResponseSchema,
  CheckoutRenameBranchResponseSchema,
  StashSaveResponseSchema,
  StashPopResponseSchema,
  StashListResponseSchema,
  ValidateBranchResponseSchema,
  BranchSuggestionsResponseSchema,
  ForgeSearchResponseSchema,
  DirectorySuggestionsResponseSchema,
  BySpaceWorktreeListResponseSchema,
  BySpaceWorktreeArchiveResponseSchema,
  CreateBySpaceWorktreeResponseSchema,
  FileExplorerResponseSchema,
  FileSubscribeResponseSchema,
  FileUnsubscribeResponseSchema,
  FileWriteResponseSchema,
  FileEntryCreateResponseSchema,
  FileEntryRenameResponseSchema,
  FileEntryDuplicateResponseSchema,
  FileEntryDeleteResponseSchema,
  FileUpdateSchema,
  ProjectIconGetResponseSchema,
  FileDownloadTokenResponseSchema,
  FileUploadResponseSchema,
  ListProviderModelsResponseMessageSchema,
  ListProviderModesResponseMessageSchema,
  ListProviderFeaturesResponseMessageSchema,
  ListAvailableProvidersResponseSchema,
  GetProvidersSnapshotResponseMessageSchema,
  ProvidersSnapshotUpdateMessageSchema,
  RefreshProvidersSnapshotResponseMessageSchema,
  ProviderDiagnosticResponseMessageSchema,
  ProviderUsageListResponseMessageSchema,
  ProviderInstallationInspectResponseSchema,
  ProviderInstallationCheckResponseSchema,
  ProviderInstallationUpdateResponseSchema,
  ProviderInstallationGetUpdateResponseSchema,
  ProviderInstallationCancelUpdateResponseSchema,
  ListCommandsResponseSchema,
  ListTerminalsResponseSchema,
  TerminalsChangedSchema,
  CreateTerminalResponseSchema,
  RenameTerminalResponseSchema,
  TerminalShellDetectResponseSchema,
  SubscribeTerminalResponseSchema,
  KillTerminalResponseSchema,
  CaptureTerminalResponseSchema,
  TerminalStreamExitSchema,
  TerminalAttentionRequiredSchema,
  ScheduleCreateResponseSchema,
  ScheduleListResponseSchema,
  ScheduleInspectResponseSchema,
  ScheduleLogsResponseSchema,
  SchedulePauseResponseSchema,
  ScheduleResumeResponseSchema,
  ScheduleDeleteResponseSchema,
  ScheduleRunOnceResponseSchema,
  ScheduleUpdateResponseSchema,
  DaemonUpdateProgressMessageSchema,
  DaemonUpdateGetStateResponseSchema,
  DaemonUpdateCheckResponseSchema,
  DaemonUpdateInstallResponseSchema,
  DaemonUpdateCheckAndInstallResponseSchema,
  ChiefGetStatusResponseSchema,
  ChiefTriggerResponseSchema,
  ChiefInventoryListResponseSchema,
  ChiefInboxAckResponseSchema,
  ChiefInboxListResponseSchema,
  ChiefSessionListResponseSchema,
  ChiefSessionManageResponseSchema,
  ChiefStatusUpdateMessageSchema,
]);

export type SessionOutboundMessage = z.infer<typeof SessionOutboundMessageSchema>;

// Type exports for individual message types
export type StatusMessage = z.infer<typeof StatusMessageSchema>;
export type ServerInfoStatusPayload = z.infer<typeof ServerInfoStatusPayloadSchema>;
export type RpcErrorMessage = z.infer<typeof RpcErrorMessageSchema>;
export type AgentUpdateMessage = z.infer<typeof AgentUpdateMessageSchema>;
export type WorkspaceSetupProgressMessage = z.infer<typeof WorkspaceSetupProgressMessageSchema>;
export type WorkspaceSetupSnapshot = z.infer<typeof WorkspaceSetupSnapshotSchema>;
export type WorkspaceSetupStatusResponseMessage = z.infer<
  typeof WorkspaceSetupStatusResponseMessageSchema
>;
export type WorkspaceSetupRunResponseMessage = z.infer<
  typeof WorkspaceSetupRunResponseMessageSchema
>;
export type AgentStreamMessage = z.infer<typeof AgentStreamMessageSchema>;
export type ProjectCheckoutLitePayload = z.infer<typeof ProjectCheckoutLitePayloadSchema>;
export type ProjectPlacementPayload = z.infer<typeof ProjectPlacementPayloadSchema>;
export type WorkspaceStateBucket = z.infer<typeof WorkspaceStateBucketSchema>;
export type WorkspaceDescriptorPayload = z.infer<typeof WorkspaceDescriptorPayloadSchema>;
export type WorkspaceProjectDescriptorPayload = z.infer<
  typeof WorkspaceProjectDescriptorPayloadSchema
>;
export type ProjectListResponseMessage = z.infer<typeof ProjectListResponseMessageSchema>;
export type WorkspaceScriptLifecycle = z.infer<typeof WorkspaceScriptLifecycleSchema>;
export type WorkspaceScriptHealth = z.infer<typeof WorkspaceScriptHealthSchema>;
export type WorkspaceScriptPayload = z.infer<typeof WorkspaceScriptPayloadSchema>;
export type FetchAgentsResponseMessage = z.infer<typeof FetchAgentsResponseMessageSchema>;
export type FetchAgentHistoryResponseMessage = z.infer<
  typeof FetchAgentHistoryResponseMessageSchema
>;
export type FetchRecentProviderSessionsResponseMessage = z.infer<
  typeof FetchRecentProviderSessionsResponseMessageSchema
>;
export type FetchWorkspacesResponseMessage = z.infer<typeof FetchWorkspacesResponseMessageSchema>;
export type ProjectAddResponse = z.infer<typeof ProjectAddResponseSchema>;
export type ProjectCreateDirectoryResponse = z.infer<typeof ProjectCreateDirectoryResponseSchema>;
export type ScriptStatusUpdateMessage = z.infer<typeof ScriptStatusUpdateMessageSchema>;
export type OpenProjectResponseMessage = z.infer<typeof OpenProjectResponseMessageSchema>;
export type WorkspaceGithubSearchRepositoriesResponse = z.infer<
  typeof WorkspaceGithubSearchRepositoriesResponseSchema
>;
export type GithubRepository = z.infer<typeof GithubRepositorySchema>;
export type ProjectGithubCloneResponse = z.infer<typeof ProjectGithubCloneResponseSchema>;
export type StartWorkspaceScriptResponseMessage = z.infer<
  typeof StartWorkspaceScriptResponseMessageSchema
>;
export type WorkspaceScriptListRequest = z.infer<typeof WorkspaceScriptListRequestSchema>;
export type WorkspaceScriptStartRequest = z.infer<typeof WorkspaceScriptStartRequestSchema>;
export type WorkspaceScriptStopRequest = z.infer<typeof WorkspaceScriptStopRequestSchema>;
export type WorkspaceScriptTunnelOpenRequest = z.infer<
  typeof WorkspaceScriptTunnelOpenRequestSchema
>;
export type WorkspaceScriptTunnelCloseRequest = z.infer<
  typeof WorkspaceScriptTunnelCloseRequestSchema
>;
export type WorkspaceScriptListResponseMessage = z.infer<
  typeof WorkspaceScriptListResponseMessageSchema
>;
export type WorkspaceScriptStartResponseMessage = z.infer<
  typeof WorkspaceScriptStartResponseMessageSchema
>;
export type WorkspaceScriptStopResponseMessage = z.infer<
  typeof WorkspaceScriptStopResponseMessageSchema
>;
export type ArchiveWorkspaceResponseMessage = z.infer<typeof ArchiveWorkspaceResponseMessageSchema>;
export type FetchAgentResponseMessage = z.infer<typeof FetchAgentResponseMessageSchema>;
export type FetchAgentTimelineResponseMessage = z.infer<
  typeof FetchAgentTimelineResponseMessageSchema
>;
export type AgentTimelineListPromptsResponseMessage = z.infer<
  typeof AgentTimelineListPromptsResponseMessageSchema
>;
export type AgentForkContextResponseMessage = z.infer<typeof AgentForkContextResponseMessageSchema>;
export type CancelAgentResponseMessage = z.infer<typeof CancelAgentResponseMessageSchema>;
export type SendAgentMessageResponseMessage = z.infer<typeof SendAgentMessageResponseMessageSchema>;
export type SetAgentModeResponseMessage = z.infer<typeof SetAgentModeResponseMessageSchema>;
export type SetAgentModelResponseMessage = z.infer<typeof SetAgentModelResponseMessageSchema>;
export type SetAgentThinkingResponseMessage = z.infer<typeof SetAgentThinkingResponseMessageSchema>;
export type SetAgentFeatureResponseMessage = z.infer<typeof SetAgentFeatureResponseMessageSchema>;
export type AgentConfigApplyResponseMessage = z.infer<typeof AgentConfigApplyResponseMessageSchema>;
export type AgentHandoffResolveResponseMessage = z.infer<
  typeof AgentHandoffResolveResponseMessageSchema
>;
export type AgentDetachResponseMessage = z.infer<typeof AgentDetachResponseMessageSchema>;
export type AgentRewindResponseMessage = z.infer<typeof AgentRewindResponseMessageSchema>;
export type UpdateAgentResponseMessage = z.infer<typeof UpdateAgentResponseMessageSchema>;
export type ProjectRenameResponse = z.infer<typeof ProjectRenameResponseSchema>;
export type ProjectIconSetResponse = z.infer<typeof ProjectIconSetResponseSchema>;
export type ProjectRemoveResponse = z.infer<typeof ProjectRemoveResponseSchema>;
export type WorkspacePinSetResponse = z.infer<typeof WorkspacePinSetResponseSchema>;
export type WorkspacePinSetResponsePayload = z.infer<typeof WorkspacePinSetResponsePayloadSchema>;
export type WorkspaceRecoveryState = z.infer<typeof WorkspaceRecoveryStateSchema>;
export type WorkspaceRecoveryInspectResponse = z.infer<
  typeof WorkspaceRecoveryInspectResponseSchema
>;
export type WorkspaceRecoveryRestoreResponse = z.infer<
  typeof WorkspaceRecoveryRestoreResponseSchema
>;
export type WorkspaceCreateRequest = z.infer<typeof WorkspaceCreateRequestSchema>;
export type WorkspaceCreateResponse = z.infer<typeof WorkspaceCreateResponseSchema>;
export type ProjectRenameResponsePayload = z.infer<typeof ProjectRenameResponsePayloadSchema>;
export type ProjectRemoveResponsePayload = z.infer<typeof ProjectRemoveResponsePayloadSchema>;
export type WaitForFinishResponseMessage = z.infer<typeof WaitForFinishResponseMessageSchema>;
export type AgentPermissionRequestMessage = z.infer<typeof AgentPermissionRequestMessageSchema>;
export type AgentPermissionResolvedMessage = z.infer<typeof AgentPermissionResolvedMessageSchema>;
export type AgentDeletedMessage = z.infer<typeof AgentDeletedMessageSchema>;
export type ListProviderModelsResponseMessage = z.infer<
  typeof ListProviderModelsResponseMessageSchema
>;
export type ListProviderModesResponseMessage = z.infer<
  typeof ListProviderModesResponseMessageSchema
>;
export type ListProviderFeaturesResponseMessage = z.infer<
  typeof ListProviderFeaturesResponseMessageSchema
>;
export type ListAvailableProvidersResponse = z.infer<typeof ListAvailableProvidersResponseSchema>;
export type DaemonGetStatusResponse = z.infer<typeof DaemonGetStatusResponseSchema>;
export type DaemonGetPairingOfferResponse = z.infer<typeof DaemonGetPairingOfferResponseSchema>;
export type DaemonAuthPasswordSetResponse = z.infer<typeof DaemonAuthPasswordSetResponseSchema>;
export type DaemonTailscaleSetRequest = z.infer<typeof DaemonTailscaleSetRequestSchema>;
export type DaemonClientsListResponse = z.infer<typeof DaemonClientsListResponseSchema>;
export type DaemonClientsChanged = z.infer<typeof DaemonClientsChangedSchema>;
export type DaemonConfigReloadResponse = z.infer<typeof DaemonConfigReloadResponseSchema>;
export type DiagnosticsResponse = z.infer<typeof DiagnosticsResponseSchema>;
export type GetProvidersSnapshotResponseMessage = z.infer<
  typeof GetProvidersSnapshotResponseMessageSchema
>;
export type ProvidersSnapshotUpdateMessage = z.infer<typeof ProvidersSnapshotUpdateMessageSchema>;
export type RefreshProvidersSnapshotResponseMessage = z.infer<
  typeof RefreshProvidersSnapshotResponseMessageSchema
>;
export type ProviderDiagnosticResponseMessage = z.infer<
  typeof ProviderDiagnosticResponseMessageSchema
>;
export type ScheduleCreateResponse = z.infer<typeof ScheduleCreateResponseSchema>;
export type ScheduleListResponse = z.infer<typeof ScheduleListResponseSchema>;
export type ScheduleInspectResponse = z.infer<typeof ScheduleInspectResponseSchema>;
export type ScheduleLogsResponse = z.infer<typeof ScheduleLogsResponseSchema>;
export type SchedulePauseResponse = z.infer<typeof SchedulePauseResponseSchema>;
export type ScheduleResumeResponse = z.infer<typeof ScheduleResumeResponseSchema>;
export type ScheduleDeleteResponse = z.infer<typeof ScheduleDeleteResponseSchema>;
export type ScheduleRunOnceResponse = z.infer<typeof ScheduleRunOnceResponseSchema>;
export type ScheduleUpdateResponse = z.infer<typeof ScheduleUpdateResponseSchema>;

// Type exports for inbound message types
export type FetchAgentsRequestMessage = z.infer<typeof FetchAgentsRequestMessageSchema>;
export type FetchAgentHistoryRequestMessage = z.infer<typeof FetchAgentHistoryRequestMessageSchema>;
export type FetchRecentProviderSessionsRequestMessage = z.infer<
  typeof FetchRecentProviderSessionsRequestMessageSchema
>;
export type FetchWorkspacesRequestMessage = z.infer<typeof FetchWorkspacesRequestMessageSchema>;
export type ProjectListRequestMessage = z.infer<typeof ProjectListRequestMessageSchema>;
export type FetchAgentRequestMessage = z.infer<typeof FetchAgentRequestMessageSchema>;
export type AgentForkContextRequestMessage = z.infer<typeof AgentForkContextRequestMessageSchema>;
export type SendAgentMessageRequest = z.infer<typeof SendAgentMessageRequestSchema>;
export type WaitForFinishRequest = z.infer<typeof WaitForFinishRequestSchema>;
export type CreateAgentRequestMessage = z.infer<typeof CreateAgentRequestMessageSchema>;
export type AgentAttachment = z.infer<typeof AgentAttachmentSchema>;
export type ForgeChangeRequestAttachment = z.infer<typeof ForgeChangeRequestAttachmentSchema>;
export type ForgeIssueAttachment = z.infer<typeof ForgeIssueAttachmentSchema>;
export type UploadedFileAttachment = z.infer<typeof UploadedFileAttachmentSchema>;
export type FirstAgentContext = z.infer<typeof FirstAgentContextSchema>;
export type ReviewAttachment = z.infer<typeof ReviewAttachmentSchema>;
export type ListProviderModelsRequestMessage = z.infer<
  typeof ListProviderModelsRequestMessageSchema
>;
export type ListProviderModesRequestMessage = z.infer<typeof ListProviderModesRequestMessageSchema>;
export type ListProviderFeaturesRequestMessage = z.infer<
  typeof ListProviderFeaturesRequestMessageSchema
>;
export type ListAvailableProvidersRequestMessage = z.infer<
  typeof ListAvailableProvidersRequestMessageSchema
>;
export type GetProvidersSnapshotRequestMessage = z.infer<
  typeof GetProvidersSnapshotRequestMessageSchema
>;
export type RefreshProvidersSnapshotRequestMessage = z.infer<
  typeof RefreshProvidersSnapshotRequestMessageSchema
>;
export type ProviderUsageListRequestMessage = z.infer<typeof ProviderUsageListRequestMessageSchema>;

export type ProviderDiagnosticRequestMessage = z.infer<
  typeof ProviderDiagnosticRequestMessageSchema
>;
export type ScheduleCreateRequest = z.infer<typeof ScheduleCreateRequestSchema>;
export type ScheduleListRequest = z.infer<typeof ScheduleListRequestSchema>;
export type ScheduleInspectRequest = z.infer<typeof ScheduleInspectRequestSchema>;
export type ScheduleLogsRequest = z.infer<typeof ScheduleLogsRequestSchema>;
export type SchedulePauseRequest = z.infer<typeof SchedulePauseRequestSchema>;
export type ScheduleResumeRequest = z.infer<typeof ScheduleResumeRequestSchema>;
export type ScheduleDeleteRequest = z.infer<typeof ScheduleDeleteRequestSchema>;
export type ScheduleRunOnceRequest = z.infer<typeof ScheduleRunOnceRequestSchema>;
export type ScheduleUpdateRequest = z.infer<typeof ScheduleUpdateRequestSchema>;
export type ResumeAgentRequestMessage = z.infer<typeof ResumeAgentRequestMessageSchema>;
export type DeleteAgentRequestMessage = z.infer<typeof DeleteAgentRequestMessageSchema>;
export type UpdateAgentRequestMessage = z.infer<typeof UpdateAgentRequestMessageSchema>;
export type ProjectIconSource = z.infer<typeof ProjectIconSourceSchema>;
export type ProjectRenameRequest = z.infer<typeof ProjectRenameRequestSchema>;
export type ProjectIconSetRequest = z.infer<typeof ProjectIconSetRequestSchema>;
export type ProjectRemoveRequest = z.infer<typeof ProjectRemoveRequestSchema>;
export type WorkspacePinSetRequest = z.infer<typeof WorkspacePinSetRequestSchema>;
export type WorkspaceRecoveryInspectRequest = z.infer<typeof WorkspaceRecoveryInspectRequestSchema>;
export type WorkspaceRecoveryRestoreRequest = z.infer<typeof WorkspaceRecoveryRestoreRequestSchema>;
export type SetAgentModeRequestMessage = z.infer<typeof SetAgentModeRequestMessageSchema>;
export type SetAgentModelRequestMessage = z.infer<typeof SetAgentModelRequestMessageSchema>;
export type SetAgentThinkingRequestMessage = z.infer<typeof SetAgentThinkingRequestMessageSchema>;
export type SetAgentFeatureRequestMessage = z.infer<typeof SetAgentFeatureRequestMessageSchema>;
export type AgentConfigApplyRequestMessage = z.infer<typeof AgentConfigApplyRequestMessageSchema>;
export type AgentHandoffResolveRequestMessage = z.infer<
  typeof AgentHandoffResolveRequestMessageSchema
>;
export type AgentDetachRequestMessage = z.infer<typeof AgentDetachRequestMessageSchema>;
export type AgentPermissionResponseMessage = z.infer<typeof AgentPermissionResponseMessageSchema>;
export type CheckoutStatusRequest = z.infer<typeof CheckoutStatusRequestSchema>;
export type CheckoutStatusResponse = z.infer<typeof CheckoutStatusResponseSchema>;
export type CheckoutStatusUpdate = z.infer<typeof CheckoutStatusUpdateSchema>;
export type SubscribeCheckoutDiffRequest = z.infer<typeof SubscribeCheckoutDiffRequestSchema>;
export type UnsubscribeCheckoutDiffRequest = z.infer<typeof UnsubscribeCheckoutDiffRequestSchema>;
export type SubscribeCheckoutDiffResponse = z.infer<typeof SubscribeCheckoutDiffResponseSchema>;
export type CheckoutDiffUpdate = z.infer<typeof CheckoutDiffUpdateSchema>;
export type CheckoutCommitRequest = z.infer<typeof CheckoutCommitRequestSchema>;
export type CheckoutCommitResponse = z.infer<typeof CheckoutCommitResponseSchema>;
export type CheckoutMergeRequest = z.infer<typeof CheckoutMergeRequestSchema>;
export type CheckoutMergeResponse = z.infer<typeof CheckoutMergeResponseSchema>;
export type CheckoutMergeFromBaseRequest = z.infer<typeof CheckoutMergeFromBaseRequestSchema>;
export type CheckoutMergeFromBaseResponse = z.infer<typeof CheckoutMergeFromBaseResponseSchema>;
export type CheckoutPullRequest = z.infer<typeof CheckoutPullRequestSchema>;
export type CheckoutPullResponse = z.infer<typeof CheckoutPullResponseSchema>;
export type CheckoutPushRequest = z.infer<typeof CheckoutPushRequestSchema>;
export type CheckoutPushResponse = z.infer<typeof CheckoutPushResponseSchema>;
export type CheckoutRefreshRequest = z.infer<typeof CheckoutRefreshRequestSchema>;
export type CheckoutRefreshResponse = z.infer<typeof CheckoutRefreshResponseSchema>;
export type CheckoutDiscardChangesRequest = z.infer<typeof CheckoutDiscardChangesRequestSchema>;
export type CheckoutDiscardChangesResponse = z.infer<typeof CheckoutDiscardChangesResponseSchema>;
export type CheckoutCommitFile = z.infer<typeof CheckoutCommitFileSchema>;
export type CheckoutCommit = z.infer<typeof CheckoutCommitSchema>;
export type CheckoutCommitsListRequest = z.infer<typeof CheckoutCommitsListRequestSchema>;
export type CheckoutCommitsListResponse = z.infer<typeof CheckoutCommitsListResponseSchema>;
export type CheckoutWorktree = z.infer<typeof CheckoutWorktreeSchema>;
export type CheckoutWorktreesListRequest = z.infer<typeof CheckoutWorktreesListRequestSchema>;
export type CheckoutWorktreesListResponse = z.infer<typeof CheckoutWorktreesListResponseSchema>;
export type CheckoutCommitFileDiffRequest = z.infer<typeof CheckoutCommitFileDiffRequestSchema>;
export type CheckoutCommitFileDiffResponse = z.infer<typeof CheckoutCommitFileDiffResponseSchema>;
export type ParsedDiffFile = z.infer<typeof ParsedDiffFileSchema>;
export type CheckoutPrCreateRequest = z.infer<typeof CheckoutPrCreateRequestSchema>;
export type CheckoutPrCreateResponse = z.infer<typeof CheckoutPrCreateResponseSchema>;
export type CheckoutPrMergeRequest = z.infer<typeof CheckoutPrMergeRequestSchema>;
export type CheckoutPrMergeResponse = z.infer<typeof CheckoutPrMergeResponseSchema>;
export type CheckoutPrMergeMethod = z.infer<typeof CheckoutPrMergeRequestSchema>["mergeMethod"];
export type CheckoutForgeSetAutoMergeRequest = z.infer<
  typeof CheckoutForgeSetAutoMergeRequestSchema
>;
export type CheckoutForgeSetAutoMergeResponse = z.infer<
  typeof CheckoutForgeSetAutoMergeResponseSchema
>;
export type CheckoutForgeGetCheckDetailsRequest = z.infer<
  typeof CheckoutForgeGetCheckDetailsRequestSchema
>;
export type CheckoutCheckDetails = z.infer<typeof CheckoutCheckDetailsSchema>;
export type CheckoutGithubCheckDetails = z.infer<typeof CheckoutGithubCheckDetailsSchema>;
export type CheckoutPipeline = z.infer<typeof CheckoutPipelineSchema>;
export type CheckoutPipelineStage = z.infer<typeof CheckoutPipelineStageSchema>;
export type CheckoutPipelineJob = z.infer<typeof CheckoutPipelineJobSchema>;
export type CheckoutForgeGetCheckDetailsResponse = z.infer<
  typeof CheckoutForgeGetCheckDetailsResponseSchema
>;
export type PullRequestMergeable = z.infer<typeof CheckoutPrStatusSchema>["mergeable"];
export type CheckoutPrStatusRequest = z.infer<typeof CheckoutPrStatusRequestSchema>;
export type CheckoutPrStatusResponse = z.infer<typeof CheckoutPrStatusResponseSchema>;
export type PullRequestTimelineRequest = z.infer<typeof PullRequestTimelineRequestSchema>;
export type PullRequestTimelineItem = z.infer<typeof PullRequestTimelineItemSchema>;
export type PullRequestTimelineResponse = z.infer<typeof PullRequestTimelineResponseSchema>;
export type CheckoutSwitchBranchRequest = z.infer<typeof CheckoutSwitchBranchRequestSchema>;
export type CheckoutSwitchBranchResponse = z.infer<typeof CheckoutSwitchBranchResponseSchema>;
export type CheckoutRenameBranchRequest = z.infer<typeof CheckoutRenameBranchRequestSchema>;
export type CheckoutRenameBranchResponse = z.infer<typeof CheckoutRenameBranchResponseSchema>;
export type StashSaveRequest = z.infer<typeof StashSaveRequestSchema>;
export type StashSaveResponse = z.infer<typeof StashSaveResponseSchema>;
export type StashPopRequest = z.infer<typeof StashPopRequestSchema>;
export type StashPopResponse = z.infer<typeof StashPopResponseSchema>;
export type StashListRequest = z.infer<typeof StashListRequestSchema>;
export type StashListResponse = z.infer<typeof StashListResponseSchema>;
export type StashEntry = z.infer<typeof StashEntrySchema>;
export type ValidateBranchRequest = z.infer<typeof ValidateBranchRequestSchema>;
export type ValidateBranchResponse = z.infer<typeof ValidateBranchResponseSchema>;
export type BranchSuggestionsRequest = z.infer<typeof BranchSuggestionsRequestSchema>;
export type BranchSuggestionsResponse = z.infer<typeof BranchSuggestionsResponseSchema>;
export type ForgeSearchItem = z.infer<typeof ForgeSearchItemSchema>;
export type ForgeSearchKind = "issue" | "change_request";
export type ForgeSearchRequest = z.infer<typeof ForgeSearchRequestSchema>;
export type ForgeSearchResponse = z.infer<typeof ForgeSearchResponseSchema>;
export type ChangeRequestCheckoutSource = z.infer<typeof ChangeRequestCheckoutSourceSchema>;
export type CreateBySpaceWorktreeRequest = z.infer<typeof CreateBySpaceWorktreeRequestSchema>;
export type DirectorySuggestionsRequest = z.infer<typeof DirectorySuggestionsRequestSchema>;
export type DirectorySuggestionsResponse = z.infer<typeof DirectorySuggestionsResponseSchema>;
export type BySpaceWorktreeListRequest = z.infer<typeof BySpaceWorktreeListRequestSchema>;
export type BySpaceWorktreeListResponse = z.infer<typeof BySpaceWorktreeListResponseSchema>;
export type BySpaceWorktreeArchiveRequest = z.infer<typeof BySpaceWorktreeArchiveRequestSchema>;
export type BySpaceWorktreeArchiveResponse = z.infer<typeof BySpaceWorktreeArchiveResponseSchema>;
export type WorkspaceSetupStatusRequest = z.infer<typeof WorkspaceSetupStatusRequestSchema>;
export type WorkspaceSetupRunRequest = z.infer<typeof WorkspaceSetupRunRequestSchema>;
export type OpenProjectRequest = z.infer<typeof OpenProjectRequestSchema>;
export type ProjectAddRequest = z.infer<typeof ProjectAddRequestSchema>;
export type ProjectCreateDirectoryRequest = z.infer<typeof ProjectCreateDirectoryRequestSchema>;
export type ProjectCreateDirectoryErrorCode = z.infer<typeof ProjectCreateDirectoryErrorCodeSchema>;
export type WorkspaceGithubSearchRepositoriesRequest = z.infer<
  typeof WorkspaceGithubSearchRepositoriesRequestSchema
>;
export type ProjectGithubCloneRequest = z.infer<typeof ProjectGithubCloneRequestSchema>;
export type ProjectGithubCloneProtocol = z.infer<typeof ProjectGithubCloneProtocolSchema>;
export type ArchiveWorkspaceRequest = z.infer<typeof ArchiveWorkspaceRequestSchema>;
export type WorkspaceClearAttentionRequest = z.infer<typeof WorkspaceClearAttentionRequestSchema>;
export type WorkspaceMarkUnreadRequest = z.infer<typeof WorkspaceMarkUnreadRequestSchema>;
export type FileExplorerRequest = z.infer<typeof FileExplorerRequestSchema>;
export type FileExplorerResponse = z.infer<typeof FileExplorerResponseSchema>;
export type FileVersion = z.infer<typeof FileVersionSchema>;
export type FileSubscribeRequest = z.infer<typeof FileSubscribeRequestSchema>;
export type FileSubscribeResponse = z.infer<typeof FileSubscribeResponseSchema>;
export type FileUnsubscribeRequest = z.infer<typeof FileUnsubscribeRequestSchema>;
export type FileUnsubscribeResponse = z.infer<typeof FileUnsubscribeResponseSchema>;
export type FileWriteRequest = z.infer<typeof FileWriteRequestSchema>;
export type FileWriteResponse = z.infer<typeof FileWriteResponseSchema>;
export type FileEntryCreateRequest = z.infer<typeof FileEntryCreateRequestSchema>;
export type FileEntryCreateResponse = z.infer<typeof FileEntryCreateResponseSchema>;
export type FileEntryRenameRequest = z.infer<typeof FileEntryRenameRequestSchema>;
export type FileEntryRenameResponse = z.infer<typeof FileEntryRenameResponseSchema>;
export type FileEntryDuplicateRequest = z.infer<typeof FileEntryDuplicateRequestSchema>;
export type FileEntryDuplicateResponse = z.infer<typeof FileEntryDuplicateResponseSchema>;
export type FileEntryDeleteRequest = z.infer<typeof FileEntryDeleteRequestSchema>;
export type FileEntryDeleteResponse = z.infer<typeof FileEntryDeleteResponseSchema>;
export type FileWriteResult = z.infer<typeof FileWriteResultSchema>;
export type FileUpdate = z.infer<typeof FileUpdateSchema>;
export type ProjectIconGetRequest = z.infer<typeof ProjectIconGetRequestSchema>;
export type ProjectIconGetResponse = z.infer<typeof ProjectIconGetResponseSchema>;
export type ProjectIcon = z.infer<typeof ProjectIconSchema>;
export type FileDownloadTokenRequest = z.infer<typeof FileDownloadTokenRequestSchema>;
export type FileDownloadTokenResponse = z.infer<typeof FileDownloadTokenResponseSchema>;
export type FileUploadRequest = z.infer<typeof FileUploadRequestSchema>;
export type FileUploadResponse = z.infer<typeof FileUploadResponseSchema>;
export type RestartServerRequestMessage = z.infer<typeof RestartServerRequestMessageSchema>;
export type ShutdownServerRequestMessage = z.infer<typeof ShutdownServerRequestMessageSchema>;
export type ClearAgentAttentionMessage = z.infer<typeof ClearAgentAttentionMessageSchema>;
export type ClearAgentAttentionResponseMessage = z.infer<
  typeof ClearAgentAttentionResponseMessageSchema
>;
export type ConnectionHeartbeatMessage = z.infer<typeof ConnectionHeartbeatMessageSchema>;
export type ListCommandsRequest = z.infer<typeof ListCommandsRequestSchema>;
export type ListCommandsResponse = z.infer<typeof ListCommandsResponseSchema>;
export type RegisterPushTokenMessage = z.infer<typeof RegisterPushTokenMessageSchema>;
export type PushUnregisterRequest = z.infer<typeof PushUnregisterRequestSchema>;
export type PushUnregisterResponse = z.infer<typeof PushUnregisterResponseSchema>;

export type ChiefGetStatusRequest = z.infer<typeof ChiefGetStatusRequestSchema>;
export type ChiefGetStatusResponse = z.infer<typeof ChiefGetStatusResponseSchema>;
export type ChiefTriggerRequest = z.infer<typeof ChiefTriggerRequestSchema>;
export type ChiefTriggerResponse = z.infer<typeof ChiefTriggerResponseSchema>;
export type ChiefInventoryListRequest = z.infer<typeof ChiefInventoryListRequestSchema>;
export type ChiefInventoryListResponse = z.infer<typeof ChiefInventoryListResponseSchema>;
export type ChiefInboxAckRequest = z.infer<typeof ChiefInboxAckRequestSchema>;
export type ChiefInboxAckResponse = z.infer<typeof ChiefInboxAckResponseSchema>;
export type ChiefInboxListRequest = z.infer<typeof ChiefInboxListRequestSchema>;
export type ChiefSessionListRequest = z.infer<typeof ChiefSessionListRequestSchema>;
export type ChiefInboxListResponse = z.infer<typeof ChiefInboxListResponseSchema>;
export type ChiefSessionListResponse = z.infer<typeof ChiefSessionListResponseSchema>;
export type ChiefSessionManageRequest = z.infer<typeof ChiefSessionManageRequestSchema>;
export type ChiefSessionManageResponse = z.infer<typeof ChiefSessionManageResponseSchema>;
export type ChiefStatusUpdateMessage = z.infer<typeof ChiefStatusUpdateMessageSchema>;

// Terminal message types
export type ListTerminalsRequest = z.infer<typeof ListTerminalsRequestSchema>;
export type ListTerminalsResponse = z.infer<typeof ListTerminalsResponseSchema>;
export type SubscribeTerminalsRequest = z.infer<typeof SubscribeTerminalsRequestSchema>;
export type UnsubscribeTerminalsRequest = z.infer<typeof UnsubscribeTerminalsRequestSchema>;
export type TerminalsChanged = z.infer<typeof TerminalsChangedSchema>;
export type CreateTerminalRequest = z.infer<typeof CreateTerminalRequestSchema>;
export type CreateTerminalResponse = z.infer<typeof CreateTerminalResponseSchema>;
export type RenameTerminalRequest = z.infer<typeof RenameTerminalRequestSchema>;
export type RenameTerminalResponse = z.infer<typeof RenameTerminalResponseSchema>;
export type TerminalShellDetectRequest = z.infer<typeof TerminalShellDetectRequestSchema>;
export type TerminalShellDetectResponse = z.infer<typeof TerminalShellDetectResponseSchema>;
export type StartWorkspaceScriptRequest = z.infer<typeof StartWorkspaceScriptRequestSchema>;
export type StartWorkspaceScriptResponse = z.infer<
  typeof StartWorkspaceScriptResponseMessageSchema
>;
export type SubscribeTerminalRequest = z.infer<typeof SubscribeTerminalRequestSchema>;
export type SubscribeTerminalResponse = z.infer<typeof SubscribeTerminalResponseSchema>;
export type UnsubscribeTerminalRequest = z.infer<typeof UnsubscribeTerminalRequestSchema>;
export type TerminalInput = z.infer<typeof TerminalInputSchema>;
export type TerminalCell = z.infer<typeof TerminalCellSchema>;
export type TerminalCursorStyle = z.infer<typeof TerminalCursorStyleSchema>;
export type TerminalCursor = z.infer<typeof TerminalCursorSchema>;
export type TerminalState = z.infer<typeof TerminalStateSchema>;
export type CloseItemsRequest = z.infer<typeof CloseItemsRequestMessageSchema>;
export type CloseItemsResponse = z.infer<typeof CloseItemsResponseSchema>;
export type KillTerminalRequest = z.infer<typeof KillTerminalRequestSchema>;
export type KillTerminalResponse = z.infer<typeof KillTerminalResponseSchema>;
export type CaptureTerminalRequest = z.infer<typeof CaptureTerminalRequestSchema>;
export type CaptureTerminalResponse = z.infer<typeof CaptureTerminalResponseSchema>;
export type TerminalStreamExit = z.infer<typeof TerminalStreamExitSchema>;

// ============================================================================
// WebSocket Level Messages (wraps session messages)
// ============================================================================

// WebSocket-only messages (not session messages)
export const WSPingMessageSchema = z.object({
  type: z.literal("ping"),
});

export const WSPongMessageSchema = z.object({
  type: z.literal("pong"),
});

export const WSClientTypeSchema = z.enum(["mobile", "browser", "cli", "mcp"]);
export type WSClientType = z.infer<typeof WSClientTypeSchema>;

export const HelloAuthSchema = z.discriminatedUnion("kind", [
  z.object({ kind: z.literal("password"), password: z.string() }),
  z.object({ kind: z.literal("agentCredential"), token: z.string() }),
]);
export type HelloAuth = z.infer<typeof HelloAuthSchema>;

export const HelloClientPlatformSchema = z.enum([
  "macos",
  "linux",
  "windows",
  "ios",
  "android",
  "web",
  "unknown",
]);
export const HelloClientInfoSchema = z.object({
  name: z.string().max(128).optional(),
  platform: HelloClientPlatformSchema.optional(),
  appKind: z.string().max(32).optional(),
  osName: z.string().max(48).optional(),
  osVersion: z.string().max(48).optional(),
  deviceModel: z.string().max(96).optional(),
  browserName: z.string().max(48).optional(),
});
export type HelloClientInfo = z.infer<typeof HelloClientInfoSchema>;

export const HelloDeviceSchema = z.object({
  alg: z.literal("ed25519"),
  publicKeyB64: z.string(),
  label: z.string().max(128).optional(),
});
export type HelloDevice = z.infer<typeof HelloDeviceSchema>;

export const HelloCapabilitiesSchema = z
  .object({
    deviceAuth: z.boolean().optional(),
  })
  .passthrough();

export const WSHelloMessageSchema = z.object({
  type: z.literal("hello"),
  clientId: z.string().min(1),
  clientType: WSClientTypeSchema.optional().default("browser"),
  protocolVersion: z.number().int(),
  appVersion: z.string().optional(),
  clientInfo: HelloClientInfoSchema.optional(),
  auth: HelloAuthSchema.optional(),
  device: HelloDeviceSchema.optional(),
  capabilities: HelloCapabilitiesSchema.optional(),
  sessionPermissions: z.array(DaemonPermissionSchema).optional(),
  routed: z.boolean().optional(),
  hostLink: z.boolean().optional(),
  producer: z
    .object({ serverId: z.string().min(1).max(256), sourceId: z.string().min(1).max(1024) })
    .optional(),
});

export const KNOWN_HELLO_REJECTED_REASONS = [
  "password_required",
  "incorrect_password",
  "incompatible_protocol",
  "auth_required",
  "invalid_credential",
  "invalid_invite",
  "invite_expired",
  "account_revoked",
] as const;
export type KnownHelloRejectedReason = (typeof KNOWN_HELLO_REJECTED_REASONS)[number];

export const HELLO_REJECTED_ACTION_URL_MAX = 2048;
export const HELLO_REJECTED_ACTION_LABEL_MAX = 120;

export const HelloRejectedOpenUrlActionSchema = z.object({
  type: z.literal("open_url"),
  url: z.string().min(1).max(HELLO_REJECTED_ACTION_URL_MAX),
  label: z.string().min(1).max(HELLO_REJECTED_ACTION_LABEL_MAX).optional(),
});

export const HelloRejectedActionSchema = HelloRejectedOpenUrlActionSchema;

export type HelloRejectedOpenUrlAction = z.infer<typeof HelloRejectedOpenUrlActionSchema>;
export type HelloRejectedAction = z.infer<typeof HelloRejectedActionSchema>;

export const WSHelloRejectedMessageSchema = z.object({
  type: z.literal("hello.rejected"),
  reason: z.string().min(1),
  accepts: z.array(z.string().min(1)).optional(),
  message: z.string().optional(),
  action: HelloRejectedActionSchema.optional(),
});
export type WSHelloRejectedMessage = z.infer<typeof WSHelloRejectedMessageSchema>;

export const WSTunnelHelloMessageSchema = z.object({
  type: z.literal("tunnel_hello"),
  ticket: z.string().min(1),
});

export const WSTunnelReadyMessageSchema = z.object({
  type: z.literal("tunnel_ready"),
  maxFramePayloadBytes: z.number().int().positive(),
  initialStreamWindowBytes: z.number().int().positive(),
  initialConnectionWindowBytes: z.number().int().positive(),
});

export const WSTunnelErrorMessageSchema = z.object({
  type: z.literal("tunnel_error"),
  code: z.string().min(1),
  message: z.string(),
});

export const WSTunnelHandshakeResponseSchema = z.discriminatedUnion("type", [
  WSTunnelReadyMessageSchema,
  WSTunnelErrorMessageSchema,
]);

export const WSHelloChallengeMessageSchema = z.object({
  type: z.literal("hello.challenge"),
  nonce: z.string(),
  daemonPublicKeyB64: z.string(),
  serverId: z.string().optional(),
});
export type WSHelloChallengeMessage = z.infer<typeof WSHelloChallengeMessageSchema>;

export const WSHelloProofMessageSchema = z.object({
  type: z.literal("hello.proof"),
  alg: z.literal("ed25519"),
  signatureB64: z.string(),
});
export type WSHelloProofMessage = z.infer<typeof WSHelloProofMessageSchema>;

// Wrapped session message
export const WSSessionInboundSchema = z.object({
  type: z.literal("session"),
  message: SessionInboundMessageSchema,
});

export const WSSessionOutboundSchema = z.object({
  type: z.literal("session"),
  message: SessionOutboundMessageSchema,
});

// Complete WebSocket message schemas
export const WSInboundMessageSchema = z.discriminatedUnion("type", [
  WSPingMessageSchema,
  WSHelloMessageSchema,
  WSHelloProofMessageSchema,
  WSTunnelHelloMessageSchema,
  WSSessionInboundSchema,
]);

export const WSOutboundMessageSchema = z.discriminatedUnion("type", [
  WSPongMessageSchema,
  WSHelloChallengeMessageSchema,
  WSHelloRejectedMessageSchema,
  WSTunnelReadyMessageSchema,
  WSTunnelErrorMessageSchema,
  WSSessionOutboundSchema,
]);

export type WSInboundMessage = z.infer<typeof WSInboundMessageSchema>;
export type WSOutboundMessage = z.infer<typeof WSOutboundMessageSchema>;
export type WSHelloMessage = z.infer<typeof WSHelloMessageSchema>;

// ============================================================================
// Helper functions for message conversion
// ============================================================================

/**
 * Extract session message from WebSocket message
 * Returns null if message should be handled at WS level only
 */
export function extractSessionMessage(wsMsg: WSInboundMessage): SessionInboundMessage | null {
  if (wsMsg.type === "session") {
    return wsMsg.message;
  }
  // Ping is WS-level only.
  return null;
}

/**
 * Wrap session message in WebSocket envelope
 */
export function wrapSessionMessage(sessionMsg: SessionOutboundMessage): WSOutboundMessage {
  return {
    type: "session",
    message: sessionMsg,
  };
}

export function parseServerInfoStatusPayload(payload: unknown): ServerInfoStatusPayload | null {
  const parsed = ServerInfoStatusPayloadSchema.safeParse(payload);
  if (!parsed.success) {
    return null;
  }
  return parsed.data;
}
