import type { HostConnection, HostProfile } from "@/types/host-connection";

export interface ConnectionCandidate {
  connectionId: string;
  connection: HostConnection;
}

export type ConnectionProbeState =
  | { status: "pending"; latencyMs: null }
  | { status: "standby"; latencyMs: null }
  | { status: "unavailable"; latencyMs: null }
  | { status: "available"; latencyMs: number };

export function orderConnectionsByPriority(
  host: Pick<HostProfile, "connections" | "preferredConnectionId">,
): HostConnection[] {
  const preferred = host.connections.find(
    (connection) => connection.id === host.preferredConnectionId,
  );
  if (!preferred) return [...host.connections];
  return [preferred, ...host.connections.filter((connection) => connection.id !== preferred.id)];
}
