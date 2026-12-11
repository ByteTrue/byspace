import { DaemonConnection } from "@/daemon/daemon-connection";
import type { DaemonConnectionConfig } from "@/daemon/daemon-connection";
import type { HostConnection } from "@/types/host-connection";
import { getOrCreateConnectionId } from "./connection-id";
import { resolveAppVersion } from "./app-version";
import { buildDaemonWebSocketUrl, buildRelayWebSocketUrl, parseHostPort } from "./daemon-endpoints";

export interface DaemonProbeConnection {
  readonly lastError: string | null;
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

function detectAuthFailureReason(input: {
  config: DaemonConnectionConfig;
  reason: string | null;
  lastError: string | null;
}): DaemonAuthFailureReason | null {
  const hasPassword = Boolean(input.config.password);
  const details = [input.reason, input.lastError].filter(Boolean).join("\n").toLowerCase();
  if (
    details.includes("401") ||
    details.includes("4004") ||
    details.includes("unauthorized") ||
    details.includes("wrong daemon password") ||
    details.includes("password required") ||
    details.includes("incorrect password")
  ) {
    return hasPassword ? "incorrect_password" : "password_required";
  }
  if (!hasPassword) {
    return null;
  }
  // A relay closes an unproven or wrong password with 4004; a 4001 there is the hello deadline
  // and a 1006 is an abnormal drop. Reporting either as a password error sent a relay outage
  // hunting for a password that was already correct.
  if (input.config.e2ee?.enabled === true) {
    return null;
  }
  // A direct browser WebSocket upgrade rejected with 401 surfaces as a bare 1006, with no status
  // to read, so it is the only auth signal available on that path.
  return details.includes("code 1006") ? "incorrect_password" : null;
}

export class DaemonConnectionTestError extends Error {
  reason: string | null;
  lastError: string | null;
  authFailureReason: DaemonAuthFailureReason | null;

  constructor(
    message: string,
    details: {
      reason: string | null;
      lastError: string | null;
      authFailureReason?: DaemonAuthFailureReason | null;
    },
  ) {
    super(message);
    this.name = "DaemonConnectionTestError";
    this.reason = details.reason;
    this.lastError = details.lastError;
    this.authFailureReason = details.authFailureReason ?? null;
  }
}

export function getConnectionAuthFailureReason(error: unknown): DaemonAuthFailureReason | null {
  if (error instanceof DaemonConnectionTestError) {
    return error.authFailureReason;
  }
  if (error instanceof Error) {
    const msg = error.message.toLowerCase();
    if (msg.includes("incorrect password") || msg.includes("wrong daemon password")) {
      return "incorrect_password";
    }
    if (msg.includes("password required")) {
      return "password_required";
    }
  }
  return null;
}

export async function buildConnectionConfig(
  connection: HostConnection,
  serverId?: string,
  options?: {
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
  const base = {
    connectionId,
    appVersion: deps.resolveAppVersion() ?? undefined,
    suppressSendErrors: true,
    reconnect: { enabled: false },
    ...(options?.trace ? { trace: options.trace } : {}),
  };

  if (connection.type === "directTcp") {
    return {
      ...base,
      url: buildDaemonWebSocketUrl(connection.endpoint, { useTls: connection.useTls ?? false }),
      ...(connection.password ? { password: connection.password } : {}),
    };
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
    ...(connection.password ? { password: connection.password } : {}),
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
        const authFailureReason = detectAuthFailureReason({ config, reason, lastError });
        let message = pickBestReason(reason, lastError);
        if (authFailureReason === "incorrect_password") {
          message = "Incorrect password";
        } else if (authFailureReason === "password_required") {
          message = "Password required";
        }
        void connection.close().catch(() => undefined);
        reject(new DaemonConnectionTestError(message, { reason, lastError, authFailureReason }));
      });
  });
}

interface ProbeOptions {
  serverId?: string;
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
