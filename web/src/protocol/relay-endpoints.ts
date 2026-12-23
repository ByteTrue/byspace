import type { RelayEndpoint, RelayEndpointStatus } from "./messages";

export const OFFICIAL_RELAY_ENDPOINT_ID = "relay_official";
export const OFFICIAL_RELAY_LABEL = "Official relay";
export const OFFICIAL_RELAY_ENDPOINT = "app.byspace.cc.cd:443";

export interface NormalizedRelayAddress {
  address: string;
  useTls: boolean;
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

/**
 * Accepts host:port or ws(s):// / http(s):// URLs and returns the canonical host:port with a
 * lowercased host plus the resolved TLS flag. A URL scheme wins over the TLS switch.
 */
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

function splitBracketedHostPort(trimmed: string): { host: string; port: string; isIpv6: boolean } {
  const end = trimmed.indexOf("]");
  if (end < 0) throw new Error("Invalid IPv6 relay address");
  const rest = trimmed.slice(end + 1);
  if (rest && !rest.startsWith(":")) throw new Error("Invalid relay address");
  return { host: trimmed.slice(1, end), port: rest ? rest.slice(1) : "", isIpv6: true };
}

function splitHostPort(trimmed: string): { host: string; port: string; isIpv6: boolean } {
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

export function createRelayEndpointId(): string {
  const bytes = new Uint8Array(8);
  globalThis.crypto.getRandomValues(bytes);
  const hex = Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
  return `relay_${hex}`;
}

export function createOfficialRelayEndpoint(enabled = false): RelayEndpoint {
  return {
    id: OFFICIAL_RELAY_ENDPOINT_ID,
    label: OFFICIAL_RELAY_LABEL,
    address: OFFICIAL_RELAY_ENDPOINT,
    useTls: true,
    internalAddress: null,
    internalUseTls: null,
    enabled,
  };
}

function isOfficialAddress(address: string): boolean {
  return address === OFFICIAL_RELAY_ENDPOINT;
}

/**
 * Ensures the pre-populated hosted endpoint exists and is enabled. Other endpoints keep their
 * enabled state: enabling relay for pairing should not re-enable something the user disabled.
 */
export function enableOfficialRelayEndpoint(endpoints: readonly RelayEndpoint[]): RelayEndpoint[] {
  let found = false;
  const next = endpoints.map((endpoint) => {
    if (
      !found &&
      (endpoint.id === OFFICIAL_RELAY_ENDPOINT_ID || isOfficialAddress(endpoint.address))
    ) {
      found = true;
      return {
        ...endpoint,
        id: OFFICIAL_RELAY_ENDPOINT_ID,
        label: endpoint.label || OFFICIAL_RELAY_LABEL,
        address: OFFICIAL_RELAY_ENDPOINT,
        useTls: true,
        enabled: true,
      };
    }
    return endpoint;
  });
  if (!found) next.push(createOfficialRelayEndpoint(true));
  return next;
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

export function isLoopbackRelayAddress(address: string): boolean {
  const host = relayAddressHost(address);
  return host === "localhost" || host === "::1" || /^127(?:\.\d{1,3}){3}$/.test(host);
}

/** HTTPS web pages can only dial wss relays; plain ws is still allowed for LAN/internal use. */
export function relayEndpointNeedsHttpsWarning(endpoint: {
  address: string;
  useTls: boolean;
}): boolean {
  return !endpoint.useTls && !isLoopbackRelayAddress(endpoint.address);
}

export function relayEndpointStatusLabelKey(status: RelayEndpointStatus): string {
  switch (status) {
    case "connected":
      return "settings.host.relay.status.connected";
    case "reconnecting":
      return "settings.host.relay.status.reconnecting";
    case "error":
      return "settings.host.relay.status.error";
    case "disabled":
      return "settings.host.relay.status.disabled";
  }
}

export function relayEndpointDialAddress(endpoint: RelayEndpoint): string {
  if (endpoint.internalAddress && endpoint.internalAddress.trim().length > 0) {
    return endpoint.internalAddress;
  }
  return endpoint.address;
}
