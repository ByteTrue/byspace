import { z } from "zod";
import { DaemonPermissionSchema } from "../daemon-permissions.js";
import type { DaemonPermission } from "../daemon-permissions.js";
import { TunnelExposureStateSchema, TunnelStabilitySchema } from "../tunnels.js";

// ---------------------------------------------------------------------------
// Mutable daemon config schemas (shared between server store and client)
// ---------------------------------------------------------------------------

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
