import {
  normalizeHostPort,
  normalizeLoopbackToLocalhost,
  parseHostPort,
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
import { RELAY_ROUTE_ID_PATTERN, type ConnectionOffer } from "@/protocol/connection-offer";
import { normalizeRelayEndpointAddress } from "@/protocol/relay-endpoints";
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

export interface RemoteSshHostConnection {
  id: string;
  type: "remoteSsh";
  host: string;
  sshPort?: number;
  daemonPort?: number;
}

export interface RelayHostConnection {
  id: string;
  type: "relay";
  relayEndpoint: string;
  useTls?: boolean;
  daemonPublicKeyB64: string;
  routeId?: string;
  minimumSecurityMode?: "protected";
  label?: string;
}

export interface RoutedHostConnection {
  id: string;
  type: "routed";
  originServerId: string;
}

export type HostConnection =
  | RoutedHostConnection
  | DirectTcpHostConnection
  | DirectSocketHostConnection
  | DirectPipeHostConnection
  | RemoteSshHostConnection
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
  return hostConnectionPayloadEquals(left, right);
}

function relayConnectionsEqual(left: RelayHostConnection, right: HostConnection): boolean {
  return (
    right.type === "relay" &&
    left.relayEndpoint === right.relayEndpoint &&
    left.useTls === right.useTls &&
    left.daemonPublicKeyB64 === right.daemonPublicKeyB64 &&
    left.routeId === right.routeId &&
    left.minimumSecurityMode === right.minimumSecurityMode &&
    left.label === right.label
  );
}

function remoteSshConnectionsEqual(left: RemoteSshHostConnection, right: HostConnection): boolean {
  return (
    right.type === "remoteSsh" &&
    left.host === right.host &&
    left.sshPort === right.sshPort &&
    left.daemonPort === right.daemonPort
  );
}

function hostConnectionPayloadEquals(left: HostConnection, right: HostConnection): boolean {
  switch (left.type) {
    case "routed":
      return right.type === "routed" && left.originServerId === right.originServerId;
    case "directTcp":
      return (
        right.type === "directTcp" &&
        left.endpoint === right.endpoint &&
        (left.useTls ?? false) === (right.useTls ?? false)
      );
    case "directSocket":
      return right.type === "directSocket" && left.path === right.path;
    case "directPipe":
      return right.type === "directPipe" && left.path === right.path;
    case "remoteSsh":
      return remoteSshConnectionsEqual(left, right);
    case "relay":
      return relayConnectionsEqual(left, right);
  }
}

function hostLifecycleEquals(left: HostLifecycle, right: HostLifecycle): boolean {
  return JSON.stringify(left) === JSON.stringify(right);
}

function sameConnectionSlot(existing: HostConnection, incoming: HostConnection): boolean {
  if (existing.id === incoming.id) return true;
  return (
    existing.type === "relay" &&
    incoming.type === "relay" &&
    existing.relayEndpoint === incoming.relayEndpoint
  );
}

function upsertHostConnectionById(
  connections: HostConnection[],
  connection: HostConnection,
): HostConnection[] {
  const next: HostConnection[] = [];
  let replaced = false;
  for (const existing of connections) {
    if (!sameConnectionSlot(existing, connection)) {
      next.push(existing);
      continue;
    }
    if (replaced) continue;
    if (
      existing.type === "relay" &&
      connection.type === "relay" &&
      !connection.minimumSecurityMode &&
      existing.minimumSecurityMode === "protected"
    ) {
      next.push({ ...connection, minimumSecurityMode: "protected" });
    } else {
      next.push(connection);
    }
    replaced = true;
  }
  if (!replaced) next.push(connection);
  return next;
}

function relayIdentityReplaced(
  connections: readonly HostConnection[],
  incoming: HostConnection,
): boolean {
  return (
    incoming.type === "relay" &&
    connections.some(
      (connection) =>
        connection.type === "relay" &&
        connection.daemonPublicKeyB64 !== incoming.daemonPublicKeyB64,
    )
  );
}

function resolveUpsertedPassword(input: {
  prev: HostProfile;
  connections: readonly HostConnection[];
  incoming: HostConnection;
  password?: string;
  clearPassword?: boolean;
}): string | undefined {
  if (input.password) return input.password;
  if (input.clearPassword) return undefined;
  if (relayIdentityReplaced(input.connections, input.incoming)) return undefined;
  return input.prev.password;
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
  preferConnection?: boolean;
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
  const existingConnections = matchedProfiles.flatMap((daemon) => daemon.connections);
  const identityReplaced = relayIdentityReplaced(existingConnections, input.connection);
  const incomingConnection = input.connection;
  const baseConnections = identityReplaced
    ? existingConnections.filter((connection) => {
        if (connection.type !== "relay") return true;
        if (incomingConnection.type !== "relay") return true;
        return (
          connection.daemonPublicKeyB64 === incomingConnection.daemonPublicKeyB64 ||
          connection.id === incomingConnection.id
        );
      })
    : existingConnections;
  const nextConnections = upsertHostConnectionById(baseConnections, input.connection);
  const nextLifecycle = prev.lifecycle;
  const nextLabel = prev.label === prev.serverId ? derivedLabel : prev.label;
  const nextPreferredConnectionId =
    !input.preferConnection &&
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
    connections: existingConnections,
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

export function preferConnectionInProfiles(input: {
  profiles: HostProfile[];
  serverId: string;
  connectionId: string;
  now?: string;
}): HostProfile[] {
  const serverId = input.serverId.trim();
  const connectionId = input.connectionId.trim();
  if (!serverId || !connectionId) {
    return input.profiles;
  }
  const now = input.now ?? new Date().toISOString();
  const target = input.profiles.find((profile) => profile.serverId === serverId);
  if (!target || !target.connections.some((connection) => connection.id === connectionId)) {
    throw new Error(`Connection ${connectionId} does not belong to host ${serverId}`);
  }
  if (target.preferredConnectionId === connectionId) {
    return input.profiles;
  }
  return input.profiles.map((profile) =>
    profile.serverId === serverId
      ? { ...profile, preferredConnectionId: connectionId, updatedAt: now }
      : profile,
  );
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

function validateSshPort(value: number, label: string): number {
  if (!Number.isInteger(value) || value < 1 || value > 65535) {
    throw new Error(`${label} must be between 1 and 65535`);
  }
  return value;
}

export function createRemoteSshHostConnection(input: {
  host: string;
  sshPort?: number;
  daemonPort?: number;
}): RemoteSshHostConnection {
  const host = input.host.trim();
  if (!host || /\s/u.test(host) || host.startsWith("-")) {
    throw new Error("SSH host is invalid");
  }
  const sshPort =
    input.sshPort === undefined ? undefined : validateSshPort(input.sshPort, "SSH port");
  const daemonPort =
    input.daemonPort === undefined ? undefined : validateSshPort(input.daemonPort, "Daemon port");
  const id = [
    "ssh",
    encodeURIComponent(host),
    sshPort === undefined ? "" : String(sshPort),
    daemonPort === undefined ? "" : String(daemonPort),
  ].join(":");
  return {
    id,
    type: "remoteSsh",
    host,
    ...(sshPort !== undefined ? { sshPort } : {}),
    ...(daemonPort !== undefined ? { daemonPort } : {}),
  };
}

export function createRoutedHostConnection(originServerId: string): RoutedHostConnection {
  const origin = originServerId.trim();
  if (!origin) throw new Error("originServerId is required");
  return { id: `routed:${origin}`, type: "routed", originServerId: origin };
}

const StoredHostConnectionSchema = z.discriminatedUnion("type", [
  z.strictObject({
    id: z.string().optional(),
    type: z.literal("directTcp"),
    endpoint: z.string(),
    useTls: z.boolean().optional(),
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
    type: z.literal("remoteSsh"),
    host: z.string(),
    sshPort: z.number().optional(),
    daemonPort: z.number().optional(),
  }),
  z.strictObject({
    id: z.string().optional(),
    type: z.literal("relay"),
    relayEndpoint: z.string(),
    useTls: z.boolean().optional(),
    daemonPublicKeyB64: z.string(),
    routeId: z.string().regex(RELAY_ROUTE_ID_PATTERN).optional(),
    minimumSecurityMode: z.literal("protected").optional(),
    label: z.string().optional(),
  }),
  z.strictObject({
    id: z.string(),
    type: z.literal("routed"),
    originServerId: z.string().min(1),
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
  if (connection.type === "remoteSsh") {
    try {
      return createRemoteSshHostConnection({
        host: connection.host,
        ...(connection.sshPort !== undefined ? { sshPort: connection.sshPort } : {}),
        ...(connection.daemonPort !== undefined ? { daemonPort: connection.daemonPort } : {}),
      });
    } catch {
      return null;
    }
  }
  if (connection.type === "routed") {
    const originServerId = connection.originServerId.trim();
    if (!originServerId) return null;
    const connectionId = connection.id.trim() || `routed:${originServerId}`;
    return { id: connectionId, type: "routed", originServerId };
  }
  if (connection.type === "relay") {
    return normalizeStoredRelayConnection(connection);
  }

  return null;
}

function normalizeStoredRelayConnection(
  connection: Extract<StoredHostConnection, { type: "relay" }>,
): RelayHostConnection | null {
  try {
    const relayEndpoint = normalizeRelayEndpointAddress(
      connection.relayEndpoint,
      connection.useTls ?? false,
    ).address;
    const daemonPublicKeyB64 = connection.daemonPublicKeyB64.trim();
    if (!daemonPublicKeyB64) return null;
    const useTls = connection.useTls;
    const label = connection.label?.trim();
    return {
      id: useTls === true ? `relay:wss:${relayEndpoint}` : `relay:${relayEndpoint}`,
      type: "relay",
      relayEndpoint,
      ...(useTls !== undefined ? { useTls } : {}),
      daemonPublicKeyB64,
      ...(connection.routeId ? { routeId: connection.routeId } : {}),
      ...(connection.minimumSecurityMode
        ? { minimumSecurityMode: connection.minimumSecurityMode }
        : {}),
      ...(label ? { label } : {}),
    };
  } catch {
    return null;
  }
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

function relayConnectionUri(connection: RelayHostConnection, serverId: string): string | null {
  if (!serverId || !connection.daemonPublicKeyB64) return null;
  const params = new URLSearchParams();
  params.set("key", connection.daemonPublicKeyB64);
  if (connection.routeId) params.set("route", connection.routeId);
  if (connection.useTls) params.set("ssl", "true");
  if (connection.minimumSecurityMode) {
    params.set("security", connection.minimumSecurityMode);
  }
  if (connection.label) params.set("label", connection.label);
  return `relay://${connection.relayEndpoint}/${encodeURIComponent(serverId)}?${params.toString()}`;
}

export function hostConnectionUri(connection: HostConnection, serverId: string): string | null {
  switch (connection.type) {
    case "directTcp":
      return `tcp://${connection.endpoint}${connection.useTls ? "?ssl=true" : ""}`;
    case "directSocket":
      return `unix://${connection.path}`;
    case "directPipe":
      return `pipe://${connection.path}`;
    case "remoteSsh": {
      const host = connection.host;
      const at = host.lastIndexOf("@");
      const user = at >= 0 ? host.slice(0, at) : "";
      const hostname = (at >= 0 ? host.slice(at + 1) : host).replace(/^\[(.*)\]$/u, "$1");
      const sshPort = connection.sshPort === undefined ? "" : `:${connection.sshPort}`;
      const daemonPort =
        connection.daemonPort === undefined || connection.daemonPort === 6767
          ? ""
          : `?daemonPort=${connection.daemonPort}`;
      return `ssh://${user ? `${encodeURIComponent(user)}@` : ""}${
        hostname.includes(":") ? `[${hostname}]` : hostname
      }${sshPort}${daemonPort}`;
    }
    case "relay":
      return relayConnectionUri(connection, serverId);
    case "routed":
      return null;
  }
}

function relayEndpointDefaultsToTls(endpoint: string): boolean {
  try {
    return parseHostPort(endpoint).port === 443;
  } catch {
    return false;
  }
}

export function relayConnectionFromOffer(offer: ConnectionOffer): RelayHostConnection {
  const inferredTls = offer.relay.useTls ?? relayEndpointDefaultsToTls(offer.relay.endpoint);
  const normalized = normalizeRelayEndpointAddress(offer.relay.endpoint, inferredTls);
  const useTls =
    offer.relay.useTls ?? (offer.relay.endpoint.includes("://") ? normalized.useTls : inferredTls);
  const relayEndpoint = normalized.address;
  const label = offer.label?.trim();
  return {
    id: useTls ? `relay:wss:${relayEndpoint}` : `relay:${relayEndpoint}`,
    type: "relay",
    relayEndpoint,
    useTls,
    daemonPublicKeyB64: offer.daemonPublicKeyB64.trim(),
    ...(offer.v === 3 ? { routeId: offer.relay.routeId } : {}),
    ...(offer.minimumSecurityMode ? { minimumSecurityMode: offer.minimumSecurityMode } : {}),
    ...(label ? { label } : {}),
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
