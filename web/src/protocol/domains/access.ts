import { z } from "zod";
import type {
  AccessInvitationCreateRequest,
  AccessInvitationSummary,
  SessionScope,
} from "../generated/domains/access.gen.js";
import { DAEMON_PERMISSIONS, DaemonPermissionSchema } from "../daemon-permissions.js";
import type { DaemonPermission } from "../daemon-permissions.js";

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

export const SessionScopeSchema = z.object({
  projectIds: z.array(z.string().min(1)).optional(),
  workspaceIds: z.array(z.string().min(1)).optional(),
  pathPrefixes: z.array(z.string().min(1)).optional(),
});

export type { SessionScope };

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

export type { AccessInvitationSummary };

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

export type { AccessInvitationCreateRequest };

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
