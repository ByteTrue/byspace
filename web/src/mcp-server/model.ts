import type { DaemonPermission } from "@/protocol/daemon-permissions";
import type {
  McpServerApproval,
  McpServerConfigureAuthPatch,
  McpServerCredential,
  McpServerStatus,
  SessionOutboundMessage,
} from "@/protocol/messages";
import type { TunnelProviderInfo } from "@/protocol/tunnels";

/** A daemon subscription as the client hands it out: a snapshot, then change messages. */
export interface McpServerObservation<Snapshot> {
  subscribe(observer: {
    snapshot(snapshot: Snapshot): void;
    update(message: SessionOutboundMessage): void;
    error?(error: unknown): void;
  }): () => void;
  release(): Promise<void>;
}

export interface McpServerConfigPatch {
  enabled?: boolean;
  tunnelProviderId?: string | null;
  publicUrl?: string | null;
  auth?: McpServerConfigureAuthPatch;
}

/** What the daemon sends for access. */
interface McpServerAccessWire {
  credentials: McpServerCredential[];
  approvals: McpServerApproval[];
}

/** The part of the daemon client MCP Server settings use. */
export interface McpServerClient {
  getLastServerInfoMessage(): {
    currentAccount?: { id: string };
    /** What this device may do on the host. Absent from hosts that grant everything. */
    permissions?: readonly DaemonPermission[] | null;
  } | null;
  observeMcpServerStatus(): McpServerObservation<{ status: McpServerStatus }>;
  observeMcpServerAccess(): McpServerObservation<McpServerAccessWire>;
  configureMcpServer(patch: McpServerConfigPatch): Promise<McpServerStatus>;
  listTunnelProviders(): Promise<{ providers: TunnelProviderInfo[] }>;
  createMcpServerToken(input: {
    label: string;
    permissions: DaemonPermission[];
  }): Promise<{ credential: McpServerCredential; token: string }>;
  revokeMcpServerCredential(credentialId: string): Promise<boolean>;
  decideMcpServerApproval(
    input:
      | { approvalId: string; decision: "approve"; permissions: DaemonPermission[] }
      | { approvalId: string; decision: "deny" },
  ): Promise<void>;
  createMcpServerApprovalCode(
    permissions: DaemonPermission[],
  ): Promise<{ code: string; expiresAt: string }>;
}

/** The tokens and sign-ins that can reach the server, and the sign-ins waiting for the owner. */
export interface McpServerAccess {
  credentials: McpServerCredential[];
  approvals: McpServerApproval[];
}

/** Null means removed or refused. A saved host can temporarily have no live client. */
export interface McpServerHost {
  getConnection(): { client: McpServerClient | null; generation: number; epoch: number } | null;
  subscribe(listener: () => void): () => void;
}

export type McpServerLoad<T> =
  | { kind: "loading" }
  | { kind: "ready"; value: T }
  | { kind: "error"; message: string };

/** Access, which only a device that can manage access is allowed to read. */
export type McpServerAccessLoad = McpServerLoad<McpServerAccess> | { kind: "forbidden" };

export type McpServerState =
  | { host: "offline"; retained?: { enabled: boolean } }
  | {
      host: "online";
      revision: number;
      mayConfigure: boolean;
      status: McpServerLoad<McpServerStatus>;
      /** Fails on its own when this device may not manage access; status still shows. */
      access: McpServerAccessLoad;
      /** The sign-in this device asks the owner about now, or null. */
      prompt: McpServerApproval | null;
    };

export class McpServerUnavailableError extends Error {
  constructor() {
    super("The host is not connected.");
    this.name = "McpServerUnavailableError";
  }
}

function readSession(connection: ReturnType<McpServerHost["getConnection"]>) {
  if (!connection) return null;
  const { client, epoch, generation } = connection;
  const info = client?.getLastServerInfoMessage();
  if (!client || !info) return null;
  const account = info.currentAccount?.id ?? null;
  const permissions = info.permissions;
  return {
    client,
    account,
    key: JSON.stringify([generation, epoch, account, permissions]),
    mayRead: !permissions || permissions.includes("access.manage"),
    mayConfigure: !permissions || permissions.includes("tunnel.manage"),
  };
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function toAccess(wire: McpServerAccessWire): McpServerAccess {
  return { credentials: wire.credentials, approvals: wire.approvals };
}

const OFFLINE: McpServerState = { host: "offline" };

function interrupted(state: McpServerState): McpServerState {
  if (state.host !== "online" || state.status.kind !== "ready") return OFFLINE;
  return { host: "offline", retained: { enabled: state.status.value.enabled } };
}

/**
 * One host's MCP Server: its status, auth modes, the tokens and sign-ins that can reach it, and the
 * sign-ins waiting for approval. Settings and the approval prompt share one model per host, so the
 * host sends each change once. The model observes the host only while something is subscribed.
 */
export function createMcpServerModel(host: McpServerHost) {
  let state: McpServerState = OFFLINE;
  let session: ReturnType<typeof readSession> = null;
  let account: string | null = null;
  let attempt = 0;

  let stopObserving: (() => void) | null = null;
  let stopHost: (() => void) | null = null;
  // Sign-ins the owner closed the prompt for. They stay waiting and listed in settings.
  const dismissed = new Set<string>();
  // A sign-in the owner reopened from settings goes ahead of older ones.
  let reviewing: string | null = null;
  const listeners = new Set<() => void>();

  const publish = (next: McpServerState) => {
    state = next;
    for (const listener of listeners) listener();
  };

  const promptFor = (access: McpServerAccessLoad): McpServerApproval | null => {
    if (access.kind !== "ready") return null;
    const waiting = new Set(access.value.approvals.map((approval) => approval.id));
    for (const id of dismissed) if (!waiting.has(id)) dismissed.delete(id);
    if (reviewing && !waiting.has(reviewing)) reviewing = null;
    const open = access.value.approvals.filter((approval) => !dismissed.has(approval.id));
    return open.find((approval) => approval.id === reviewing) ?? open[0] ?? null;
  };

  const update = (change: {
    status?: McpServerLoad<McpServerStatus>;
    access?: McpServerAccessLoad;
  }) => {
    if (state.host !== "online") return;
    const access = change.access ?? state.access;
    publish({
      ...state,
      status: change.status ?? state.status,
      access,
      prompt: promptFor(access),
    });
  };

  const observe = (observed: McpServerClient, mayRead: boolean): (() => void) => {
    const started = attempt;
    // A new observer on the same client can see broadcasts before its own initial response.
    const current = () => started === attempt;
    const handles: { release(): Promise<void> }[] = [];
    const unsubscribe: (() => void)[] = [];
    const cleanup = () => {
      for (const off of unsubscribe) off();
      for (const handle of handles)
        void handle
          .release()
          .catch((error: unknown) =>
            console.error("MCP Server subscription cleanup failed", error),
          );
    };
    try {
      const status = observed.observeMcpServerStatus();
      handles.push(status);
      const access = mayRead ? observed.observeMcpServerAccess() : null;
      if (access) handles.push(access);
      unsubscribe.push(
        status.subscribe({
          snapshot: (snapshot) => {
            if (current()) update({ status: { kind: "ready", value: snapshot.status } });
          },
          update: (message) => {
            if (
              current() &&
              state.host === "online" &&
              state.status.kind === "ready" &&
              message.type === "mcp_server.status.changed"
            ) {
              update({ status: { kind: "ready", value: message.payload.status } });
            }
          },
          error: (error) => {
            if (current()) update({ status: { kind: "error", message: errorMessage(error) } });
          },
        }),
      );
      if (access)
        unsubscribe.push(
          access.subscribe({
            snapshot: (snapshot) => {
              if (current()) update({ access: { kind: "ready", value: toAccess(snapshot) } });
            },
            update: (message) => {
              if (
                current() &&
                state.host === "online" &&
                state.access.kind === "ready" &&
                message.type === "mcp_server.access.changed"
              ) {
                update({ access: { kind: "ready", value: toAccess(message.payload) } });
              }
            },
            error: (error) => {
              if (current()) update({ access: { kind: "error", message: errorMessage(error) } });
            },
          }),
        );
      return cleanup;
    } catch (error) {
      cleanup();
      throw error;
    }
  };

  const sync = () => {
    const connection = host.getConnection();
    const next = readSession(connection);
    const removed = !connection;
    if (next && next.client === session?.client && next.key === session.key) return;
    if (!next && state.host === "offline" && !removed) return;
    attempt++;
    stopObserving?.();
    stopObserving = null;
    session = next;
    reviewing = null;
    if (removed || (next && (next.account !== account || !next.mayRead))) dismissed.clear();
    if (!next) {
      if (removed) account = null;
      publish(removed ? OFFLINE : interrupted(state));
      return;
    }
    account = next.account;
    const { mayRead } = next;
    publish({
      host: "online",
      revision: attempt,
      mayConfigure: next.mayConfigure,
      status: { kind: "loading" },
      access: mayRead ? { kind: "loading" } : { kind: "forbidden" },
      prompt: null,
    });
    try {
      stopObserving = observe(next.client, mayRead);
    } catch (error) {
      attempt++;
      session = null;
      // A partial setup must leave this handshake eligible for retry.
      const failed = { kind: "error" as const, message: errorMessage(error) };
      update({ status: failed, access: failed });
    }
  };

  const start = () => {
    stopHost = host.subscribe(sync);
    sync();
  };

  const stop = () => {
    attempt++;
    stopHost?.();
    stopHost = null;
    stopObserving?.();
    stopObserving = null;
    session = null;
    account = null;
    dismissed.clear();
    reviewing = null;
    state = OFFLINE;
  };

  const run = async <T>(
    permission: "network" | "access",
    operation: (client: McpServerClient) => Promise<T>,
  ): Promise<T> => {
    const current = readSession(host.getConnection());
    const started = attempt;
    if (
      !session ||
      session.key !== current?.key ||
      session.client !== current.client ||
      state.host !== "online"
    )
      throw new McpServerUnavailableError();
    const allowed =
      permission === "network"
        ? session.mayConfigure && state.status.kind === "ready"
        : state.access.kind === "ready";
    if (!allowed) throw new McpServerUnavailableError();
    const result = await operation(session.client);
    if (started !== attempt) throw new McpServerUnavailableError();
    return result;
  };

  const decide = (input: Parameters<McpServerClient["decideMcpServerApproval"]>[0]) =>
    run("access", (client) => {
      if (
        state.host !== "online" ||
        state.access.kind !== "ready" ||
        !state.access.value.approvals.some((a) => a.id === input.approvalId)
      )
        throw new McpServerUnavailableError();
      return client.decideMcpServerApproval(input);
    });

  return {
    retry() {
      if (
        !stopHost ||
        state.host !== "online" ||
        (state.status.kind !== "error" && state.access.kind !== "error")
      )
        return;
      session = null;
      sync();
    },
    getSnapshot: (): McpServerState => state,
    subscribe(listener: () => void): () => void {
      listeners.add(listener);
      if (!stopHost) start();
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0) stop();
      };
    },
    async configure(patch: McpServerConfigPatch): Promise<void> {
      await run(patch.auth ? "access" : "network", (client) => client.configureMcpServer(patch));
    },
    async listTunnelProviders(): Promise<TunnelProviderInfo[]> {
      return (await run("network", (client) => client.listTunnelProviders())).providers;
    },
    createToken(input: { label: string; permissions: readonly DaemonPermission[] }) {
      return run("access", (client) =>
        client.createMcpServerToken({ label: input.label, permissions: [...input.permissions] }),
      );
    },
    async revoke(credentialId: string): Promise<void> {
      await run("access", (client) => client.revokeMcpServerCredential(credentialId));
    },
    approve(approvalId: string, permissions: readonly DaemonPermission[]): Promise<void> {
      return decide({ approvalId, decision: "approve", permissions: [...permissions] });
    },
    deny(approvalId: string): Promise<void> {
      return decide({ approvalId, decision: "deny" });
    },
    createApprovalCode(permissions: readonly DaemonPermission[]) {
      return run("access", (client) => client.createMcpServerApprovalCode([...permissions]));
    },
    /** Stops prompting for a sign-in without deciding it. Settings still lists it. */
    dismissPrompt(approvalId: string): void {
      dismissed.add(approvalId);
      if (reviewing === approvalId) reviewing = null;
      update({});
    },
    /** Prompts again for a sign-in the owner closed earlier. */
    reviewApproval(approvalId: string): void {
      dismissed.delete(approvalId);
      reviewing = approvalId;
      update({});
    },
  };
}

export type McpServerModel = ReturnType<typeof createMcpServerModel>;
