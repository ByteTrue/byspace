import { isLoopbackHostname } from "@/protocol/daemon-endpoints";
import type { RelayEndpoint } from "@/protocol/messages";

export const OFFICIAL_RELAY_ENDPOINT_ID = "relay_official";
export const OVERRIDE_RELAY_ENDPOINT_ID = "relay_override";
export const OFFICIAL_RELAY_LABEL = "Official relay";
export const OFFICIAL_RELAY_ENDPOINT = "app.byspace.cc.cd:443";

export interface NormalizedRelayAddress {
  address: string;
  useTls: boolean;
}

export interface RelayEndpointAddressIdentity {
  address: string;
  useTls: boolean;
}

export interface RelayHostPortParts {
  host: string;
  port: string;
  isIpv6: boolean;
}

function defaultPort(useTls: boolean): string {
  return useTls ? "443" : "80";
}

function validatePort(portText: string): string {
  if (!/^\d{1,5}$/.test(portText)) throw new Error("Relay port must be between 1 and 65535");
  const port = Number(portText);
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    throw new Error("Relay port must be between 1 and 65535");
  }
  return String(port);
}

function formatHostPort(host: string, port: string, isIpv6: boolean): string {
  return isIpv6 ? `[${host}]:${port}` : `${host}:${port}`;
}

function normalizeUrlRelayAddress(trimmed: string): NormalizedRelayAddress {
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error("Invalid relay address");
  }
  if (!parsed.hostname) throw new Error("Relay address host is required");
  if (parsed.username || parsed.password) {
    throw new Error("Relay address must not include user info");
  }
  if (parsed.search || parsed.hash) {
    throw new Error("Relay address must not include a query or fragment");
  }
  const scheme = parsed.protocol.replace(/:$/, "").toLowerCase();
  if (!["ws", "wss", "http", "https"].includes(scheme)) {
    throw new Error(`Unsupported relay address scheme "${scheme}"`);
  }
  const resolvedTls = scheme === "wss" || scheme === "https";
  const port = validatePort(parsed.port || defaultPort(resolvedTls));
  const host = parsed.hostname.toLowerCase().replace(/^\[|\]$/g, "");
  if (!host) throw new Error("Relay address host is required");
  return {
    address: formatHostPort(host, port, parsed.hostname.startsWith("[") || host.includes(":")),
    useTls: resolvedTls,
  };
}

function splitBracketedHostPort(trimmed: string): RelayHostPortParts {
  const end = trimmed.indexOf("]");
  if (end < 0) throw new Error("Invalid IPv6 relay address");
  const rest = trimmed.slice(end + 1);
  if (rest && !rest.startsWith(":")) throw new Error("Invalid relay address");
  return { host: trimmed.slice(1, end), port: rest ? rest.slice(1) : "", isIpv6: true };
}

function splitHostPort(trimmed: string): RelayHostPortParts {
  if (trimmed.startsWith("[")) return splitBracketedHostPort(trimmed);
  const colonCount = (trimmed.match(/:/g) ?? []).length;
  if (colonCount > 1) {
    throw new Error("Wrap IPv6 relay hosts in brackets, e.g. [::1]:8087");
  }
  if (colonCount === 0) return { host: trimmed, port: "", isIpv6: false };
  const index = trimmed.lastIndexOf(":");
  return { host: trimmed.slice(0, index), port: trimmed.slice(index + 1), isIpv6: false };
}

/**
 * Accepts host:port or ws(s):// / http(s):// URLs and returns the canonical host:port with a
 * lowercased host plus the resolved TLS flag. A URL scheme wins over the TLS switch.
 */
export function normalizeRelayEndpointAddress(
  raw: string,
  useTls: boolean,
): NormalizedRelayAddress {
  const trimmed = raw.trim();
  if (!trimmed) throw new Error("Address is required");
  if (trimmed.includes("://")) return normalizeUrlRelayAddress(trimmed);

  const { host: rawHost, port, isIpv6 } = splitHostPort(trimmed);
  const host = rawHost.trim().toLowerCase();
  if (!host || /[\s/?#]/.test(host)) throw new Error("Invalid relay address");
  const resolvedTls = useTls;
  const resolvedPort = validatePort(port || defaultPort(resolvedTls));
  return {
    address: formatHostPort(host, resolvedPort, isIpv6 || host.includes(":")),
    useTls: resolvedTls,
  };
}

/**
 * Stable comparison key for a Relay endpoint address: normalized host:port plus the TLS choice.
 * Two entries are the same Relay route only when both match.
 */
export function relayEndpointAddressKey(endpoint: RelayEndpointAddressIdentity): string {
  const scheme = endpoint.useTls ? "wss" : "ws";
  try {
    const normalized = normalizeRelayEndpointAddress(endpoint.address, endpoint.useTls);
    return `${normalized.useTls ? "wss" : "ws"}://${normalized.address}`;
  } catch {
    return `${scheme}://${endpoint.address.trim().toLowerCase()}`;
  }
}

export function createRelayEndpointId(): string {
  const bytes = new Uint8Array(8);
  globalThis.crypto.getRandomValues(bytes);
  const hex = Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
  return `relay_${hex}`;
}

export interface OfficialRelayEndpointInput {
  enabled: boolean;
  existingEndpoints: readonly RelayEndpoint[];
}

/**
 * Builds the ordinary hosted endpoint. If a customized entry already holds the official id, the
 * hosted entry takes a fresh id instead of colliding with it.
 */
export function createOfficialRelayEndpoint(input: OfficialRelayEndpointInput): RelayEndpoint {
  const officialIdTaken = input.existingEndpoints.some(
    (endpoint) => endpoint.id === OFFICIAL_RELAY_ENDPOINT_ID,
  );
  return {
    id: officialIdTaken ? createRelayEndpointId() : OFFICIAL_RELAY_ENDPOINT_ID,
    label: OFFICIAL_RELAY_LABEL,
    address: OFFICIAL_RELAY_ENDPOINT,
    useTls: true,
    internalAddress: null,
    internalUseTls: null,
    enabled: input.enabled,
  };
}

function isOfficialAddress(address: string): boolean {
  return address === OFFICIAL_RELAY_ENDPOINT;
}

export function isOfficialRelayEndpoint(endpoint: Pick<RelayEndpoint, "address">): boolean {
  return isOfficialAddress(endpoint.address);
}

/**
 * Ensures the pre-populated hosted endpoint exists and is enabled. A matching official-address
 * entry is only enabled (its edited label/TLS stays intact), and a customized entry is never
 * rewritten: when none matches, the hosted endpoint is appended.
 */
export function enableOfficialRelayEndpoint(endpoints: readonly RelayEndpoint[]): RelayEndpoint[] {
  let matched = false;
  let changed = false;
  const next = endpoints.map((endpoint) => {
    if (matched || !isOfficialRelayEndpoint(endpoint)) return endpoint;
    matched = true;
    if (endpoint.enabled) return endpoint;
    changed = true;
    return { ...endpoint, enabled: true };
  });
  if (matched) return changed ? next : [...endpoints];
  return [
    ...endpoints,
    createOfficialRelayEndpoint({ enabled: true, existingEndpoints: endpoints }),
  ];
}

function relayAddressHost(address: string): string {
  const trimmed = address.trim().toLowerCase();
  if (trimmed.startsWith("[")) {
    const end = trimmed.indexOf("]");
    return end > 0 ? trimmed.slice(1, end) : trimmed;
  }
  const colon = trimmed.lastIndexOf(":");
  return colon > 0 ? trimmed.slice(0, colon) : trimmed;
}

/** HTTPS web pages can only dial wss relays; plain ws is still allowed for LAN/internal use. */
export function relayEndpointNeedsHttpsWarning(
  endpoint: Pick<RelayEndpoint, "address" | "useTls">,
): boolean {
  return !endpoint.useTls && !isLoopbackHostname(relayAddressHost(endpoint.address));
}
