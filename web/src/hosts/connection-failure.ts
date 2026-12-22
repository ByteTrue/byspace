import type { DaemonHelloRejection } from "@/daemon/daemon-connection";

export type ConnectionFailureKind =
  | "timeout"
  | "dns"
  | "refused"
  | "tls"
  | "relay_unreachable"
  | "e2ee"
  | "hello_refusal"
  | "host_unreachable"
  | "closed"
  | "unknown";

export type ConnectionFailurePhase =
  | "connect"
  | "tls"
  | "relay"
  | "e2ee"
  | "hello"
  | "transport"
  | "unknown";

export type ConnectionFailureRetryAction =
  | "retry"
  | "enter_password"
  | "pair"
  | "update_app"
  | null;

export interface RelayHealthResult {
  reachable: boolean;
  status?: number | null;
  error?: string | null;
}

export interface ConnectionFailure {
  kind: ConnectionFailureKind;
  phase: ConnectionFailurePhase;
  transport: string | null;
  closeCode: number | null;
  closeReason: string | null;
  helloRejection: DaemonHelloRejection | null;
  relayHealth: RelayHealthResult | null;
  message: string;
  reason: string | null;
  lastError: string | null;
  retryable: boolean;
  retryAction: ConnectionFailureRetryAction;
}

export interface ConnectionFailureContext {
  phase?: string | null;
  transport?: string | null;
  connectionType?: string | null;
  closeCode?: number | null;
  closeReason?: string | null;
  helloRejection?: DaemonHelloRejection | null;
  relayHealth?: RelayHealthResult | null;
}

type UnknownRecord = Record<string, unknown>;

function asRecord(value: unknown): UnknownRecord | null {
  return typeof value === "object" && value !== null && !Array.isArray(value)
    ? (value as UnknownRecord)
    : null;
}

function nonEmptyString(value: unknown): string | null {
  if (typeof value !== "string") return null;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

function firstString(record: UnknownRecord | null, keys: readonly string[]): string | null {
  if (!record) return null;
  for (const key of keys) {
    const value = nonEmptyString(record[key]);
    if (value) return value;
  }
  return null;
}

function normalizeHelloRejection(value: unknown): DaemonHelloRejection | null {
  const record = asRecord(value);
  if (!record) return null;
  const reason = nonEmptyString(record.reason) ?? "unknown";
  const accepts: string[] = [];
  if (Array.isArray(record.accepts)) {
    for (const entry of record.accepts) {
      if (typeof entry !== "string") continue;
      const token = entry.trim();
      if (token && !accepts.includes(token)) accepts.push(token);
    }
  }
  const message = nonEmptyString(record.message);
  return {
    reason,
    accepts,
    ...(message ? { message } : {}),
  };
}

function normalizeRelayHealth(value: unknown): RelayHealthResult | null {
  const record = asRecord(value);
  if (!record || typeof record.reachable !== "boolean") return null;
  const status = typeof record.status === "number" ? record.status : null;
  const error = nonEmptyString(record.error);
  return {
    reachable: record.reachable,
    ...(status !== null ? { status } : {}),
    ...(error ? { error } : {}),
  };
}

function parseCloseCode(value: string | null): number | null {
  if (!value) return null;
  const match = /\bcode\s+(\d{3,4})\b/i.exec(value);
  if (!match?.[1]) return null;
  const parsed = Number(match[1]);
  return Number.isInteger(parsed) ? parsed : null;
}

function extractCloseCode(record: UnknownRecord | null, strings: (string | null)[]): number | null {
  if (record) {
    for (const key of ["closeCode", "close_code"] as const) {
      const value = record[key];
      if (typeof value === "number" && Number.isFinite(value)) return value;
    }
  }
  for (const value of strings) {
    const parsed = parseCloseCode(value);
    if (parsed !== null) return parsed;
  }
  return null;
}

function extractHelloRejection(record: UnknownRecord | null): DaemonHelloRejection | null {
  if (!record) return null;
  const direct = normalizeHelloRejection(record.helloRejection);
  if (direct) return direct;
  if (record.name === "DaemonHelloRejectedError") {
    return normalizeHelloRejection(record.rejection);
  }
  if (record.rejection && typeof record.rejection === "object") {
    return normalizeHelloRejection(record.rejection);
  }
  return null;
}

function normalizePhase(value: string | null | undefined): ConnectionFailurePhase | null {
  if (!value) return null;
  const lower = value.trim().toLowerCase();
  switch (lower) {
    case "connect":
    case "endpoint_resolution":
    case "resolve":
    case "dns":
      return "connect";
    case "tls":
      return "tls";
    case "relay":
      return "relay";
    case "e2ee":
    case "handshake":
      return "e2ee";
    case "hello":
    case "auth":
      return "hello";
    case "transport":
    case "close":
    case "websocket":
      return "transport";
    case "unknown":
      return "unknown";
    default:
      return null;
  }
}

function normalizeTransport(value: string | null | undefined): string | null {
  const trimmed = value?.trim();
  if (!trimmed) return null;
  switch (trimmed) {
    case "directTcp":
      return "directTcp";
    case "directSocket":
      return "directSocket";
    case "directPipe":
      return "directPipe";
    case "relay":
      return "relay";
    case "remoteSsh":
      return "remoteSsh";
    case "routed":
      return "routed";
    case "tcp":
    case "tls":
    case "sse":
    case "websocket":
      return trimmed;
    default:
      return trimmed;
  }
}

function isRelayTransport(transport: string | null, connectionType: string | null): boolean {
  if (transport === "relay" || connectionType === "relay") return true;
  if (!transport) return false;
  return /relay/i.test(transport);
}

const E2EE_INDICATORS = [
  "e2ee",
  "encrypted channel",
  "encrypted transport",
  "daemonpublickey",
  "daemon public key",
  "public key encoding",
  "invalid public key",
  "decryption failed",
  "ciphertext",
  "re-handshake",
] as const;

const DNS_INDICATORS = [
  "unable to resolve host",
  "enotfound",
  "eai_again",
  "getaddrinfo",
  "name or service not known",
  "nodename nor servname",
  "could not resolve host",
  "dns",
] as const;

const TLS_INDICATORS = [
  "certificate",
  "certpathvalidator",
  "trust anchor",
  "self signed",
  "self-signed",
  "err_cert",
  "invalid cert",
  "tls",
  "ssl",
] as const;

const REFUSED_INDICATORS = [
  "econnrefused",
  "connection refused",
  "err_connection_refused",
  "connect_exception",
] as const;

const TIMEOUT_INDICATORS = [
  "timed out",
  "timeout",
  "etimedout",
  "connect_timeout",
  "liveness_timeout",
] as const;

const UNREACHABLE_INDICATORS = [
  "ehostunreach",
  "enetunreach",
  "host is unreachable",
  "network is unreachable",
] as const;

const RELAY_UNREACHABLE_INDICATORS = [
  "unreachable",
  "unavailable",
  "failed",
  "disconnected",
  "could not reach",
  "cannot reach",
  "can't reach",
] as const;

function includesAny(haystack: string, needles: readonly string[]): boolean {
  return needles.some((needle) => haystack.includes(needle));
}

function isE2eeFailure(lower: string, phase: ConnectionFailurePhase | null): boolean {
  if (phase === "e2ee") return true;
  if (includesAny(lower, E2EE_INDICATORS)) return true;
  if (
    lower.includes("handshake") &&
    !lower.includes("ssl") &&
    !lower.includes("tls") &&
    (lower.includes("closed during handshake") || lower.includes("encrypted"))
  ) {
    return true;
  }
  return false;
}

function classifyBaseFailure(
  lower: string,
  closeCode: number | null,
): { kind: ConnectionFailureKind; phase: ConnectionFailurePhase | null } {
  if (includesAny(lower, DNS_INDICATORS)) return { kind: "dns", phase: "connect" };
  if (includesAny(lower, TLS_INDICATORS)) return { kind: "tls", phase: "tls" };
  if (includesAny(lower, REFUSED_INDICATORS)) return { kind: "refused", phase: "connect" };
  if (includesAny(lower, TIMEOUT_INDICATORS)) return { kind: "timeout", phase: "connect" };
  if (lower.includes("not found")) return { kind: "dns", phase: "connect" };
  if (includesAny(lower, UNREACHABLE_INDICATORS)) {
    return { kind: "host_unreachable", phase: "connect" };
  }
  if (
    closeCode !== null ||
    lower.includes("connection closed") ||
    lower.includes("transport closed")
  ) {
    return { kind: "closed", phase: "transport" };
  }
  return { kind: "unknown", phase: "connect" };
}

function retryActionForHelloRejection(
  rejection: DaemonHelloRejection,
): ConnectionFailureRetryAction {
  if (rejection.reason === "incompatible_protocol") return "update_app";
  if (rejection.reason === "account_revoked") return null;
  if (
    rejection.reason === "password_required" ||
    rejection.reason === "incorrect_password" ||
    rejection.accepts.includes("password")
  ) {
    return "enter_password";
  }
  if (
    rejection.reason === "invalid_credential" ||
    rejection.reason === "invalid_invite" ||
    rejection.reason === "invite_expired" ||
    rejection.reason === "auth_required"
  ) {
    return "pair";
  }
  return "retry";
}

function resolveHelloRejection(input: {
  errorRecord: UnknownRecord | null;
  nestedCause: UnknownRecord | null;
  context: ConnectionFailureContext;
  authFailureReason: string | null;
}): DaemonHelloRejection | null {
  const { errorRecord, nestedCause, context, authFailureReason } = input;
  const explicit =
    extractHelloRejection(errorRecord) ??
    extractHelloRejection(nestedCause) ??
    context.helloRejection ??
    null;
  if (explicit) return explicit;
  if (!authFailureReason) return null;
  return {
    reason: authFailureReason,
    accepts:
      authFailureReason === "incorrect_password" || authFailureReason === "password_required"
        ? ["password"]
        : [],
  };
}

function resolveRelayHealth(
  errorRecord: UnknownRecord | null,
  nestedCause: UnknownRecord | null,
  context: ConnectionFailureContext,
): RelayHealthResult | null {
  return (
    normalizeRelayHealth(errorRecord?.relayHealth) ??
    normalizeRelayHealth(errorRecord?.relayProbe) ??
    normalizeRelayHealth(nestedCause?.relayHealth) ??
    normalizeRelayHealth(context.relayHealth)
  );
}

function resolveCloseReason(
  errorRecord: UnknownRecord | null,
  nestedCause: UnknownRecord | null,
  context: ConnectionFailureContext,
): string | null {
  return (
    firstString(errorRecord, ["closeReason", "close_reason"]) ??
    firstString(nestedCause, ["closeReason", "close_reason"]) ??
    nonEmptyString(context.closeReason)
  );
}

function resolveCloseCode(input: {
  errorRecord: UnknownRecord | null;
  context: ConnectionFailureContext;
  closeReason: string | null;
  reason: string | null;
  lastError: string | null;
  message: string;
}): number | null {
  const { errorRecord, context, closeReason, reason, lastError, message } = input;
  if (typeof errorRecord?.closeCode === "number") return errorRecord.closeCode;
  if (typeof context.closeCode === "number") return context.closeCode;
  return extractCloseCode(errorRecord, [closeReason, reason, lastError, message]);
}

function resolveTransport(
  errorRecord: UnknownRecord | null,
  context: ConnectionFailureContext,
): string | null {
  return (
    normalizeTransport(firstString(errorRecord, ["transport", "transportKind"])) ??
    normalizeTransport(context.transport) ??
    normalizeTransport(context.connectionType) ??
    null
  );
}

function resolveConnectionType(
  errorRecord: UnknownRecord | null,
  context: ConnectionFailureContext,
): string | null {
  return (
    normalizeTransport(context.connectionType) ??
    normalizeTransport(firstString(errorRecord, ["connectionType", "transportKind"])) ??
    null
  );
}

function isRelayUnreachable(input: {
  lower: string;
  kind: ConnectionFailureKind;
  transport: string | null;
  connectionType: string | null;
  relayHealth: RelayHealthResult | null;
}): boolean {
  const { lower, kind, transport, connectionType, relayHealth } = input;
  if (relayHealth?.reachable === false) return true;
  const mentionsRelay = /\brelay\b/i.test(lower);
  if (mentionsRelay && includesAny(lower, RELAY_UNREACHABLE_INDICATORS)) return true;
  if (!isRelayTransport(transport, connectionType)) return false;
  if (relayHealth?.reachable === true) return false;
  return (
    kind === "dns" ||
    kind === "refused" ||
    kind === "timeout" ||
    kind === "host_unreachable" ||
    kind === "closed" ||
    kind === "unknown"
  );
}

function classifyKindAndPhase(input: {
  lower: string;
  closeCode: number | null;
  helloRejection: DaemonHelloRejection | null;
  explicitPhase: ConnectionFailurePhase | null;
  transport: string | null;
  connectionType: string | null;
  relayHealth: RelayHealthResult | null;
}): { kind: ConnectionFailureKind; phase: ConnectionFailurePhase } {
  const {
    lower,
    closeCode,
    helloRejection,
    explicitPhase,
    transport,
    connectionType,
    relayHealth,
  } = input;
  if (helloRejection) return { kind: "hello_refusal", phase: "hello" };
  if (isE2eeFailure(lower, explicitPhase)) return { kind: "e2ee", phase: "e2ee" };
  const base = classifyBaseFailure(lower, closeCode);
  if (
    isRelayUnreachable({
      lower,
      kind: base.kind,
      transport,
      connectionType,
      relayHealth,
    })
  ) {
    return { kind: "relay_unreachable", phase: "relay" };
  }
  return { kind: base.kind, phase: explicitPhase ?? base.phase ?? "unknown" };
}

function resolveFailureMessage(
  input: unknown,
  record: UnknownRecord | null,
  nestedCause: UnknownRecord | null,
  isError: boolean,
): string {
  if (isError) {
    const errorMessage = nonEmptyString((input as Error).message);
    if (errorMessage) return errorMessage;
  }
  return (
    firstString(record, ["message"]) ??
    (typeof input === "string" ? nonEmptyString(input) : null) ??
    firstString(nestedCause, ["message"]) ??
    ""
  );
}

export function classifyConnectionFailure(
  input: unknown,
  context: ConnectionFailureContext = {},
): ConnectionFailure {
  const record = asRecord(input);
  const isError = input instanceof Error;
  const errorRecord = record;
  const nestedCause =
    errorRecord && errorRecord.cause !== undefined ? asRecord(errorRecord.cause) : null;

  const message = resolveFailureMessage(input, record, nestedCause, isError);
  const reason =
    firstString(errorRecord, ["reason"]) ?? firstString(nestedCause, ["reason"]) ?? null;
  const lastError =
    firstString(errorRecord, ["lastError", "last_error"]) ??
    firstString(nestedCause, ["lastError", "last_error"]) ??
    null;
  const authFailureReason =
    firstString(errorRecord, ["authFailureReason"]) ??
    firstString(nestedCause, ["authFailureReason"]);
  const helloRejection = resolveHelloRejection({
    errorRecord,
    nestedCause,
    context,
    authFailureReason,
  });
  const relayHealth = resolveRelayHealth(errorRecord, nestedCause, context);
  const closeReason = resolveCloseReason(errorRecord, nestedCause, context);
  const closeCode = resolveCloseCode({
    errorRecord,
    context,
    closeReason,
    reason,
    lastError,
    message,
  });
  const transport = resolveTransport(errorRecord, context);
  const connectionType = resolveConnectionType(errorRecord, context);
  const explicitPhase = normalizePhase(
    firstString(errorRecord, ["phase"]) ?? context.phase ?? null,
  );
  const combined = [message, reason, lastError, closeReason].filter(Boolean).join(" ").trim();
  const lower = combined.toLowerCase();
  const { kind, phase } = classifyKindAndPhase({
    lower,
    closeCode,
    helloRejection,
    explicitPhase,
    transport,
    connectionType,
    relayHealth,
  });
  const retryAction: ConnectionFailureRetryAction = helloRejection
    ? retryActionForHelloRejection(helloRejection)
    : "retry";

  return {
    kind,
    phase,
    transport,
    closeCode,
    closeReason,
    helloRejection,
    relayHealth,
    message: message || lastError || reason || "",
    reason,
    lastError,
    retryable: retryAction !== null,
    retryAction,
  };
}

export function connectionFailureSummary(failure: ConnectionFailure): string {
  switch (failure.kind) {
    case "timeout":
      return "Connection timed out";
    case "dns":
      return "Host not found";
    case "refused":
      return "Connection refused";
    case "tls":
      return "TLS/certificate error";
    case "relay_unreachable":
      return "Relay unreachable";
    case "e2ee":
      return "Encrypted handshake failed";
    case "hello_refusal":
      return failure.helloRejection?.message ?? (failure.message || "Connection refused by host");
    case "host_unreachable":
      return "Host is unreachable";
    case "closed":
      return "Connection closed";
    case "unknown":
      return "Unable to connect";
  }
}

export function formatConnectionFailureDetails(failure: ConnectionFailure): string {
  const lines: string[] = [];
  const add = (label: string, value: string | number | null | undefined) => {
    if (value === null || value === undefined) return;
    const text = String(value).trim();
    if (text.length > 0) lines.push(`${label}: ${text}`);
  };
  add("Failure", failure.kind);
  add("Phase", failure.phase);
  add("Transport", failure.transport);
  add("Close code", failure.closeCode);
  add("Close reason", failure.closeReason);
  if (failure.helloRejection) {
    add(
      "Host refusal",
      [
        failure.helloRejection.reason,
        failure.helloRejection.message,
        failure.helloRejection.accepts.length > 0
          ? `accepts=${failure.helloRejection.accepts.join(",")}`
          : null,
      ]
        .filter(Boolean)
        .join(" — "),
    );
  }
  if (failure.relayHealth) {
    add(
      "Relay health probe",
      [
        failure.relayHealth.reachable ? "reachable" : "unreachable",
        failure.relayHealth.status !== null && failure.relayHealth.status !== undefined
          ? `status=${failure.relayHealth.status}`
          : null,
        failure.relayHealth.error ?? null,
      ]
        .filter(Boolean)
        .join(" — "),
    );
  }
  add("Message", failure.message);
  add("Reason", failure.reason);
  add("Last error", failure.lastError);
  return lines.join("\n");
}
