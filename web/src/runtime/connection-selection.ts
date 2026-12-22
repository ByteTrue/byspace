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
