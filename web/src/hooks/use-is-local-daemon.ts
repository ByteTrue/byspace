import { useMemo } from "react";
import { normalizeEndpoint } from "@/protocol/daemon-endpoints";
import { useHosts, useHostRegistryLoaded } from "@/runtime/host-runtime";
import type { HostProfile } from "@/types/host-connection";

/**
 * Whether a directTcp endpoint addresses the machine the app device runs on:
 * loopback literals only (localhost, 127.0.0.1, 0.0.0.0, ::1, ::) via the
 * shared protocol normalizer. Host names are case-insensitive in DNS, so the
 * comparison is too. An ssh tunnel mapping a remote daemon to a local loopback
 * port also matches here; the consumers are ordering/badge/redirect
 * presentation, and the web platform has no stronger local-machine proof.
 */
export function isLoopbackEndpoint(endpoint: string): boolean {
  try {
    return normalizeEndpoint(endpoint).toLowerCase().startsWith("localhost:");
  } catch {
    // Socket/pipe and other non host:port endpoints are never loopback.
    return false;
  }
}

function isLocalConnection(connection: HostProfile["connections"][number]): boolean {
  if (connection.type === "directSocket" || connection.type === "directPipe") {
    return true;
  }
  return connection.type === "directTcp" && isLoopbackEndpoint(connection.endpoint);
}

/** First host whose directTcp endpoint or local IPC connection addresses this machine. */
export function resolveLocalDaemonServerId(hosts: HostProfile[]): string | null {
  const match = hosts.find((host) => host.connections.some(isLocalConnection));
  return match?.serverId ?? null;
}

/**
 * "The daemon on this machine" — the host with a loopback directTcp endpoint.
 * Deliberately independent of where the web app is open: from cloud web the
 * home daemon still counts as local (issue 058).
 */
export function useLocalDaemonServerId(): string | null {
  const hosts = useHosts();
  return useMemo(() => resolveLocalDaemonServerId(hosts), [hosts]);
}

export type LocalDaemonServerIdState =
  | { status: "loading" }
  | { status: "resolved"; serverId: string | null };

export function useLocalDaemonServerIdState(): LocalDaemonServerIdState {
  const loaded = useHostRegistryLoaded();
  const serverId = useLocalDaemonServerId();
  if (!loaded) return { status: "loading" };
  return { status: "resolved", serverId };
}
