import type { HostConnection, HostProfile } from "@/types/host-connection";
import type { ConnectionFailure } from "@/hosts/connection-failure";

export interface ConnectionCandidate {
  connectionId: string;
  connection: HostConnection;
}

export type ConnectionProbeState =
  | { status: "pending"; latencyMs: null }
  | { status: "standby"; latencyMs: null }
  | {
      status: "unavailable";
      latencyMs: null;
      failure?: string;
      failureInfo?: ConnectionFailure;
    }
  | { status: "available"; latencyMs: number };

export interface SelectBestConnectionInput {
  candidates: ConnectionCandidate[];
  probeByConnectionId: Map<string, ConnectionProbeState>;
  preferredConnectionId?: string | null;
}

export const ADAPTIVE_SWITCH_THRESHOLD_MS = 40;
export const ADAPTIVE_SWITCH_THRESHOLD_RATIO = 0.35;

export function isLocalIpcConnection(connection: HostConnection): boolean {
  return connection.type === "directSocket" || connection.type === "directPipe";
}

export function orderConnectionsByPriority(
  host: Pick<HostProfile, "connections" | "preferredConnectionId">,
): HostConnection[] {
  const indexed = host.connections.map((connection, index) => ({ connection, index }));
  indexed.sort((left, right) => {
    const leftTier = isLocalIpcConnection(left.connection) ? 0 : 1;
    const rightTier = isLocalIpcConnection(right.connection) ? 0 : 1;
    if (leftTier !== rightTier) return leftTier - rightTier;
    const leftPreferred = left.connection.id === host.preferredConnectionId ? 0 : 1;
    const rightPreferred = right.connection.id === host.preferredConnectionId ? 0 : 1;
    if (leftPreferred !== rightPreferred) return leftPreferred - rightPreferred;
    return left.index - right.index;
  });
  return indexed.map((entry) => entry.connection);
}

function availableLatency(
  probeByConnectionId: Map<string, ConnectionProbeState>,
  connectionId: string,
): number | null {
  const probe = probeByConnectionId.get(connectionId);
  return probe?.status === "available" && Number.isFinite(probe.latencyMs) ? probe.latencyMs : null;
}

/**
 * Selects the best available route: any healthy local IPC route outranks a network route, and
 * within a tier the lowest measured RTT wins. Ties keep the candidate order, which callers build
 * with the preferred route first inside each tier.
 */
export function selectBestConnection(input: SelectBestConnectionInput): string | null {
  const { candidates, probeByConnectionId } = input;
  if (candidates.length === 0) {
    return null;
  }

  const available = candidates
    .map((candidate) => ({
      candidate,
      latencyMs: availableLatency(probeByConnectionId, candidate.connectionId),
    }))
    .filter(
      (entry): entry is { candidate: ConnectionCandidate; latencyMs: number } =>
        entry.latencyMs !== null,
    );
  if (available.length === 0) {
    return null;
  }
  const localIpc = available.filter((entry) => isLocalIpcConnection(entry.candidate.connection));
  if (localIpc.length > 0 && input.preferredConnectionId) {
    const preferredLocalIpc = localIpc.find(
      (entry) => entry.candidate.connectionId === input.preferredConnectionId,
    );
    if (preferredLocalIpc) {
      return preferredLocalIpc.candidate.connectionId;
    }
  }
  const pool = localIpc.length > 0 ? localIpc : available;

  let best = pool[0]!;
  for (const entry of pool.slice(1)) {
    if (entry.latencyMs < best.latencyMs) {
      best = entry;
    }
  }
  return best.candidate.connectionId;
}

export interface ShouldSwitchConnectionInput {
  activeConnection: HostConnection;
  activeLatencyMs: number;
  candidateConnection: HostConnection;
  candidateLatencyMs: number;
}

/**
 * Adaptive switch policy with a 40ms + 35% hysteresis: a candidate network route must beat the live
 * route on both absolute and relative latency. A local IPC route upgrades from a network route
 * immediately, and a live local IPC route is never downgraded to a network route.
 */
export function shouldSwitchConnection(input: ShouldSwitchConnectionInput): boolean {
  const { activeConnection, activeLatencyMs, candidateConnection, candidateLatencyMs } = input;
  if (!Number.isFinite(activeLatencyMs) || !Number.isFinite(candidateLatencyMs)) {
    return false;
  }
  if (candidateConnection.id === activeConnection.id) {
    return false;
  }
  const activeIsLocalIpc = isLocalIpcConnection(activeConnection);
  const candidateIsLocalIpc = isLocalIpcConnection(candidateConnection);
  if (candidateIsLocalIpc && !activeIsLocalIpc) {
    return true;
  }
  if (activeIsLocalIpc && !candidateIsLocalIpc) {
    return false;
  }
  const improvementMs = activeLatencyMs - candidateLatencyMs;
  if (improvementMs <= 0) {
    return false;
  }
  if (improvementMs + 1e-9 < ADAPTIVE_SWITCH_THRESHOLD_MS) {
    return false;
  }
  const improvementRatio = activeLatencyMs > 0 ? improvementMs / activeLatencyMs : 1;
  return improvementRatio + 1e-9 >= ADAPTIVE_SWITCH_THRESHOLD_RATIO;
}
