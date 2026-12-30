import type { AccessAccountEntry, DaemonConnection } from "@/daemon/daemon-connection";
import type {
  AccessInvitationSummary,
  AccessInvitationCreateRequest,
  AccessPermissionPreset,
} from "@/protocol/messages";
import { ACCESS_PERMISSION_PRESETS } from "@/protocol/messages";
import { composeInviteLinks, type DirectEndpoint } from "@/protocol/invite-links";
import { getErrorMessage } from "@/protocol/error-utils";

export type InviteAudience = "self" | "other";
export type InviteRole = AccessPermissionPreset;
export type InviteConnection = "relay" | "direct" | "tailscale";
export type InviteNameError = "required" | "tooLong";

export const INVITE_EXPIRES_IN_MS = 10 * 60_000;
export const MAX_NAME_LENGTH = 128;

export interface InviteAdmission {
  protectionOff: boolean;
  relayRequiresAuth: boolean;
  passwordConfigured: boolean;
}

export interface InviteRelayEndpoint {
  endpointId: string;
  label: string;
  pairingUrl: string;
}

export interface InviteEndpoints {
  admission: InviteAdmission | null;
  relayEndpoints: readonly InviteRelayEndpoint[];
  canEnableRelay: boolean;
  directEndpoints: DirectEndpoint[];
  tailscaleEndpoint: DirectEndpoint | null;
}

export type InviteConnectionChoice =
  | { kind: "relay"; id: string; label: string; endpointId: string }
  | { kind: "relay-enable"; id: "relay" }
  | { kind: "direct"; id: "direct" }
  | { kind: "tailscale"; id: "tailscale" };

export interface InviteChoiceOptions {
  offered: InviteConnectionChoice[];
  ready: InviteConnectionChoice[];
}

export interface ResolvedInviteChoice {
  choice: InviteConnectionChoice | null;
  lost: InviteConnectionChoice | null;
}

export interface ResolvedInviteConnection {
  connection: string | null;
  choice: InviteConnectionChoice | null;
  lost: InviteConnectionChoice | null;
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
  ): ReturnType<DaemonConnection["createAccessInvitation"]>;
  now?(): number;
}

export type InviteSubmitError =
  | { kind: "failed"; message: string }
  | { kind: "noLink" }
  | { kind: "interrupted" };

interface InviteFormFields {
  loading: boolean;
  audience: InviteAudience;
  name: string;
  role: InviteRole;
  connection: string | null;
  connections: InviteConnectionChoice[];
  connectionLost: InviteConnectionChoice | null;
  relayIsOff: boolean;
  showAudience: boolean;
  showNameAndRole: boolean;
  recipient: string | null;
  nameError: InviteNameError | null;
  submitError: InviteSubmitError | null;
  openRouteWarning: boolean;
  canSubmit: boolean;
}

interface InviteDirectory {
  accounts: readonly AccessAccountEntry[];
  invitations?: readonly AccessInvitationSummary[];
}
interface InvitationChange {
  invite: AccessInvitationSummary;
  before: InviteDirectory;
  after: InviteDirectory;
}

function canStillGrant(invite: AccessInvitationSummary, directory: InviteDirectory) {
  const issuer = directory.accounts.find((account) => account.id === invite.createdByAccountId);
  const permissions = issuer?.permissions;
  if (!permissions?.includes("access.manage")) return false;
  const target = directory.accounts.find((account) => account.id === invite.targetAccountId);
  const grants =
    invite.targetKind === "existing_account" ? target?.permissions : invite.targetPermissions;
  if (!grants || grants.length === 0) return false;
  return grants.every((grant) => permissions.includes(grant));
}

type Outcome = "unavailable" | "checking" | "pending" | "joined" | "inactive" | "expired";

function isWaiting(outcome: Outcome) {
  return outcome === "pending" || outcome === "checking";
}

// The directory carries no redemption ID. Require a unique new credential on
// the intended account and reject competing invites for the same recipient.
function recipientAccount(change: InvitationChange) {
  const { invite, before, after } = change;
  const id = invite.targetAccountId;
  if (
    before.invitations?.some(
      (other) =>
        other.id !== invite.id &&
        (id !== null ? other.targetAccountId === id : other.targetLabel === invite.targetLabel),
    )
  )
    return null;
  if (id !== null) {
    if (!before.accounts.find((account) => account.id === id)?.credentials) return null;
    return after.accounts.find((account) => account.id === id && !account.service) ?? null;
  }
  const matches = after.accounts.filter((account) => account.label === invite.targetLabel);
  const account = matches[0];
  const grants = invite.targetPermissions;
  if (!account || account.service || matches.length !== 1 || !grants) return null;
  if (
    before.accounts.some(
      (previous) => previous.id === account.id || previous.label === account.label,
    )
  )
    return null;
  if (
    account.permissions?.length !== grants.length ||
    !grants.every((grant) => account.permissions?.includes(grant))
  )
    return null;
  if (!(Date.parse(account.createdAt ?? "") >= Date.parse(invite.createdAt))) return null;
  return account;
}

function joinedDevice(change: InvitationChange) {
  const { invite, before } = change;
  const account = recipientAccount(change);
  if (!account) return null;
  const previous = before.accounts.flatMap((a) => a.credentials ?? []);
  const known = new Set(previous.map((credential) => credential.id));
  const added = account.credentials?.filter((c) => !known.has(c.id));
  const device = added?.[0];
  if (
    !device ||
    added?.length !== 1 ||
    device.accountId !== account.id ||
    device.revokedAt !== null
  )
    return null;
  const enrolled = Date.parse(device.createdAt);
  const issued = Date.parse(invite.createdAt);
  if (!(issued <= enrolled && enrolled <= Date.parse(invite.expiresAt))) return null;

  return device;
}

export type InviteFormState =
  | (InviteFormFields & { step: "form" | "creating" })
  | (InviteFormFields & {
      step: "share";
      link: string;
      linkKind: InviteLinkKind;
      expiry: InviteExpiry;
      expired: boolean;
      outcome: Outcome;
      deviceLabel: string | null;
    });

export interface InviteFormModel {
  getState(): InviteFormState;
  subscribe(listener: () => void): () => void;
  applyDirectory(directory: InviteDirectory | null): void;
  applyCurrentAccount(accountId: string | null): void;
  applyEndpoints(endpoints: InviteEndpoints | null): void;
  setAudience(audience: InviteAudience): void;
  setName(name: string): void;
  setRole(role: InviteRole): void;
  setConnection(connectionId: string): void;
  submit(): Promise<void>;
  refresh(): void;
  startOver(): void;
}

interface Submitted {
  audience: InviteAudience;
  name: string;
  role: InviteRole;
  connection: InviteConnectionChoice;
  recipient: string | null;
}

type Phase =
  | { step: "form" }
  | { step: "creating"; submitted: Submitted; early: (InviteDirectory | null)[] }
  | {
      step: "share";
      submitted: Submitted;
      link: ShareableLink;
      route: string;
      expiresAtMs: number;
      invitation: AccessInvitationSummary;
      pending: InviteDirectory | null;
      outcome: Outcome;
      deviceLabel: string | null;
    };

type Sharing = Extract<Phase, { step: "share" }>;

interface Inputs {
  audience: InviteAudience;
  name: string;
  role: InviteRole;
  connectionChoice: string | null;
  shownConnection: InviteConnectionChoice | null;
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

const RELAY_CHOICE_PREFIX = "relay:";
const RELAY_OFF_CHOICE_ID = "relay";

function relayChoiceId(endpointId: string): string {
  return `${RELAY_CHOICE_PREFIX}${endpointId}`;
}

function linkForChoice(
  token: string,
  endpoints: InviteEndpoints,
  choice: InviteConnectionChoice,
): ShareableLink | undefined {
  switch (choice.kind) {
    case "relay": {
      const endpoint = endpoints.relayEndpoints.find(
        (candidate) => candidate.endpointId === choice.endpointId,
      );
      if (!endpoint) return undefined;
      const relay = composeInviteLinks({
        token,
        relayPairingUrl: endpoint.pairingUrl,
        directEndpoint: null,
      });
      return relay.app === undefined ? undefined : { url: relay.app, kind: "open" };
    }
    case "relay-enable":
      return undefined;
    case "direct": {
      for (const endpoint of endpoints.directEndpoints) {
        const link = composeInviteLinks({
          token,
          relayPairingUrl: null,
          directEndpoint: endpoint,
        }).direct;
        if (link !== undefined) return { url: link, kind: "paste" };
      }
      return undefined;
    }
    case "tailscale": {
      const link = composeInviteLinks({
        token,
        relayPairingUrl: null,
        directEndpoint: endpoints.tailscaleEndpoint,
      }).direct;
      return link === undefined ? undefined : { url: link, kind: "paste" };
    }
  }
}

function optionsFor(endpoints: InviteEndpoints): InviteChoiceOptions {
  const offered: InviteConnectionChoice[] = [];
  const ready: InviteConnectionChoice[] = [];
  for (const endpoint of endpoints.relayEndpoints) {
    const choice: InviteConnectionChoice = {
      id: relayChoiceId(endpoint.endpointId),
      kind: "relay",
      label: endpoint.label,
      endpointId: endpoint.endpointId,
    };
    offered.push(choice);
    if (linkForChoice("probe", endpoints, choice) !== undefined) ready.push(choice);
  }
  if (endpoints.canEnableRelay && endpoints.relayEndpoints.length === 0) {
    offered.push({ id: RELAY_OFF_CHOICE_ID, kind: "relay-enable" });
  }
  const direct: InviteConnectionChoice = { id: "direct", kind: "direct" };
  if (linkForChoice("probe", endpoints, direct) !== undefined) {
    offered.push(direct);
    ready.push(direct);
  }
  const tailscale: InviteConnectionChoice = { id: "tailscale", kind: "tailscale" };
  if (linkForChoice("probe", endpoints, tailscale) !== undefined) {
    offered.push(tailscale);
    ready.push(tailscale);
  }
  return { offered, ready };
}

function availableConnections(endpoints: InviteEndpoints | null): InviteChoiceOptions {
  if (endpoints === null) return { offered: [], ready: [] };
  return optionsFor(endpoints);
}

function inviteConnectionKind(choice: InviteConnectionChoice | null): InviteConnection | null {
  if (choice === null) return null;
  switch (choice.kind) {
    case "relay":
    case "relay-enable":
      return "relay";
    case "direct":
      return "direct";
    case "tailscale":
      return "tailscale";
  }
}

function letsUninvitedIn(
  admission: InviteAdmission | null,
  connectionKind: InviteConnection | null,
  isCollaboratorInvite: boolean,
): boolean {
  if (!isCollaboratorInvite || connectionKind === null || admission === null) return false;
  if (!admission.protectionOff || admission.passwordConfigured) return false;
  return !(connectionKind === "relay" && admission.relayRequiresAuth);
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

export function openInviteForm(seed: InviteFormSeed, deps: InviteFormDeps): InviteFormModel {
  const now = deps.now ?? (() => performance.now());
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
    available: InviteChoiceOptions,
  ): ResolvedInviteChoice {
    const chosen =
      current.connectionChoice === null
        ? null
        : (available.offered.find((choice) => choice.id === current.connectionChoice) ?? null);
    if (chosen) {
      return { choice: chosen, lost: null };
    }
    const shown = current.shownConnection;
    if (shown !== null && !available.offered.some((choice) => choice.id === shown.id)) {
      if (shown.kind === "relay") {
        const relayEnable = available.offered.find((choice) => choice.kind === "relay-enable");
        if (relayEnable) return { choice: relayEnable, lost: null };
      }
      if (shown.kind === "relay-enable") {
        const relay = available.ready.find((choice) => choice.kind === "relay") ?? null;
        if (relay) return { choice: relay, lost: null };
      }
      if (available.offered.length > 0) {
        return { choice: null, lost: shown };
      }
    }
    return { choice: available.ready[0] ?? available.offered[0] ?? null, lost: null };
  }

  function recipientOf(audience: InviteAudience, name: string): string | null {
    if (targetAccount) return targetAccount.label;
    return audience === "other" ? name.trim() || null : null;
  }

  function resolveSelectedConnection(
    current: Inputs,
    available: InviteChoiceOptions,
  ): ResolvedInviteConnection {
    if (current.phase.step !== "form") {
      const choice = current.phase.submitted.connection;
      return { connection: choice.id, choice, lost: null };
    }
    const resolved = resolveConnection(current, available);
    return {
      connection: resolved.choice?.id ?? null,
      choice: resolved.choice,
      lost: resolved.lost,
    };
  }

  function deriveFields(current: Inputs): InviteFormFields {
    const available = availableConnections(current.endpoints);
    const { phase } = current;
    const submitted = phase.step === "form" ? null : phase.submitted;
    const selected = resolveSelectedConnection(current, available);
    const audience = submitted ? submitted.audience : current.audience;
    const name = submitted ? submitted.name : current.name;
    const role = submitted ? submitted.role : current.role;
    const asksWho = !targetAccount && audience === "other";

    const relayIsOff = selected.choice?.kind === "relay-enable";
    const loading = current.endpoints === null || current.currentAccountId === null;
    return {
      loading,
      audience,
      name,
      role,
      connection: selected.connection,
      connections: available.offered,
      connectionLost: selected.lost,
      relayIsOff,
      showAudience: !targetAccount,
      showNameAndRole: asksWho,
      recipient: submitted ? submitted.recipient : recipientOf(audience, name),
      nameError: current.nameError,
      submitError: current.submitError,
      openRouteWarning: letsUninvitedIn(
        current.endpoints?.admission ?? null,
        inviteConnectionKind(selected.choice),
        recipientRole(targetAccount, asksWho, role) === "collaborator",
      ),
      canSubmit: phase.step === "form" && !loading && selected.connection !== null && !relayIsOff,
    };
  }

  function derive(current: Inputs): InviteFormState {
    const fields = deriveFields(current);
    const { phase } = current;
    if (phase.step !== "share") return { ...fields, step: phase.step };
    const timeLeftMs = phase.expiresAtMs - now();
    const outcome = phase.outcome === "pending" && !current.endpoints ? "checking" : phase.outcome;
    const showLink = outcome === "pending" && timeLeftMs > 0;
    return {
      ...fields,
      step: "share",
      outcome,
      deviceLabel: phase.deviceLabel,
      link: showLink ? phase.link.url : "",
      linkKind: phase.link.kind,
      expiry: describeInviteExpiry(timeLeftMs),
      expired: phase.outcome === "expired",
    };
  }

  let state = derive(inputs);

  function rememberShownConnection(): void {
    if (state.connection !== null && state.step === "form" && !state.loading) {
      const shown = state.connections.find((choice) => choice.id === state.connection) ?? null;
      if (shown) inputs = { ...inputs, shownConnection: shown };
    }
  }
  rememberShownConnection();

  function publish(next: Partial<Inputs>): void {
    inputs = { ...inputs, ...next };
    const phase = inputs.phase;
    if (phase.step === "share" && isWaiting(phase.outcome) && now() >= phase.expiresAtMs) {
      inputs = {
        ...inputs,
        phase: {
          ...phase,
          outcome: "expired",
          link: { ...phase.link, url: "" },
        },
      };
    } else if (
      phase.step === "share" &&
      phase.outcome === "pending" &&
      inputs.endpoints &&
      linkForChoice("probe", inputs.endpoints, phase.submitted.connection)?.url !== phase.route
    ) {
      // A pending invitation says nothing about whether its original address
      // still works. Compare the route without retaining another copy of the token.
      inputs = { ...inputs, phase: retire({ phase, outcome: "unavailable", deviceLabel: null }) };
    }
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
    if (!state.canSubmit) return;
    const available = availableConnections(inputs.endpoints);
    const selected = resolveSelectedConnection(inputs, available);
    if (selected.choice === null) return;
    const connection = selected.choice;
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
    const started = now();
    const creating: Extract<Phase, { step: "creating" }> = {
      step: "creating",
      submitted,
      early: [],
    };
    publish({ phase: creating, submitError: null, nameError: null });
    try {
      const created = await deps.createInvitation(request);
      if (inputs.phase !== creating) return;
      const link = inputs.endpoints
        ? linkForChoice(created.token, inputs.endpoints, connection)
        : undefined;
      const route = inputs.endpoints
        ? linkForChoice("probe", inputs.endpoints, connection)?.url
        : undefined;
      if (link === undefined || route === undefined) {
        publish({ phase: { step: "form" }, submitError: { kind: "noLink" } });
        return;
      }
      const lifetimeMs =
        Date.parse(created.invitation.expiresAt) - Date.parse(created.invitation.createdAt);
      const phase: Sharing = {
        step: "share",
        submitted,
        link,
        route,
        invitation: created.invitation,
        pending: null,
        outcome: "checking",
        deviceLabel: null,
        expiresAtMs: started + (Number.isFinite(lifetimeMs) ? lifetimeMs : 0),
      };
      // A push can beat the create reply. Replay only observations from this request.
      publish({ phase: creating.early.reduce(reconcile, phase) });
    } catch (error) {
      if (inputs.phase !== creating) return;
      publish({
        phase: { step: "form" },
        submitError: { kind: "failed", message: getErrorMessage(error) },
      });
    }
  }

  function resetViewer(currentAccountId: string | null) {
    publish({
      currentAccountId,
      phase: { step: "form" },
      name: "",
      audience: "self",
      role: "collaborator",
      nameError: null,
      submitError: null,
    });
  }

  function reconcile(phase: Sharing, directory: InviteDirectory | null): Sharing {
    if (
      phase.outcome === "joined" ||
      phase.outcome === "inactive" ||
      phase.outcome === "unavailable"
    )
      return phase;
    const expired = phase.outcome === "expired" || now() >= phase.expiresAtMs;
    if (!directory) {
      if (expired) return phase;
      return { ...phase, outcome: "checking" };
    }
    if (directory.invitations?.some((invitation) => invitation.id === phase.invitation.id)) {
      if (expired) return phase;
      if (!canStillGrant(phase.invitation, directory))
        return retire({ phase, outcome: "inactive", deviceLabel: null });
      return { ...phase, pending: directory, outcome: "pending" };
    }
    if (!phase.pending) return phase;
    const unused = expired ? "expired" : "inactive";
    const device = joinedDevice({
      invite: phase.invitation,
      before: phase.pending,
      after: directory,
    });
    const outcome = device ? "joined" : unused;
    return retire({ phase, outcome, deviceLabel: device?.label.trim() || null });
  }
  function retire({
    phase,
    outcome,
    deviceLabel,
  }: {
    phase: Sharing;
    outcome: Outcome;
    deviceLabel: string | null;
  }): Sharing {
    return {
      ...phase,
      pending: null,
      outcome,
      deviceLabel,
      link: { ...phase.link, url: "" },
    };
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
    applyDirectory(directory) {
      const viewer = directory?.accounts.find((account) => account.id === inputs.currentAccountId);
      if (
        directory &&
        (!directory.invitations || !viewer?.permissions?.includes("access.manage"))
      ) {
        resetViewer(null);
        return;
      }
      const phase = inputs.phase;
      if (!directory && phase.step === "creating") {
        // The host may have committed it. Ignore a late reply and require a deliberate retry.
        publish({ phase: { step: "form" }, endpoints: null, submitError: { kind: "interrupted" } });
        return;
      }
      if (phase.step === "creating") phase.early.push(directory);
      if (phase.step === "share")
        publish({
          phase: reconcile(phase, directory),
          endpoints: directory ? inputs.endpoints : null,
        });
    },
    applyCurrentAccount(currentAccountId) {
      if (inputs.currentAccountId === currentAccountId) return;
      if (inputs.currentAccountId === null) publish({ currentAccountId });
      else resetViewer(currentAccountId);
    },
    applyEndpoints(endpoints) {
      if (!sameEndpoints(inputs.endpoints, endpoints)) publish({ endpoints });
    },
    setAudience: (audience) => editForm({ audience, nameError: null, submitError: null }),
    setName: (name) => editForm({ name, nameError: null, submitError: null }),
    setRole: (role) => editForm({ role }),
    setConnection(connectionId) {
      if (state.connections.some((choice) => choice.id === connectionId)) {
        editForm({ connectionChoice: connectionId, submitError: null });
      }
    },
    submit,
    refresh() {
      if (inputs.phase.step !== "share" || state.step !== "share") return;
      if (!isWaiting(state.outcome)) return;
      const remaining = inputs.phase.expiresAtMs - now();
      if (remaining > 0 && sameExpiry(describeInviteExpiry(remaining), state.expiry)) return;
      publish({});
    },
    startOver() {
      if (inputs.phase.step !== "share" || isWaiting(inputs.phase.outcome)) return;
      publish({
        phase: { step: "form" },
        name: inputs.phase.outcome === "joined" ? "" : inputs.name,
        submitError: null,
      });
    },
  };
}
