import { isLoopbackEndpoint } from "@/hooks/use-is-local-daemon";
import { parseHostPort } from "@/protocol/daemon-endpoints";
import type { ActiveConnection } from "@/runtime/host-runtime";
import type { HostConnection } from "@/types/host-connection";

export type HostConnectionKind = "local" | "relay" | "tailscale" | "ssh" | "direct" | "routed";

export interface HostConnectionDescriptor {
  kind: HostConnectionKind;
  detail: string | null;
}

const DEFAULT_DISPLAY_PORTS: ReadonlySet<number> = new Set([80, 443, 6767, 6777]);

export function formatConnectionEndpoint(endpoint: string): string {
  const trimmed = endpoint.trim();
  if (!trimmed) {
    return "";
  }
  try {
    const parsed = parseHostPort(trimmed);
    const host = parsed.isIpv6 ? `[${parsed.host}]` : parsed.host;
    if (DEFAULT_DISPLAY_PORTS.has(parsed.port)) {
      return host;
    }
    return `${host}:${parsed.port}`;
  } catch {
    return trimmed;
  }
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
  const trimmed = endpoint.trim();
  if (!trimmed) {
    return false;
  }
  try {
    const { host } = parseHostPort(trimmed);
    const lower = host.toLowerCase();
    if (lower.endsWith(".ts.net") || lower.endsWith(".tailscale.net")) {
      return true;
    }
    if (lower.startsWith("fd7a:115c:a1e0:")) {
      return true;
    }
    return isTailscaleCarrierGradeNatIpv4(lower);
  } catch {
    return false;
  }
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
  options?: { isLocalHost?: boolean },
): HostConnectionDescriptor {
  if (options?.isLocalHost || isLoopbackEndpoint(endpoint)) {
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
  options?: { isLocalHost?: boolean },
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
        detail: formatConnectionEndpoint(activeConnection.endpoint) || null,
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
      return { kind: "routed", detail: activeConnection.endpoint || null };
  }
}

export function describeHostConnection(
  connection: HostConnection | null | undefined,
  options?: { isLocalHost?: boolean },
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
        detail: formatConnectionEndpoint(connection.relayEndpoint) || null,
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
      return { kind: "routed", detail: connection.originServerId || null };
  }
}
