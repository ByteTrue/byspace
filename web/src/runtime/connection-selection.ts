import type { HostConnection } from "@/types/host-connection";
import type { ConnectionFailure } from "@/hosts/connection-failure";

export interface ConnectionCandidate {
  connectionId: string;
  connection: HostConnection;
}

export type ConnectionProbeState =
  | { status: "pending"; latencyMs: number | null }
  | {
      status: "unavailable";
      latencyMs: number | null;
      failure?: string;
      failureInfo?: ConnectionFailure;
    }
  | { status: "available"; latencyMs: number };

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

/**
 * Returns the pinned route when it is healthy, never falling back to another route. Without a pin,
 * returns the first healthy saved route. Callers pass candidates in saved priority order.
 */
export function selectFirstHealthyConnection(
  input: SelectFirstHealthyConnectionInput,
): string | null {
  if (input.pinnedConnectionId) {
    const pinned = input.candidates.find(
      (candidate) => candidate.connectionId === input.pinnedConnectionId,
    );
    if (!pinned) return null;
    return isProbeHealthy(input.probeByConnectionId.get(pinned.connectionId))
      ? pinned.connectionId
      : null;
  }
  for (const candidate of input.candidates) {
    if (isProbeHealthy(input.probeByConnectionId.get(candidate.connectionId))) {
      return candidate.connectionId;
    }
  }
  return null;
}

/**
 * Returns the first healthy saved route once every earlier route is known not to be healthy, or
 * null when no route is healthy. Undefined means an earlier probe is still pending, so a later
 * healthy route must wait instead of overriding saved order.
 */
export function selectSettledFirstHealthyConnection(
  input: SelectFirstHealthyConnectionInput,
): string | null | undefined {
  if (input.pinnedConnectionId) {
    const pinned = input.candidates.find(
      (candidate) => candidate.connectionId === input.pinnedConnectionId,
    );
    if (!pinned) return null;
    const probe = input.probeByConnectionId.get(pinned.connectionId);
    if (!probe || probe.status === "pending") return undefined;
    return isProbeHealthy(probe) ? pinned.connectionId : null;
  }
  for (const candidate of input.candidates) {
    const probe = input.probeByConnectionId.get(candidate.connectionId);
    if (!probe) continue;
    if (probe.status === "pending") return undefined;
    if (isProbeHealthy(probe)) return candidate.connectionId;
  }
  return null;
}
