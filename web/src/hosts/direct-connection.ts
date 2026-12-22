import {
  parseHostPort,
  parseRelayConnectionUri,
  parseConnectionUri,
} from "@/utils/daemon-endpoints";
import { parsePairingOfferUrl } from "@/utils/pair-offer";
import type { DaemonAuthFailureReason } from "@/utils/test-daemon-connection";

export type DirectConnectionMode = "form" | "uri";

export interface DirectConnectionFormValue {
  host: string;
  port: string;
  useTls: boolean;
  password: string;
}

export interface DirectConnectionPasswordPrompt {
  host?: string;
  reason: DaemonAuthFailureReason;
  password: string;
}

export type DirectConnectionFormInput = {
  type: "form";
} & DirectConnectionFormValue;

export interface DirectConnectionUriInput {
  type: "uri";
  uri: string;
  passwordPrompt: DirectConnectionPasswordPrompt | null;
}

export type DirectConnectionInput = DirectConnectionFormInput | DirectConnectionUriInput;

export type DirectConnectionResolvedValue =
  | {
      kind: "socket";
      path: string;
    }
  | {
      kind: "pipe";
      path: string;
    }
  | {
      kind: "ssh";
      host: string;
      sshPort?: number;
      daemonPort?: number;
      password?: string;
    }
  | {
      kind: "tcp";
      endpoint: string;
      useTls: boolean;
      password?: string;
      invite?: string;
    }
  | {
      kind: "relay";
      serverId: string;
      relayEndpoint: string;
      useTls: boolean;
      daemonPublicKeyB64: string;
      password?: string;
      invite?: string;
    }
  | {
      kind: "offer";
      offerUrl: string;
      password?: string;
    };

export type DirectConnectionResolutionError =
  | "host_required"
  | "invalid_port"
  | "invalid_connection";

export type DirectConnectionResolutionResult =
  | {
      ok: true;
      value: DirectConnectionResolvedValue;
    }
  | {
      ok: false;
      error: DirectConnectionResolutionError;
    };

export const DEFAULT_DIRECT_CONNECTION_PORT = "6777";
const DEFAULT_PORT = DEFAULT_DIRECT_CONNECTION_PORT;
const TLS_QUERY_VALUES = new Set(["1", "true", "yes", "on"]);

function formatHostPort(host: string, port: number): string {
  const isIpv6 = host.includes(":") && !host.startsWith("[") && !host.endsWith("]");
  return isIpv6 ? `[${host}]:${port}` : `${host}:${port}`;
}

function openFormConnection(
  initialValue?: Partial<DirectConnectionFormValue>,
): DirectConnectionFormInput {
  return {
    type: "form",
    host: initialValue?.host ?? "",
    port: initialValue?.port ?? DEFAULT_PORT,
    useTls: initialValue?.useTls ?? false,
    password: initialValue?.password ?? "",
  };
}

export function openDirectConnection(
  initialValue?: Partial<DirectConnectionFormValue>,
): DirectConnectionInput {
  return openFormConnection(initialValue);
}

function isPairingLink(value: string): boolean {
  const trimmed = value.trim();
  return (
    trimmed.toLowerCase().startsWith("relay://") ||
    trimmed.includes("#connect=") ||
    trimmed.includes("#offer=")
  );
}

function isUriLikeText(value: string): boolean {
  const trimmed = value.trim();
  return /^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed) || isPairingLink(trimmed);
}

const SCHEME_PATTERN = /^[a-z][a-z0-9+.-]*:\/\//i;
const BRACKETED_IPV6_PATTERN = /^\[([^\]]*)\](?::(.*))?$/;

function splitLenientUri(uri: string): {
  host: string;
  port: string | null;
  isIpv6: boolean;
  query: URLSearchParams;
} {
  const rest = uri.trim().replace(SCHEME_PATTERN, "");
  const queryIndex = rest.indexOf("?");
  const query = new URLSearchParams(
    queryIndex === -1 ? "" : rest.slice(queryIndex + 1).split("#")[0],
  );
  const authority = rest.split(/[/?#]/)[0] ?? "";
  const bracketed = BRACKETED_IPV6_PATTERN.exec(authority);
  if (bracketed) {
    return { host: bracketed[1] ?? "", port: bracketed[2] || null, isIpv6: true, query };
  }
  const parts = authority.split(":");
  if (parts.length === 2) {
    return { host: parts[0] ?? "", port: parts[1] || null, isIpv6: false, query };
  }
  return { host: authority, port: null, isIpv6: parts.length > 2, query };
}

function uriHostLabel(uri: string): string | null {
  const trimmed = uri.trim();
  if (isPairingLink(trimmed)) {
    try {
      const offerRes = parsePairingOfferUrl(trimmed);
      if (offerRes.ok) return offerRes.offer.serverId;
      return parseRelayConnectionUri(trimmed).offer.serverId;
    } catch {
      return null;
    }
  }
  const address = splitLenientUri(trimmed);
  if (!address.host || !address.port) return null;
  return address.isIpv6 ? `[${address.host}]:${address.port}` : `${address.host}:${address.port}`;
}

function tryParseFormFromUri(uri: string): DirectConnectionFormValue | null {
  const trimmed = uri.trim();
  if (!trimmed) {
    return {
      host: "",
      port: DEFAULT_PORT,
      useTls: false,
      password: "",
    };
  }

  if (isPairingLink(trimmed)) {
    return null;
  }

  try {
    const parsed = parseConnectionUri(trimmed);
    return {
      host: parsed.host,
      port: String(parsed.port),
      useTls: parsed.useTls,
      password: parsed.password ?? "",
    };
  } catch {
    // Try lenient tcp:// or bare host below.
  }

  if (/^tcp:\/\//i.test(trimmed) || !isUriLikeText(trimmed)) {
    const address = splitLenientUri(trimmed);
    if (!address.host) {
      return {
        host: "",
        port: DEFAULT_PORT,
        useTls: false,
        password: "",
      };
    }
    const sslParam =
      address.query.get("ssl") ?? address.query.get("tls") ?? address.query.get("useTls");
    const useTls = sslParam ? TLS_QUERY_VALUES.has(sslParam.trim().toLowerCase()) : false;
    return {
      host: address.host,
      port: address.port ?? DEFAULT_PORT,
      useTls,
      password: address.query.get("password") ?? "",
    };
  }

  return null;
}

function serializeFormUri(form: DirectConnectionFormValue): string {
  const rawHost = form.host.trim();
  if (!rawHost) {
    return "";
  }
  const isIpv6 = rawHost.includes(":") && !rawHost.startsWith("[") && !rawHost.endsWith("]");
  const host = isIpv6 ? `[${rawHost}]` : rawHost;
  const port = form.port.trim() || DEFAULT_PORT;
  const query = new URLSearchParams();
  if (form.useTls) query.set("ssl", "true");
  if (form.password.trim()) query.set("password", form.password.trim());
  const search = query.toString();
  return `tcp://${host}:${port}${search ? `?${search}` : ""}`;
}

export function canSwitchToForm(input: DirectConnectionInput): boolean {
  if (input.type === "form") {
    return true;
  }
  const trimmed = input.uri.trim();
  if (!trimmed) {
    return true;
  }
  return tryParseFormFromUri(trimmed) !== null;
}

export function switchMode(
  input: DirectConnectionInput,
  target: DirectConnectionMode,
): DirectConnectionInput {
  if (input.type === target) {
    return input;
  }
  if (input.type === "form") {
    return {
      type: "uri",
      uri: serializeFormUri(input),
      passwordPrompt: null,
    };
  }
  const parsed = tryParseFormFromUri(input.uri);
  if (!parsed) {
    return input;
  }
  const promptPassword = input.passwordPrompt?.password.trim() ?? "";
  return {
    type: "form",
    ...parsed,
    password: promptPassword || parsed.password,
  };
}

export function editForm(
  input: DirectConnectionInput,
  patch: Partial<DirectConnectionFormValue>,
): DirectConnectionInput {
  const form = input.type === "form" ? input : switchMode(input, "form");
  if (form.type !== "form") {
    return input;
  }
  return {
    ...form,
    ...patch,
  };
}

export function editHost(input: DirectConnectionInput, rawValue: string): DirectConnectionInput {
  const trimmed = rawValue.trim();
  if (isUriLikeText(trimmed)) {
    return {
      type: "uri",
      uri: trimmed,
      passwordPrompt: null,
    };
  }

  const form: DirectConnectionFormInput = input.type === "form" ? input : openFormConnection();
  if (trimmed && !trimmed.startsWith("[") && trimmed.includes(":")) {
    try {
      const parsed = parseHostPort(trimmed);
      if (!parsed.isIpv6) {
        return {
          ...form,
          host: parsed.host,
          port: String(parsed.port),
        };
      }
    } catch {
      // Keep raw host text while typing.
    }
  }

  return {
    ...form,
    host: rawValue,
  };
}

export function editUri(input: DirectConnectionInput, uri: string): DirectConnectionInput {
  return {
    type: "uri",
    uri,
    // A retry password belongs to the exact URI that was rejected. Once the
    // user edits that URI, its explicit credentials must not be overridden by
    // the stale prompt, even when the host stays the same.
    passwordPrompt: input.type === "uri" && input.uri === uri ? input.passwordPrompt : null,
  };
}

export function promptForPassword(
  input: DirectConnectionInput,
  reason: DaemonAuthFailureReason,
): DirectConnectionInput {
  if (input.type !== "uri") {
    return input;
  }
  return {
    ...input,
    passwordPrompt: {
      host: uriHostLabel(input.uri) ?? "host",
      reason,
      password: input.passwordPrompt?.password ?? "",
    },
  };
}

export function editPromptPassword(
  input: DirectConnectionInput,
  password: string,
): DirectConnectionInput {
  if (input.type !== "uri" || !input.passwordPrompt) {
    return input;
  }
  return {
    ...input,
    passwordPrompt: {
      ...input.passwordPrompt,
      password,
    },
  };
}

function parseLooseTcpUri(rawUri: string): DirectConnectionResolvedValue | null {
  try {
    const url = new URL(rawUri);
    if (url.protocol.toLowerCase() !== "tcp:") {
      return null;
    }
    const rawHost = url.hostname.trim();
    if (!rawHost) {
      return null;
    }
    const host = rawHost.startsWith("[") && rawHost.endsWith("]") ? rawHost.slice(1, -1) : rawHost;
    const port = url.port ? Number(url.port) : Number(DEFAULT_PORT);
    if (!Number.isInteger(port) || port < 1 || port > 65535) {
      return null;
    }
    const sslParam =
      url.searchParams.get("ssl") ?? url.searchParams.get("tls") ?? url.searchParams.get("useTls");
    const useTls = sslParam ? TLS_QUERY_VALUES.has(sslParam.trim().toLowerCase()) : false;
    const rawPassword = url.password || url.searchParams.get("password") || "";
    const password = rawPassword ? decodeURIComponent(rawPassword) : undefined;
    const invite = url.searchParams.get("invite") || undefined;
    return {
      kind: "tcp",
      endpoint: formatHostPort(host, port),
      useTls,
      ...(password ? { password } : {}),
      ...(invite ? { invite } : {}),
    };
  } catch {
    return null;
  }
}

function parseSocketOrPipeInput(trimmed: string): DirectConnectionResolvedValue | null {
  let path = "";
  let kind: "socket" | "pipe" = "socket";
  if (trimmed.startsWith("unix://")) {
    path = trimmed.slice("unix://".length).trim();
  } else if (trimmed.startsWith("pipe://")) {
    kind = "pipe";
    path = trimmed.slice("pipe://".length).trim();
  } else if (trimmed.startsWith("\\\\.\\pipe\\") || trimmed.startsWith("\\\\.\\pipe")) {
    kind = "pipe";
    path = trimmed;
  } else if (trimmed.startsWith("/")) {
    path = trimmed;
  } else {
    return null;
  }
  if (!path) return null;
  return kind === "pipe" ? { kind: "pipe", path } : { kind: "socket", path };
}

function parsePortValue(value: string | null, fallback: number): number | null {
  if (value === null) return fallback;
  const parsed = Number(value);
  return Number.isInteger(parsed) && parsed >= 1 && parsed <= 65535 ? parsed : null;
}

function isSupportedSshSearchParam(key: string): boolean {
  return key === "daemonPort" || key === "password";
}

function parseRemoteSshInput(trimmed: string): DirectConnectionResolvedValue | null {
  let uri: URL;
  try {
    uri = new URL(trimmed);
  } catch {
    return null;
  }
  if (uri.protocol !== "ssh:" || !uri.hostname || uri.password || uri.hash) return null;
  if (uri.pathname !== "" && uri.pathname !== "/") return null;
  for (const key of uri.searchParams.keys()) {
    if (!isSupportedSshSearchParam(key)) return null;
  }
  const sshPort = parsePortValue(uri.port || null, 0);
  if (sshPort === null || (uri.port === "" && sshPort === 0)) return null;
  const daemonPort = parsePortValue(uri.searchParams.get("daemonPort"), 6767);
  if (daemonPort === null) return null;
  const username = decodeURIComponent(uri.username);
  const rawHost = uri.hostname.replace(/^\[|\]$/g, "");
  const hostname = rawHost.includes(":") ? `[${rawHost}]` : rawHost;
  const password = uri.searchParams.get("password");
  return {
    kind: "ssh",
    host: username ? `${username}@${hostname}` : hostname,
    ...(uri.port ? { sshPort } : {}),
    daemonPort,
    ...(password ? { password } : {}),
  };
}

function resolveLocalOrSshUri(trimmed: string): DirectConnectionResolutionResult | null {
  if (/^ssh:\/\//i.test(trimmed)) {
    const parsedSsh = parseRemoteSshInput(trimmed);
    return parsedSsh ? { ok: true, value: parsedSsh } : { ok: false, error: "invalid_connection" };
  }
  const localPath = parseSocketOrPipeInput(trimmed);
  return localPath ? { ok: true, value: localPath } : null;
}

function tryResolveStructuredUri(
  trimmed: string,
  passwordOverride: string | undefined,
): DirectConnectionResolutionResult | null {
  try {
    const parsedTcp = parseConnectionUri(trimmed);
    const password = passwordOverride ?? parsedTcp.password;
    return {
      ok: true,
      value: {
        kind: "tcp",
        endpoint: formatHostPort(parsedTcp.host, parsedTcp.port),
        useTls: parsedTcp.useTls,
        ...(password ? { password } : {}),
        ...(parsedTcp.invite ? { invite: parsedTcp.invite } : {}),
      },
    };
  } catch {
    // Continue to loose tcp or relay.
  }

  const looseTcp = parseLooseTcpUri(trimmed);
  if (looseTcp && looseTcp.kind === "tcp") {
    const password = passwordOverride ?? looseTcp.password;
    return {
      ok: true,
      value: {
        ...looseTcp,
        ...(password ? { password } : {}),
      },
    };
  }

  try {
    const parsedRelay = parseRelayConnectionUri(trimmed);
    const password = passwordOverride ?? parsedRelay.password;
    return {
      ok: true,
      value: {
        kind: "relay",
        serverId: parsedRelay.offer.serverId,
        relayEndpoint: parsedRelay.offer.relay.endpoint,
        useTls: Boolean(parsedRelay.offer.relay.useTls),
        daemonPublicKeyB64: parsedRelay.offer.daemonPublicKeyB64,
        ...(password ? { password } : {}),
        ...(parsedRelay.offer.invite ? { invite: parsedRelay.offer.invite } : {}),
      },
    };
  } catch {
    return null;
  }
}

function resolveUriConnection(
  rawUri: string,
  promptPassword?: string,
): DirectConnectionResolutionResult {
  const trimmed = rawUri.trim();
  if (!trimmed) {
    return { ok: false, error: "invalid_connection" };
  }

  const passwordOverride = promptPassword?.trim() || undefined;
  const localOrSsh = resolveLocalOrSshUri(trimmed);
  if (localOrSsh) {
    return localOrSsh;
  }
  const structured = tryResolveStructuredUri(trimmed, passwordOverride);
  if (structured) {
    return structured;
  }

  const offerRes = parsePairingOfferUrl(trimmed);
  if (offerRes.ok) {
    return {
      ok: true,
      value: {
        kind: "offer",
        offerUrl: trimmed,
        ...(passwordOverride ? { password: passwordOverride } : {}),
      },
    };
  }

  if (/^tcp:\/\//i.test(trimmed)) {
    const address = splitLenientUri(trimmed);
    if (!address.host) {
      return { ok: false, error: "host_required" };
    }
    const portNum = Number(address.port ?? DEFAULT_PORT);
    if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
      return { ok: false, error: "invalid_port" };
    }
  }

  const bare = resolveBareHostConnection(trimmed, passwordOverride);
  if (bare) return bare;
  return { ok: false, error: "invalid_connection" };
}

function resolveBareHostConnection(
  trimmed: string,
  passwordOverride: string | undefined,
): DirectConnectionResolutionResult | null {
  if (isUriLikeText(trimmed)) return null;
  try {
    const parsedHostPort = parseHostPort(trimmed);
    return {
      ok: true,
      value: {
        kind: "tcp",
        endpoint: formatHostPort(parsedHostPort.host, parsedHostPort.port),
        useTls: false,
        ...(passwordOverride ? { password: passwordOverride } : {}),
      },
    };
  } catch {
    if (trimmed.includes("/") || trimmed.includes("?") || trimmed.includes("#")) return null;
    return {
      ok: true,
      value: {
        kind: "tcp",
        endpoint: formatHostPort(trimmed, Number(DEFAULT_PORT)),
        useTls: false,
        ...(passwordOverride ? { password: passwordOverride } : {}),
      },
    };
  }
}

export function resolveDirectConnectionResult(
  input: DirectConnectionInput,
): DirectConnectionResolutionResult {
  if (input.type === "uri") {
    return resolveUriConnection(input.uri, input.passwordPrompt?.password);
  }

  const host = input.host.trim();
  if (!host) {
    return { ok: false, error: "host_required" };
  }
  const portText = input.port.trim() || DEFAULT_PORT;
  const port = Number(portText);
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    return { ok: false, error: "invalid_port" };
  }

  const password = input.password.trim() || undefined;
  return {
    ok: true,
    value: {
      kind: "tcp",
      endpoint: formatHostPort(host, port),
      useTls: input.useTls,
      ...(password ? { password } : {}),
    },
  };
}

export function resolveConnection(
  input: DirectConnectionInput,
): DirectConnectionResolvedValue | null {
  const result = resolveDirectConnectionResult(input);
  return result.ok ? result.value : null;
}

export function parseDirectConnectionInput(rawUri: string): DirectConnectionResolvedValue | null {
  const result = resolveUriConnection(rawUri);
  return result.ok ? result.value : null;
}
