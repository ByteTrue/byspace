import type { HostConnection } from "@/types/host-connection";
import type { ConnectionFailure } from "@/hosts/connection-failure";

export interface ConnectionCandidate {
  connectionId: string;
  connection: HostConnection;
}

export interface UnavailableProbeInput {
  latencyMs: number | null;
  failure?: string | null;
  failureInfo?: ConnectionFailure | null;
}

export interface ConnectionProbeStateUnavailable {
  status: "unavailable";
  latencyMs: number | null;
  failure?: string;
  failureInfo?: ConnectionFailure;
}

export type ConnectionProbeState =
  | { status: "pending"; latencyMs: number | null }
  | ConnectionProbeStateUnavailable
  | { status: "available"; latencyMs: number };

export function createUnavailableProbe(
  input: UnavailableProbeInput,
): ConnectionProbeStateUnavailable {
  const failure = input.failure?.trim();
  return {
    status: "unavailable",
    latencyMs: input.latencyMs,
    ...(failure ? { failure } : {}),
    ...(input.failureInfo ? { failureInfo: input.failureInfo } : {}),
  };
}

export interface SelectFirstHealthyConnectionInput {
  candidates: ConnectionCandidate[];
  probeByConnectionId: Map<string, ConnectionProbeState>;
  pinnedConnectionId?: string | null;
}

export function probeLatencyMs(probe: ConnectionProbeState | undefined): number | null {
  if (!probe || probe.latencyMs === null || !Number.isFinite(probe.latencyMs)) {
    return null;
  }
  return probe.latencyMs;
}

export function isProbeHealthy(probe: ConnectionProbeState | undefined): boolean {
  return probe?.status === "available" && Number.isFinite(probe.latencyMs);
}

type ProbeCycleMode = "immediately" | "settled";

function selectPinnedConnection(
  input: SelectFirstHealthyConnectionInput,
  mode: ProbeCycleMode,
): string | null | undefined {
  const pinned = input.candidates.find(
    (candidate) => candidate.connectionId === input.pinnedConnectionId,
  );
  if (!pinned) return null;
  const probe = input.probeByConnectionId.get(pinned.connectionId);
  if (mode === "settled" && (!probe || probe.status === "pending")) return undefined;
  return isProbeHealthy(probe) ? pinned.connectionId : null;
}

function selectUnpinnedConnection(
  input: SelectFirstHealthyConnectionInput,
  mode: ProbeCycleMode,
): string | null | undefined {
  for (const candidate of input.candidates) {
    const probe = input.probeByConnectionId.get(candidate.connectionId);
    if (mode === "settled") {
      if (!probe) continue;
      if (probe.status === "pending") return undefined;
    }
    if (isProbeHealthy(probe)) return candidate.connectionId;
  }
  return null;
}

function scanFirstHealthyConnection(
  input: SelectFirstHealthyConnectionInput,
  mode: ProbeCycleMode,
): string | null | undefined {
  if (input.pinnedConnectionId) return selectPinnedConnection(input, mode);
  return selectUnpinnedConnection(input, mode);
}

/**
 * Returns the pinned route when it is healthy, never falling back to another route. Without a pin,
 * returns the first healthy saved route. Callers pass candidates in saved priority order.
 */
export function selectFirstHealthyConnection(
  input: SelectFirstHealthyConnectionInput,
): string | null {
  const selected = scanFirstHealthyConnection(input, "immediately");
  return selected === undefined ? null : selected;
}

/**
 * Returns the first healthy saved route once every earlier route is known not to be healthy, or
 * null when no route is healthy. Undefined means an earlier probe is still pending, so a later
 * healthy route must wait instead of overriding saved order.
 */
export function selectSettledFirstHealthyConnection(
  input: SelectFirstHealthyConnectionInput,
): string | null | undefined {
  return scanFirstHealthyConnection(input, "settled");
}
