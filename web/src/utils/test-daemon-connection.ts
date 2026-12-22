import { DaemonConnection, getDaemonHelloRejection } from "@/daemon/daemon-connection";
import type { DaemonConnectionConfig, DaemonHelloRejection } from "@/daemon/daemon-connection";
import type { HostConnection } from "@/types/host-connection";
import { getOrCreateConnectionId } from "./connection-id";
import { getAppDeviceKeyStore } from "@/devices/device-key-store";
import { resolveAppVersion } from "./app-version";
import { buildDaemonWebSocketUrl, buildRelayWebSocketUrl, parseHostPort } from "./daemon-endpoints";

export interface DaemonProbeConnection {
  readonly lastError: string | null;
  readonly helloRejection?: DaemonHelloRejection | null;
  connect(): Promise<void>;
  close(): Promise<void>;
  getLastServerInfoMessage(): { serverId: string; hostname: string | null } | null;
}

export interface DaemonConnectionDependencies<TConnection extends DaemonProbeConnection> {
  getConnectionId(): Promise<string>;
  resolveAppVersion(): string | null;
  createConnection(config: DaemonConnectionConfig): TConnection;
}

const defaultDaemonConnectionDependencies: DaemonConnectionDependencies<DaemonConnection> = {
  getConnectionId: getOrCreateConnectionId,
  resolveAppVersion,
  createConnection: (config) => new DaemonConnection(config),
};

function normalizeNonEmptyString(value: unknown): string | null {
  if (typeof value !== "string") return null;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

function pickBestReason(reason: string | null, lastError: string | null): string {
  const genericReason =
    reason &&
    (reason.toLowerCase() === "transport error" || reason.toLowerCase() === "transport closed");
  const genericLastError =
    lastError &&
    (lastError.toLowerCase() === "transport error" ||
      lastError.toLowerCase() === "transport closed" ||
      lastError.toLowerCase() === "unable to connect");

  if (genericReason && lastError && !genericLastError) {
    return lastError;
  }
  if (reason) return reason;
  if (lastError) return lastError;
  return "Unable to connect";
}

export interface DaemonConnectionBrowserContext {
  isWeb: boolean;
  protocol: string | null;
}

function readBrowserConnectionContext(): DaemonConnectionBrowserContext {
  if (typeof window === "undefined") {
    return { isWeb: false, protocol: null };
  }
  return {
    isWeb: true,
    protocol: window.location.protocol,
  };
}

export function assertDirectTcpConnectionAllowed(
  connection: HostConnection,
  context: DaemonConnectionBrowserContext = readBrowserConnectionContext(),
): void {
  if (
    connection.type !== "directTcp" ||
    !context.isWeb ||
    context.protocol !== "https:" ||
    connection.useTls
  ) {
    return;
  }

  let host: string;
  try {
    host = parseHostPort(connection.endpoint).host.toLowerCase();
  } catch {
    return;
  }
  if (
    host === "localhost" ||
    host.endsWith(".localhost") ||
    host === "127.0.0.1" ||
    host === "::1"
  ) {
    return;
  }

  throw new Error(
    "Insecure direct connections are unavailable from hosted HTTPS pages. Enable SSL or the relay.",
  );
}

export type DaemonAuthFailureReason = "password_required" | "incorrect_password";

function deriveAuthFailureReason(
  rejection: DaemonHelloRejection | null,
): DaemonAuthFailureReason | null {
  if (!rejection) return null;
  if (rejection.reason === "password_required" || rejection.reason === "incorrect_password") {
    return rejection.reason;
  }
  return null;
}

export class DaemonConnectionTestError extends Error {
  reason: string | null;
  lastError: string | null;
  helloRejection: DaemonHelloRejection | null;
  authFailureReason: DaemonAuthFailureReason | null;

  constructor(
    message: string,
    details: {
      reason: string | null;
      lastError: string | null;
      helloRejection?: DaemonHelloRejection | null;
      authFailureReason?: DaemonAuthFailureReason | null;
    },
  ) {
    super(message);
    this.name = "DaemonConnectionTestError";
    this.reason = details.reason;
    this.lastError = details.lastError;
    this.helloRejection = details.helloRejection ?? null;
    this.authFailureReason =
      details.authFailureReason ?? deriveAuthFailureReason(this.helloRejection);
  }
}

export function getConnectionHelloRejection(error: unknown): DaemonHelloRejection | null {
  if (error instanceof DaemonConnectionTestError) return error.helloRejection;
  return getDaemonHelloRejection(error);
}

export function getConnectionAuthFailureReason(error: unknown): DaemonAuthFailureReason | null {
  if (error instanceof DaemonConnectionTestError) return error.authFailureReason;
  return deriveAuthFailureReason(getDaemonHelloRejection(error));
}

function buildProbeBaseConfig(
  connectionId: string,
  appVersion: string | null,
  serverId: string | undefined,
  options:
    | {
        invite?: string;
        trace?: DaemonConnectionConfig["trace"];
      }
    | undefined,
): Omit<DaemonConnectionConfig, "url"> {
  return {
    connectionId,
    appVersion: appVersion ?? undefined,
    suppressSendErrors: true,
    reconnect: { enabled: false },
    deviceKeyStore: getAppDeviceKeyStore(),
    ...(serverId ? { serverId } : {}),
    ...(options?.invite ? { invite: options.invite } : {}),
    ...(options?.trace ? { trace: options.trace } : {}),
  };
}

export async function buildConnectionConfig(
  connection: HostConnection,
  serverId?: string,
  options?: {
    password?: string;
    invite?: string;
    trace?: DaemonConnectionConfig["trace"];
    browserContext?: DaemonConnectionBrowserContext;
  },
  deps: Pick<
    DaemonConnectionDependencies<DaemonProbeConnection>,
    "getConnectionId" | "resolveAppVersion"
  > = defaultDaemonConnectionDependencies,
): Promise<DaemonConnectionConfig> {
  assertDirectTcpConnectionAllowed(connection, options?.browserContext);
  const connectionId = await deps.getConnectionId();
  const base = buildProbeBaseConfig(connectionId, deps.resolveAppVersion(), serverId, options);

  if (connection.type === "directTcp") {
    return {
      ...base,
      url: buildDaemonWebSocketUrl(connection.endpoint, { useTls: connection.useTls ?? false }),
      ...(options?.password ? { password: options.password } : {}),
    };
  }
  if (connection.type === "directSocket") {
    return {
      ...base,
      url: `ws+unix://${connection.path}:/ws`,
      ...(options?.password ? { password: options.password } : {}),
    };
  }
  if (connection.type === "directPipe") {
    return {
      ...base,
      url: "ws://localhost/ws",
      ...(options?.password ? { password: options.password } : {}),
    };
  }
  if (connection.type === "remoteSsh") {
    throw new Error("Remote SSH is only available in the desktop app.");
  }
  if (connection.type === "routed") {
    throw new Error("Routed connections require an origin host");
  }

  if (!serverId) {
    throw new Error("serverId is required to probe a relay connection");
  }

  return {
    ...base,
    url: buildRelayWebSocketUrl({
      endpoint: connection.relayEndpoint,
      useTls: connection.useTls ?? false,
      serverId,
    }),
    ...(options?.password ? { password: options.password } : {}),
    e2ee: { enabled: true, daemonPublicKeyB64: connection.daemonPublicKeyB64 },
  };
}

export function connectAndProbe(
  config: DaemonConnectionConfig,
  timeoutMs: number,
): Promise<{ connection: DaemonConnection; serverId: string; hostname: string | null }>;
export function connectAndProbe<TConnection extends DaemonProbeConnection>(
  config: DaemonConnectionConfig,
  timeoutMs: number,
  deps: Pick<DaemonConnectionDependencies<TConnection>, "createConnection">,
): Promise<{ connection: TConnection; serverId: string; hostname: string | null }>;
export function connectAndProbe(
  config: DaemonConnectionConfig,
  timeoutMs: number,
  deps: Pick<
    DaemonConnectionDependencies<DaemonProbeConnection>,
    "createConnection"
  > = defaultDaemonConnectionDependencies,
): Promise<{ connection: DaemonProbeConnection; serverId: string; hostname: string | null }> {
  const connection = deps.createConnection(config);

  return new Promise<{
    connection: DaemonProbeConnection;
    serverId: string;
    hostname: string | null;
  }>((resolve, reject) => {
    const timer = setTimeout(() => {
      void connection.close().catch(() => undefined);
      reject(
        new DaemonConnectionTestError("Connection timed out", {
          reason: "Connection timed out",
          lastError: connection.lastError ?? null,
        }),
      );
    }, timeoutMs);

    void connection
      .connect()
      .then(() => {
        clearTimeout(timer);
        const serverInfo = connection.getLastServerInfoMessage();
        if (!serverInfo) {
          void connection.close().catch(() => undefined);
          reject(
            new DaemonConnectionTestError("Missing server info message", {
              reason: "Missing server info message",
              lastError: connection.lastError ?? null,
            }),
          );
          return;
        }
        resolve({
          connection,
          serverId: serverInfo.serverId,
          hostname: serverInfo.hostname,
        });
        return;
      })
      .catch((error) => {
        clearTimeout(timer);
        const reason = normalizeNonEmptyString(
          error instanceof Error ? error.message : String(error),
        );
        const lastError = normalizeNonEmptyString(connection.lastError);
        const helloRejection = getDaemonHelloRejection(error) ?? connection.helloRejection ?? null;
        const authFailureReason = deriveAuthFailureReason(helloRejection);
        let message = pickBestReason(reason, lastError);
        if (authFailureReason === "incorrect_password") {
          message = "Incorrect password";
        } else if (authFailureReason === "password_required") {
          message = "Password required";
        }
        void connection.close().catch(() => undefined);
        reject(
          new DaemonConnectionTestError(message, {
            reason,
            lastError,
            helloRejection,
            authFailureReason,
          }),
        );
      });
  });
}

interface ProbeOptions {
  serverId?: string;
  password?: string;
  invite?: string;
  timeoutMs?: number;
  trace?: DaemonConnectionConfig["trace"];
  browserContext?: DaemonConnectionBrowserContext;
}

function resolveTimeout(connection: HostConnection, options?: ProbeOptions): number {
  if (options?.timeoutMs) return options.timeoutMs;
  return connection.type === "relay" ? 10_000 : 6_000;
}

export function connectToDaemon(
  connection: HostConnection,
  options?: ProbeOptions,
): Promise<{ connection: DaemonConnection; serverId: string; hostname: string | null }>;
export function connectToDaemon<TConnection extends DaemonProbeConnection>(
  connection: HostConnection,
  options: ProbeOptions | undefined,
  deps: DaemonConnectionDependencies<TConnection>,
): Promise<{ connection: TConnection; serverId: string; hostname: string | null }>;
export async function connectToDaemon(
  connection: HostConnection,
  options?: ProbeOptions,
  deps: DaemonConnectionDependencies<DaemonProbeConnection> = defaultDaemonConnectionDependencies,
): Promise<{ connection: DaemonProbeConnection; serverId: string; hostname: string | null }> {
  const config = await buildConnectionConfig(connection, options?.serverId, options, deps);
  return connectAndProbe(config, resolveTimeout(connection, options), deps);
}
