import {
  parseHostPort,
  parseRelayConnectionUri,
  parseConnectionUri,
  serializeConnectionUriForStorage,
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
      kind: "tcp";
      endpoint: string;
      useTls: boolean;
      password?: string;
    }
  | {
      kind: "relay";
      serverId: string;
      relayEndpoint: string;
      useTls: boolean;
      daemonPublicKeyB64: string;
      password?: string;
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

function isUriLikeText(value: string): boolean {
  const trimmed = value.trim();
  return /^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed) || trimmed.startsWith("#offer=");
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

  try {
    const parsed = parseConnectionUri(trimmed);
    return {
      host: parsed.host,
      port: String(parsed.port),
      useTls: parsed.useTls,
      password: parsed.password ?? "",
    };
  } catch {
    // Try bare host or host:port below.
  }

  if (isUriLikeText(trimmed)) {
    return null;
  }

  try {
    const parsed = parseHostPort(trimmed);
    return {
      host: parsed.host,
      port: String(parsed.port),
      useTls: false,
      password: "",
    };
  } catch {
    if (!trimmed.includes("/") && !trimmed.includes("?") && !trimmed.includes("#")) {
      return {
        host: trimmed,
        port: DEFAULT_PORT,
        useTls: false,
        password: "",
      };
    }
    return null;
  }
}

function serializeFormUri(form: DirectConnectionFormValue): string {
  const host = form.host.trim();
  if (!host) {
    return "";
  }
  const portNum = Number(form.port.trim() || DEFAULT_PORT);
  const validPort =
    Number.isInteger(portNum) && portNum >= 1 && portNum <= 65535 ? portNum : Number(DEFAULT_PORT);
  const isIpv6 = host.includes(":") && !host.startsWith("[") && !host.endsWith("]");
  return serializeConnectionUriForStorage({
    host,
    port: validPort,
    isIpv6,
    useTls: form.useTls,
    password: form.password.trim() || undefined,
  });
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
    const parsedForm = tryParseFormFromUri(trimmed);
    if (parsedForm) {
      return {
        type: "form",
        ...parsedForm,
      };
    }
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
    passwordPrompt: null,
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
    return {
      kind: "tcp",
      endpoint: formatHostPort(host, port),
      useTls,
      ...(password ? { password } : {}),
    };
  } catch {
    return null;
  }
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

  if (!isUriLikeText(trimmed)) {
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
      if (!trimmed.includes("/") && !trimmed.includes("?") && !trimmed.includes("#")) {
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
  }

  return { ok: false, error: "invalid_connection" };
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
