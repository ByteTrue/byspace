import { createAgentClient } from "./agent.js";
import type { AgentClient } from "./agent-types.js";
export * from "./agent-types.js";
import {
  DaemonConnection,
  describeHelloRejection,
  getDaemonHelloRejection,
} from "../web/src/daemon/daemon-connection.js";
import { KNOWN_HELLO_REJECTED_REASONS } from "../web/src/protocol/messages.js";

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
  connect(): Promise<void>;
  getDaemonStatus(options?: DaemonStatusOptions): Promise<DaemonStatus>;
  subscribeConnectionStatus(listener: (status: ConnectionStatus) => void): () => void;
  close(): Promise<void>;
}

export class BySpaceClientError extends Error {
  constructor(
    readonly code: "HELLO_REJECTED" | "CONNECTION_FAILED" | "DAEMON_STATUS_FAILED",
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

  return {
    agent: createAgentClient(connection, subscriptions),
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
      const unsubscribe = connection.subscribeConnectionStatus(({ status }) => {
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
      });
      const dispose = () => {
        subscriptions.delete(dispose);
        unsubscribe();
      };
      subscriptions.add(dispose);
      return dispose;
    },
    async close() {
      for (const dispose of subscriptions) dispose();
      await connection.close();
    },
  };
}
