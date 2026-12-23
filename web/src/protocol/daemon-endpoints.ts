import { RELAY_ROUTE_ID_PATTERN, type ConnectionOffer } from "./connection-offer";

export interface HostPortParts {
  host: string;
  port: number;
  isIpv6: boolean;
}

export interface ConnectionUriParts extends HostPortParts {
  useTls: boolean;
}

export interface ParsedConnectionUri extends ConnectionUriParts {
  password?: string;
  invite?: string;
}

export interface ParsedRelayConnectionUri {
  offer: ConnectionOffer;
  password?: string;
}

function readSingleOptionalInvite(
  searchParams: URLSearchParams,
  context: string,
): string | undefined {
  const invites = searchParams.getAll("invite");
  if (invites.length > 1) {
    throw new Error(`${context} has duplicate invite parameters`);
  }
  const invite = invites[0];
  return invite && invite.length > 0 ? invite : undefined;
}

export function normalizeHostname(url: URL): string {
  return url.hostname.toLowerCase().replace(/^\[|\]$/g, "");
}

function ipv4Loopback(host: string): boolean {
  return /^127(?:\.\d{1,3}){3}$/.test(host);
}

/** True for a host name that never leaves this machine. */
export function isLoopbackHostname(host: string): boolean {
  return (
    host === "localhost" ||
    host.endsWith(".localhost") ||
    host === "::1" ||
    ipv4Loopback(host) ||
    host === "::ffff:127.0.0.1"
  );
}

function readRelayRouteFromParams(searchParams: URLSearchParams): string | undefined {
  const routes = searchParams.getAll("route");
  if (routes.length > 1) {
    throw new Error("Relay connection URI has duplicate route parameters");
  }
  const routeId = routes[0];
  if (routeId !== undefined && !RELAY_ROUTE_ID_PATTERN.test(routeId)) {
    throw new Error("Relay connection URI has an invalid route");
  }
  return routeId;
}

function readRelaySecurityFromParams(searchParams: URLSearchParams): "protected" | undefined {
  const values = searchParams.getAll("security");
  if (values.length > 1) {
    throw new Error("Relay connection URI has duplicate security parameters");
  }
  const security = values[0];
  if (security !== undefined && security !== "protected") {
    throw new Error("Relay connection URI has an unsupported security mode");
  }
  return security;
}

function readRelayLabelFromParams(searchParams: URLSearchParams): string | undefined {
  const values = searchParams.getAll("label");
  if (values.length > 1) {
    throw new Error("Relay connection URI has duplicate label parameters");
  }
  const label = values[0]?.trim();
  return label ? label : undefined;
}

export function parseRelayConnectionUri(input: string): ParsedRelayConnectionUri {
  const trimmed = input.trim();
  const connectIndex = trimmed.indexOf("#connect=");
  const uri =
    connectIndex >= 0
      ? decodeURIComponent(trimmed.slice(connectIndex + "#connect=".length))
      : trimmed;
  let url: URL;
  try {
    url = new URL(uri);
  } catch {
    throw new Error("Invalid relay connection URI");
  }
  if (url.protocol !== "relay:" || !url.hostname || !url.port || url.username || url.password) {
    throw new Error("Invalid relay connection URI");
  }
  const serverId = decodeURIComponent(url.pathname.slice(1));
  const keys = url.searchParams.getAll("key");
  if (keys.length > 1) {
    throw new Error("Relay connection URI requires a server id and key");
  }
  const key = keys[0];
  if (!serverId || !key || serverId.includes("/")) {
    throw new Error("Relay connection URI requires a server id and key");
  }
  const endpoint = normalizeHostPort(url.host);
  const password = url.searchParams.get("password") || undefined;
  const security = readRelaySecurityFromParams(url.searchParams);
  const routeId = readRelayRouteFromParams(url.searchParams);
  const invite = readSingleOptionalInvite(url.searchParams, "Relay connection URI");
  const label = readRelayLabelFromParams(url.searchParams);
  const useTls = url.searchParams.get("ssl") === "true";
  const minimumSecurityMode = security ? { minimumSecurityMode: security } : {};
  const common = {
    serverId,
    daemonPublicKeyB64: key,
    ...minimumSecurityMode,
    ...(label ? { label } : {}),
    ...(invite ? { invite } : {}),
  };
  return {
    offer: routeId
      ? {
          v: 3,
          ...common,
          relay: { endpoint, useTls, routeId },
        }
      : {
          v: 2,
          ...common,
          relay: { endpoint, useTls },
        },
    ...(password ? { password } : {}),
  };
}

function relayEndpointDefaultsToTls(endpoint: string): boolean {
  try {
    return parseHostPort(endpoint).port === 443;
  } catch {
    return false;
  }
}

export function serializeRelayConnectionUri(parts: ParsedRelayConnectionUri): string {
  const url = new URL(
    `relay://${parts.offer.relay.endpoint}/${encodeURIComponent(parts.offer.serverId)}`,
  );
  url.searchParams.set("key", parts.offer.daemonPublicKeyB64);
  let useTls = parts.offer.relay.useTls;
  if (parts.offer.v === 3) {
    if (!RELAY_ROUTE_ID_PATTERN.test(parts.offer.relay.routeId)) {
      throw new Error("Relay connection URI has an invalid route");
    }
    url.searchParams.set("route", parts.offer.relay.routeId);
    useTls ??= relayEndpointDefaultsToTls(parts.offer.relay.endpoint);
  }
  if (useTls) url.searchParams.set("ssl", "true");
  if (parts.offer.minimumSecurityMode) {
    url.searchParams.set("security", parts.offer.minimumSecurityMode);
  }
  if (parts.password) url.searchParams.set("password", parts.password);
  if (parts.offer.label) url.searchParams.set("label", parts.offer.label);
  if (parts.offer.invite) url.searchParams.set("invite", parts.offer.invite);
  return url.toString();
}

export type RelayRole = "server" | "client";
// The relay protocol is v2 only. v1 was removed, and the relay rejects any other value.
export const CURRENT_RELAY_PROTOCOL_VERSION = "2";
// The hosted relay lives on the app origin.
//
// `relay.byspace.cc.cd` was a second hostname for the same Worker, from when the relay was its own
// service. The Worker serves `/ws` on the app origin (`run_worker_first`), so the extra hostname was
// a second route to the same Durable Object namespace and a second thing to keep pointing somewhere.
// Retired: one origin per channel carries both the PWA and its relay, which is what a pairing offer
// already assumes.
export const DEFAULT_RELAY_ENDPOINT = "app.byspace.cc.cd:443";

export function isBySpaceHostedRelayEndpoint(value: string | undefined): boolean {
  return value === DEFAULT_RELAY_ENDPOINT;
}

function parsePort(portStr: string, context: string): number {
  const port = Number(portStr);
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    throw new Error(`${context}: port must be between 1 and 65535`);
  }
  return port;
}

export function parseHostPort(input: string): HostPortParts {
  const trimmed = input.trim();
  if (!trimmed) {
    throw new Error("Host is required");
  }

  // IPv6: [::1]:6777
  if (trimmed.startsWith("[")) {
    const match = trimmed.match(/^\[([^\]]+)\]:(\d{1,5})$/);
    if (!match) {
      throw new Error("Invalid host:port (expected [::1]:6777)");
    }
    const host = match[1].trim();
    if (!host) throw new Error("Host is required");
    const port = parsePort(match[2], "Invalid host:port");
    return { host, port, isIpv6: true };
  }

  const match = trimmed.match(/^(.+):(\d{1,5})$/);
  if (!match) {
    throw new Error("Invalid host:port (expected localhost:6777)");
  }
  const host = match[1].trim();
  if (!host) throw new Error("Host is required");
  const port = parsePort(match[2], "Invalid host:port");
  return { host, port, isIpv6: false };
}

export function normalizeHostPort(input: string): string {
  const { host, port, isIpv6 } = parseHostPort(input);
  return isIpv6 ? `[${host}]:${port}` : `${host}:${port}`;
}

/**
 * Normalize a relay endpoint, filling in the port the endpoint implies.
 *
 * A bare host is a legitimate relay endpoint — the scheme decides the port — but `parseHostPort`
 * rejects it, so pairing links minted before the port was filled in (and anything a user types by
 * hand) failed with `Invalid host:port (expected localhost:6777)`.
 */
export function normalizeRelayEndpointHostPort(input: string, useTls?: boolean): string {
  const trimmed = input.trim();
  if (!trimmed) {
    throw new Error("Host is required");
  }
  try {
    const { host, port, isIpv6 } = parseHostPort(trimmed);
    const normalizedHost = host.toLowerCase();
    return isIpv6 ? `[${normalizedHost}]:${port}` : `${normalizedHost}:${port}`;
  } catch {
    // No port: fall through and add the one the scheme implies.
  }
  const bracketed = trimmed.startsWith("[") && trimmed.endsWith("]");
  const host = (bracketed ? trimmed.slice(1, -1) : trimmed).toLowerCase();
  if (!host) {
    throw new Error("Host is required");
  }
  const port = useTls === false ? 80 : 443;
  return bracketed ? `[${host}]:${port}` : `${host}:${port}`;
}

export function parseConnectionUri(input: string): ParsedConnectionUri {
  const trimmed = input.trim();
  if (!trimmed) {
    throw new Error("Connection URI is required");
  }

  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error("Invalid connection URI");
  }

  if (parsed.protocol !== "tcp:") {
    throw new Error("Connection URI protocol must be tcp:");
  }
  if (!parsed.hostname) {
    throw new Error("Connection URI host is required");
  }
  if (!parsed.port) {
    throw new Error("Connection URI port is required");
  }
  if (parsed.username || parsed.password) {
    throw new Error("Connection URI userinfo is not supported");
  }

  const isIpv6 = parsed.hostname.startsWith("[") && parsed.hostname.endsWith("]");
  const host = isIpv6 ? parsed.hostname.slice(1, -1) : parsed.hostname;
  const password = parsed.searchParams.get("password") || undefined;
  const invite = readSingleOptionalInvite(parsed.searchParams, "Connection URI");

  return {
    host,
    port: parsePort(parsed.port, "Invalid connection URI"),
    isIpv6,
    useTls: parsed.searchParams.get("ssl") === "true",
    ...(password ? { password } : {}),
    ...(invite ? { invite } : {}),
  };
}

export function serializeConnectionUri(parts: ConnectionUriParts): string {
  return createConnectionUri(parts).toString();
}

export function serializeConnectionUriForStorage(parts: ParsedConnectionUri): string {
  const url = createConnectionUri(parts);
  if (parts.password) {
    url.searchParams.set("password", parts.password);
  }
  if (parts.invite) {
    url.searchParams.set("invite", parts.invite);
  }
  return url.toString();
}

function createConnectionUri(parts: ConnectionUriParts): URL {
  const hostPart = parts.isIpv6 ? `[${parts.host}]` : parts.host;
  const url = new URL(`tcp://${hostPart}:${parts.port}`);
  if (parts.useTls) {
    url.searchParams.set("ssl", "true");
  }
  return url;
}

export function normalizeLoopbackToLocalhost(endpoint: string): string {
  const { host, port, isIpv6 } = parseHostPort(endpoint);
  if (host === "127.0.0.1" || (!isIpv6 && host === "0.0.0.0")) {
    return `localhost:${port}`;
  }
  if (isIpv6 && (host === "::1" || host === "::")) {
    return `localhost:${port}`;
  }
  return endpoint;
}

// normalizeEndpoint is the canonical spelling for comparing two references to the same endpoint:
// the port is normalized and a loopback address becomes `localhost`, so an endpoint the user typed
// as 127.0.0.1 matches the same one the daemon reports as localhost.
export function normalizeEndpoint(endpoint: string): string {
  return normalizeLoopbackToLocalhost(normalizeHostPort(endpoint));
}

export function deriveLabelFromEndpoint(endpoint: string): string {
  try {
    const { host } = parseHostPort(endpoint);
    return host || "Unnamed Host";
  } catch {
    return "Unnamed Host";
  }
}

export interface WebSocketUrlOptions {
  useTls: boolean;
}

export function buildDaemonWebSocketUrl(endpoint: string, opts: WebSocketUrlOptions): string {
  const { host, port, isIpv6 } = parseHostPort(endpoint);
  const protocol = opts.useTls ? "wss" : "ws";
  const hostPart = isIpv6 ? `[${host}]` : host;
  return new URL(`${protocol}://${hostPart}:${port}/ws`).toString();
}

export function buildRelayWebSocketUrl(params: {
  endpoint: string;
  useTls: boolean;
  serverId: string;
  routeId?: string;
  role: RelayRole;
  /**
   * Per-connection routing identifier used by the daemon to open server data sockets.
   * Clients should NOT provide this — the relay assigns a routing ID on connect.
   */
  connectionId?: string;
}): string {
  const { host, port, isIpv6 } = parseHostPort(params.endpoint);
  const protocol = params.useTls ? "wss" : "ws";
  const hostPart = isIpv6 ? `[${host}]` : host;
  const url = new URL(`${protocol}://${hostPart}:${port}/ws`);
  url.searchParams.set("serverId", params.routeId ?? params.serverId);
  url.searchParams.set("role", params.role);
  url.searchParams.set("v", CURRENT_RELAY_PROTOCOL_VERSION);
  if (params.connectionId) {
    url.searchParams.set("connectionId", params.connectionId);
  }
  return url.toString();
}

export function extractHostPortFromWebSocketUrl(wsUrl: string): string {
  const parsed = new URL(wsUrl);
  if (parsed.protocol !== "ws:" && parsed.protocol !== "wss:") {
    throw new Error("Invalid WebSocket URL protocol");
  }
  if (parsed.pathname.replace(/\/+$/, "") !== "/ws") {
    throw new Error("Invalid WebSocket URL (expected /ws path)");
  }

  const host = parsed.hostname;
  let port: number;
  if (parsed.port) {
    port = Number(parsed.port);
  } else if (parsed.protocol === "wss:") {
    port = 443;
  } else {
    port = 80;
  }
  if (!host) {
    throw new Error("Invalid WebSocket URL (missing hostname)");
  }
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    throw new Error("Invalid WebSocket URL (invalid port)");
  }

  const isIpv6 = host.includes(":") && !host.startsWith("[") && !host.endsWith("]");
  return isIpv6 ? `[${host}]:${port}` : `${host}:${port}`;
}

export function isRelayClientWebSocketUrl(url: string): boolean {
  try {
    const parsed = new URL(url);
    return parsed.searchParams.get("role") === "client" && parsed.searchParams.has("serverId");
  } catch {
    return false;
  }
}
