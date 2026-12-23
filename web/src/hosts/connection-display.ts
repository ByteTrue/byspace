import { isLoopbackHostname, parseHostPort } from "@/protocol/daemon-endpoints";
import type { ActiveConnection } from "@/runtime/host-runtime";
import type { HostConnection, HostProfile } from "@/types/host-connection";

export type HostConnectionKind = "local" | "relay" | "tailscale" | "ssh" | "direct" | "routed";

export interface HostConnectionDescriptor {
  kind: HostConnectionKind;
  detail: string | null;
}

export interface DescribeConnectionOptions {
  isLocalHost?: boolean;
  originLabel?: string | null;
}

/** The route a host row names before one is active: the pinned route, else the first saved route. */
export function resolveHostDisplayConnection(
  host: HostProfile | null | undefined,
): HostConnection | null {
  if (!host) return null;
  if (host.pinnedConnectionId) {
    const pinned = host.connections.find((connection) => connection.id === host.pinnedConnectionId);
    if (pinned) return pinned;
  }
  return host.connections[0] ?? null;
}

const DEFAULT_DISPLAY_PORTS: ReadonlySet<number> = new Set([80, 443, 6767, 6777]);

interface DisplayEndpoint {
  host: string;
  port: number | null;
  isIpv6: boolean;
}

function parseDisplayEndpoint(endpoint: string): DisplayEndpoint | null {
  const trimmed = endpoint.trim();
  if (!trimmed) {
    return null;
  }
  try {
    const parsed = parseHostPort(trimmed);
    return { host: parsed.host, port: parsed.port, isIpv6: parsed.isIpv6 };
  } catch {
    // Fall through: saved routes and badges can name a host without a port.
  }
  if (trimmed.startsWith("[")) {
    const match = trimmed.match(/^\[([^\]]+)\](?::.*)?$/);
    if (!match) return null;
    const host = match[1]?.trim();
    return host ? { host, port: null, isIpv6: true } : null;
  }
  if (trimmed.includes(":")) {
    const colonCount = (trimmed.match(/:/g) ?? []).length;
    if (colonCount >= 2) {
      return { host: trimmed, port: null, isIpv6: true };
    }
    return null;
  }
  return { host: trimmed, port: null, isIpv6: false };
}

export function formatConnectionEndpoint(endpoint: string): string {
  const trimmed = endpoint.trim();
  if (!trimmed) {
    return "";
  }
  const parsed = parseDisplayEndpoint(trimmed);
  if (!parsed) {
    return trimmed;
  }
  const host = parsed.isIpv6 ? `[${parsed.host}]` : parsed.host;
  if (parsed.port === null || DEFAULT_DISPLAY_PORTS.has(parsed.port)) {
    return host;
  }
  return `${host}:${parsed.port}`;
}

function isTailscaleCarrierGradeNatIpv4(host: string): boolean {
  const parts = host.split(".");
  if (parts.length !== 4) {
    return false;
  }
  const octets = parts.map((part) => (part && /^\d+$/.test(part) ? Number(part) : Number.NaN));
  if (octets.some((octet) => !Number.isInteger(octet) || octet < 0 || octet > 255)) {
    return false;
  }
  return octets[0] === 100 && octets[1] >= 64 && octets[1] <= 127;
}

export function isTailscaleEndpoint(endpoint: string): boolean {
  const parsed = parseDisplayEndpoint(endpoint);
  if (!parsed) {
    return false;
  }
  const lower = parsed.host.toLowerCase();
  if (lower.endsWith(".ts.net") || lower.endsWith(".tailscale.net")) {
    return true;
  }
  if (lower.startsWith("fd7a:115c:a1e0:")) {
    return true;
  }
  return isTailscaleCarrierGradeNatIpv4(lower);
}

function isLoopbackDisplayEndpoint(endpoint: string): boolean {
  const parsed = parseDisplayEndpoint(endpoint);
  if (!parsed) {
    return false;
  }
  const lower = parsed.host.toLowerCase();
  return isLoopbackHostname(lower) || lower === "0.0.0.0" || lower === "::";
}

function shortenSocketPath(path: string): string {
  const segments = path.split(/[\\/]/).filter(Boolean);
  if (segments.length <= 2) return path;
  return `…/${segments.slice(-2).join("/")}`;
}

function shortenPipePath(path: string): string {
  return path.replace(/^\\\\\.\\pipe\\/i, "");
}

function describeDirectEndpoint(
  endpoint: string,
  options?: DescribeConnectionOptions,
): HostConnectionDescriptor {
  if (options?.isLocalHost || isLoopbackDisplayEndpoint(endpoint)) {
    return { kind: "local", detail: null };
  }
  const detail = formatConnectionEndpoint(endpoint) || null;
  if (isTailscaleEndpoint(endpoint)) {
    return { kind: "tailscale", detail };
  }
  return { kind: "direct", detail };
}

export function describeActiveConnection(
  activeConnection: ActiveConnection | null | undefined,
  options?: DescribeConnectionOptions,
): HostConnectionDescriptor | null {
  if (options?.isLocalHost) {
    return { kind: "local", detail: null };
  }
  if (!activeConnection) {
    return null;
  }
  switch (activeConnection.type) {
    case "relay":
      return {
        kind: "relay",
        detail:
          activeConnection.label?.trim() ||
          formatConnectionEndpoint(activeConnection.endpoint) ||
          null,
      };
    case "directTcp":
      return describeDirectEndpoint(activeConnection.endpoint, options);
    case "directSocket":
      return { kind: "local", detail: shortenSocketPath(activeConnection.endpoint) };
    case "directPipe":
      return { kind: "local", detail: shortenPipePath(activeConnection.endpoint) };
    case "remoteSsh":
      return { kind: "ssh", detail: activeConnection.endpoint || null };
    case "routed":
      return {
        kind: "routed",
        detail: options?.originLabel?.trim() || activeConnection.endpoint || null,
      };
  }
}

export function describeHostConnection(
  connection: HostConnection | null | undefined,
  options?: DescribeConnectionOptions,
): HostConnectionDescriptor | null {
  if (options?.isLocalHost) {
    return { kind: "local", detail: null };
  }
  if (!connection) {
    return null;
  }
  switch (connection.type) {
    case "relay":
      return {
        kind: "relay",
        detail:
          connection.label?.trim() || formatConnectionEndpoint(connection.relayEndpoint) || null,
      };
    case "directTcp":
      return describeDirectEndpoint(connection.endpoint, options);
    case "directSocket":
      return { kind: "local", detail: shortenSocketPath(connection.path) };
    case "directPipe":
      return { kind: "local", detail: shortenPipePath(connection.path) };
    case "remoteSsh":
      return { kind: "ssh", detail: connection.host || null };
    case "routed":
      return {
        kind: "routed",
        detail: options?.originLabel?.trim() || connection.originServerId || null,
      };
  }
}
