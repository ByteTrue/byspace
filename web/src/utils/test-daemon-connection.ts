import {
  DaemonConnection,
  getDaemonHelloRejection,
  normalizeHelloRejection,
} from "@/daemon/daemon-connection";
import type {
  DaemonConnectionConfig,
  DaemonConnectionFailureInfo,
  DaemonHelloRejection,
} from "@/daemon/daemon-connection";
import type { HostConnection } from "@/types/host-connection";
import type { RelayHealthResult } from "@/hosts/connection-failure";
import { getOrCreateConnectionId } from "./connection-id";
import { getAppDeviceKeyStore } from "@/devices/device-key-store";
import { resolveAppVersion } from "./app-version";
import { buildDaemonWebSocketUrl, buildRelayWebSocketUrl, parseHostPort } from "./daemon-endpoints";
import { isRelayClientWebSocketUrl } from "@/protocol/daemon-endpoints";

export interface DaemonProbeConnection {
  readonly lastError: string | null;
  readonly helloRejection?: DaemonHelloRejection | null;
  readonly lastFailure?: DaemonConnectionFailureInfo | null;
  connect(): Promise<void>;
  close(): Promise<void>;
  mcp: {
    getLastServerInfoMessage(): { serverId: string; hostname: string | null } | null;
  };
}

export type RelayHealthProber = (input: {
  endpoint: string;
  useTls: boolean;
  timeoutMs?: number;
}) => Promise<RelayHealthResult>;

export interface DaemonConnectionDependencies<TConnection extends DaemonProbeConnection> {
  getConnectionId(): Promise<string>;
  resolveAppVersion(): string | null;
  createConnection(config: DaemonConnectionConfig): TConnection;
  /** Best-effort relay /health check used after a relay connection fails. */
  probeRelayHealth?: RelayHealthProber;
}

export const probeRelayHealth: RelayHealthProber = async ({ endpoint, useTls, timeoutMs }) => {
  if (typeof fetch !== "function") {
    return { reachable: false, error: "fetch is unavailable" };
  }
  let url: string;
  try {
    const hostPort = parseHostPort(endpoint);
    const host = hostPort.isIpv6 ? `[${hostPort.host}]` : hostPort.host;
    url = `${useTls ? "https" : "http"}://${host}:${hostPort.port}/health`;
  } catch (error) {
    return {
      reachable: false,
      status: null,
      error: error instanceof Error ? error.message : String(error),
    };
  }
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs ?? 1_000);
  try {
    const response = await fetch(url, {
      method: "GET",
      mode: "no-cors",
      cache: "no-store",
      signal: controller.signal,
    });
    const status = typeof response.status === "number" ? response.status : null;
    const reachable = status === null || status === 0 || status < 500;
    return {
      reachable,
      status,
      error: reachable ? null : `relay health check returned ${status}`,
    };
  } catch (error) {
    return {
      reachable: false,
      status: null,
      error: error instanceof Error ? error.message : String(error),
    };
  } finally {
    clearTimeout(timer);
  }
};

const defaultDaemonConnectionDependencies: DaemonConnectionDependencies<DaemonConnection> = {
  getConnectionId: getOrCreateConnectionId,
  resolveAppVersion,
  createConnection: (config) => new DaemonConnection(config),
  probeRelayHealth,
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
  phase: string | null;
  transport: string | null;
  closeCode: number | null;
  closeReason: string | null;
  relayHealth: RelayHealthResult | null;

  constructor(
    message: string,
    details: {
      reason: string | null;
      lastError: string | null;
      helloRejection?: DaemonHelloRejection | null;
      authFailureReason?: DaemonAuthFailureReason | null;
      phase?: string | null;
      transport?: string | null;
      closeCode?: number | null;
      closeReason?: string | null;
      relayHealth?: RelayHealthResult | null;
    },
  ) {
    super(message);
    this.name = "DaemonConnectionTestError";
    this.reason = details.reason;
    this.lastError = details.lastError;
    this.helloRejection =
      details.helloRejection ??
      (details.authFailureReason
        ? normalizeHelloRejection({ reason: details.authFailureReason, accepts: ["password"] })
        : null);
    this.authFailureReason =
      details.authFailureReason ?? deriveAuthFailureReason(this.helloRejection);
    this.phase = details.phase ?? null;
    this.transport = details.transport ?? null;
    this.closeCode = details.closeCode ?? null;
    this.closeReason = details.closeReason ?? null;
    this.relayHealth = details.relayHealth ?? null;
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
      transportKind: connection.type,
      url: buildDaemonWebSocketUrl(connection.endpoint, { useTls: connection.useTls ?? false }),
      ...(options?.password ? { password: options.password } : {}),
    };
  }
  if (connection.type === "directSocket") {
    return {
      ...base,
      transportKind: connection.type,
      url: `ws+unix://${connection.path}:/ws`,
      ...(options?.password ? { password: options.password } : {}),
    };
  }
  if (connection.type === "directPipe") {
    return {
      ...base,
      transportKind: connection.type,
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
    transportKind: connection.type,
    url: buildRelayWebSocketUrl({
      endpoint: connection.relayEndpoint,
      useTls: connection.useTls ?? false,
      serverId,
      ...(connection.routeId ? { routeId: connection.routeId } : {}),
    }),
    ...(options?.password ? { password: options.password } : {}),
    e2ee: { enabled: true, daemonPublicKeyB64: connection.daemonPublicKeyB64 },
  };
}

function relayProbeTargetFromConfig(config: DaemonConnectionConfig): {
  endpoint: string;
  useTls: boolean;
} | null {
  const isRelay =
    config.transportKind === "relay" ||
    config.e2ee?.enabled === true ||
    isRelayClientWebSocketUrl(config.url);
  if (!isRelay) return null;
  try {
    const parsed = new URL(config.url);
    if (parsed.protocol !== "ws:" && parsed.protocol !== "wss:") return null;
    const host = parsed.hostname.includes(":") ? `[${parsed.hostname}]` : parsed.hostname;
    const defaultPort = parsed.protocol === "wss:" ? "443" : "80";
    return {
      endpoint: `${host}:${parsed.port || defaultPort}`,
      useTls: parsed.protocol === "wss:",
    };
  } catch {
    return null;
  }
}

function finiteNumberOrNull(value: unknown): number | null {
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

function trimmedStringOrNull(value: unknown): string | null {
  return typeof value === "string" && value.trim() ? value.trim() : null;
}

function firstStringValue(...values: (string | null | undefined)[]): string | null {
  for (const value of values) {
    if (value != null) return value;
  }
  return null;
}

function firstNumberValue(...values: (number | null | undefined)[]): number | null {
  for (const value of values) {
    if (value != null) return value;
  }
  return null;
}

function failureDetailsFromUnknown(input: { error: unknown; connection: DaemonProbeConnection }): {
  phase: string | null;
  transport: string | null;
  closeCode: number | null;
  closeReason: string | null;
} {
  const { error, connection } = input;
  const record = error && typeof error === "object" ? (error as Record<string, unknown>) : null;
  const fromConnection = connection.lastFailure ?? null;
  return {
    phase: firstStringValue(trimmedStringOrNull(record?.phase), fromConnection?.phase),
    transport: firstStringValue(
      trimmedStringOrNull(record?.transport),
      trimmedStringOrNull(record?.transportKind),
      fromConnection?.transport,
    ),
    closeCode: firstNumberValue(finiteNumberOrNull(record?.closeCode), fromConnection?.closeCode),
    closeReason: firstStringValue(
      trimmedStringOrNull(record?.closeReason),
      fromConnection?.closeReason,
    ),
  };
}

async function bestEffortRelayHealth(input: {
  config: DaemonConnectionConfig;
  error: unknown;
  connection: DaemonProbeConnection;
  deps: Pick<DaemonConnectionDependencies<DaemonProbeConnection>, "probeRelayHealth">;
}): Promise<RelayHealthResult | null> {
  const target = relayProbeTargetFromConfig(input.config);
  if (!target) return null;
  const helloRejection =
    getDaemonHelloRejection(input.error) ?? input.connection.helloRejection ?? null;
  if (helloRejection) return null;
  const combined = [
    input.error instanceof Error ? input.error.message : String(input.error ?? ""),
    input.connection.lastError ?? "",
    input.connection.lastFailure?.message ?? "",
  ]
    .join(" ")
    .toLowerCase();
  if (combined.includes("e2ee") || combined.includes("encrypted channel")) return null;
  const prober = input.deps.probeRelayHealth ?? probeRelayHealth;
  try {
    const result = await prober({ ...target, timeoutMs: 800 });
    if (result && typeof result.reachable === "boolean") return result;
    return null;
  } catch (error) {
    return {
      reachable: false,
      status: null,
      error: error instanceof Error ? error.message : String(error),
    };
  }
}

export function connectAndProbe(
  config: DaemonConnectionConfig,
  timeoutMs: number,
): Promise<{ connection: DaemonConnection; serverId: string; hostname: string | null }>;
export function connectAndProbe<TConnection extends DaemonProbeConnection>(
  config: DaemonConnectionConfig,
  timeoutMs: number,
  deps: Pick<DaemonConnectionDependencies<TConnection>, "createConnection" | "probeRelayHealth">,
): Promise<{ connection: TConnection; serverId: string; hostname: string | null }>;
export function connectAndProbe(
  config: DaemonConnectionConfig,
  timeoutMs: number,
  deps: Pick<
    DaemonConnectionDependencies<DaemonProbeConnection>,
    "createConnection" | "probeRelayHealth"
  > = defaultDaemonConnectionDependencies,
): Promise<{ connection: DaemonProbeConnection; serverId: string; hostname: string | null }> {
  const connection = deps.createConnection(config);

  return new Promise<{
    connection: DaemonProbeConnection;
    serverId: string;
    hostname: string | null;
  }>((resolve, reject) => {
    const timer = setTimeout(() => {
      void (async () => {
        const timeoutError = new DaemonConnectionTestError("Connection timed out", {
          reason: "Connection timed out",
          lastError: connection.lastError ?? null,
          phase: "connect",
          transport: connection.lastFailure?.transport ?? config.transportKind ?? null,
        });
        const relayHealth = await bestEffortRelayHealth({
          config,
          error: timeoutError,
          connection,
          deps,
        });
        void connection.close().catch(() => undefined);
        reject(
          new DaemonConnectionTestError("Connection timed out", {
            reason: "Connection timed out",
            lastError: connection.lastError ?? null,
            phase: timeoutError.phase,
            transport: timeoutError.transport,
            relayHealth,
          }),
        );
      })();
    }, timeoutMs);

    void connection
      .connect()
      .then(() => {
        clearTimeout(timer);
        const serverInfo = connection.mcp.getLastServerInfoMessage();
        if (!serverInfo) {
          void (async () => {
            const missingError = new DaemonConnectionTestError("Missing server info message", {
              reason: "Missing server info message",
              lastError: connection.lastError ?? null,
              phase: "hello",
              transport: connection.lastFailure?.transport ?? config.transportKind ?? null,
            });
            const relayHealth = await bestEffortRelayHealth({
              config,
              error: missingError,
              connection,
              deps,
            });
            void connection.close().catch(() => undefined);
            reject(
              new DaemonConnectionTestError("Missing server info message", {
                reason: "Missing server info message",
                lastError: connection.lastError ?? null,
                phase: missingError.phase,
                transport: missingError.transport,
                relayHealth,
              }),
            );
          })();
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
        void (async () => {
          const reason = normalizeNonEmptyString(
            error instanceof Error ? error.message : String(error),
          );
          const lastError = normalizeNonEmptyString(connection.lastError);
          const helloRejection =
            getDaemonHelloRejection(error) ?? connection.helloRejection ?? null;
          const authFailureReason = deriveAuthFailureReason(helloRejection);
          let message = pickBestReason(reason, lastError);
          if (authFailureReason === "incorrect_password") {
            message = "Incorrect password";
          } else if (authFailureReason === "password_required") {
            message = "Password required";
          }
          const details = failureDetailsFromUnknown({ error, connection });
          const relayHealth = await bestEffortRelayHealth({
            config,
            error,
            connection,
            deps,
          });
          void connection.close().catch(() => undefined);
          reject(
            new DaemonConnectionTestError(message, {
              reason,
              lastError,
              helloRejection,
              authFailureReason,
              phase: details.phase,
              transport: details.transport ?? config.transportKind ?? null,
              closeCode: details.closeCode,
              closeReason: details.closeReason,
              relayHealth,
            }),
          );
        })();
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
