import type { AccessInvitationCreateRequest, AccessPermissionPreset } from "@/protocol/messages";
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
  ): Promise<{ token: string; invitation: { createdAt: string; expiresAt: string } }>;
  now?(): number;
}

export type InviteSubmitError = { kind: "failed"; message: string } | { kind: "noLink" };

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
    const needsCurrentAccount = !targetAccount && audience === "self";
    const relayIsOff = selected.choice?.kind === "relay-enable";
    const loading =
      current.endpoints === null || (needsCurrentAccount && current.currentAccountId === null);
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
      const shown = state.connections.find((choice) => choice.id === state.connection) ?? null;
      if (shown) inputs = { ...inputs, shownConnection: shown };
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
    publish({ phase: { step: "creating", submitted }, submitError: null, nameError: null });
    try {
      const created = await deps.createInvitation(request);
      const link = inputs.endpoints
        ? linkForChoice(created.token, inputs.endpoints, connection)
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
        submitError: { kind: "failed", message: getErrorMessage(error) },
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
    setConnection(connectionId) {
      if (state.connections.some((choice) => choice.id === connectionId)) {
        editForm({ connectionChoice: connectionId, submitError: null });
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
