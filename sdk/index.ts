import { createAgentClient } from "./agent.js";
import type { AgentClient } from "./agent-types.js";
export * from "./agent-types.js";
import {
  DaemonConnection,
  describeHelloRejection,
  getDaemonHelloRejection,
} from "../web/src/daemon/daemon-connection.js";
import { createRoutedTransportFactory } from "../web/src/runtime/routed-transport.js";
import { createHostInspection } from "./host-inspection.js";
import { KNOWN_HELLO_REJECTED_REASONS } from "../web/src/protocol/messages.js";

import type { ScheduleClient, TerminalClient, WorkspaceClient } from "./domains.js";

export type { ScheduleClient, TerminalClient, WorkspaceClient } from "./domains.js";
export { DaemonRpcError } from "../web/src/rpc/error.js";

export interface DaemonStatusOptions {
  requestId?: string;
  timeout?: number;
}

export interface DaemonStatus {
  requestId: string;
  serverId: string;
  version?: string | null;
  pid: number;
}

export interface BySpaceClientOptions {
  serverId?: string;
  url: string;
  password?: string;
  reconnect?: boolean;
}

export type ConnectionStatus = "idle" | "connecting" | "connected" | "disconnected";

export interface BySpaceRoutedClientOptions {
  origin: BySpaceClient;
  serverId: string;
  reconnect?: boolean;
}

export interface HostProviderConfig {
  id: string;
  label?: string;
  enabled?: boolean;
  extends?: string;
  shownModels?: string[];
  credentialPresent?: boolean;
}

export interface HostConfig {
  serverId: string;
  providerRevision?: string;
  providers: HostProviderConfig[];
  providerOrder?: string[];
}

export interface ProviderRename {
  serverId: string;
  provider: string;
  revision: string;
  label: string;
}

export interface ProviderChoice {
  id: string;
  label: string;
  description?: string;
  isDefault?: boolean;
}

export interface ProviderModel extends ProviderChoice {
  provider: string;
  isSelectable?: boolean;
  thinkingOptions?: ProviderChoice[];
  defaultThinkingOptionId?: string;
}

export interface ProviderMode extends ProviderChoice {
  permissionTier?: "planning" | "safe" | "moderate" | "dangerous";
  isUnattended?: boolean;
}

export type ProviderControl = ProviderChoice &
  (
    | { type: "toggle"; value: boolean }
    | { type: "select"; value: string | null; options: ProviderChoice[] }
  );

export type ProviderOptionValue =
  | string
  | number
  | boolean
  | null
  | ProviderOptionValue[]
  | { [key: string]: ProviderOptionValue };

export interface ProviderDraft {
  provider: string;
  cwd: string;
  model?: string;
  modeId?: string;
  thinkingOptionId?: string;
  featureValues?: Record<string, unknown>;
  providerOptions?: Record<string, ProviderOptionValue>;
}

export interface ProviderCatalogEntry {
  provider: string;
  label?: string;
  enabled: boolean;
  status: "ready" | "loading" | "error" | "unavailable";
  models?: ProviderModel[];
  modes?: ProviderMode[];
  defaultModeId?: string | null;
  modelsStale?: boolean;
}

export interface ProviderCatalog {
  cwd?: string;
  generatedAt: string;
  entries: ProviderCatalogEntry[];
}

export interface UsageWindow {
  id: string;
  label: string;
  shortLabel?: string;
  usedPct?: number | null;
  remainingPct?: number | null;
  resetsAt?: string | null;
  durationSeconds?: number;
}

export interface UsageBalance {
  id: string;
  label: string;
  unit: "usd" | "credits" | "requests" | "tokens";
  used?: number;
  remaining?: number;
  limit?: number;
  resetsAt?: string;
}

export interface UsageReport {
  accountId?: string;
  accountLabel?: string;
  providerId: string;
  displayName: string;
  status: "available" | "unavailable" | "error" | "missing" | "unsupported" | "not_fetched";
  planLabel: string | null;
  sourceLabel?: string | null;
  fetchedAt?: string | null;
  windows: UsageWindow[];
  balances?: UsageBalance[];
}

export interface HostUsageReport extends UsageReport {
  id: string;
  sourceId: string;
  hostId: string;
  refresh: "manual" | "observed" | "unsupported";
  lastSuccessful?: UsageReport;
}

export interface HostUsage {
  fetchedAt: string;
  providers: HostUsageReport[];
}

export interface HostInspection {
  config: {
    get(): Promise<HostConfig>;
    renameProvider(input: ProviderRename): Promise<HostConfig>;
  };
  providers: {
    snapshot(options?: { cwd?: string }): Promise<ProviderCatalog>;
    listModels(provider: string, options?: { cwd?: string }): Promise<ProviderModel[]>;
    listModes(provider: string, options?: { cwd?: string }): Promise<ProviderMode[]>;
    listControls(draft: ProviderDraft): Promise<ProviderControl[]>;
    subscribe(listener: (catalog: ProviderCatalog) => void): () => void;
  };
  usage: {
    list(options?: { sourceId?: string }): Promise<HostUsage>;
    refresh(sourceId: string): Promise<HostUsage>;
  };
}

export interface BySpaceClient extends HostInspection {
  readonly agent: AgentClient;
  readonly workspace: WorkspaceClient;
  readonly terminal: TerminalClient;
  readonly schedules: ScheduleClient;
  connect(): Promise<void>;
  getDaemonStatus(options?: DaemonStatusOptions): Promise<DaemonStatus>;
  subscribeConnectionStatus(listener: (status: ConnectionStatus) => void): () => void;
  close(): Promise<void>;
}

export class BySpaceClientError extends Error {
  constructor(
    readonly code:
      | "HELLO_REJECTED"
      | "CONNECTION_FAILED"
      | "DAEMON_STATUS_FAILED"
      | "NOT_CONNECTED"
      | "HOST_NOT_CONNECTED"
      | "HOST_IDENTITY_MISMATCH"
      | "HOST_REQUEST_FAILED"
      | "REQUEST_REFUSED"
      | "INVALID_INPUT"
      | "STALE_CONFIG"
      | "DELIVERY_UNCONFIRMED",
    message: string,
    readonly reason?: string,
  ) {
    super(message);
    this.name = "BySpaceClientError";
  }
}

const quiet = () => {};

const connections = new WeakMap<BySpaceClient, DaemonConnection>();

export function createBySpaceClient(
  options: BySpaceClientOptions | BySpaceRoutedClientOptions,
): BySpaceClient {
  const connectionId = globalThis.crypto.randomUUID();
  const pinnedServerId = options.serverId;
  if (
    pinnedServerId !== undefined &&
    (!pinnedServerId || pinnedServerId.trim() !== pinnedServerId)
  ) {
    throw new BySpaceClientError("INVALID_INPUT", "An exact Host ID is required");
  }
  let endpoint;
  if ("origin" in options) {
    const origin = connections.get(options.origin);
    if (!origin || !pinnedServerId) {
      throw new BySpaceClientError(
        "INVALID_INPUT",
        "A BySpace origin and exact destination Host ID are required",
      );
    }
    endpoint = {
      url: "ws://routed-host/ws",
      transportFactory: createRoutedTransportFactory(
        () => {
          if (!origin.isConnected) throw new Error("Origin Host is offline");
          return origin.host;
        },
        pinnedServerId,
        connectionId,
      ),
    };
  } else {
    endpoint = { url: options.url, password: options.password };
  }
  const connection = new DaemonConnection({
    ...endpoint,
    serverId: pinnedServerId,
    connectionId,
    reconnect: { enabled: options.reconnect ?? true },
    logger: { debug: quiet, info: quiet, warn: quiet, error: quiet },
  });

  const subscriptions = new Set<() => void>();
  function connected(): DaemonConnection {
    if (!connection.isConnected) {
      throw new BySpaceClientError("NOT_CONNECTED", "Connect to the BySpace Host first");
    }
    return connection;
  }

  function observe(attach: (notify: (callback: () => void) => void) => () => void): () => void {
    if (connection.getConnectionState().status === "disposed") return quiet;
    const unsubscribe = attach((callback) => {
      // Deliver outside transport transitions. Release also cancels queued callbacks.
      queueMicrotask(() => {
        if (!subscriptions.has(dispose)) return;
        try {
          callback();
        } catch {
          // One consumer cannot interrupt another observer or the transport.
        }
      });
    });
    const dispose = () => {
      if (subscriptions.delete(dispose)) unsubscribe();
    };
    subscriptions.add(dispose);
    return dispose;
  }

  const client: BySpaceClient = {
    ...createHostInspection(connection, observe),
    agent: createAgentClient(connection, subscriptions),
    workspace: createWorkspaceClient(connected),
    terminal: createTerminalClient(connected, observe),
    schedules: createScheduleClient(connected),
    async connect() {
      try {
        await connection.connect();
      } catch (error) {
        if (connection.lastError === "Daemon serverId mismatch") {
          throw new BySpaceClientError(
            "HOST_IDENTITY_MISMATCH",
            "The endpoint belongs to a different Host",
          );
        }
        const rejection = getDaemonHelloRejection(error);
        if (rejection) {
          // Refusal codes are safe to expose. Peer messages and recovery links can echo credentials.
          const reason =
            KNOWN_HELLO_REJECTED_REASONS.find((item) => item === rejection.reason) ?? "unknown";
          const message = describeHelloRejection({ reason, accepts: [] });
          throw new BySpaceClientError("HELLO_REJECTED", message, reason);
        }
        throw new BySpaceClientError("CONNECTION_FAILED", "Could not connect to BySpace Host");
      }
    },
    async getDaemonStatus(request) {
      try {
        const { requestId, serverId, version, pid } = await connection.getDaemonStatus({
          ...request,
          includeProviders: false,
        });
        return { requestId, serverId, ...(version !== undefined ? { version } : {}), pid };
      } catch {
        throw new BySpaceClientError("DAEMON_STATUS_FAILED", "Could not read BySpace Host status");
      }
    },
    subscribeConnectionStatus(listener) {
      return observe((notify) =>
        connection.subscribeConnectionStatus(({ status }) => {
          if (status !== "disposed") notify(() => listener(status));
        }),
      );
    },
    async close() {
      for (const dispose of subscriptions) dispose();
      await connection.close();
    },
  };
  connections.set(client, connection);
  return client;
}

function createWorkspaceClient(connected: () => DaemonConnection): WorkspaceClient {
  return {
    addProject: async (...args) => connected().workspaceGit.addProject(...args),
    listProjects: async (...args) => connected().workspaceGit.listProjects(...args),
    openProject: async (...args) => connected().workspaceGit.openProject(...args),
    createWorkspace: async (...args) => connected().workspaceGit.createWorkspace(...args),
    fetchWorkspaces: async (...args) => connected().workspaceGit.fetchWorkspaces(...args),
    setWorkspaceLabel: async (...args) => connected().workspaceGit.setWorkspaceLabel(...args),
    listWorkspaceScripts: async (...args) => connected().workspaceGit.listWorkspaceScripts(...args),
    startWorkspaceScript: async (...args) => connected().workspaceGit.startWorkspaceScript(...args),
    stopWorkspaceScript: async (...args) => connected().workspaceGit.stopWorkspaceScript(...args),
    previewWorkspaceArchive: async (...args) =>
      connected().workspaceGit.previewWorkspaceArchive(...args),
    archiveWorkspace: async (workspaceId, review, requestId) => {
      if (!review) throw new TypeError("A Workspace archive review revision is required");
      return connected().workspaceGit.archiveWorkspace(workspaceId, requestId, { review });
    },
    inspectWorkspaceRecovery: async (...args) =>
      connected().workspaceGit.inspectWorkspaceRecovery(...args),
    restoreWorkspace: async (...args) => connected().workspaceGit.restoreWorkspace(...args),
  };
}

function createTerminalClient(
  connected: () => DaemonConnection,
  observe: (register: () => () => void) => () => void,
): TerminalClient {
  return {
    list: async ({ cwd, workspaceId }, requestId) => {
      requireWorkspaceId(workspaceId);
      return connected().terminal.listTerminals(cwd, requestId, { workspaceId });
    },
    attach: async (terminalId, requestId) =>
      connected().terminal.subscribeTerminal(terminalId, { requestId, restore: { mode: "live" } }),
    detach: (terminalId) => connected().terminal.unsubscribeTerminal(terminalId),
    onOutput: (terminalId, listener) =>
      observe(() =>
        connected().terminal.onTerminalStreamEvent((event) => {
          if (event.terminalId === terminalId && event.type !== "snapshot") listener(event.data);
        }),
      ),
    onExit: (terminalId, listener) =>
      observe(() =>
        connected().on("terminal_stream_exit", ({ payload }) => {
          if (payload.terminalId === terminalId) listener();
        }),
      ),
    resize: (terminalId, size) =>
      connected().terminal.sendTerminalInput(terminalId, { type: "resize", ...size }),
    capture: async (...args) => connected().terminal.captureTerminal(...args),
    close: async (...args) => connected().terminal.killTerminal(...args),
  };
}

function createScheduleClient(connected: () => DaemonConnection): ScheduleClient {
  return {
    scheduleCreate: async (...args) => connected().schedules.scheduleCreate(...args),
    scheduleList: async (...args) => connected().schedules.scheduleList(...args),
    scheduleInspect: async (...args) => connected().schedules.scheduleInspect(...args),
    scheduleLogs: async (...args) => connected().schedules.scheduleLogs(...args),
    schedulePause: async (...args) => connected().schedules.schedulePause(...args),
    scheduleResume: async (...args) => connected().schedules.scheduleResume(...args),
    scheduleDelete: async (...args) => connected().schedules.scheduleDelete(...args),
    scheduleRunOnce: async (...args) => connected().schedules.scheduleRunOnce(...args),
    scheduleUpdate: async (...args) => connected().schedules.scheduleUpdate(...args),
  };
}

function requireWorkspaceId(workspaceId: string): void {
  if (!workspaceId?.trim()) throw new TypeError("A Workspace ID is required");
}
