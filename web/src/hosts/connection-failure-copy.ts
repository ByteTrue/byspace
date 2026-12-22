import { DaemonConnectionTestError } from "@/utils/test-daemon-connection";
import {
  classifyConnectionFailure,
  type ConnectionFailure,
  type RelayHealthResult,
} from "@/hosts/connection-failure";

export interface ConnectionFailureLabels {
  failedToConnect: (endpoint: string) => string;
  noAdditionalDetails: (detail: string) => string;
  timedOut: string;
  refused: string;
  hostNotFound: string;
  hostUnreachable: string;
  tlsError: string;
  relayUnavailable: string;
  e2eeFailed: string;
  connectionClosed: string;
  helloRefused: string;
  unableToConnect: string;
}

function normalizeTransportMessage(message: string | null | undefined): string | null {
  if (!message) return null;
  const trimmed = message.trim();
  if (!trimmed) return null;
  return trimmed;
}

function formatTechnicalTransportDetails(
  details: (string | null)[],
  labels: ConnectionFailureLabels,
): string | null {
  const unique = Array.from(
    new Set(
      details
        .map((value) => normalizeTransportMessage(value))
        .filter((value): value is string => Boolean(value)),
    ),
  );

  if (unique.length === 0) return null;

  const allGeneric = unique.every((value) => {
    const lower = value.toLowerCase();
    return lower === "transport error" || lower === "transport closed";
  });

  if (allGeneric) {
    return labels.noAdditionalDetails(unique[0] ?? "");
  }

  return unique.join(" — ");
}

function rawDetailForFailure(error: unknown, labels: ConnectionFailureLabels): string | null {
  if (error instanceof DaemonConnectionTestError) {
    return (
      formatTechnicalTransportDetails([error.reason, error.lastError], labels) ??
      normalizeTransportMessage(error.message)
    );
  }
  if (error instanceof Error) {
    return normalizeTransportMessage(error.message);
  }
  return null;
}

function helloRefusalDetail(
  error: unknown,
  raw: string | null,
  failure: ConnectionFailure,
  labels: ConnectionFailureLabels,
): string {
  const helloMessage =
    (error instanceof Error ? normalizeTransportMessage(error.message) : null) ??
    failure.helloRejection?.message ??
    raw;
  const rejection = failure.helloRejection;
  if (!rejection) {
    return helloMessage ?? raw ?? labels.helloRefused;
  }
  if (rejection.reason === "incorrect_password" || rejection.reason === "password_required") {
    return helloMessage ?? raw ?? labels.helloRefused;
  }
  return helloMessage ?? raw ?? rejection.message ?? labels.helloRefused;
}

export function buildConnectionFailureCopy(input: {
  endpoint: string;
  error: unknown;
  labels: ConnectionFailureLabels;
  connectionType?: string | null;
  relayHealth?: RelayHealthResult | null;
}): { title: string; detail: string | null; raw: string | null } {
  const { endpoint, error, labels } = input;
  const title = labels.failedToConnect(endpoint);
  const raw = rawDetailForFailure(error, labels);
  const failure = classifyConnectionFailure(error, {
    connectionType: input.connectionType,
    relayHealth: input.relayHealth,
  });
  let detail: string | null = null;

  if (failure.helloRejection) {
    detail = helloRefusalDetail(error, raw, failure, labels);
  } else if (raw === "Incorrect password" || raw === "Password required") {
    detail = raw;
  } else {
    switch (failure.kind) {
      case "timeout":
        detail = labels.timedOut;
        break;
      case "refused":
        detail = labels.refused;
        break;
      case "dns":
        detail = labels.hostNotFound;
        break;
      case "tls":
        detail = labels.tlsError;
        break;
      case "relay_unreachable":
        detail = labels.relayUnavailable;
        break;
      case "e2ee":
        detail = labels.e2eeFailed;
        break;
      case "host_unreachable":
        detail = labels.hostUnreachable;
        break;
      case "closed":
        detail = labels.connectionClosed;
        break;
      default:
        detail = labels.unableToConnect;
        break;
    }
  }

  return { title, detail, raw };
}
