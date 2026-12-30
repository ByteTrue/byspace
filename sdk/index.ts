import { createAgentClient } from "./agent.js";
import type { AgentClient } from "./agent-types.js";
export * from "./agent-types.js";
import {
  DaemonConnection,
  describeHelloRejection,
  getDaemonHelloRejection,
} from "../web/src/daemon/daemon-connection.js";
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

export interface BySpaceClient {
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
      | "NOT_CONNECTED",
    message: string,
    readonly reason?: string,
  ) {
    super(message);
    this.name = "BySpaceClientError";
  }
}

const quiet = () => {};

export function createBySpaceClient(options: BySpaceClientOptions): BySpaceClient {
  if (
    options.serverId !== undefined &&
    (!options.serverId.trim() || options.serverId.trim() !== options.serverId)
  )
    throw new Error("Expected an exact Host ID");
  const connection = new DaemonConnection({
    url: options.url,
    serverId: options.serverId,
    password: options.password,
    connectionId: globalThis.crypto.randomUUID(),
    reconnect: { enabled: options.reconnect ?? true },
    logger: { debug: quiet, info: quiet, warn: quiet, error: quiet },
  });

  const subscriptions = new Set<() => void>();
  function observe(register: () => () => void): () => void {
    const unsubscribe = register();
    const dispose = () => {
      if (subscriptions.delete(dispose)) unsubscribe();
    };
    subscriptions.add(dispose);
    return dispose;
  }
  function connected(): DaemonConnection {
    if (!connection.isConnected) {
      throw new BySpaceClientError("NOT_CONNECTED", "Connect to the BySpace Host first");
    }
    return connection;
  }

  return {
    agent: createAgentClient(connection, subscriptions),
    workspace: createWorkspaceClient(connected),
    terminal: createTerminalClient(connected, observe),
    schedules: createScheduleClient(connected),
    async connect() {
      try {
        await connection.connect();
      } catch (error) {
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
      if (connection.getConnectionState().status === "disposed") return quiet;
      const dispose = observe(() =>
        connection.subscribeConnectionStatus(({ status }) => {
          if (status === "disposed") return;
          // A subscriber can close the client, so deliver outside the transport's state transition.
          queueMicrotask(() => {
            if (!subscriptions.has(dispose)) return;
            try {
              listener(status);
            } catch {
              // Match the shared connection's isolation between status observers.
            }
          });
        }),
      );
      return dispose;
    },
    async close() {
      for (const dispose of subscriptions) dispose();
      await connection.close();
    },
  };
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
