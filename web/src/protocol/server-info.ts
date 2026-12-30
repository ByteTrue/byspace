import { z } from "zod";
import { DaemonPermissionSchema } from "./daemon-permissions.js";

export const ServerInfoStatusPayloadSchema = z
  .object({
    status: z.literal("server_info"),
    serverId: z.string().regex(/\S/),
    // Display metadata is best effort; it must not decide handshake admission.
    hostname: z.unknown().optional(),
    version: z.unknown().optional(),
    // Best-effort machine kind detected by the daemon (e.g. "laptop", "mini", "cloud").
    // The UI maps unknown machine kinds to its generic icon.
    machineKind: z.unknown().optional(),
    // VAPID application server public key (base64url, uncompressed P-256 point).
    // Only meaningful when features.webPush is true.
    webPushPublicKey: z.string().regex(/\S/).optional(),
    protocolVersion: z.number().int().optional(),
    permissions: z.array(DaemonPermissionSchema).optional(),
    scopeChanged: z.boolean().optional(),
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
    // Runtime-state capabilities only. The app and daemon ship together, so
    // always-on capabilities are unconditional and have no wire flags.
    features: z
      .object({
        // Gates browser push: clients only subscribe when this is true and
        // webPushPublicKey is present. False when the daemon has no VAPID keys.
        webPush: z.boolean().optional(),
        daemonPasswordManagement: z.boolean().optional(),
        daemonAccounts: z.boolean().optional(),
        piToolRestrictions: z.boolean().optional(),
      })
      .optional(),
  })
  .passthrough();

function displayString(value: unknown): string | null {
  if (typeof value !== "string") return null;
  return value.trim() || null;
}

export function parseServerInfoStatusPayload(payload: unknown) {
  const parsed = ServerInfoStatusPayloadSchema.safeParse(payload);
  if (!parsed.success) return null;
  const { serverId, hostname, version, machineKind, webPushPublicKey, ...rest } = parsed.data;
  return {
    ...rest,
    serverId: serverId.trim(),
    hostname: displayString(hostname),
    version: displayString(version),
    ...(machineKind !== undefined ? { machineKind: displayString(machineKind) } : {}),
    ...(webPushPublicKey !== undefined ? { webPushPublicKey: webPushPublicKey.trim() } : {}),
  };
}

export type ServerInfoStatusPayload = NonNullable<ReturnType<typeof parseServerInfoStatusPayload>>;
