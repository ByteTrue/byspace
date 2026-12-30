import { z } from "zod";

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
    providers: z.array(MutableStructuredGenerationProviderSchema).optional(),
    instructions: z.string().optional(),
  })
  .passthrough();

// A patch carries only the fields the user touched: the config view normalizes
// metadataGeneration.providers to [] after validation, and letting that default apply to a patch
// would wipe the provider list whenever the instructions sheet saved.
const MutableMetadataGenerationConfigPatchSchema = z
  .object({
    providers: z.array(MutableStructuredGenerationProviderSchema).optional(),
    instructions: z.string().optional(),
  })
  .passthrough();

export const AGENT_PROFILE_TIERS = ["fast", "standard", "strong"] as const;

export const AgentProfileTierSchema = z.enum(AGENT_PROFILE_TIERS);

export type {
  AgentSkillSelection,
  AgentSkillTargetId,
} from "../generated/domains/agent-messages.gen.js";
import type {
  AgentSkillSelection,
  AgentSkillTargetId,
} from "../generated/domains/agent-messages.gen.js";
import type { AgentProfileTier } from "../generated/domains/daemon-config.gen.js";
export type { AgentProfileTier };
import type {
  AgentProfile,
  ChiefConfig,
  ChiefConfigPatch,
  ChiefDreamConfig,
  ChiefHeartbeatConfig,
  ChiefTelegramConfig,
  DaemonPairingOffer,
  KeepAwakeLevel,
  MutableDaemonConfigPatch,
  RelayEndpoint,
  RelayEndpointState,
  RelayEndpointStatus,
} from "../generated/domains/daemon-messages.gen.js";
export type {
  AgentProfile,
  ChiefConfig,
  ChiefConfigPatch,
  ChiefDreamConfig,
  ChiefHeartbeatConfig,
  ChiefTelegramConfig,
  DaemonPairingOffer,
  KeepAwakeLevel,
  MutableDaemonConfigPatch,
  RelayEndpoint,
  RelayEndpointState,
  RelayEndpointStatus,
};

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

export const ChiefConfigPatchSchema = z
  .object({
    workspace: z.string().nullable().optional(),
    provider: ChiefProviderSchema.optional(),
    providerOptions: ChiefProviderOptionsSchema.nullable().optional(),
    model: z.string().nullable().optional(),
    thinkingOptionId: z.string().nullable().optional(),
    modeId: z.string().nullable().optional(),
    // Loose on purpose: an unknown zone, a negative window, or a mode the daemon rejects has to
    // reach daemon.config.set.request so the card can show the daemon's validation message.
    sessionTtlMinutes: z.number().optional(),
    timezone: z.string().optional(),
    timezoneMode: z.string().optional(),
    telegram: ChiefTelegramPatchConfigSchema.nullable().optional(),
    heartbeat: ChiefHeartbeatPatchConfigSchema.nullable().optional(),
    dream: ChiefDreamPatchConfigSchema.nullable().optional(),
  })
  .passthrough();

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

// Workspace callers can choose a launch bundle without reading host configuration.
export const AgentProfileListRequestMessageSchema = z.object({
  type: z.literal("agent.profile.list.request"),
  target: z.string().optional(),
  requestId: z.string(),
});

export const AgentProfileListResponseMessageSchema = z.object({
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

/** One endpoint's configuration plus its live outbound state. */
export const RelayEndpointStateSchema = RelayEndpointSchema.extend({
  status: RelayEndpointStatusSchema,
  lastError: z.string().nullable(),
  connectedSince: z.string().nullable(),
});

export const DaemonPairingOfferSchema = z.object({
  endpointId: z.string().min(1),
  label: z.string(),
  address: z.string().min(1),
  useTls: z.boolean(),
  url: z.string().min(1),
});

export const AgentSkillSelectionSchema = z.discriminatedUnion("mode", [
  z.object({ mode: z.literal("all") }).strict(),
  z.object({ mode: z.literal("custom"), skills: z.array(z.string()) }).strict(),
]);

/**
 * Agent homes a selection may target. `agents` is `~/.agents/skills`, which Codex
 * and Pi also read as a skill root; `claude` is `~/.claude/skills`. Both are
 * always advertised by a daemon that supports picking them.
 */
export const AGENT_SKILL_TARGET_IDS = ["agents", "claude"] as const;

export const AgentSkillTargetIdSchema = z.enum(AGENT_SKILL_TARGET_IDS);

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

export const CodexSetupSchema = z.object({
  serverId: z.string(),
  provider: z.string(),
  generation: z.string(),
  revision: z.string(),
  present: z.boolean(),
  mode: z.enum(["default", "managed", "custom"]),
  path: z.string(),
  share: z.boolean(),
  source: z.enum(["cli_login", "api_key"]),
  baseUrl: z.string(),
  variables: z.record(z.string(), z.string()),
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
    providers: z.record(z.string(), MutableDaemonProviderConfigSchema).optional(),
    metadataGeneration: MutableMetadataGenerationConfigSchema.optional(),
    autoArchiveAfterMerge: z.boolean().default(false),
    // Flat on the wire; the daemon nests it under `agents` on disk. Required:
    // the daemon always sends it, defaulting to true, so a view without the key
    // is a malformed config rather than a daemon that predates the setting.
    idleRuntimeCleanup: z.boolean(),
    resumeOnStartup: z.boolean(),
    resumePrompt: z.string().min(1),
    terminalAgentHooks: TerminalAgentHookSettingsSchema.optional(),
    appendSystemPrompt: z.string().default(""),
    // Path of the shell the daemon spawns for new terminals. Absent (or null,
    // after a client patch clears it) means auto: $SHELL / ComSpec, the
    // pre-config behavior.
    terminalDefaultShell: z.string().min(1).nullish(),
    providerRevision: z.string().optional(),
    providerBases: z.array(z.string()).optional(),
    codexSetups: z
      .record(
        z.string(),
        CodexSetupSchema.extend({ login: z.string().optional(), managed: z.string().optional() }),
      )
      .optional(),
    providerCredentials: z
      .record(
        z.string(),
        z.object({
          serverId: z.string(),
          provider: z.string(),
          required: z.boolean(),
          generation: z.string(),
          revision: z.string(),
          present: z.boolean(),
        }),
      )
      .optional(),
    providerOrder: z.array(z.string().min(1)).optional(),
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
    resumeOnStartup: z.boolean().optional(),
    resumePrompt: z.string().min(1).optional(),
    terminalAgentHooks: TerminalAgentHookSettingsSchema.optional(),
    appendSystemPrompt: z.string().optional(),
    terminalDefaultShell: z.string().min(1).nullish(),
    providerOrder: z.array(z.string().min(1)).optional(),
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

type MutableDaemonConfigWire = z.infer<typeof MutableDaemonConfigSchema>;
type MutableMetadataGenerationWire = NonNullable<MutableDaemonConfigWire["metadataGeneration"]>;
type MutableMetadataGenerationConfig = MutableMetadataGenerationWire & {
  providers: NonNullable<MutableMetadataGenerationWire["providers"]>;
};
export type MutableDaemonConfig = MutableDaemonConfigWire & {
  providers: NonNullable<MutableDaemonConfigWire["providers"]>;
  metadataGeneration: MutableMetadataGenerationConfig;
};
