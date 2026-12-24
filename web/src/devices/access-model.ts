import type { AccessAccountEntry, AccessStatusPayload } from "@/daemon/daemon-connection";
import type { DaemonPermission } from "@/protocol/daemon-permissions";
import type { AccessInvitationSummary, DaemonSessionSummary } from "@/protocol/messages";
import { describeInviteExpiry, type InviteExpiry } from "./invite-form-model";

export type AccountRole = "owner" | "collaborator";
export { describeInviteExpiry };
export type { InviteExpiry };

const BUILT_IN_OWNER_ID = "owner";

export type LiveClients =
  | { status: "ready"; sessions: readonly DaemonSessionSummary[] }
  | { status: "loading" }
  | { status: "error"; message: string }
  | { status: "unavailable"; reason: "unsupported" | "forbidden" };

export interface AccessSnapshot {
  policy: Pick<AccessStatusPayload["policy"], "mode" | "relayRequiresAuth">;
  currentAccount: AccessStatusPayload["currentAccount"];
  accounts: readonly AccessAccountEntry[];
  invitations?: readonly AccessInvitationSummary[];
}

export type DeviceKeyState =
  | { status: "loading" }
  | { status: "ready"; publicKeyB64: string | null };

export interface DevicesScreenInput {
  daemonAccounts: boolean;
  serverPermissions: readonly DaemonPermission[] | undefined;
  access: AccessSnapshot | null;
  clients: LiveClients;
  deviceKey: DeviceKeyState;
  nowMs: number;
}

export type DevicePresence = "online" | "offline" | "unknown";

export interface DeviceView {
  credentialId: string;
  label: string;
  lastUsedAt: string;
  isThisDevice: boolean;
  presence: DevicePresence;
  canRevoke: boolean;
}

export interface AccountView {
  id: string;
  label: string;
  avatarRevision: string | null;
  role: AccountRole;
  devices: DeviceView[];
  onlineCount: number;
  canAddDevice: boolean;
  canRevokeAccount: boolean;
}

export interface InvitationView {
  id: string;
  label: string | null;
  role: AccountRole;
  expiresInMs: number;
  canRevoke: boolean;
}

export interface AccessImpact {
  clientsStatus: "loading" | "ready" | "error";
  staysConnected: DaemonSessionSummary[];
  disconnects: DaemonSessionSummary[];
}

export type DevicesScreenModel =
  | { mode: "legacy" }
  | { mode: "collaborator"; yourAccount: AccountView }
  | {
      mode: "owner_open";
      yourAccount: AccountView | null;
      sharedAccounts: AccountView[];
      pendingInvitations: InvitationView[];
      enableImpact: AccessImpact;
      relayUpgradeImpact: AccessImpact | null;
      otherConnections: DaemonSessionSummary[] | null;
    }
  | {
      mode: "owner_protected";
      relayRequiresAuth: boolean;
      yourAccount: AccountView;
      sharedAccounts: AccountView[];
      pendingInvitations: InvitationView[];
      otherConnections: DaemonSessionSummary[];
    };

export function canManageAccess(permissions: readonly DaemonPermission[] | undefined): boolean {
  return permissions === undefined || permissions.includes("access.manage");
}

export function canManageDaemon(permissions: readonly DaemonPermission[] | undefined): boolean {
  return permissions === undefined || permissions.includes("daemon.manage");
}

export function partitionSessions(sessions: readonly DaemonSessionSummary[]): {
  hostLinks: DaemonSessionSummary[];
  clients: DaemonSessionSummary[];
} {
  const hostLinks: DaemonSessionSummary[] = [];
  const clients: DaemonSessionSummary[] = [];
  for (const session of sessions) {
    (session.servesHostLink === true ? hostLinks : clients).push(session);
  }
  return { hostLinks, clients };
}

export function buildDevicesScreenModel(input: DevicesScreenInput): DevicesScreenModel | null {
  if (!input.daemonAccounts) {
    return { mode: "legacy" };
  }
  if (input.access === null) {
    return null;
  }
  const context = { ...input, access: input.access };
  const yourAccount = buildYourAccount(context);
  if (!canManageAccess(input.serverPermissions)) {
    return { mode: "collaborator", yourAccount };
  }
  const { policy, currentAccount, accounts } = context.access;
  const sharedAccounts = accounts
    .filter((entry) => entry.id !== currentAccount.id && !entry.service)
    .map((entry) => buildAccountView(entry, roleOfEntry(entry), context));
  const pendingInvitations = buildPendingInvitations(context, [yourAccount, ...sharedAccounts]);
  if (policy.mode === "open") {
    const impact = buildAccessImpact(input.clients);
    const cards = [yourAccount, ...sharedAccounts];
    return {
      mode: "owner_open",
      otherConnections: cards.some((card) => card.devices.length > 0)
        ? buildOtherConnections(context, cards)
        : null,
      yourAccount: policy.relayRequiresAuth || yourAccount.devices.length > 0 ? yourAccount : null,
      sharedAccounts,
      pendingInvitations,
      enableImpact: impact,
      relayUpgradeImpact: policy.relayRequiresAuth ? null : overRelay(impact),
    };
  }
  return {
    mode: "owner_protected",
    relayRequiresAuth: policy.relayRequiresAuth,
    yourAccount,
    sharedAccounts,
    pendingInvitations,
    otherConnections: buildOtherConnections(context, [yourAccount, ...sharedAccounts]),
  };
}

type Context = DevicesScreenInput & { access: AccessSnapshot };
type AccessCredentialView = NonNullable<AccessAccountEntry["credentials"]>[number];

function mayChangeAccount(context: Context, accountId: string): boolean {
  return accountId !== BUILT_IN_OWNER_ID || context.access.currentAccount.id === BUILT_IN_OWNER_ID;
}

function holdsAllOf(entry: AccessAccountEntry, context: Context): boolean {
  const held = context.serverPermissions;
  if (held === undefined || entry.id === context.access.currentAccount.id) return true;
  return (entry.permissions ?? []).every((permission) => held.includes(permission));
}

function roleOfEntry(entry: Pick<AccessAccountEntry, "id" | "permissions">): AccountRole {
  return entry.id === BUILT_IN_OWNER_ID || entry.permissions?.includes("access.manage")
    ? "owner"
    : "collaborator";
}

function buildYourAccount(context: Context): AccountView {
  const { currentAccount, accounts } = context.access;
  const listed = accounts.find((entry) => entry.id === currentAccount.id);
  const entry: AccessAccountEntry = {
    ...currentAccount,
    label: listed?.label ?? currentAccount.label,
    avatarRevision: listed ? listed.avatarRevision : currentAccount.avatarRevision,
    permissions: [...currentAccount.permissions],
    ...(listed?.credentials !== undefined ? { credentials: listed.credentials } : {}),
  };
  return buildAccountView(entry, roleOfEntry(entry), context);
}

function buildAccountView(
  entry: AccessAccountEntry,
  role: AccountRole,
  context: Context,
): AccountView {
  const isCurrentAccount = entry.id === context.access.currentAccount.id;
  const devices = (entry.credentials ?? [])
    .filter((credential) => credential.revokedAt === null)
    .map((credential) => buildDeviceView(credential, entry.id, context))
    .sort(compareDevices);
  return {
    id: entry.id,
    label: entry.label,
    avatarRevision: entry.avatarRevision,
    role,
    devices,
    onlineCount: devices.filter((device) => device.presence === "online").length,
    canAddDevice:
      !isCurrentAccount && mayChangeAccount(context, entry.id) && holdsAllOf(entry, context),
    canRevokeAccount:
      !isCurrentAccount && entry.id !== BUILT_IN_OWNER_ID && mayChangeAccount(context, entry.id),
  };
}

function buildDeviceView(
  credential: AccessCredentialView,
  accountId: string,
  context: Context,
): DeviceView {
  const { clients, deviceKey } = context;
  const sessions = clients.status === "ready" ? clients.sessions : null;
  const liveSession = sessions?.find((session) => session.credentialId === credential.id);
  const keyMatches =
    deviceKey.status === "ready" &&
    deviceKey.publicKeyB64 !== null &&
    credential.publicKeyB64 === deviceKey.publicKeyB64;
  const isThisDevice = keyMatches || liveSession?.isCurrentSession === true;
  const isConnected = (liveSession !== undefined && liveSession.socketCount > 0) || isThisDevice;
  let presence: DevicePresence = "unknown";
  if (isConnected) presence = "online";
  else if (sessions !== null) presence = "offline";
  return {
    credentialId: credential.id,
    label: credential.label,
    lastUsedAt: credential.lastUsedAt,
    isThisDevice,
    presence,
    canRevoke:
      deviceKey.status === "ready" && !isThisDevice && mayChangeAccount(context, accountId),
  };
}

function compareDevices(a: DeviceView, b: DeviceView): number {
  if (a.isThisDevice !== b.isThisDevice) {
    return a.isThisDevice ? -1 : 1;
  }
  const aOnline = a.presence === "online";
  if (aOnline !== (b.presence === "online")) {
    return aOnline ? -1 : 1;
  }
  return Date.parse(b.lastUsedAt) - Date.parse(a.lastUsedAt);
}

function buildPendingInvitations(
  context: Context,
  accounts: readonly AccountView[],
): InvitationView[] {
  return (context.access.invitations ?? [])
    .map((invitation) => ({
      invitation,
      expiresInMs: Date.parse(invitation.expiresAt) - context.nowMs,
    }))
    .filter(({ expiresInMs }) => expiresInMs > 0)
    .sort((a, b) => a.expiresInMs - b.expiresInMs)
    .map(({ invitation, expiresInMs }) => {
      const target = accounts.find((account) => account.id === invitation.targetAccountId);
      return {
        id: invitation.id,
        label: invitation.targetLabel ?? target?.label ?? null,
        role: roleOfInvitation(invitation, target),
        expiresInMs,
        canRevoke:
          invitation.targetAccountId === null ||
          mayChangeAccount(context, invitation.targetAccountId),
      };
    });
}

function roleOfInvitation(
  invitation: AccessInvitationSummary,
  target: AccountView | undefined,
): AccountRole {
  if (invitation.targetPermissions) {
    return invitation.targetPermissions.includes("access.manage") ? "owner" : "collaborator";
  }
  return target?.role ?? "collaborator";
}

function buildOtherConnections(
  context: Context,
  cards: readonly AccountView[],
): DaemonSessionSummary[] {
  if (context.clients.status !== "ready") return [];
  const onCards = new Set(
    cards.flatMap((card) => card.devices.map((device) => device.credentialId)),
  );
  return partitionSessions(context.clients.sessions).clients.filter(
    (session) => session.credentialId == null || !onCards.has(session.credentialId),
  );
}

export function buildAccessImpact(clients: LiveClients): AccessImpact {
  const impact: AccessImpact = {
    clientsStatus:
      clients.status === "ready" || clients.status === "loading" ? clients.status : "error",
    staysConnected: [],
    disconnects: [],
  };
  if (clients.status !== "ready") return impact;
  for (const session of clients.sessions) {
    const disconnects = session.authMethod === "unprotected" && !session.isCurrentSession;
    (disconnects ? impact.disconnects : impact.staysConnected).push(session);
  }
  return impact;
}

function overRelay(impact: AccessImpact): AccessImpact {
  const relayed = (session: DaemonSessionSummary) => session.transport === "relay";
  return {
    clientsStatus: impact.clientsStatus,
    staysConnected: impact.staysConnected.filter(relayed),
    disconnects: impact.disconnects.filter(relayed),
  };
}
