import type { AccessInvitationCreateRequest, AccessPermissionPreset } from "@/protocol/messages";
import { ACCESS_PERMISSION_PRESETS } from "@/protocol/messages";
import { composeInviteLinks, type DirectEndpoint } from "@/protocol/invite-links";

export type InviteAudience = "self" | "other";
export type InviteRole = AccessPermissionPreset;
export type InviteConnection = "relay" | "direct" | "tailscale";
export type InviteNameError = "required" | "tooLong";

export const INVITE_EXPIRES_IN_MS = 10 * 60_000;
export const MAX_NAME_LENGTH = 128;
const CONNECTION_ORDER: readonly InviteConnection[] = ["relay", "direct", "tailscale"];

export interface InviteAdmission {
  protectionOff: boolean;
  relayRequiresAuth: boolean;
  passwordConfigured: boolean;
}

export interface InviteEndpoints {
  admission: InviteAdmission | null;
  relayPairingUrl: string | null;
  canEnableRelay: boolean;
  directEndpoints: DirectEndpoint[];
  tailscaleEndpoint: DirectEndpoint | null;
}

export interface InviteTargetAccount {
  id: string;
  label: string;
  role: InviteRole;
}

export interface InviteFormSeed {
  currentAccountId: string | null;
  targetAccount: InviteTargetAccount | null;
  endpoints: InviteEndpoints | null;
}

export type InviteCreateRequest = Omit<AccessInvitationCreateRequest, "type" | "requestId">;

export interface InviteFormDeps {
  createInvitation(
    request: InviteCreateRequest,
  ): Promise<{ token: string; invitation: { createdAt: string; expiresAt: string } }>;
  now?(): number;
}

export type InviteSubmitError = { kind: "failed"; message: string } | { kind: "noLink" };

interface InviteFormFields {
  loading: boolean;
  audience: InviteAudience;
  name: string;
  role: InviteRole;
  connection: InviteConnection | null;
  connections: InviteConnection[];
  connectionLost: InviteConnection | null;
  relayIsOff: boolean;
  showAudience: boolean;
  showNameAndRole: boolean;
  recipient: string | null;
  nameError: InviteNameError | null;
  submitError: InviteSubmitError | null;
  openRouteWarning: boolean;
  canSubmit: boolean;
}

export type InviteFormState =
  | (InviteFormFields & { step: "form" | "creating" })
  | (InviteFormFields & {
      step: "share";
      link: string;
      linkKind: InviteLinkKind;
      expiry: InviteExpiry;
      expired: boolean;
    });

export interface InviteFormModel {
  getState(): InviteFormState;
  subscribe(listener: () => void): () => void;
  applyCurrentAccount(accountId: string | null): void;
  applyEndpoints(endpoints: InviteEndpoints | null): void;
  setAudience(audience: InviteAudience): void;
  setName(name: string): void;
  setRole(role: InviteRole): void;
  setConnection(connection: InviteConnection): void;
  submit(): Promise<void>;
  refresh(): void;
  startOver(): void;
}

interface Submitted {
  audience: InviteAudience;
  name: string;
  role: InviteRole;
  connection: InviteConnection;
  recipient: string | null;
}

type Phase =
  | { step: "form" }
  | { step: "creating"; submitted: Submitted }
  | {
      step: "share";
      submitted: Submitted;
      link: ShareableLink;
      expiresAtMs: number;
    };

interface Inputs {
  audience: InviteAudience;
  name: string;
  role: InviteRole;
  connectionChoice: InviteConnection | null;
  shownConnection: InviteConnection | null;
  currentAccountId: string | null;
  endpoints: InviteEndpoints | null;
  phase: Phase;
  nameError: InviteNameError | null;
  submitError: InviteSubmitError | null;
}

export type InviteLinkKind = "open" | "paste";

interface ShareableLink {
  url: string;
  kind: InviteLinkKind;
}

type Links = Record<InviteConnection, ShareableLink | undefined>;

function linksFor(token: string, endpoints: InviteEndpoints): Links {
  const compose = (relayPairingUrl: string | null, directEndpoint: DirectEndpoint | null) =>
    composeInviteLinks({ token, relayPairingUrl, directEndpoint });
  const relay = compose(endpoints.relayPairingUrl, null);
  const firstDirect = endpoints.directEndpoints
    .map((endpoint) => compose(null, endpoint).direct)
    .find((link) => link !== undefined);
  const paste = (url: string | undefined): ShareableLink | undefined =>
    url === undefined ? undefined : { url, kind: "paste" };
  return {
    relay: relay.app === undefined ? undefined : { url: relay.app, kind: "open" },
    direct: paste(firstDirect),
    tailscale: paste(compose(null, endpoints.tailscaleEndpoint).direct),
  };
}

interface Connections {
  offered: InviteConnection[];
  ready: InviteConnection[];
}

function availableConnections(endpoints: InviteEndpoints | null): Connections {
  if (endpoints === null) return { offered: [], ready: [] };
  const links = linksFor("probe", endpoints);
  const ready = CONNECTION_ORDER.filter((connection) => links[connection] !== undefined);
  const offered = CONNECTION_ORDER.filter(
    (connection) =>
      ready.includes(connection) || (connection === "relay" && endpoints.canEnableRelay),
  );
  return { offered, ready };
}

function letsUninvitedIn(
  admission: InviteAdmission | null,
  connection: InviteConnection | null,
  isCollaboratorInvite: boolean,
): boolean {
  if (!isCollaboratorInvite || connection === null || admission === null) return false;
  if (!admission.protectionOff || admission.passwordConfigured) return false;
  return !(connection === "relay" && admission.relayRequiresAuth);
}

function recipientRole(
  targetAccount: InviteTargetAccount | null,
  asksWho: boolean,
  pickedRole: InviteRole,
): InviteRole | null {
  if (targetAccount) return targetAccount.role;
  return asksWho ? pickedRole : null;
}

function validateName(name: string): InviteNameError | null {
  const trimmed = name.trim();
  if (trimmed.length === 0) return "required";
  if (trimmed.length > MAX_NAME_LENGTH) return "tooLong";
  return null;
}

function sameEndpoints(a: InviteEndpoints | null, b: InviteEndpoints | null): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

function sameExpiry(a: InviteExpiry, b: InviteExpiry): boolean {
  return a.unit === b.unit && a.count === b.count;
}

export interface InviteExpiry {
  unit: "minutes" | "hours" | "days";
  count: number;
}

export function describeInviteExpiry(remainingMs: number): InviteExpiry {
  const minute = 60_000;
  const hour = 60 * minute;
  const day = 24 * hour;
  const minutes = Math.max(1, Math.ceil(remainingMs / minute));
  if (minutes < 60) {
    return { unit: "minutes", count: minutes };
  }
  if (remainingMs < day) {
    return { unit: "hours", count: Math.max(1, Math.floor(remainingMs / hour)) };
  }
  return { unit: "days", count: Math.floor(remainingMs / day) };
}

function messageOf(error: unknown): string {
  if (error instanceof Error) return error.message;
  return typeof error === "string" ? error : String(error);
}

export function openInviteForm(seed: InviteFormSeed, deps: InviteFormDeps): InviteFormModel {
  const now = deps.now ?? Date.now;
  const listeners = new Set<() => void>();
  const { targetAccount } = seed;
  let inputs: Inputs = {
    audience: "self",
    name: "",
    role: "collaborator",
    connectionChoice: null,
    shownConnection: null,
    currentAccountId: seed.currentAccountId,
    endpoints: seed.endpoints,
    phase: { step: "form" },
    nameError: null,
    submitError: null,
  };

  function resolveConnection(
    current: Inputs,
    { offered, ready }: Connections,
  ): { connection: InviteConnection | null; lost: InviteConnection | null } {
    if (current.connectionChoice && offered.includes(current.connectionChoice)) {
      return { connection: current.connectionChoice, lost: null };
    }
    const shown = current.shownConnection;
    if (shown !== null && !offered.includes(shown) && offered.length > 0) {
      return { connection: null, lost: shown };
    }
    return { connection: ready[0] ?? offered[0] ?? null, lost: null };
  }

  function recipientOf(audience: InviteAudience, name: string): string | null {
    if (targetAccount) return targetAccount.label;
    return audience === "other" ? name.trim() || null : null;
  }

  function deriveFields(current: Inputs): InviteFormFields {
    const available = availableConnections(current.endpoints);
    const { phase } = current;
    const submitted = phase.step === "form" ? null : phase.submitted;
    const resolved = submitted
      ? { connection: submitted.connection, lost: null }
      : resolveConnection(current, available);
    const { connection } = resolved;
    const audience = submitted ? submitted.audience : current.audience;
    const name = submitted ? submitted.name : current.name;
    const role = submitted ? submitted.role : current.role;
    const asksWho = !targetAccount && audience === "other";
    const needsCurrentAccount = !targetAccount && audience === "self";
    const relayIsOff =
      connection === "relay" &&
      current.endpoints !== null &&
      current.endpoints.relayPairingUrl === null;
    const loading =
      current.endpoints === null || (needsCurrentAccount && current.currentAccountId === null);
    return {
      loading,
      audience,
      name,
      role,
      connection,
      connections: available.offered,
      connectionLost: resolved.lost,
      relayIsOff,
      showAudience: !targetAccount,
      showNameAndRole: asksWho,
      recipient: submitted ? submitted.recipient : recipientOf(audience, name),
      nameError: current.nameError,
      submitError: current.submitError,
      openRouteWarning: letsUninvitedIn(
        current.endpoints?.admission ?? null,
        connection,
        recipientRole(targetAccount, asksWho, role) === "collaborator",
      ),
      canSubmit: phase.step === "form" && !loading && connection !== null && !relayIsOff,
    };
  }

  function derive(current: Inputs): InviteFormState {
    const fields = deriveFields(current);
    const { phase } = current;
    if (phase.step !== "share") return { ...fields, step: phase.step };
    const timeLeftMs = phase.expiresAtMs - now();
    return {
      ...fields,
      step: "share",
      link: phase.link.url,
      linkKind: phase.link.kind,
      expiry: describeInviteExpiry(timeLeftMs),
      expired: timeLeftMs <= 0,
    };
  }

  let state = derive(inputs);

  function rememberShownConnection(): void {
    if (state.connection !== null && state.step === "form" && !state.loading) {
      inputs = { ...inputs, shownConnection: state.connection };
    }
  }
  rememberShownConnection();

  function publish(next: Partial<Inputs>): void {
    inputs = { ...inputs, ...next };
    state = derive(inputs);
    rememberShownConnection();
    for (const listener of listeners) listener();
  }

  function buildRequest(submitted: Submitted): InviteCreateRequest | null {
    const expiresInMs = INVITE_EXPIRES_IN_MS;
    if (targetAccount) {
      return { targetKind: "existing_account", targetAccountId: targetAccount.id, expiresInMs };
    }
    if (submitted.audience === "self") {
      if (inputs.currentAccountId === null) return null;
      return {
        targetKind: "existing_account",
        targetAccountId: inputs.currentAccountId,
        expiresInMs,
      };
    }
    return {
      targetKind: "new_account",
      targetLabel: submitted.name,
      targetPermissions: [...ACCESS_PERMISSION_PRESETS[submitted.role]],
      expiresInMs,
    };
  }

  async function submit(): Promise<void> {
    if (!state.canSubmit || state.connection === null) return;
    const { connection } = state;
    if (state.showNameAndRole) {
      const nameError = validateName(inputs.name);
      if (nameError) {
        publish({ nameError });
        return;
      }
    }
    const submitted: Submitted = {
      audience: inputs.audience,
      name: inputs.name.trim(),
      role: inputs.role,
      connection,
      recipient: recipientOf(inputs.audience, inputs.name),
    };
    const request = buildRequest(submitted);
    if (request === null) return;
    publish({ phase: { step: "creating", submitted }, submitError: null, nameError: null });
    try {
      const created = await deps.createInvitation(request);
      const link = inputs.endpoints
        ? linksFor(created.token, inputs.endpoints)[connection]
        : undefined;
      if (link === undefined) {
        publish({ phase: { step: "form" }, submitError: { kind: "noLink" } });
        return;
      }
      const lifetimeMs =
        Date.parse(created.invitation.expiresAt) - Date.parse(created.invitation.createdAt);
      publish({ phase: { step: "share", submitted, link, expiresAtMs: now() + lifetimeMs } });
    } catch (error) {
      publish({
        phase: { step: "form" },
        submitError: { kind: "failed", message: messageOf(error) },
      });
    }
  }

  function editForm(next: Partial<Inputs>): void {
    if (inputs.phase.step === "form") publish(next);
  }

  return {
    getState: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    applyCurrentAccount(currentAccountId) {
      if (inputs.currentAccountId !== currentAccountId) publish({ currentAccountId });
    },
    applyEndpoints(endpoints) {
      if (!sameEndpoints(inputs.endpoints, endpoints)) publish({ endpoints });
    },
    setAudience: (audience) => editForm({ audience, nameError: null, submitError: null }),
    setName: (name) => editForm({ name, nameError: null, submitError: null }),
    setRole: (role) => editForm({ role }),
    setConnection(connection) {
      if (state.connections.includes(connection)) {
        editForm({ connectionChoice: connection, submitError: null });
      }
    },
    submit,
    refresh() {
      if (inputs.phase.step !== "share" || state.step !== "share") return;
      const next = derive(inputs);
      if (next.step !== "share") return;
      if (next.expired === state.expired && sameExpiry(next.expiry, state.expiry)) return;
      publish({});
    },
    startOver() {
      if (inputs.phase.step !== "share") return;
      publish({ phase: { step: "form" }, submitError: null });
    },
  };
}
