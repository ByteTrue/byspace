import {
  normalizeHostPort,
  normalizeLoopbackToLocalhost,
  normalizeRelayEndpointHostPort,
} from "@/protocol/daemon-endpoints";
import {
  DirectTcpHostConnectionSchema,
  type DirectTcpHostConnection as WireDirectTcpHostConnection,
} from "@/protocol/host-connection-schema";
import {
  type HostAppearance,
  defaultHostAppearance,
  HostAppearanceSchema,
  normalizeStoredHostAppearance,
} from "@/hosts/appearance";
import type { ConnectionOffer } from "@/protocol/connection-offer";
import { z } from "zod";

export { DirectTcpHostConnectionSchema };
export type DirectTcpHostConnection = WireDirectTcpHostConnection;

export interface DirectSocketHostConnection {
  id: string;
  type: "directSocket";
  path: string;
}

export interface DirectPipeHostConnection {
  id: string;
  type: "directPipe";
  path: string;
}

export interface RelayHostConnection {
  id: string;
  type: "relay";
  relayEndpoint: string;
  useTls?: boolean;
  daemonPublicKeyB64: string;
}

export type HostConnection =
  | DirectTcpHostConnection
  | DirectSocketHostConnection
  | DirectPipeHostConnection
  | RelayHostConnection;

export type HostLifecycle = Record<string, never>;

export interface HostProfile {
  serverId: string;
  /** The daemon password saved on this device for every route to this host. */
  password?: string;
  label: string;
  appearance: HostAppearance;
  lifecycle: HostLifecycle;
  connections: HostConnection[];
  preferredConnectionId: string | null;
  createdAt: string;
  updatedAt: string;
}

export function defaultLifecycle(): HostLifecycle {
  return {};
}

export function normalizeHostLabel(value: string | null | undefined, serverId: string): string {
  const trimmed = value?.trim() ?? "";
  return trimmed.length > 0 ? trimmed : serverId;
}

export function orderHostsLocalFirst<T extends { serverId: string }>(
  hosts: T[],
  localServerId: string | null,
): T[] {
  if (!localServerId) {
    return hosts;
  }
  const localIndex = hosts.findIndex((host) => host.serverId === localServerId);
  if (localIndex <= 0) {
    return hosts;
  }
  const ordered = hosts.slice();
  const [local] = ordered.splice(localIndex, 1);
  if (local) {
    ordered.unshift(local);
  }
  return ordered;
}

/**
 * Resolves which host a settings host section should target: the picker
 * selection, else the local daemon, else the first connected host.
 *
 * Only a serverId that names a currently connected host is used. Both the
 * selection and the local daemon can name a host that isn't connected (a stale
 * selection, or a local daemon whose id persists in storage while it's stopped);
 * using one would resolve the section to an unknown id and render "host not found".
 */
export function resolveActiveHostServerId(params: {
  selectedServerId: string | null;
  localServerId: string | null;
  hosts: readonly { serverId: string }[];
  orderedHosts: readonly { serverId: string }[];
}): string | null {
  const { selectedServerId, localServerId, hosts, orderedHosts } = params;
  const connected = (serverId: string | null): string | null =>
    serverId && hosts.some((host) => host.serverId === serverId) ? serverId : null;
  return (
    connected(selectedServerId) ?? connected(localServerId) ?? orderedHosts[0]?.serverId ?? null
  );
}

function hostConnectionEquals(left: HostConnection, right: HostConnection): boolean {
  if (left.type !== right.type || left.id !== right.id) {
    return false;
  }

  if (left.type === "directTcp" && right.type === "directTcp") {
    return left.endpoint === right.endpoint && (left.useTls ?? false) === (right.useTls ?? false);
  }
  if (left.type === "directSocket" && right.type === "directSocket") {
    return left.path === right.path;
  }
  if (left.type === "directPipe" && right.type === "directPipe") {
    return left.path === right.path;
  }
  if (left.type === "relay" && right.type === "relay") {
    return (
      left.relayEndpoint === right.relayEndpoint &&
      left.useTls === right.useTls &&
      left.daemonPublicKeyB64 === right.daemonPublicKeyB64
    );
  }

  return false;
}

function hostLifecycleEquals(left: HostLifecycle, right: HostLifecycle): boolean {
  return JSON.stringify(left) === JSON.stringify(right);
}

function upsertHostConnectionById(
  connections: HostConnection[],
  connection: HostConnection,
): HostConnection[] {
  const next: HostConnection[] = [];
  let replaced = false;
  for (const existing of connections) {
    if (existing.id !== connection.id) {
      next.push(existing);
      continue;
    }
    if (replaced) continue;
    next.push(connection);
    replaced = true;
  }
  if (!replaced) next.push(connection);
  return next;
}

function resolveUpsertedPassword(input: {
  prev: HostProfile;
  incoming: HostConnection;
  password?: string;
  clearPassword?: boolean;
}): string | undefined {
  if (input.password) return input.password;
  if (input.clearPassword) return undefined;
  const incomingRelayKey =
    input.incoming.type === "relay" ? input.incoming.daemonPublicKeyB64 : null;
  const identityReplaced =
    incomingRelayKey !== null &&
    input.prev.connections.some(
      (connection) =>
        connection.type === "relay" && connection.daemonPublicKeyB64 !== incomingRelayKey,
    );
  return identityReplaced ? undefined : input.prev.password;
}

function connectionsDiffer(next: HostConnection[], prev: HostConnection[]): boolean {
  if (next.length !== prev.length) return true;
  return next.some((connection, index) => {
    const previous = prev[index];
    return !previous || !hostConnectionEquals(connection, previous);
  });
}

function profileChanged(input: {
  matchingCount: number;
  prev: HostProfile;
  serverId: string;
  label: string;
  preferredConnectionId: string;
  password: string | undefined;
  createdAt: string;
  lifecycle: HostLifecycle;
  connections: HostConnection[];
}): boolean {
  const { prev } = input;
  return (
    input.matchingCount > 1 ||
    prev.serverId !== input.serverId ||
    input.createdAt !== prev.createdAt ||
    input.label !== prev.label ||
    input.preferredConnectionId !== prev.preferredConnectionId ||
    input.password !== prev.password ||
    !hostLifecycleEquals(prev.lifecycle, input.lifecycle) ||
    connectionsDiffer(input.connections, prev.connections)
  );
}

export function upsertHostConnectionInProfiles(input: {
  profiles: HostProfile[];
  serverId: string;
  label?: string;
  password?: string;
  clearPassword?: boolean;
  connection: HostConnection;
  now?: string;
}): HostProfile[] {
  const serverId = input.serverId.trim();
  if (!serverId) {
    throw new Error("serverId is required");
  }

  const now = input.now ?? new Date().toISOString();
  const labelTrimmed = input.label?.trim() ?? "";
  const derivedLabel = labelTrimmed || serverId;
  const existing = input.profiles;
  const matchingIndexes = existing.reduce<number[]>((matches, daemon, index) => {
    if (
      daemon.serverId === serverId ||
      daemon.connections.some((connection) => hostConnectionEquals(connection, input.connection))
    ) {
      matches.push(index);
    }
    return matches;
  }, []);

  if (matchingIndexes.length === 0) {
    const profile: HostProfile = {
      serverId,
      ...(input.password ? { password: input.password } : {}),
      label: derivedLabel,
      appearance: defaultHostAppearance(),
      lifecycle: defaultLifecycle(),
      connections: [input.connection],
      preferredConnectionId: input.connection.id,
      createdAt: now,
      updatedAt: now,
    };
    return [...existing, profile];
  }

  const matchedProfiles = matchingIndexes.map((index) => existing[index]);
  const prev = matchedProfiles.find((daemon) => daemon.serverId === serverId) ?? matchedProfiles[0];
  const nextConnections = upsertHostConnectionById(
    matchedProfiles.flatMap((daemon) => daemon.connections),
    input.connection,
  );
  const nextLifecycle = prev.lifecycle;
  const nextLabel = prev.label === prev.serverId ? derivedLabel : prev.label;
  const nextPreferredConnectionId =
    prev.preferredConnectionId &&
    nextConnections.some((connection) => connection.id === prev.preferredConnectionId)
      ? prev.preferredConnectionId
      : input.connection.id;
  const nextCreatedAt = matchedProfiles.reduce(
    (earliest, daemon) => (daemon.createdAt < earliest ? daemon.createdAt : earliest),
    prev.createdAt,
  );
  const nextPassword = resolveUpsertedPassword({
    prev,
    incoming: input.connection,
    password: input.password,
    clearPassword: input.clearPassword,
  });
  if (
    !profileChanged({
      matchingCount: matchingIndexes.length,
      prev,
      serverId,
      label: nextLabel,
      preferredConnectionId: nextPreferredConnectionId,
      password: nextPassword,
      createdAt: nextCreatedAt,
      lifecycle: nextLifecycle,
      connections: nextConnections,
    })
  ) {
    return existing;
  }

  const { password: _previousPassword, ...prevWithoutPassword } = prev;
  const nextProfile: HostProfile = {
    ...prevWithoutPassword,
    ...(nextPassword ? { password: nextPassword } : {}),
    serverId,
    label: nextLabel,
    lifecycle: nextLifecycle,
    connections: nextConnections,
    preferredConnectionId: nextPreferredConnectionId,
    createdAt: nextCreatedAt,
    updatedAt: now,
  };
  const firstIndex = matchingIndexes[0];
  const matchingIndexSet = new Set(matchingIndexes);
  const next = existing.filter((_daemon, index) => !matchingIndexSet.has(index));
  next.splice(firstIndex, 0, nextProfile);
  return next;
}

export function connectionFromListen(listen: string): HostConnection | null {
  const normalizedListen = listen.trim();
  if (!normalizedListen) {
    return null;
  }

  if (normalizedListen.startsWith("pipe://")) {
    const path = normalizedListen.slice("pipe://".length).trim();
    return path ? { id: `pipe:${path}`, type: "directPipe", path } : null;
  }
  if (normalizedListen.startsWith("unix://")) {
    const path = normalizedListen.slice("unix://".length).trim();
    return path ? { id: `socket:${path}`, type: "directSocket", path } : null;
  }
  if (normalizedListen.startsWith("\\\\.\\pipe\\")) {
    return {
      id: `pipe:${normalizedListen}`,
      type: "directPipe",
      path: normalizedListen,
    };
  }
  if (normalizedListen.startsWith("/")) {
    return {
      id: `socket:${normalizedListen}`,
      type: "directSocket",
      path: normalizedListen,
    };
  }

  try {
    const endpoint = normalizeLoopbackToLocalhost(normalizeHostPort(normalizedListen));
    return {
      id: `direct:${endpoint}`,
      type: "directTcp",
      endpoint,
    };
  } catch {
    return null;
  }
}

const StoredHostConnectionSchema = z.discriminatedUnion("type", [
  z.strictObject({
    id: z.string().optional(),
    type: z.literal("directTcp"),
    endpoint: z.string(),
    useTls: z.boolean().optional(),
    // Legacy per-connection password: accepted only so an old record is ignored instead of
    // dropping the whole host. It is never read or migrated to HostProfile.password.
    password: z.unknown().optional(),
  }),
  z.strictObject({
    id: z.string().optional(),
    type: z.literal("directSocket"),
    path: z.string(),
  }),
  z.strictObject({
    id: z.string().optional(),
    type: z.literal("directPipe"),
    path: z.string(),
  }),
  z.strictObject({
    id: z.string().optional(),
    type: z.literal("relay"),
    relayEndpoint: z.string(),
    useTls: z.boolean().optional(),
    daemonPublicKeyB64: z.string(),
    password: z.unknown().optional(),
  }),
]);
const StoredHostProfileSchema = z.strictObject({
  serverId: z.string().trim().min(1),
  password: z.string().optional(),
  label: z.string().optional(),
  appearance: HostAppearanceSchema.optional(),
  lifecycle: z.strictObject({}).optional(),
  connections: z.array(StoredHostConnectionSchema).min(1),
  preferredConnectionId: z.string().nullable().optional(),
  createdAt: z.string().datetime({ offset: true }).optional(),
  updatedAt: z.string().datetime({ offset: true }).optional(),
});
export const StoredHostRegistrySchema = z.array(StoredHostProfileSchema);

type StoredHostConnection = z.infer<typeof StoredHostConnectionSchema>;

function normalizeStoredConnection(connection: StoredHostConnection): HostConnection | null {
  if (connection.type === "directTcp") {
    try {
      const endpoint = normalizeLoopbackToLocalhost(normalizeHostPort(connection.endpoint));
      return {
        id: `direct:${endpoint}`,
        type: "directTcp",
        endpoint,
        useTls: connection.useTls ?? false,
      };
    } catch {
      return null;
    }
  }
  if (connection.type === "directSocket") {
    const path = connection.path.trim();
    return path ? { id: `socket:${path}`, type: "directSocket", path } : null;
  }
  if (connection.type === "directPipe") {
    const path = connection.path.trim();
    return path ? { id: `pipe:${path}`, type: "directPipe", path } : null;
  }
  if (connection.type === "relay") {
    try {
      const relayEndpoint = normalizeRelayEndpointHostPort(
        connection.relayEndpoint,
        connection.useTls,
      );
      const daemonPublicKeyB64 = connection.daemonPublicKeyB64.trim();
      if (!daemonPublicKeyB64) return null;
      const useTls = connection.useTls;
      return {
        id: useTls === true ? `relay:wss:${relayEndpoint}` : `relay:${relayEndpoint}`,
        type: "relay",
        relayEndpoint,
        ...(useTls !== undefined ? { useTls } : {}),
        daemonPublicKeyB64,
      };
    } catch {
      return null;
    }
  }

  return null;
}

export function normalizeStoredHostProfile(entry: unknown): HostProfile | null {
  const result = StoredHostProfileSchema.safeParse(entry);
  if (!result.success) {
    return null;
  }
  const record = result.data;
  const serverId = record.serverId;

  const connections = record.connections
    .map((connection) => normalizeStoredConnection(connection))
    .filter((connection): connection is HostConnection => connection !== null);
  if (connections.length === 0) {
    return null;
  }

  const now = new Date().toISOString();
  const label = normalizeHostLabel(record.label, serverId);
  const preferredConnectionId =
    record.preferredConnectionId !== null &&
    record.preferredConnectionId !== undefined &&
    connections.some((connection) => connection.id === record.preferredConnectionId)
      ? record.preferredConnectionId
      : (connections[0]?.id ?? null);

  return {
    serverId,
    ...(record.password ? { password: record.password } : {}),
    label,
    appearance: normalizeStoredHostAppearance(record.appearance),
    lifecycle: defaultLifecycle(),
    connections,
    preferredConnectionId,
    createdAt: record.createdAt ?? now,
    updatedAt: record.updatedAt ?? now,
  };
}

export function hostHasConnection(host: HostProfile, connection: HostConnection): boolean {
  return host.connections.some((existing) => hostConnectionEquals(existing, connection));
}

export function registryHasConnection(hosts: HostProfile[], connection: HostConnection): boolean {
  return hosts.some((host) => hostHasConnection(host, connection));
}

export function relayConnectionFromOffer(offer: ConnectionOffer): RelayHostConnection {
  const useTls = offer.relay.useTls ?? false;
  const relayEndpoint = normalizeRelayEndpointHostPort(offer.relay.endpoint, useTls);
  return {
    id: useTls ? `relay:wss:${relayEndpoint}` : `relay:${relayEndpoint}`,
    type: "relay",
    relayEndpoint,
    useTls,
    daemonPublicKeyB64: offer.daemonPublicKeyB64.trim(),
  };
}

export function findReplacedRelayKey(
  connections: readonly HostConnection[],
  daemonPublicKeyB64: string,
): string | null {
  for (const connection of connections) {
    if (connection.type === "relay" && connection.daemonPublicKeyB64 !== daemonPublicKeyB64) {
      return connection.daemonPublicKeyB64;
    }
  }
  return null;
}
