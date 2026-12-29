import { useCallback, useSyncExternalStore, useMemo } from "react";
import { useShallow } from "zustand/react/shallow";
import localStorageAsync from "@/platform/local-storage-async";
import equal from "fast-deep-equal/es6";
import {
  DaemonConnection,
  type AgentClient,
  type DaemonConnectionConfig,
  type DaemonHelloRejection,
  type ConnectionState,
  type FetchAgentsOptions,
} from "@/daemon/daemon-connection";
import {
  connectionFromListen,
  findReplacedRelayKey,
  normalizeStoredHostProfile,
  relayConnectionFromOffer,
  upsertHostConnectionInProfiles,
  registryHasConnection,
  StoredHostRegistrySchema,
  type HostConnection,
  type HostProfile,
} from "@/types/host-connection";
import { parseServerInfoStatusPayload } from "@/protocol/server-info";
import { forgetHostKey, guardHostKey, memoryKeyStore } from "@/runtime/host-keys";
import { HostConfirmations, type HostConfirmationRequest } from "@/runtime/host-confirmation";
import {
  defaultHostAppearance,
  type HostBadgeDisplay,
  type HostColor,
  type HostIcon,
} from "@/hosts/appearance";
import {
  buildDaemonWebSocketUrl,
  buildRelayWebSocketUrl,
  normalizeHostPort,
  parseRelayConnectionUri,
} from "@/protocol/daemon-endpoints";
import { normalizeRelayEndpointAddress } from "@/hosts/relay-endpoints";
import { resolveAppVersion } from "@/utils/app-version";
import {
  ConnectionOfferSchema,
  decodeOfferFragmentPayload,
  type ConnectionOffer,
} from "@/protocol/connection-offer";
import {
  assertDirectTcpConnectionAllowed,
  connectToDaemon,
  getConnectionHelloRejection,
} from "@/utils/test-daemon-connection";
import { getOrCreateConnectionId } from "@/utils/connection-id";
import { z } from "zod";
import { readValidatedJson } from "@/storage/validated-storage";
import {
  createUnavailableProbe,
  isProbeHealthy,
  probeLatencyMs,
  selectFirstHealthyConnection,
  selectSettledFirstHealthyConnection,
  type ConnectionCandidate,
  type ConnectionProbeState,
} from "@/runtime/connection-selection";
import { classifyConnectionFailure, type ConnectionFailure } from "@/hosts/connection-failure";
import {
  daemonServerInfoFromPayload,
  selectAgentTimelineState,
  useSessionStore,
  type Agent,
  type WorkspaceDescriptor,
  type ProjectDescriptor,
} from "@/stores/session-store";
import type { TurnLivenessTransition } from "@/timeline/turn-liveness";
import { DirectorySync, type RefreshAgentDirectoryResult } from "@/runtime/directory-sync";
import { forgetPrompts } from "@/runtime/prompt-access";
import { ReplicaCache } from "@/runtime/replica-cache";
import type { ReplicaRowStore } from "@/runtime/replica-cache/row-store";
import { createReplicaRowStore } from "@/runtime/replica-cache/row-store";
import {
  createTimelineReplica,
  createViewedTimelineOwner,
  type TimelineReplica,
  type TimelineResponsePayload,
  type ViewedTimelineOwner,
  type ViewedTimelineOwnerPorts,
} from "@/timeline/viewed-timeline-sync";
import {
  consumeForcedTimelineTailReplacement,
  fenceTimelineRequest,
  requestTimelineReplacement,
  TimelineReplacementRequests,
} from "@/timeline/timeline-replacement";
import type { AgentStreamReducerEvent } from "@/timeline/session-stream-reducers";
import {
  createInitDeferred,
  getInitDeferred,
  getInitKey,
  refreshAgentInitializationTimeout,
  rejectInitDeferred,
  type SetAgentInitializing,
} from "@/utils/agent-initialization";
import { nativePerformanceTrace } from "@/performance/native-trace";
import { createAppWebSocketFactory } from "./websocket-factory";
import { createRoutedTransportFactory } from "./routed-transport";
import { createInertHostRuntimeServices, type HostRuntimeServices } from "./host-runtime-services";

export type HostRuntimeConnectionStatus = "idle" | "connecting" | "online" | "offline" | "error";

export type HostPasswordSubmissionResult =
  | { status: "online" }
  | { status: "rejected"; rejection: DaemonHelloRejection }
  | { status: "failed"; code: "host_not_found" | "connection_failed"; message?: string };
export type HostRegistryStatus = "loading" | "ready";

export type ActiveConnection =
  | { type: "directTcp"; endpoint: string; display: string }
  | { type: "directSocket"; endpoint: string; display: "socket" }
  | { type: "directPipe"; endpoint: string; display: "pipe" }
  | { type: "remoteSsh"; endpoint: string; display: "ssh" }
  | { type: "routed"; endpoint: string; display: "routed" }
  | { type: "relay"; endpoint: string; display: "relay"; useTls: boolean; label?: string };

interface ActiveConnectionOnlineInput {
  candidates: ConnectionCandidate[];
  activeConnectionId: string | null;
  activeConnection: HostConnection | null;
  activeDaemonConnection: DaemonConnection | null;
}

interface ProbeCycleInput {
  manual: boolean;
  forceProbe: boolean;
}

interface ActiveConnectionFailureInput {
  daemonConnection: DaemonConnection;
  connection: HostConnection;
  state: ConnectionState;
}

interface BuildActiveConnectionPatchInput {
  daemonConnection: DaemonConnection;
  connection: HostConnection;
  state: ConnectionState;
  failure: ConnectionFailure | null;
  rejection: DaemonConnection["helloRejection"];
}

type HandleActiveConnectionStatusInput = ActiveConnectionFailureInput;

export type HostRuntimeAgentDirectoryStatus =
  | "idle"
  | "initial_loading"
  | "revalidating"
  | "ready"
  | "error_before_first_success"
  | "error_after_ready";

export interface HostRuntimeSnapshot {
  serverId: string;
  activeConnectionId: string | null;
  activeConnection: ActiveConnection | null;
  connectionStatus: HostRuntimeConnectionStatus;
  daemonConnection: DaemonConnection | null;
  lastError: string | null;
  lastFailure?: ConnectionFailure | null;
  helloRejection: DaemonHelloRejection | null;
  helloRejectionEpisode?: number;
  lastOnlineAt: string | null;
  agentDirectoryStatus: HostRuntimeAgentDirectoryStatus;
  agentDirectoryError: string | null;
  hasEverLoadedAgentDirectory: boolean;
  probeByConnectionId: Map<string, ConnectionProbeState>;
  connectionGeneration: number;
  connectionEpoch: number;
}

type HostRuntimeSnapshotPatch = Partial<
  Omit<HostRuntimeSnapshot, "serverId" | "connectionGeneration">
>;

function setSnapshotPatchField<Key extends keyof HostRuntimeSnapshotPatch>(
  patch: HostRuntimeSnapshotPatch,
  key: Key,
  value: HostRuntimeSnapshot[Key],
): void {
  patch[key] = value;
}

export function isHostRuntimeConnected(snapshot: HostRuntimeSnapshot | null): boolean {
  return snapshot?.connectionStatus === "online";
}

export function isHostRuntimeDirectoryLoading(snapshot: HostRuntimeSnapshot | null): boolean {
  if (!snapshot) {
    return true;
  }
  if (
    snapshot.agentDirectoryStatus === "initial_loading" ||
    snapshot.agentDirectoryStatus === "revalidating"
  ) {
    return true;
  }
  return (
    !snapshot.hasEverLoadedAgentDirectory &&
    (snapshot.connectionStatus === "connecting" || snapshot.connectionStatus === "online")
  );
}

function toErrorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function hashForLog(value: string): string {
  let hash = 0;
  for (let index = 0; index < value.length; index += 1) {
    hash = (hash * 31 + value.charCodeAt(index)) | 0;
  }
  return `h_${Math.abs(hash).toString(16)}`;
}

export interface HostRuntimeControllerDeps {
  createConnection: (input: {
    host: HostProfile;
    connection: HostConnection;
    connectionId: string;
    runtimeGeneration: number;
  }) => DaemonConnection;
  connectToDaemon: (input: {
    host: HostProfile;
    connection: HostConnection;
    timeoutMs?: number;
    invite?: string;
  }) => Promise<{
    connection: DaemonConnection;
    serverId: string;
    hostname: string | null;
  }>;
  getConnectionId: () => Promise<string>;
  readInitialConnectionHint?: () => InitialDaemonConnectionHint | null;
  mountConnectionHandlers?: (input: {
    connection: DaemonConnection;
    host: HostProfile;
    hostConnection: HostConnection;
  }) => () => void;
  // Where accepted host keys are remembered. Defaults to an in-memory store; the app passes the
  // browser store so the decision survives a reload.
  keyStore?: HostRuntimeStorage;
  // Asked before connecting to a host whose public key changed. Defaults to refusing, which is the
  // safe answer when nobody is there to confirm.
  confirmKeyChange?: (host: HostProfile) => Promise<boolean>;
  // The daemon running on the machine this app is open on. A loopback direct connection only means
  // that machine; another host's record may still carry one, and using it dials this machine's own
  // daemon instead. Null while the bootstrap has not learned it.
  getLocalDaemonServerId?: () => string | null;
  getOriginConnection?: (serverId: string) => DaemonConnection | null;
}

export interface HostRuntimeStorage {
  getItem: (key: string) => Promise<string | null>;
  setItem: (key: string, value: string) => Promise<void>;
  removeItem: (key: string) => Promise<void>;
}

export interface HostRuntimeStartOptions {
  autoProbe?: boolean;
  initialConnection?: {
    connectionId: string;
    existingConnection: DaemonConnection;
  };
}

const PROBE_TICK_MS = 2_000;
const PROBE_STEADY_MS = 10_000;
const PROBE_MAX_BACKOFF_MS = 30_000;
const CONFIGURED_OVERRIDE_BOOTSTRAP_RETRY_MS = 1_000;

export function activeConnectionForConnection(connection: HostConnection): ActiveConnection {
  if (connection.type === "directTcp") {
    return {
      type: "directTcp",
      endpoint: connection.endpoint,
      display: connection.endpoint,
    };
  }
  if (connection.type === "directSocket") {
    return { type: "directSocket", endpoint: connection.path, display: "socket" };
  }
  if (connection.type === "directPipe") {
    return { type: "directPipe", endpoint: connection.path, display: "pipe" };
  }
  if (connection.type === "remoteSsh") {
    return { type: "remoteSsh", endpoint: connection.host, display: "ssh" };
  }
  if (connection.type === "routed") {
    return { type: "routed", endpoint: connection.originServerId, display: "routed" };
  }
  return {
    type: "relay",
    endpoint: connection.relayEndpoint,
    display: "relay",
    useTls: connection.useTls ?? false,
    ...(connection.label ? { label: connection.label } : {}),
  };
}

interface HostRuntimeConnectionFailureCarrier {
  lastError: string | null;
  lastFailure: ConnectionFailure | null;
}

type HostRuntimeConnectionMachineState =
  | { tag: "booting" }
  | ({
      tag: "connecting";
      activeConnectionId: string;
      activeConnection: ActiveConnection;
    } & HostRuntimeConnectionFailureCarrier)
  | {
      tag: "online";
      activeConnectionId: string;
      activeConnection: ActiveConnection;
      lastOnlineAt: string;
    }
  | ({
      tag: "offline";
      activeConnectionId: string | null;
      activeConnection: ActiveConnection | null;
    } & HostRuntimeConnectionFailureCarrier)
  | ({
      tag: "error";
      activeConnectionId: string | null;
      activeConnection: ActiveConnection | null;
      message: string;
    } & HostRuntimeConnectionFailureCarrier);

type HostRuntimeConnectionMachineEvent =
  | { type: "select_connection"; connectionId: string; connection: ActiveConnection }
  | {
      type: "connection_state";
      state: ConnectionState;
      lastError: string | null;
      failure?: ConnectionFailure | null;
    }
  | { type: "connect_failed"; message: string; failure?: ConnectionFailure | null }
  | { type: "no_connections" }
  | { type: "stopped" };

function extractPreviousConnectionRef(state: HostRuntimeConnectionMachineState): {
  id: string | null;
  connection: ActiveConnection | null;
} {
  if (
    state.tag === "connecting" ||
    state.tag === "online" ||
    state.tag === "offline" ||
    state.tag === "error"
  ) {
    return { id: state.activeConnectionId, connection: state.activeConnection };
  }
  return { id: null, connection: null };
}

function extractPreviousFailure(state: HostRuntimeConnectionMachineState): {
  lastError: string | null;
  lastFailure: ConnectionFailure | null;
} {
  if (state.tag === "connecting" || state.tag === "offline") {
    return { lastError: state.lastError, lastFailure: state.lastFailure };
  }
  if (state.tag === "error") {
    return {
      lastError: state.message,
      lastFailure: state.lastFailure,
    };
  }
  return { lastError: null, lastFailure: null };
}

function failureForConnectionState(input: {
  state: ConnectionState;
  lastError: string | null;
  failure?: ConnectionFailure | null;
  activeConnection: ActiveConnection | null;
  previous: HostRuntimeConnectionFailureCarrier;
}): ConnectionFailure | null {
  const { state, lastError, activeConnection, previous } = input;
  if (state.status === "connected") return null;
  if (input.failure) return input.failure;
  if (state.status === "connecting" || state.status === "idle") {
    return previous.lastFailure;
  }
  if (state.status === "disposed") {
    return previous.lastFailure;
  }
  if (state.status !== "disconnected") {
    return previous.lastFailure;
  }
  const reason = state.reason ?? lastError ?? null;
  if (!reason || reason === "connection_closed") {
    return previous.lastFailure;
  }
  return classifyConnectionFailure(
    {
      message: reason,
      reason: state.reason,
      lastError,
      ...(state.closeCode !== undefined ? { closeCode: state.closeCode } : {}),
      ...(state.closeReason !== undefined ? { closeReason: state.closeReason } : {}),
    },
    {
      connectionType: activeConnection?.type ?? null,
      helloRejection: previous.lastFailure?.helloRejection ?? null,
    },
  );
}

function connectingConnectionState(
  previousActiveConnectionId: string,
  previousActiveConnection: ActiveConnection,
  event: Extract<HostRuntimeConnectionMachineEvent, { type: "connection_state" }>,
  previous: HostRuntimeConnectionFailureCarrier,
): HostRuntimeConnectionMachineState {
  const carried = event.failure ?? previous.lastFailure;
  return {
    tag: "connecting",
    activeConnectionId: previousActiveConnectionId,
    activeConnection: previousActiveConnection,
    lastError: carried?.message ?? event.lastError ?? previous.lastError ?? null,
    lastFailure: carried,
  };
}

function disposedConnectionState(
  previousActiveConnectionId: string,
  previousActiveConnection: ActiveConnection,
  event: Extract<HostRuntimeConnectionMachineEvent, { type: "connection_state" }>,
  previous: HostRuntimeConnectionFailureCarrier,
): HostRuntimeConnectionMachineState {
  return {
    tag: "offline",
    activeConnectionId: previousActiveConnectionId,
    activeConnection: previousActiveConnection,
    lastError: event.failure?.message ?? previous.lastError,
    lastFailure: event.failure ?? previous.lastFailure,
  };
}

function offlineConnectionState(
  previousActiveConnectionId: string,
  previousActiveConnection: ActiveConnection,
  failure: ConnectionFailure | null,
  previous: HostRuntimeConnectionFailureCarrier,
): HostRuntimeConnectionMachineState {
  return {
    tag: "offline",
    activeConnectionId: previousActiveConnectionId,
    activeConnection: previousActiveConnection,
    lastError: failure?.message ?? previous.lastError,
    lastFailure: failure,
  };
}

function resolveConnectionStateResult(
  previousActiveConnectionId: string,
  previousActiveConnection: ActiveConnection,
  event: Extract<HostRuntimeConnectionMachineEvent, { type: "connection_state" }>,
  previous: HostRuntimeConnectionFailureCarrier,
): HostRuntimeConnectionMachineState {
  const status = event.state.status;
  if (status === "connected") {
    return {
      tag: "online",
      activeConnectionId: previousActiveConnectionId,
      activeConnection: previousActiveConnection,
      lastOnlineAt: new Date().toISOString(),
    };
  }
  if (status === "connecting" || status === "idle") {
    return connectingConnectionState(
      previousActiveConnectionId,
      previousActiveConnection,
      event,
      previous,
    );
  }
  if (status === "disposed") {
    return disposedConnectionState(
      previousActiveConnectionId,
      previousActiveConnection,
      event,
      previous,
    );
  }

  const failure = failureForConnectionState({
    state: event.state,
    lastError: event.lastError,
    failure: event.failure ?? null,
    activeConnection: previousActiveConnection,
    previous,
  });
  const disconnectedReason =
    event.state.status === "disconnected" ? (event.state.reason ?? null) : null;
  const reason = disconnectedReason ?? event.lastError ?? null;
  if (!reason || reason === "connection_closed") {
    return offlineConnectionState(
      previousActiveConnectionId,
      previousActiveConnection,
      failure,
      previous,
    );
  }
  return {
    tag: "error",
    activeConnectionId: previousActiveConnectionId,
    activeConnection: previousActiveConnection,
    message: reason,
    lastError: reason,
    lastFailure: failure,
  };
}

function nextConnectionMachineState(input: {
  state: HostRuntimeConnectionMachineState;
  event: HostRuntimeConnectionMachineEvent;
}): HostRuntimeConnectionMachineState {
  const { state, event } = input;

  if (event.type === "select_connection") {
    const previousFailure = extractPreviousFailure(state);
    return {
      tag: "connecting",
      activeConnectionId: event.connectionId,
      activeConnection: event.connection,
      lastError: previousFailure.lastError,
      lastFailure: previousFailure.lastFailure,
    };
  }

  if (event.type === "connect_failed") {
    const failed = extractPreviousConnectionRef(state);
    return {
      tag: "error",
      activeConnectionId: failed.id,
      activeConnection: failed.connection,
      message: event.message,
      lastError: event.message,
      lastFailure:
        event.failure ??
        classifyConnectionFailure(
          { message: event.message },
          { connectionType: failed.connection?.type ?? null },
        ),
    };
  }

  if (event.type === "no_connections" || event.type === "stopped") {
    const previousFailure = extractPreviousFailure(state);
    return {
      tag: "offline",
      activeConnectionId: null,
      activeConnection: null,
      lastError: previousFailure.lastError,
      lastFailure: previousFailure.lastFailure,
    };
  }

  const previous = extractPreviousConnectionRef(state);
  if (!previous.id || !previous.connection) {
    if (state.tag === "booting") return state;
    const previousFailure = extractPreviousFailure(state);
    return {
      tag: "offline",
      activeConnectionId: null,
      activeConnection: null,
      lastError: previousFailure.lastError,
      lastFailure: previousFailure.lastFailure,
    };
  }

  return resolveConnectionStateResult(
    previous.id,
    previous.connection,
    event,
    extractPreviousFailure(state),
  );
}

function toSnapshotConnectionPatch(
  state: HostRuntimeConnectionMachineState,
  connectionEpoch: number,
): Pick<
  HostRuntimeSnapshot,
  | "activeConnectionId"
  | "activeConnection"
  | "connectionStatus"
  | "lastError"
  | "lastFailure"
  | "lastOnlineAt"
  | "connectionEpoch"
> {
  if (state.tag === "booting") {
    return {
      activeConnectionId: null,
      activeConnection: null,
      connectionStatus: "connecting",
      lastError: null,
      lastFailure: null,
      lastOnlineAt: null,
      connectionEpoch,
    };
  }
  if (state.tag === "connecting") {
    return {
      activeConnectionId: state.activeConnectionId,
      activeConnection: state.activeConnection,
      connectionStatus: "connecting",
      lastError: state.lastError,
      lastFailure: state.lastFailure,
      lastOnlineAt: null,
      connectionEpoch,
    };
  }
  if (state.tag === "online") {
    return {
      activeConnectionId: state.activeConnectionId,
      activeConnection: state.activeConnection,
      connectionStatus: "online",
      lastError: null,
      lastFailure: null,
      lastOnlineAt: state.lastOnlineAt,
      connectionEpoch,
    };
  }
  if (state.tag === "offline") {
    return {
      activeConnectionId: state.activeConnectionId,
      activeConnection: state.activeConnection,
      connectionStatus: "offline",
      lastError: state.lastError,
      lastFailure: state.lastFailure,
      lastOnlineAt: null,
      connectionEpoch,
    };
  }
  return {
    activeConnectionId: state.activeConnectionId,
    activeConnection: state.activeConnection,
    connectionStatus: "error",
    lastError: state.message,
    lastFailure: state.lastFailure,
    lastOnlineAt: null,
    connectionEpoch,
  };
}

function buildConnectionCandidates(host: HostProfile): ConnectionCandidate[] {
  return host.connections.map((connection) => ({
    connectionId: connection.id,
    connection,
  }));
}

function findConnectionById(host: HostProfile, connectionId: string | null): HostConnection | null {
  if (!connectionId) {
    return null;
  }
  return host.connections.find((connection) => connection.id === connectionId) ?? null;
}

interface ProbeFailureSummary {
  message: string;
  failure: ConnectionFailure;
}

interface HostConnectionDiff {
  passwordChanged: boolean;
  priorityChanged: boolean;
  pinnedChanged: boolean;
  removedConnectionIds: string[];
  addedConnectionIds: string[];
  changedConnectionIds: string[];
  hasRouteEdit: boolean;
}

function diffHostConnections(previousHost: HostProfile, host: HostProfile): HostConnectionDiff {
  const passwordChanged = previousHost.password !== host.password;
  const priorityChanged =
    previousHost.connections.length !== host.connections.length ||
    previousHost.connections.some(
      (connection, index) => connection.id !== host.connections[index]?.id,
    );
  const pinnedChanged = previousHost.pinnedConnectionId !== host.pinnedConnectionId;
  const removedConnectionIds = previousHost.connections
    .filter((connection) => !host.connections.some((next) => next.id === connection.id))
    .map((connection) => connection.id);
  const addedConnectionIds = host.connections
    .filter((connection) => !previousHost.connections.some((prev) => prev.id === connection.id))
    .map((connection) => connection.id);
  const changedConnectionIds = host.connections
    .filter((connection) => {
      const previous = findConnectionById(previousHost, connection.id);
      return previous !== null && !equal(previous, connection);
    })
    .map((connection) => connection.id);
  return {
    passwordChanged,
    priorityChanged,
    pinnedChanged,
    removedConnectionIds,
    addedConnectionIds,
    changedConnectionIds,
    hasRouteEdit:
      passwordChanged ||
      priorityChanged ||
      pinnedChanged ||
      removedConnectionIds.length > 0 ||
      changedConnectionIds.length > 0,
  };
}

// isLoopbackDirectConnection reports whether a direct socket addresses this machine. The host
// profile is device-local, so such a route only ever names this machine's daemon.
export function isLoopbackDirectConnection(connection: HostConnection): boolean {
  if (connection.type === "directSocket" || connection.type === "directPipe") {
    return true;
  }
  if (connection.type !== "directTcp") {
    return false;
  }
  const endpoint = connection.endpoint.trim().toLowerCase();
  return (
    endpoint.startsWith("localhost:") ||
    endpoint.startsWith("127.") ||
    endpoint.startsWith("[::1]:") ||
    endpoint.startsWith("::1:")
  );
}

// connectionUsableOnThisMachine hides a loopback route whose host is not this machine's daemon.
// Such a profile would otherwise connect to the local daemon under another host's name.
export function connectionUsableOnThisMachine(input: {
  connection: HostConnection;
  hostServerId: string;
  localDaemonServerId: string | null;
}): boolean {
  if (!isLoopbackDirectConnection(input.connection)) {
    return true;
  }
  return input.localDaemonServerId === null || input.localDaemonServerId === input.hostServerId;
}

function probeIntervalForConnection(firstSeenAt: number, now: number): number {
  const age = now - firstSeenAt;
  if (age < 10_000) return 2_000;
  if (age < 30_000) return 5_000;
  if (age < 60_000) return PROBE_STEADY_MS;
  return PROBE_MAX_BACKOFF_MS;
}

function createDefaultDeps(
  services: HostRuntimeServices,
  getOriginConnection: (serverId: string) => DaemonConnection | null = () => null,
): HostRuntimeControllerDeps {
  // Browser host automation was desktop-only and is retired (issue 025 A3).

  const deps: HostRuntimeControllerDeps = {
    createConnection: ({ host, connection, connectionId, runtimeGeneration }) => {
      const webSocketConfig = { webSocketFactory: createAppWebSocketFactory() };
      const base = {
        suppressSendErrors: true,
        connectionId,
        appVersion: resolveAppVersion() ?? undefined,
        transportKind: connection.type,
        runtimeGeneration,
        trace: nativePerformanceTrace,
        providerSnapshots: "wire",
        deviceKeyStore: services.getDeviceKeyStore(),
        ...(host.serverId ? { serverId: host.serverId } : {}),
      } satisfies Omit<DaemonConnectionConfig, "url">;
      if (connection.type === "routed") {
        return new DaemonConnection({
          ...base,
          url: "ws://routed-host/ws",
          transportFactory: createRoutedTransportFactory(
            () => {
              const origin = getOriginConnection(connection.originServerId);
              if (!origin?.isConnected) {
                throw new Error(`Origin host ${connection.originServerId} is unavailable`);
              }
              return origin.host;
            },
            host.serverId,
            connectionId,
          ),
        });
      }
      if (connection.type === "remoteSsh") {
        throw new Error("Remote SSH is only available in the desktop app.");
      }
      if (connection.type === "directTcp") {
        assertDirectTcpConnectionAllowed(connection);
        return new DaemonConnection({
          ...base,
          ...webSocketConfig,
          url: buildDaemonWebSocketUrl(connection.endpoint, {
            useTls: connection.useTls ?? false,
          }),
          ...(host.password ? { password: host.password } : {}),
        });
      }
      if (connection.type === "directSocket") {
        return new DaemonConnection({
          ...base,
          ...webSocketConfig,
          url: `ws+unix://${connection.path}:/ws`,
          ...(host.password ? { password: host.password } : {}),
        });
      }
      if (connection.type === "directPipe") {
        return new DaemonConnection({
          ...base,
          ...webSocketConfig,
          url: "ws://localhost/ws",
          ...(host.password ? { password: host.password } : {}),
        });
      }
      return new DaemonConnection({
        ...base,
        ...webSocketConfig,
        url: buildRelayWebSocketUrl({
          endpoint: connection.relayEndpoint,
          useTls: connection.useTls ?? false,
          serverId: host.serverId,
          role: "client",
          ...(connection.routeId ? { routeId: connection.routeId } : {}),
        }),
        ...(host.password ? { password: host.password } : {}),
        e2ee: {
          enabled: true,
          daemonPublicKeyB64: connection.daemonPublicKeyB64,
        },
      });
    },
    connectToDaemon: async ({ host, connection, timeoutMs, invite }) => {
      if (connection.type === "routed") {
        const connectionId = await getOrCreateConnectionId();
        const routed = new DaemonConnection({
          url: "ws://routed-host/ws",
          connectionId,
          appVersion: resolveAppVersion() ?? undefined,
          suppressSendErrors: true,
          reconnect: { enabled: false },
          trace: nativePerformanceTrace,
          transportFactory: createRoutedTransportFactory(
            () => {
              const origin = getOriginConnection(connection.originServerId);
              if (!origin?.isConnected) {
                throw new Error(`Origin host ${connection.originServerId} is unavailable`);
              }
              return origin.host;
            },
            host.serverId,
            connectionId,
          ),
        });
        try {
          await routed.connect();
          return { connection: routed, serverId: host.serverId, hostname: null };
        } catch (error) {
          await routed.close().catch(() => undefined);
          throw error;
        }
      }
      if (connection.type === "remoteSsh") {
        throw new Error("Remote SSH is only available in the desktop app.");
      }
      return connectToDaemon(connection, {
        ...(host.serverId ? { serverId: host.serverId } : {}),
        ...(host.password ? { password: host.password } : {}),
        ...(invite ? { invite } : {}),
        ...(timeoutMs !== undefined ? { timeoutMs } : {}),
        trace: nativePerformanceTrace,
      });
    },
    getConnectionId: () => getOrCreateConnectionId(),
    confirmKeyChange: (host) => services.confirmHostKeyChange(host),
    mountConnectionHandlers: ({ connection, host }) => {
      const unmountServerData = services.mountServerPushRouter({
        connection,
        serverId: host.serverId,
      });
      const recordServerInfo = (serverInfo: ReturnType<typeof parseServerInfoStatusPayload>) => {
        if (!serverInfo) return;
        useSessionStore
          .getState()
          .updateSessionServerInfo(host.serverId, daemonServerInfoFromPayload(serverInfo));
      };
      recordServerInfo(connection.mcp.getLastServerInfoMessage());
      const unsubStatus = connection.host.on("status", (message) => {
        if (message.type !== "status") return;
        recordServerInfo(parseServerInfoStatusPayload(message.payload));
      });
      return () => {
        unsubStatus();
        unmountServerData();
      };
    },
  };
  return deps;
}

interface ProbeCycleContext {
  requestVersion: number;
  now: number;
  forceProbe: boolean;
  selectionEnabled: boolean;
  pinnedConnectionId: string | null;
  candidates: ConnectionCandidate[];
  probeByConnectionId: Map<string, ConnectionProbeState>;
  successfulConnections: Map<string, DaemonConnection>;
  activationTail: Promise<void>;
}

export class HostRuntimeController {
  private host: HostProfile;
  private deps: HostRuntimeControllerDeps;
  private onReconcileServerId: ((oldId: string, newId: string) => void) | null;
  private connectionMachineState: HostRuntimeConnectionMachineState;
  private connectionEpoch = 0;
  private snapshot: HostRuntimeSnapshot;
  private listeners = new Set<() => void>();
  private activeDaemonConnection: DaemonConnection | null = null;
  private activeHostConnection: HostConnection | null = null;
  private unsubscribeConnectionStatus: (() => void) | null = null;
  private unsubscribeConnectionHandlers: (() => void) | null = null;
  private probeIntervalHandle: ReturnType<typeof setInterval> | null = null;
  private started = false;
  private connectionFirstSeenAt = new Map<string, number>();
  private connectionLastProbedAt = new Map<string, number>();
  private connectionIdPromise: Promise<string> | null = null;
  private connectionIdHash: string | null = null;
  private switchRequestVersion = 0;
  private probeRequestVersion = 0;
  private fallbackKeyStore = memoryKeyStore();
  private probeCycleInFlight: Promise<void> | null = null;
  private readonly activeLatencyProbeIds = new Set<string>();
  private readonly refusedConnectionIds = new Set<string>();

  constructor(input: {
    host: HostProfile;
    deps?: HostRuntimeControllerDeps;
    onReconcileServerId?: (oldId: string, newId: string) => void;
  }) {
    this.host = input.host;
    this.deps = input.deps ?? createDefaultDeps(createInertHostRuntimeServices());
    this.onReconcileServerId = input.onReconcileServerId ?? null;
    this.connectionMachineState = {
      tag: "booting",
    };
    this.snapshot = {
      serverId: this.host.serverId,
      ...toSnapshotConnectionPatch(this.connectionMachineState, this.connectionEpoch),
      daemonConnection: null,
      agentDirectoryStatus: "idle",
      agentDirectoryError: null,
      hasEverLoadedAgentDirectory: false,
      probeByConnectionId: new Map(),
      helloRejection: null,
      lastFailure: null,
      helloRejectionEpisode: 0,
      connectionGeneration: 0,
    };
  }

  getSnapshot(): HostRuntimeSnapshot {
    return this.snapshot;
  }

  getDaemonConnection(): DaemonConnection | null {
    return this.snapshot.daemonConnection;
  }

  private connectionUsable(connection: HostConnection): boolean {
    return connectionUsableOnThisMachine({
      connection,
      hostServerId: this.host.serverId,
      localDaemonServerId: this.deps.getLocalDaemonServerId?.() ?? null,
    });
  }

  private buildCandidates(): ConnectionCandidate[] {
    return buildConnectionCandidates({
      ...this.host,
      connections: this.host.connections.filter(
        (connection) =>
          this.connectionUsable(connection) && !this.refusedConnectionIds.has(connection.id),
      ),
    });
  }

  private resolvedPinnedConnectionId(): string | null {
    const pinnedConnectionId = this.host.pinnedConnectionId;
    if (!pinnedConnectionId) return null;
    return findConnectionById(this.host, pinnedConnectionId) ? pinnedConnectionId : null;
  }

  private async enforcePinnedExclusiveActive(pinnedConnectionId: string | null): Promise<void> {
    const activeConnectionId = this.snapshot.activeConnectionId;
    if (!pinnedConnectionId || !activeConnectionId || activeConnectionId === pinnedConnectionId) {
      return;
    }
    await this.disposePreviousActiveConnection();
    this.applyConnectionEvent({ type: "no_connections" });
    this.updateSnapshot({
      ...toSnapshotConnectionPatch(this.connectionMachineState, this.connectionEpoch),
      daemonConnection: null,
    });
  }

  subscribe(listener: () => void): () => void {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  async start(options?: HostRuntimeStartOptions): Promise<void> {
    if (this.started) {
      return;
    }
    this.started = true;
    this.trackConnectionFirstSeen();
    if (options?.initialConnection) {
      const pinnedConnectionId = this.resolvedPinnedConnectionId();
      if (pinnedConnectionId && options.initialConnection.connectionId !== pinnedConnectionId) {
        await options.initialConnection.existingConnection.close().catch(() => undefined);
      } else {
        await this.switchToConnection({
          connectionId: options.initialConnection.connectionId,
          existingConnection: options.initialConnection.existingConnection,
        });
      }
    }
    await this.runProbeCycleNow();
    if (options?.autoProbe !== false) {
      this.probeIntervalHandle = setInterval(() => {
        void this.runProbeCycleNow();
      }, PROBE_TICK_MS);
    }
  }

  async stop(): Promise<void> {
    this.switchRequestVersion += 1;
    this.probeRequestVersion += 1;
    this.started = false;
    if (this.probeIntervalHandle) {
      clearInterval(this.probeIntervalHandle);
      this.probeIntervalHandle = null;
    }
    if (this.unsubscribeConnectionStatus) {
      this.unsubscribeConnectionStatus();
      this.unsubscribeConnectionStatus = null;
    }
    if (this.unsubscribeConnectionHandlers) {
      this.unsubscribeConnectionHandlers();
      this.unsubscribeConnectionHandlers = null;
    }
    if (this.activeDaemonConnection) {
      const prev = this.activeDaemonConnection;
      this.activeDaemonConnection = null;
      this.activeHostConnection = null;
      await prev.close().catch(() => undefined);
    }
    this.applyConnectionEvent({ type: "stopped" });
    this.updateSnapshot({
      ...toSnapshotConnectionPatch(this.connectionMachineState, this.connectionEpoch),
      daemonConnection: null,
    });
  }

  private applyHostUpdate(host: HostProfile, passwordChanged: boolean): void {
    this.host = host;
    if (passwordChanged) {
      this.refusedConnectionIds.clear();
      this.connectionLastProbedAt.clear();
      this.connectionFirstSeenAt.clear();
      this.updateSnapshot({ helloRejection: null, probeByConnectionId: new Map() });
    }
    this.trackConnectionFirstSeen();
  }

  private pruneEditedConnectionProbeState(diff: HostConnectionDiff): void {
    const probeByConnectionId = new Map(this.snapshot.probeByConnectionId);
    let probeStateChanged = false;
    for (const connectionId of [
      ...diff.removedConnectionIds,
      ...diff.addedConnectionIds,
      ...diff.changedConnectionIds,
    ]) {
      if (probeByConnectionId.delete(connectionId)) probeStateChanged = true;
      this.connectionLastProbedAt.delete(connectionId);
      this.refusedConnectionIds.delete(connectionId);
    }
    for (const connectionId of diff.removedConnectionIds) {
      this.connectionFirstSeenAt.delete(connectionId);
    }
    if (probeStateChanged) {
      this.updateSnapshot({ probeByConnectionId });
    }
  }

  private async resetProbesAfterRouteEdit(): Promise<void> {
    // Results from the old routes/order must not activate a route after the edit.
    for (const connection of this.host.connections) {
      this.connectionLastProbedAt.delete(connection.id);
    }
    this.probeRequestVersion += 1;
    await this.probeCycleInFlight;
  }

  private async reconcileEditedActiveConnection(
    activeConnectionId: string | null,
    previousActiveConnection: HostConnection | null,
  ): Promise<boolean> {
    if (!activeConnectionId || !previousActiveConnection) return false;
    const nextActiveConnection = findConnectionById(this.host, activeConnectionId);
    if (nextActiveConnection && !equal(previousActiveConnection, nextActiveConnection)) {
      this.connectionLastProbedAt.delete(activeConnectionId);
      const remainingProbes = new Map(this.snapshot.probeByConnectionId);
      if (remainingProbes.delete(activeConnectionId)) {
        this.updateSnapshot({ probeByConnectionId: remainingProbes });
      }
      await this.switchToConnection({ connectionId: activeConnectionId });
      return false;
    }
    if (nextActiveConnection || this.host.connections.length > 0) return false;
    await this.disposePreviousActiveConnection();
    this.applyConnectionEvent({ type: "no_connections" });
    this.updateSnapshot({
      ...toSnapshotConnectionPatch(this.connectionMachineState, this.connectionEpoch),
      daemonConnection: null,
      probeByConnectionId: new Map(),
    });
    return true;
  }

  private async removeLingeringRemovedActiveConnection(): Promise<void> {
    // A removed active route must not linger after its replacement failed to connect.
    const currentActiveId = this.snapshot.activeConnectionId;
    if (!currentActiveId || findConnectionById(this.host, currentActiveId)) return;
    await this.disposePreviousActiveConnection();
    this.applyConnectionEvent({ type: "no_connections" });
    this.updateSnapshot({
      ...toSnapshotConnectionPatch(this.connectionMachineState, this.connectionEpoch),
      daemonConnection: null,
    });
  }

  async updateHost(host: HostProfile): Promise<void> {
    const previousHost = this.host;
    const activeConnectionId = this.snapshot.activeConnectionId;
    const previousActiveConnection = findConnectionById(previousHost, activeConnectionId);
    const diff = diffHostConnections(previousHost, host);
    this.applyHostUpdate(host, diff.passwordChanged);
    this.pruneEditedConnectionProbeState(diff);
    if (diff.hasRouteEdit) await this.resetProbesAfterRouteEdit();
    if (await this.reconcileEditedActiveConnection(activeConnectionId, previousActiveConnection)) {
      return;
    }
    await this.runProbeCycleNow();
    await this.removeLingeringRemovedActiveConnection();
  }

  ensureConnected(): void {
    if (this.activeDaemonConnection) {
      this.activeDaemonConnection.ensureConnected({ verifyLiveness: true });
      return;
    }
    // A host first opened offline has no socket to reconnect. Retry its saved routes now.
    if (!this.started || this.probeCycleInFlight) return;
    this.connectionLastProbedAt.clear();
    void this.runProbeCycleNow();
  }

  markAgentDirectorySyncLoading(): void {
    const status = this.snapshot.hasEverLoadedAgentDirectory ? "revalidating" : "initial_loading";
    this.updateSnapshot({
      agentDirectoryStatus: status,
      agentDirectoryError: null,
    });
  }

  markAgentDirectorySyncReady(): void {
    this.updateSnapshot({
      agentDirectoryStatus: "ready",
      agentDirectoryError: null,
      hasEverLoadedAgentDirectory: true,
    });
  }

  markAgentDirectorySyncError(error: string): void {
    const hasEverLoadedAgentDirectory = this.snapshot.hasEverLoadedAgentDirectory;
    this.updateSnapshot({
      agentDirectoryStatus: hasEverLoadedAgentDirectory
        ? "error_after_ready"
        : "error_before_first_success",
      agentDirectoryError: error,
      hasEverLoadedAgentDirectory,
    });
  }

  markAgentDirectorySyncIdle(): void {
    this.updateSnapshot({
      agentDirectoryStatus: this.snapshot.hasEverLoadedAgentDirectory ? "ready" : "idle",
      agentDirectoryError: null,
    });
  }

  markStartupError(message: string): void {
    this.applyConnectionEvent({
      type: "connect_failed",
      message,
      failure: classifyConnectionFailure({ message }),
    });
    this.updateSnapshot({
      ...toSnapshotConnectionPatch(this.connectionMachineState, this.connectionEpoch),
    });
  }

  async activateConnection(input: {
    connectionId: string;
    existingConnection?: DaemonConnection;
  }): Promise<void> {
    const pinnedConnectionId = this.resolvedPinnedConnectionId();
    if (pinnedConnectionId && input.connectionId !== pinnedConnectionId) {
      if (input.existingConnection) {
        await input.existingConnection.close().catch(() => undefined);
      }
      return;
    }
    await this.switchToConnection(input);
  }

  private setPendingProbe(ctx: ProbeCycleContext, connectionId: string): void {
    ctx.probeByConnectionId.set(connectionId, {
      status: "pending",
      latencyMs: probeLatencyMs(ctx.probeByConnectionId.get(connectionId)),
    });
  }

  private setAvailableProbe(ctx: ProbeCycleContext, connectionId: string, latencyMs: number): void {
    ctx.probeByConnectionId.set(connectionId, { status: "available", latencyMs });
  }

  private setUnavailableProbe(
    ctx: ProbeCycleContext,
    connectionId: string,
    connection: HostConnection,
    error: unknown,
    rejection: DaemonHelloRejection | null,
  ): void {
    const failureInfo = classifyConnectionFailure(error, {
      connectionType: connection.type,
      ...(rejection ? { helloRejection: rejection } : {}),
    });
    ctx.probeByConnectionId.set(
      connectionId,
      createUnavailableProbe({
        latencyMs: probeLatencyMs(ctx.probeByConnectionId.get(connectionId)),
        failure: toErrorMessage(error),
        failureInfo,
      }),
    );
  }

  private resetProbeState(): void {
    this.probeRequestVersion += 1;
    this.probeCycleInFlight = null;
    this.refusedConnectionIds.clear();
    this.connectionLastProbedAt.clear();
    this.connectionFirstSeenAt.clear();
    this.trackConnectionFirstSeen();
    this.updateSnapshot({
      helloRejection: null,
      probeByConnectionId: new Map(),
    });
  }

  async runProbeCycleNow(options?: { clearRefusals?: boolean; manual?: boolean }): Promise<void> {
    if (options?.clearRefusals) {
      this.resetProbeState();
    } else if (this.probeCycleInFlight) {
      return this.probeCycleInFlight;
    }

    const cycle = this.runProbeCycle({
      manual: options?.manual === true,
      forceProbe: options?.clearRefusals === true,
    }).finally(() => {
      if (this.probeCycleInFlight === cycle) {
        this.probeCycleInFlight = null;
      }
    });
    this.probeCycleInFlight = cycle;
    return cycle;
  }

  async testRoutes(): Promise<void> {
    await this.runProbeCycleNow({ manual: true });
  }

  private publishProbeState(ctx: ProbeCycleContext): void {
    if (!this.isCurrentProbeRequest(ctx.requestVersion)) return;
    this.updateSnapshot({ probeByConnectionId: new Map(ctx.probeByConnectionId) });
  }

  private shouldProbeConnection(ctx: ProbeCycleContext, connectionId: string): boolean {
    if (ctx.forceProbe) return true;
    const lastProbed = this.connectionLastProbedAt.get(connectionId);
    if (lastProbed == null) return true;
    const firstSeen = this.connectionFirstSeenAt.get(connectionId) ?? ctx.now;
    const interval = probeIntervalForConnection(firstSeen, ctx.now);
    return ctx.now - lastProbed >= interval;
  }

  private activeConnectionHealthyAfterProbe(liveActiveId: string | null): boolean {
    const snapshot = this.snapshot;
    const liveActiveConnection = findConnectionById(this.host, liveActiveId);
    const liveActiveDaemon = snapshot.daemonConnection;
    const liveActiveCandidate = this.buildCandidates().some(
      (candidate) => candidate.connectionId === liveActiveId,
    );
    const liveActiveConfigurationCurrent = Boolean(
      liveActiveConnection &&
      this.activeHostConnection &&
      equal(liveActiveConnection, this.activeHostConnection),
    );
    return Boolean(
      liveActiveId &&
      liveActiveConnection &&
      liveActiveCandidate &&
      liveActiveConfigurationCurrent &&
      liveActiveDaemon &&
      snapshot.connectionStatus === "online" &&
      liveActiveDaemon.getConnectionState().status === "connected",
    );
  }

  private async maybeActivateSettledProbe(ctx: ProbeCycleContext): Promise<void> {
    if (!ctx.selectionEnabled) return;
    const run = ctx.activationTail.then(async (): Promise<void> => {
      if (!this.isCurrentProbeRequest(ctx.requestVersion)) return undefined;
      if (this.activeConnectionHealthyAfterProbe(this.snapshot.activeConnectionId)) {
        return undefined;
      }
      const selectedConnectionId = selectSettledFirstHealthyConnection({
        candidates: ctx.candidates,
        probeByConnectionId: ctx.probeByConnectionId,
        pinnedConnectionId: ctx.pinnedConnectionId,
      });
      if (!selectedConnectionId) return undefined;
      if (this.snapshot.activeConnectionId === selectedConnectionId) {
        if (this.activeConnectionHealthyAfterProbe(selectedConnectionId)) return undefined;
      }
      const daemonConnection = ctx.successfulConnections.get(selectedConnectionId);
      if (!daemonConnection) return undefined;
      await this.switchToConnection({
        connectionId: selectedConnectionId,
        expectedProbeVersion: ctx.requestVersion,
        existingConnection: daemonConnection,
      });
      return undefined;
    });
    ctx.activationTail = run.catch(() => undefined);
    await run;
  }

  private async probeConnection(
    ctx: ProbeCycleContext,
    candidate: ConnectionCandidate,
  ): Promise<void> {
    const { connection, connectionId } = candidate;
    this.connectionLastProbedAt.set(connectionId, ctx.now);
    this.setPendingProbe(ctx, connectionId);
    this.publishProbeState(ctx);
    let connectedConnection: DaemonConnection | null = null;
    try {
      const { connection: daemonConnection, serverId } = await this.deps.connectToDaemon({
        host: this.host,
        connection,
      });
      connectedConnection = daemonConnection;
      if (serverId !== this.host.serverId) {
        if (isPlaceholderServerId(this.host.serverId) && this.onReconcileServerId) {
          this.onReconcileServerId(this.host.serverId, serverId);
        } else {
          throw new Error(`Connection resolved to ${serverId}, expected ${this.host.serverId}.`);
        }
      }
      if (!this.isCurrentProbeRequest(ctx.requestVersion)) {
        await daemonConnection.close().catch(() => undefined);
        return;
      }
      const latencyMs = await daemonConnection.measureLatency({ timeoutMs: 5000 });
      if (!this.isCurrentProbeRequest(ctx.requestVersion)) {
        await daemonConnection.close().catch(() => undefined);
        return;
      }
      this.setAvailableProbe(ctx, connectionId, latencyMs);
      ctx.successfulConnections.set(connectionId, daemonConnection);
      this.publishProbeState(ctx);
      if (this.snapshot.helloRejection) {
        this.updateSnapshot({ helloRejection: null });
      }
      await this.maybeActivateSettledProbe(ctx);
    } catch (error) {
      if (connectedConnection) {
        await connectedConnection.close().catch(() => undefined);
      }
      const rejection =
        getConnectionHelloRejection(error) ?? connectedConnection?.helloRejection ?? null;
      if (rejection) {
        this.refusedConnectionIds.add(connectionId);
        this.updateSnapshot({ helloRejection: rejection });
      }
      if (this.isCurrentProbeRequest(ctx.requestVersion)) {
        this.setUnavailableProbe(ctx, connectionId, connection, error, rejection);
        this.publishProbeState(ctx);
        await this.maybeActivateSettledProbe(ctx);
      }
    }
  }

  private async probeActiveConnectionForManualTest(
    ctx: ProbeCycleContext,
    connectionId: string,
    connection: HostConnection,
    daemonConnection: DaemonConnection,
  ): Promise<void> {
    this.connectionLastProbedAt.set(connectionId, ctx.now);
    this.setPendingProbe(ctx, connectionId);
    this.publishProbeState(ctx);
    try {
      const latencyMs = await daemonConnection.measureLatency({ timeoutMs: 5000 });
      if (!this.isCurrentProbeRequest(ctx.requestVersion)) return;
      this.setAvailableProbe(ctx, connectionId, latencyMs);
    } catch (error) {
      if (!this.isCurrentProbeRequest(ctx.requestVersion)) return;
      this.setUnavailableProbe(ctx, connectionId, connection, error, null);
    }
    this.publishProbeState(ctx);
  }

  private probeFailureForCandidates(ctx: ProbeCycleContext): ProbeFailureSummary | null {
    const ordered = ctx.pinnedConnectionId
      ? ctx.candidates.filter((candidate) => candidate.connectionId === ctx.pinnedConnectionId)
      : ctx.candidates;
    for (const candidate of ordered) {
      const probe = ctx.probeByConnectionId.get(candidate.connectionId);
      if (probe?.status !== "unavailable") continue;
      const message = probe.failure ?? null;
      if (!message) continue;
      const failure =
        probe.failureInfo ??
        classifyConnectionFailure({ message }, { connectionType: candidate.connection.type });
      return { message, failure };
    }
    return null;
  }

  private async reconcileProbeResults(ctx: ProbeCycleContext): Promise<void> {
    try {
      if (!this.isCurrentProbeRequest(ctx.requestVersion)) return;
      if (!ctx.selectionEnabled) return;
      const liveActiveId = this.snapshot.activeConnectionId;
      if (this.activeConnectionHealthyAfterProbe(liveActiveId)) return;
      const selectedConnectionId = selectFirstHealthyConnection({
        candidates: ctx.candidates,
        probeByConnectionId: ctx.probeByConnectionId,
        pinnedConnectionId: ctx.pinnedConnectionId,
      });
      if (!selectedConnectionId) {
        const probeFailure = this.probeFailureForCandidates(ctx);
        if (
          probeFailure &&
          this.snapshot.connectionStatus !== "online" &&
          !this.snapshot.lastError
        ) {
          this.applyConnectionEvent({
            type: "connect_failed",
            message: probeFailure.message,
            failure: probeFailure.failure,
          });
          this.updateSnapshot(
            toSnapshotConnectionPatch(this.connectionMachineState, this.connectionEpoch),
          );
        }
        return;
      }
      if (selectedConnectionId === liveActiveId) return;
      const target = ctx.successfulConnections.get(selectedConnectionId);
      if (!target) return;
      await this.switchToConnection({
        connectionId: selectedConnectionId,
        expectedProbeVersion: ctx.requestVersion,
        existingConnection: target,
      });
    } finally {
      for (const daemonConnection of ctx.successfulConnections.values()) {
        if (
          daemonConnection === this.activeDaemonConnection ||
          daemonConnection === this.snapshot.daemonConnection
        ) {
          continue;
        }
        await daemonConnection.close().catch(() => undefined);
      }
    }
  }

  private isActiveConnectionOnline(input: ActiveConnectionOnlineInput): boolean {
    const { candidates, activeConnectionId, activeConnection, activeDaemonConnection } = input;
    if (!activeConnectionId || !activeConnection || !activeDaemonConnection) return false;
    if (!candidates.some((candidate) => candidate.connectionId === activeConnectionId)) {
      return false;
    }
    if (!this.activeHostConnection || !equal(activeConnection, this.activeHostConnection)) {
      return false;
    }
    return (
      this.snapshot.connectionStatus === "online" &&
      activeDaemonConnection.getConnectionState().status === "connected"
    );
  }

  private probeConnectionTasks(
    ctx: ProbeCycleContext,
    activeConnectionId: string | null,
    manualOnlineProbe: boolean,
  ): Promise<void>[] {
    // The active transport owns its retry timer and handshake. Keep probing other routes for failover.
    const active = this.snapshot.daemonConnection;
    const recovering =
      !ctx.forceProbe &&
      active !== null &&
      equal(findConnectionById(this.host, activeConnectionId), this.activeHostConnection) &&
      (active.getConnectionState().status === "connecting" || active.hasScheduledReconnect);
    const tasks: Promise<void>[] = [];
    for (const candidate of ctx.candidates) {
      if ((manualOnlineProbe || recovering) && candidate.connectionId === activeConnectionId)
        continue;
      if (!this.shouldProbeConnection(ctx, candidate.connectionId)) continue;
      tasks.push(this.probeConnection(ctx, candidate));
    }
    return tasks;
  }

  private async runProbeCycle(input: ProbeCycleInput): Promise<void> {
    const requestVersion = ++this.probeRequestVersion;
    if (this.host.connections.length === 0) {
      if (!this.isCurrentProbeRequest(requestVersion)) return;
      this.applyConnectionEvent({ type: "no_connections" });
      this.updateSnapshot({
        ...toSnapshotConnectionPatch(this.connectionMachineState, this.connectionEpoch),
        probeByConnectionId: new Map(),
      });
      return;
    }

    const pinnedConnectionId = this.resolvedPinnedConnectionId();
    if (
      pinnedConnectionId &&
      this.snapshot.activeConnectionId &&
      this.snapshot.activeConnectionId !== pinnedConnectionId
    ) {
      await this.enforcePinnedExclusiveActive(pinnedConnectionId);
    }
    const now = performance.now();
    const allCandidates = this.buildCandidates();
    const candidates =
      pinnedConnectionId && !input.manual
        ? allCandidates.filter((candidate) => candidate.connectionId === pinnedConnectionId)
        : allCandidates;
    const activeConnectionId = this.snapshot.activeConnectionId;
    const activeConnection = findConnectionById(this.host, activeConnectionId);
    const activeDaemonConnection = this.snapshot.daemonConnection;
    const activeOnline = this.isActiveConnectionOnline({
      candidates: allCandidates,
      activeConnectionId,
      activeConnection,
      activeDaemonConnection,
    });
    if (activeOnline && !input.manual && !input.forceProbe) return;
    const manualOnlineProbe =
      input.manual && activeOnline && activeConnection !== null && activeDaemonConnection !== null;
    const ctx: ProbeCycleContext = {
      requestVersion,
      now,
      forceProbe: input.forceProbe || input.manual,
      selectionEnabled: !activeOnline,
      pinnedConnectionId,
      candidates,
      probeByConnectionId: new Map(this.snapshot.probeByConnectionId),
      successfulConnections: new Map(),
      activationTail: Promise.resolve(),
    };

    const tasks = this.probeConnectionTasks(ctx, activeConnectionId, manualOnlineProbe);
    if (manualOnlineProbe && activeConnectionId && activeConnection && activeDaemonConnection) {
      tasks.unshift(
        this.probeActiveConnectionForManualTest(
          ctx,
          activeConnectionId,
          activeConnection,
          activeDaemonConnection,
        ),
      );
    }
    await Promise.all(tasks);
    await ctx.activationTail;
    await this.reconcileProbeResults(ctx);
  }

  private updateSnapshot(patch: HostRuntimeSnapshotPatch): void {
    const preservedPatch: HostRuntimeSnapshotPatch = { ...patch };
    if (
      "helloRejection" in patch &&
      patch.helloRejection !== null &&
      patch.helloRejection !== undefined &&
      !equal(this.snapshot.helloRejection, patch.helloRejection)
    ) {
      preservedPatch.helloRejectionEpisode = (this.snapshot.helloRejectionEpisode ?? 0) + 1;
    }
    let hasChanged = this.host.serverId !== this.snapshot.serverId;
    for (const key of Object.keys(patch) as (keyof HostRuntimeSnapshotPatch)[]) {
      const incomingValue = patch[key];
      if (equal(this.snapshot[key], incomingValue)) {
        setSnapshotPatchField(preservedPatch, key, this.snapshot[key]);
        continue;
      }
      hasChanged = true;
    }
    if (!hasChanged) {
      return;
    }
    this.snapshot = {
      ...this.snapshot,
      ...preservedPatch,
      serverId: this.host.serverId,
    };
    for (const listener of this.listeners) {
      listener();
    }
  }

  private applyConnectionEvent(event: HostRuntimeConnectionMachineEvent): void {
    const previousState = this.connectionMachineState;
    const nextState = nextConnectionMachineState({
      state: previousState,
      event,
    });
    if (previousState.tag !== "online" && nextState.tag === "online") {
      this.connectionEpoch += 1;
    }
    this.connectionMachineState = nextState;
    this.logConnectionTransition({
      from: previousState.tag,
      to: nextState.tag,
      event,
    });
  }

  private logConnectionTransition(_input: {
    from: HostRuntimeConnectionMachineState["tag"];
    to: HostRuntimeConnectionMachineState["tag"];
    event: HostRuntimeConnectionMachineEvent;
  }): void {
    // Intentionally empty - logging removed.
  }

  private trackConnectionFirstSeen(): void {
    const now = performance.now();
    const currentIds = new Set(this.host.connections.map((c) => c.id));
    for (const id of this.connectionFirstSeenAt.keys()) {
      if (!currentIds.has(id)) {
        this.connectionFirstSeenAt.delete(id);
        this.connectionLastProbedAt.delete(id);
      }
    }
    for (const connection of this.host.connections) {
      if (!this.connectionFirstSeenAt.has(connection.id)) {
        this.connectionFirstSeenAt.set(connection.id, now);
      }
    }
  }

  private isCurrentSwitchRequest(version: number): boolean {
    return version === this.switchRequestVersion;
  }

  private isCurrentProbeRequest(version: number): boolean {
    return version === this.probeRequestVersion;
  }

  private canProceedForProbe(expectedProbeVersion: number | undefined): boolean {
    if (expectedProbeVersion === undefined) {
      return true;
    }
    return this.isCurrentProbeRequest(expectedProbeVersion);
  }

  private async abortSwitchWithConnection(
    daemonConnection: DaemonConnection | undefined,
  ): Promise<void> {
    if (daemonConnection) {
      await daemonConnection.close().catch(() => undefined);
    }
  }

  private isSwitchStillValid(requestVersion: number, expectedProbeVersion?: number): boolean {
    return (
      this.isCurrentSwitchRequest(requestVersion) && this.canProceedForProbe(expectedProbeVersion)
    );
  }

  private async resolveConnectionIdForSwitch(args: {
    existingConnection: DaemonConnection | undefined;
    requestVersion: number;
  }): Promise<string | null> {
    try {
      return await this.resolveConnectionId();
    } catch (error) {
      await this.abortSwitchWithConnection(args.existingConnection);
      if (!this.isCurrentSwitchRequest(args.requestVersion)) {
        return null;
      }
      const message = toErrorMessage(error);
      this.applyConnectionEvent({
        type: "connect_failed",
        message: `Failed to resolve connection id: ${message}`,
      });
      this.updateSnapshot({
        ...toSnapshotConnectionPatch(this.connectionMachineState, this.connectionEpoch),
      });
      return null;
    }
  }

  private async disposePreviousActiveConnection(): Promise<void> {
    if (this.unsubscribeConnectionStatus) {
      this.unsubscribeConnectionStatus();
      this.unsubscribeConnectionStatus = null;
    }
    if (this.unsubscribeConnectionHandlers) {
      this.unsubscribeConnectionHandlers();
      this.unsubscribeConnectionHandlers = null;
    }
    if (this.activeDaemonConnection) {
      const previousConnection = this.activeDaemonConnection;
      this.activeDaemonConnection = null;
      this.activeHostConnection = null;
      await previousConnection.close().catch(() => undefined);
    }
  }

  private buildAgentDirectoryStatusPatch(): Partial<HostRuntimeSnapshotPatch> {
    if (this.snapshot.hasEverLoadedAgentDirectory) return {};
    const tag = this.connectionMachineState.tag;
    if (tag === "connecting" || tag === "online") {
      return { agentDirectoryStatus: "initial_loading", agentDirectoryError: null };
    }
    if (tag === "error") {
      return {
        agentDirectoryStatus: "error_before_first_success",
        agentDirectoryError: this.connectionMachineState.message,
      };
    }
    return { agentDirectoryStatus: "idle", agentDirectoryError: null };
  }

  private async measureActiveConnectionLatency(
    connectionId: string,
    daemonConnection: DaemonConnection,
  ): Promise<void> {
    if (this.activeLatencyProbeIds.has(connectionId)) return;
    this.activeLatencyProbeIds.add(connectionId);
    try {
      const probeByConnectionId = new Map(this.snapshot.probeByConnectionId);
      probeByConnectionId.set(connectionId, {
        status: "pending",
        latencyMs: probeLatencyMs(probeByConnectionId.get(connectionId)),
      });
      this.updateSnapshot({ probeByConnectionId });
      const latencyMs = await daemonConnection.measureLatency({ timeoutMs: 5000 });
      if (
        this.activeDaemonConnection !== daemonConnection ||
        this.snapshot.activeConnectionId !== connectionId
      ) {
        return;
      }
      const latestProbes = new Map(this.snapshot.probeByConnectionId);
      latestProbes.set(connectionId, { status: "available", latencyMs });
      this.updateSnapshot({ probeByConnectionId: latestProbes });
    } catch {
      // A latency measurement never drives teardown; the heartbeat owns liveness.
    } finally {
      this.activeLatencyProbeIds.delete(connectionId);
    }
  }

  private activeConnectionFailureForState(
    input: ActiveConnectionFailureInput,
  ): ConnectionFailure | null {
    const { daemonConnection, connection, state } = input;
    const rejection = daemonConnection.helloRejection;
    const connectionFailure = daemonConnection.lastFailure ?? null;
    const hasFailureSignal = Boolean(daemonConnection.lastError || connectionFailure || rejection);
    if (state.status === "connected" || !hasFailureSignal) return null;
    const failureInput: Record<string, unknown> = {
      message: daemonConnection.lastError ?? connectionFailure?.message ?? "",
    };
    if (connectionFailure) Object.assign(failureInput, connectionFailure);
    if (rejection) failureInput.helloRejection = rejection;
    return classifyConnectionFailure(failureInput, { connectionType: connection.type });
  }

  private markActiveProbeUnavailable(
    connectionId: string,
    failure: ConnectionFailure | null,
    lastError: string | null,
  ): Map<string, ConnectionProbeState> {
    const probeByConnectionId = new Map(this.snapshot.probeByConnectionId);
    probeByConnectionId.set(
      connectionId,
      createUnavailableProbe({
        latencyMs: probeLatencyMs(probeByConnectionId.get(connectionId)),
        failure: failure?.message ?? lastError,
        failureInfo: failure,
      }),
    );
    return probeByConnectionId;
  }

  private buildActiveConnectionPatch(
    input: BuildActiveConnectionPatchInput,
  ): HostRuntimeSnapshotPatch {
    const { daemonConnection, connection, state, failure, rejection } = input;
    const patch: HostRuntimeSnapshotPatch = {
      ...toSnapshotConnectionPatch(this.connectionMachineState, this.connectionEpoch),
      ...this.buildAgentDirectoryStatusPatch(),
    };
    if (rejection) {
      patch.helloRejection = rejection;
    } else if (state.status === "connected") {
      patch.helloRejection = null;
    }
    if (state.status === "disconnected" || state.status === "disposed") {
      patch.probeByConnectionId = this.markActiveProbeUnavailable(
        connection.id,
        failure,
        daemonConnection.lastError,
      );
    }
    return patch;
  }

  private handleActiveConnectionStatus(input: HandleActiveConnectionStatusInput): void {
    const { daemonConnection, connection, state } = input;
    if (this.activeDaemonConnection !== daemonConnection) return;
    if (state.status === "disconnected" || state.status === "disposed") {
      // Rerun automatic selection immediately instead of waiting for healthy-route backoff.
      this.connectionLastProbedAt.clear();
    }
    const rejection = daemonConnection.helloRejection;
    if (rejection) {
      this.refusedConnectionIds.add(connection.id);
    }
    const failure = this.activeConnectionFailureForState(input);
    this.applyConnectionEvent({
      type: "connection_state",
      state,
      lastError: daemonConnection.lastError,
      failure,
    });
    this.updateSnapshot(
      this.buildActiveConnectionPatch({
        daemonConnection,
        connection,
        state,
        failure,
        rejection,
      }),
    );
    if (state.status !== "connected") return;
    const probe = this.snapshot.probeByConnectionId.get(connection.id);
    if (!isProbeHealthy(probe) && probe?.status !== "pending") {
      void this.measureActiveConnectionLatency(connection.id, daemonConnection);
    }
  }

  private async attachActiveConnection(input: {
    daemonConnection: DaemonConnection;
    connection: HostConnection;
    nextGeneration: number;
  }): Promise<void> {
    const { daemonConnection, connection, nextGeneration } = input;
    this.activeDaemonConnection = daemonConnection;
    this.activeHostConnection = connection;
    this.unsubscribeConnectionHandlers =
      this.deps.mountConnectionHandlers?.({
        connection: daemonConnection,
        host: this.host,
        hostConnection: connection,
      }) ?? null;
    this.applyConnectionEvent({
      type: "select_connection",
      connectionId: connection.id,
      connection: activeConnectionForConnection(connection),
    });
    this.snapshot = {
      ...this.snapshot,
      serverId: this.host.serverId,
      ...toSnapshotConnectionPatch(this.connectionMachineState, this.connectionEpoch),
      daemonConnection,
      connectionGeneration: nextGeneration,
    };
    for (const listener of this.listeners) {
      listener();
    }

    this.unsubscribeConnectionStatus = daemonConnection.host.subscribeConnectionStatus((state) => {
      this.handleActiveConnectionStatus({ daemonConnection, connection, state });
    });
  }

  private detachActiveConnectionListeners(): void {
    if (this.unsubscribeConnectionStatus) {
      this.unsubscribeConnectionStatus();
      this.unsubscribeConnectionStatus = null;
    }
    if (this.unsubscribeConnectionHandlers) {
      this.unsubscribeConnectionHandlers();
      this.unsubscribeConnectionHandlers = null;
    }
  }

  private async completeExistingSwitch(input: {
    daemonConnection: DaemonConnection;
    connection: HostConnection;
    nextGeneration: number;
  }): Promise<void> {
    const { daemonConnection, connection, nextGeneration } = input;
    const previousConnection = this.activeDaemonConnection;
    this.detachActiveConnectionListeners();
    await this.attachActiveConnection({ daemonConnection, connection, nextGeneration });
    if (previousConnection && previousConnection !== daemonConnection) {
      await previousConnection.close().catch(() => undefined);
    }
  }

  private async completeMakeBeforeBreakSwitch(input: {
    daemonConnection: DaemonConnection;
    connection: HostConnection;
    nextGeneration: number;
    requestVersion: number;
    expectedProbeVersion?: number;
    workingActiveConnection: DaemonConnection;
  }): Promise<void> {
    const {
      daemonConnection,
      connection,
      nextGeneration,
      requestVersion,
      expectedProbeVersion,
      workingActiveConnection,
    } = input;
    try {
      await daemonConnection.connect();
    } catch {
      await daemonConnection.close().catch(() => undefined);
      return;
    }
    if (
      !this.isSwitchStillValid(requestVersion, expectedProbeVersion) ||
      daemonConnection.getConnectionState().status !== "connected"
    ) {
      await daemonConnection.close().catch(() => undefined);
      return;
    }
    this.detachActiveConnectionListeners();
    await this.attachActiveConnection({ daemonConnection, connection, nextGeneration });
    this.activeDaemonConnection = daemonConnection;
    if (workingActiveConnection !== daemonConnection) {
      await workingActiveConnection.close().catch(() => undefined);
    }
  }

  private async completeFreshSwitch(input: {
    daemonConnection: DaemonConnection;
    connection: HostConnection;
    nextGeneration: number;
    connectionId: string;
    requestVersion: number;
    expectedProbeVersion?: number;
  }): Promise<void> {
    const {
      daemonConnection,
      connection,
      nextGeneration,
      connectionId,
      requestVersion,
      expectedProbeVersion,
    } = input;
    await this.disposePreviousActiveConnection();
    if (!this.isSwitchStillValid(requestVersion, expectedProbeVersion)) {
      await daemonConnection.close().catch(() => undefined);
      return;
    }
    await this.attachActiveConnection({ daemonConnection, connection, nextGeneration });
    try {
      await daemonConnection.connect();
    } catch (error) {
      this.handleSwitchConnectFailure({
        daemonConnection,
        connectionId,
        requestVersion,
        error,
      });
    }
  }

  private async switchToConnection(input: {
    connectionId: string;
    expectedProbeVersion?: number;
    existingConnection?: DaemonConnection;
  }): Promise<void> {
    const { connectionId, expectedProbeVersion, existingConnection } = input;
    if (!this.canProceedForProbe(expectedProbeVersion)) {
      await this.abortSwitchWithConnection(existingConnection);
      return;
    }
    const connection = findConnectionById(this.host, connectionId);
    if (!connection) {
      await this.abortSwitchWithConnection(existingConnection);
      return;
    }
    const requestVersion = ++this.switchRequestVersion;
    const workingActiveConnection =
      this.snapshot.connectionStatus === "online" &&
      this.activeDaemonConnection?.getConnectionState().status === "connected"
        ? this.activeDaemonConnection
        : null;

    const nextConnectionId = await this.resolveConnectionIdForSwitch({
      existingConnection,
      requestVersion,
    });
    if (nextConnectionId === null) return;

    if (!this.isSwitchStillValid(requestVersion, expectedProbeVersion)) {
      await this.abortSwitchWithConnection(existingConnection);
      return;
    }

    const nextGeneration = this.snapshot.connectionGeneration + 1;
    if (
      !(await guardHostKey(
        this.deps.keyStore ?? this.fallbackKeyStore,
        this.host,
        this.deps.confirmKeyChange ?? (async () => false),
      ))
    ) {
      await this.abortSwitchWithConnection(existingConnection);
      return;
    }
    if (!this.isSwitchStillValid(requestVersion, expectedProbeVersion)) {
      await this.abortSwitchWithConnection(existingConnection);
      return;
    }

    const daemonConnection =
      existingConnection ??
      this.deps.createConnection({
        host: this.host,
        connection,
        connectionId: nextConnectionId,
        runtimeGeneration: nextGeneration,
      });
    daemonConnection.setReconnectEnabled(true);

    if (!this.isSwitchStillValid(requestVersion, expectedProbeVersion)) {
      await daemonConnection.close().catch(() => undefined);
      return;
    }

    // An already-probed replacement is connected before the switch; swap it in before closing the
    // route it replaces so there is never a snapshot where no route is active.
    if (existingConnection) {
      await this.completeExistingSwitch({ daemonConnection, connection, nextGeneration });
      return;
    }

    // Make before break: when a live route is online, a freshly created replacement connects
    // while the old route keeps serving. Only swap after the replacement is connected.
    if (workingActiveConnection) {
      await this.completeMakeBeforeBreakSwitch({
        daemonConnection,
        connection,
        nextGeneration,
        requestVersion,
        expectedProbeVersion,
        workingActiveConnection,
      });
      return;
    }

    await this.completeFreshSwitch({
      daemonConnection,
      connection,
      nextGeneration,
      connectionId,
      requestVersion,
      expectedProbeVersion,
    });
  }

  private handleSwitchConnectFailure(input: {
    daemonConnection: DaemonConnection;
    connectionId: string;
    requestVersion: number;
    error: unknown;
  }): void {
    const { daemonConnection, connectionId, requestVersion, error } = input;
    if (
      !this.isCurrentSwitchRequest(requestVersion) ||
      this.activeDaemonConnection !== daemonConnection
    ) {
      return;
    }
    const rejection = getConnectionHelloRejection(error) ?? daemonConnection.helloRejection ?? null;
    if (rejection) {
      this.refusedConnectionIds.add(connectionId);
    }
    const hostConnection = findConnectionById(this.host, connectionId);
    const failure = classifyConnectionFailure(error, {
      connectionType: hostConnection?.type ?? null,
      ...(rejection ? { helloRejection: rejection } : {}),
    });
    this.applyConnectionEvent({
      type: "connect_failed",
      message: toErrorMessage(error),
      failure,
    });
    this.updateSnapshot({
      ...toSnapshotConnectionPatch(this.connectionMachineState, this.connectionEpoch),
      ...(rejection ? { helloRejection: rejection } : {}),
    });
  }

  adoptReconciledServerId(newServerId: string): void {
    this.host = { ...this.host, serverId: newServerId };
    this.snapshot = { ...this.snapshot, serverId: newServerId };
    for (const listener of this.listeners) {
      listener();
    }
  }

  private resolveConnectionId(): Promise<string> {
    if (!this.connectionIdPromise) {
      this.connectionIdPromise = this.deps.getConnectionId().then((value) => {
        this.connectionIdHash = hashForLog(value);
        return value;
      });
    }
    return this.connectionIdPromise;
  }
}

const REGISTRY_STORAGE_KEY = "@byspace:daemon-registry";
const LOCALHOST_FALLBACK_ENDPOINT = "localhost:6777";
const DEFAULT_LOCALHOST_BOOTSTRAP_TIMEOUT_MS = 2500;
const E2E_STORAGE_KEY = "@byspace:e2e";
const INITIAL_DAEMON_CONNECTION_HINT_GLOBAL_KEY = "__BYSPACE_INITIAL_DAEMON_CONNECTION__";

export interface InitialDaemonConnectionHint {
  listen: string;
  useTls?: boolean;
  label?: string;
  serverId?: string;
}

const InitialDaemonConnectionHintSchema: z.ZodType<InitialDaemonConnectionHint> = z.object({
  listen: z.string().trim().min(1),
  useTls: z.boolean().optional().default(false),
  label: z.string().trim().min(1).optional(),
  serverId: z.string().trim().min(1).optional(),
});

export function readInitialDaemonConnectionHint(input?: {
  isWebRuntime?: boolean;
}): InitialDaemonConnectionHint | null {
  const isWebRuntime = input?.isWebRuntime ?? true;
  if (!isWebRuntime || typeof globalThis === "undefined") {
    return null;
  }
  const result = InitialDaemonConnectionHintSchema.safeParse(
    Reflect.get(globalThis, INITIAL_DAEMON_CONNECTION_HINT_GLOBAL_KEY),
  );
  return result.success ? result.data : null;
}

function readConfiguredLocalDaemonOverride(): string | null {
  const value = process.env.BYSPACE_LOCAL_DAEMON?.trim();
  return value && value.length > 0 ? value : null;
}

function isPlaceholderServerId(serverId: string): boolean {
  return serverId.startsWith("local:");
}

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function rekeyMap<V>(map: Map<string, V>, oldKey: string, newKey: string): void {
  const value = map.get(oldKey);
  if (value === undefined) {
    return;
  }
  map.delete(oldKey);
  map.set(newKey, value);
}

interface AgentDirectoryRefreshInput {
  serverId: string;
  filter?: FetchAgentsOptions["filter"];
  subscribe?: FetchAgentsOptions["subscribe"];
  page?: FetchAgentsOptions["page"];
}

export class HostRuntimeStore {
  private controllers = new Map<string, HostRuntimeController>();
  private serverListeners = new Map<string, Set<() => void>>();
  private globalListeners = new Set<() => void>();
  private hostListListeners = new Set<() => void>();
  private hostUpdatePromises = new Map<string, Promise<void>>();
  private version = 0;
  private hostListVersion = 0;
  private hostRegistryLoaded = false;
  private hosts: HostProfile[] = [];
  // Set when the end-to-end browser suite marked this profile (@byspace:e2e). The suite manages
  // its own host list; read once at boot, before any controller exists.
  private e2eMode = false;
  // The daemon on this machine, learned from the bootstrap connection. A host profile may carry a
  // loopback connection, but only this server id may use it.
  private localDaemonServerId: string | null = null;
  private hostAppearanceMutationTail: Promise<void> = Promise.resolve();
  private hostRegistryStatus: HostRegistryStatus = "loading";
  private deps: HostRuntimeControllerDeps;
  private lastConnectionStatusByServer = new Map<string, HostRuntimeConnectionStatus>();
  private connectionStatusStartedAtByServer = new Map<string, number>();
  private readonly queueHolds = new Map<
    string,
    { count: number; closedOn: DaemonConnection | null }
  >();
  private directorySyncByServer = new Map<string, DirectorySync>();
  private nextCancellationRequestId = 0;
  private timelineReplicaByServer = new Map<string, TimelineReplica>();
  private viewedTimelineOwnerByServer = new Map<string, ViewedTimelineOwner>();
  private timelineReplacementRequestsByServer = new Map<string, TimelineReplacementRequests>();
  private viewedTimelineConnectionByServer = new Map<
    string,
    {
      connection: DaemonConnection | null;
      connectionGeneration: number;
      online: boolean;
      connected: boolean;
    }
  >();
  private viewedTimelineConnectionListenersByServer = new Map<
    string,
    Set<(connected: boolean) => void>
  >();
  private configuredOverrideBootstrapInFlight: Promise<void> | null = null;
  private bootPromise: Promise<void> | null = null;
  private hostRegistryLoadPromise: Promise<void> | null = null;
  private storage: HostRuntimeStorage;
  private replicaCache: ReplicaCache;
  private readonly services: HostRuntimeServices;
  private readonly revokePushNotifications: (input: {
    connection: DaemonConnection | null;
    serverId: string;
  }) => Promise<void>;

  constructor(input?: {
    deps?: HostRuntimeControllerDeps;
    storage?: HostRuntimeStorage;
    replicaRowStore?: ReplicaRowStore;
    services?: HostRuntimeServices;
    revokePushNotifications?: (input: {
      connection: DaemonConnection | null;
      serverId: string;
    }) => Promise<void>;
  }) {
    this.services = input?.services ?? createInertHostRuntimeServices();
    this.deps =
      input?.deps ??
      createDefaultDeps(this.services, (serverId) => this.getDaemonConnection(serverId));
    this.storage = input?.storage ?? localStorageAsync;
    this.replicaCache = new ReplicaCache(input?.replicaRowStore ?? createReplicaRowStore());
    this.revokePushNotifications =
      input?.revokePushNotifications ??
      ((request) => this.services.revokePushNotifications(request));
  }

  // --- Host registry ---

  getHosts(): HostProfile[] {
    return this.hosts;
  }

  getHostRegistryStatus(): HostRegistryStatus {
    return this.hostRegistryStatus;
  }

  subscribeHostList(listener: () => void): () => void {
    this.hostListListeners.add(listener);
    return () => {
      this.hostListListeners.delete(listener);
    };
  }

  getHostListVersion(): number {
    return this.hostListVersion;
  }

  isHostRegistryLoaded(): boolean {
    return this.hostRegistryLoaded;
  }

  boot(): Promise<void> {
    if (!this.bootPromise) {
      this.bootPromise = this.readE2EMode()
        .catch(() => undefined)
        .then(() => this.runBoot());
    }
    return this.bootPromise;
  }

  private async readE2EMode(): Promise<void> {
    try {
      this.e2eMode = (await this.storage.getItem(E2E_STORAGE_KEY)) !== null;
    } catch {
      this.e2eMode = false;
    }
  }

  // Mutations must never run against a not-yet-loaded registry: the pairing-offer
  // import on a cold web load races boot(), and an upsert computed from an empty
  // registry would replace every stored host instead of merging with it.
  private ensureHostRegistryLoaded(): Promise<void> {
    if (!this.hostRegistryLoadPromise) {
      this.hostRegistryLoadPromise = this.loadFromStorage();
      // loadFromStorage() never rejects on its own (catch-all body + guarded
      // finally); this only guards against a throwing host-list listener during
      // the finally-block emit, so one bad listener can't brick every mutation.
      this.hostRegistryLoadPromise.catch(() => {
        this.hostRegistryLoadPromise = null;
      });
    }
    return this.hostRegistryLoadPromise;
  }

  private async runBoot(): Promise<void> {
    const override = readConfiguredLocalDaemonOverride();
    await this.ensureHostRegistryLoaded();
    this.markHostRegistryLoaded();

    if (this.e2eMode) {
      return;
    }

    const initialHint = this.deps.readInitialConnectionHint
      ? this.deps.readInitialConnectionHint()
      : readInitialDaemonConnectionHint();
    if (initialHint) {
      const bootstrapped = await this.bootstrapInitialConnectionHint(initialHint);
      if (bootstrapped) {
        return;
      }
    }

    if (override) {
      this.bootstrapConfiguredOverride(override);
    } else {
      await this.bootstrapDefaultLocalhost();
    }
  }

  private async loadFromStorage(): Promise<void> {
    let shouldPersistHosts = false;
    let profiles: HostProfile[] = [];
    try {
      const stored = await readValidatedJson(
        this.storage,
        REGISTRY_STORAGE_KEY,
        StoredHostRegistrySchema,
      );
      if (stored) {
        const normalizedProfiles: HostProfile[] = [];
        for (const entry of stored) {
          const profile = normalizeStoredHostProfile(entry);
          if (!profile) {
            await this.storage.removeItem(REGISTRY_STORAGE_KEY);
            normalizedProfiles.length = 0;
            break;
          }
          normalizedProfiles.push(profile);
        }
        profiles = normalizedProfiles.filter((entry) => !isPlaceholderServerId(entry.serverId));
        if (profiles.length !== normalizedProfiles.length) {
          shouldPersistHosts = true;
        }
      }
      this.hosts = profiles;
      this.replicaCache.setHosts(profiles.map((profile) => profile.serverId));
      this.services.projectIcons.setHosts(profiles.map((profile) => profile.serverId));
      await this.services.projectIcons.restore();
      this.syncHosts(profiles);
      for (const profile of profiles) {
        void this.directorySyncByServer
          .get(profile.serverId)
          ?.restoreCachedDirectory()
          .catch(() => undefined);
      }
    } catch (error) {
      console.error("[HostRuntime] Failed to load host registry from storage", error);
    } finally {
      this.hostRegistryStatus = "ready";
      this.emitHostList();
      if (shouldPersistHosts) {
        void this.persistHosts().catch((error) =>
          console.error("[HostRuntime] Failed to persist host registry", error),
        );
      }
    }
  }

  private markHostRegistryLoaded(): void {
    if (this.hostRegistryLoaded) {
      return;
    }
    this.hostRegistryLoaded = true;
    this.emitHostList();
  }

  private async bootstrapDefaultLocalhost(): Promise<void> {
    const connection = connectionFromListen(LOCALHOST_FALLBACK_ENDPOINT);
    if (!connection) {
      return;
    }
    const existing = this.hosts.find((host) => registryHasConnection([host], connection));
    if (existing) {
      this.localDaemonServerId = existing.serverId;
      return;
    }

    try {
      const bootstrapped = await this.probeAndUpsertConnection({
        connection,
        timeoutMs: DEFAULT_LOCALHOST_BOOTSTRAP_TIMEOUT_MS,
      });
      this.localDaemonServerId = bootstrapped.serverId;
    } catch (error) {
      console.warn("[HostRuntime] bootstrap probe failed", {
        endpoint: LOCALHOST_FALLBACK_ENDPOINT,
        error,
      });
    }
  }

  private bootstrapConfiguredOverride(endpoint: string): void {
    const connection = connectionFromListen(endpoint);
    if (!connection) {
      return;
    }
    if (registryHasConnection(this.hosts, connection)) {
      const existing = this.hosts.find((host) => registryHasConnection([host], connection));
      if (existing) {
        this.localDaemonServerId = existing.serverId;
      }
      return;
    }
    if (this.configuredOverrideBootstrapInFlight) {
      return;
    }

    const bootstrap = this.runConfiguredOverrideBootstrap(endpoint, connection).finally(() => {
      if (this.configuredOverrideBootstrapInFlight === bootstrap) {
        this.configuredOverrideBootstrapInFlight = null;
      }
    });
    this.configuredOverrideBootstrapInFlight = bootstrap;
  }

  private async runConfiguredOverrideBootstrap(
    endpoint: string,
    connection: HostConnection,
  ): Promise<void> {
    let attempt = 0;
    while (!registryHasConnection(this.hosts, connection)) {
      attempt += 1;
      try {
        const bootstrapped = await this.probeAndUpsertConnection({
          connection,
          timeoutMs: DEFAULT_LOCALHOST_BOOTSTRAP_TIMEOUT_MS,
        });
        this.localDaemonServerId = bootstrapped.serverId;
        return;
      } catch (error) {
        if (attempt === 1 || attempt % 10 === 0) {
          console.warn("[HostRuntime] configured bootstrap probe failed", {
            endpoint,
            attempt,
            error,
          });
        }
        await delay(CONFIGURED_OVERRIDE_BOOTSTRAP_RETRY_MS);
      }
    }
  }

  private async bootstrapInitialConnectionHint(
    hint: InitialDaemonConnectionHint,
  ): Promise<boolean> {
    const connection = connectionFromListen(hint.listen);
    if (!connection) {
      return false;
    }
    const connectionWithHint: HostConnection =
      connection.type === "directTcp"
        ? {
            ...connection,
            useTls: hint.useTls ?? connection.useTls ?? false,
          }
        : connection;
    if (registryHasConnection(this.hosts, connectionWithHint)) {
      const matched = this.hosts.find((h) => registryHasConnection([h], connectionWithHint));
      if (matched) {
        this.localDaemonServerId = matched.serverId;
        if (hint.label && hint.label !== "BySpace" && matched.label === "BySpace") {
          await this.renameHost(matched.serverId, hint.label);
        }
      }
      return true;
    }

    try {
      const bootstrapped = await this.probeAndUpsertConnection({
        connection: connectionWithHint,
        ...(hint.label ? { label: hint.label } : {}),
        timeoutMs: DEFAULT_LOCALHOST_BOOTSTRAP_TIMEOUT_MS,
      });
      this.localDaemonServerId = bootstrapped.serverId;
      return true;
    } catch (error) {
      const hintServerId = hint.serverId?.trim();
      if (hintServerId && getConnectionHelloRejection(error)) {
        // Local Web knows which daemon served it. Keep the host profile so the refusal sheet can
        // ask for the password even though the first hello was rejected before server_info.
        await this.upsertHostConnection({
          serverId: hintServerId,
          ...(hint.label ? { label: hint.label } : {}),
          connection: connectionWithHint,
        });
        this.localDaemonServerId = hintServerId;
        return true;
      }
      console.warn("[HostRuntime] initial connection hint probe failed", {
        listen: hint.listen,
        useTls: hint.useTls,
        error,
      });
      return false;
    }
  }

  reconcileServerId(oldServerId: string, newServerId: string): void {
    if (oldServerId === newServerId) {
      return;
    }
    const controller = this.controllers.get(oldServerId);
    if (!controller) {
      return;
    }
    if (this.controllers.has(newServerId)) {
      return;
    }

    rekeyMap(this.controllers, oldServerId, newServerId);
    rekeyMap(this.lastConnectionStatusByServer, oldServerId, newServerId);
    rekeyMap(this.connectionStatusStartedAtByServer, oldServerId, newServerId);
    this.replicaCache.reconcileServerId(oldServerId, newServerId);
    this.services.projectIcons.reconcileServerId(oldServerId, newServerId);
    this.disposeViewedTimelineOwner(oldServerId);
    this.directorySyncByServer.get(oldServerId)?.dispose();
    this.directorySyncByServer.delete(oldServerId);
    this.timelineReplicaByServer.delete(oldServerId);
    const directory = new DirectorySync(
      newServerId,
      {
        onAgentStoppedRunning: (agentId) =>
          this.drainQueuedAgentMessage(newServerId, agentId, "turn-closed"),
        markAgentLoading: () => controller.markAgentDirectorySyncLoading(),
        markAgentReady: () => controller.markAgentDirectorySyncReady(),
        markAgentError: (error) => controller.markAgentDirectorySyncError(error),
      },
      this.replicaCache,
      this.services.directorySync,
    );
    this.directorySyncByServer.set(newServerId, directory);
    controller.adoptReconciledServerId(newServerId);
    const snapshot = controller.getSnapshot();
    this.clearHostReplica(oldServerId);
    this.syncSessionReplica(newServerId, snapshot);
    this.installHostTimelineRuntime(newServerId, directory);
    directory.connectionChanged({
      daemonConnection: snapshot.daemonConnection,
      status: snapshot.connectionStatus === "online" ? "online" : "offline",
      source: {
        connectionGeneration: snapshot.connectionGeneration,
        connectionEpoch: snapshot.connectionEpoch,
      },
    });

    const listeners = this.serverListeners.get(oldServerId);
    if (listeners) {
      this.serverListeners.delete(oldServerId);
      const merged = this.serverListeners.get(newServerId) ?? new Set<() => void>();
      for (const listener of listeners) {
        merged.add(listener);
      }
      this.serverListeners.set(newServerId, merged);
    }

    this.hosts = this.hosts.map((host) =>
      host.serverId === oldServerId
        ? { ...host, serverId: newServerId, updatedAt: new Date().toISOString() }
        : host,
    );
    this.emitHostList();
    this.emit(newServerId);
    void this.persistHosts().catch((error) =>
      console.error("[HostRuntime] Failed to persist host registry", error),
    );
  }

  async upsertDirectConnection(input: {
    serverId: string;
    endpoint: string;
    useTls?: boolean;
    password?: string;
    label?: string;
    existingConnection?: DaemonConnection;
  }): Promise<HostProfile> {
    const endpoint = normalizeHostPort(input.endpoint);
    const password = input.password?.trim();
    return this.upsertHostConnection({
      serverId: input.serverId,
      label: input.label,
      password,
      connection: {
        id: `direct:${endpoint}`,
        type: "directTcp",
        endpoint,
        useTls: input.useTls ?? false,
      },
      existingConnection: input.existingConnection,
    });
  }

  async probeAndUpsertConnection(input: {
    connection: HostConnection;
    password?: string;
    invite?: string;
    label?: string;
    timeoutMs?: number;
  }): Promise<{ profile: HostProfile; serverId: string; hostname: string | null }> {
    if (input.connection.type === "relay") {
      throw new Error("Cannot probe a relay connection without a server id.");
    }
    const probeHost: HostProfile = {
      serverId: "",
      ...(input.password ? { password: input.password } : {}),
      label: input.label ?? input.connection.id,
      appearance: defaultHostAppearance(),
      lifecycle: {},
      connections: [input.connection],
      pinnedConnectionId: null,
      createdAt: new Date(0).toISOString(),
      updatedAt: new Date(0).toISOString(),
    };
    const {
      connection: daemonConnection,
      serverId,
      hostname,
    } = await this.deps.connectToDaemon({
      host: probeHost,
      connection: input.connection,
      ...(input.timeoutMs !== undefined ? { timeoutMs: input.timeoutMs } : {}),
      ...(input.invite ? { invite: input.invite } : {}),
    });
    const profile = await this.upsertHostConnection({
      serverId,
      label: input.label ?? hostname ?? undefined,
      password: input.password,
      clearPassword: Boolean(input.invite && !input.password),
      connection: input.connection,
      existingConnection: daemonConnection,
    });
    return { profile, serverId, hostname };
  }

  async probeAndUpsertDirectConnection(input: {
    endpoint: string;
    useTls?: boolean;
    password?: string;
    invite?: string;
    label?: string;
  }): Promise<{ profile: HostProfile; serverId: string; hostname: string | null }> {
    const endpoint = normalizeHostPort(input.endpoint);
    const password = input.password?.trim();
    return this.probeAndUpsertConnection({
      label: input.label,
      password,
      ...(input.invite !== undefined ? { invite: input.invite } : {}),
      connection: {
        id: `direct:${endpoint}`,
        type: "directTcp",
        endpoint,
        useTls: input.useTls ?? false,
      },
    });
  }

  async upsertRelayConnection(input: {
    serverId: string;
    relayEndpoint: string;
    useTls?: boolean;
    daemonPublicKeyB64: string;
    routeId?: string;
    minimumSecurityMode?: "protected";
    hostLabel?: string;
    relayRouteLabel?: string;
    password?: string;
  }): Promise<HostProfile> {
    const requestedUseTls = input.useTls ?? false;
    // The offer carries whatever the daemon configured, and a bare host is a legal choice there:
    // the scheme decides the port. `normalizeHostPort` demands an explicit one and threw
    // `Invalid host:port` before any connection was attempted.
    const normalized = normalizeRelayEndpointAddress(input.relayEndpoint, requestedUseTls);
    const relayEndpoint = normalized.address;
    const useTls = normalized.useTls;
    const daemonPublicKeyB64 = input.daemonPublicKeyB64.trim();
    if (!daemonPublicKeyB64) {
      throw new Error("daemonPublicKeyB64 is required");
    }
    const explicitUseTls = input.useTls !== undefined || useTls !== requestedUseTls;
    const password = input.password?.trim();
    const relayRouteLabel = input.relayRouteLabel?.trim();
    return this.upsertHostConnection({
      serverId: input.serverId,
      label: input.hostLabel,
      password,
      connection: {
        id: useTls ? `relay:wss:${relayEndpoint}` : `relay:${relayEndpoint}`,
        type: "relay",
        relayEndpoint,
        ...(explicitUseTls ? { useTls } : {}),
        daemonPublicKeyB64,
        ...(input.routeId ? { routeId: input.routeId } : {}),
        ...(input.minimumSecurityMode ? { minimumSecurityMode: input.minimumSecurityMode } : {}),
        ...(relayRouteLabel ? { label: relayRouteLabel } : {}),
      },
    });
  }

  async upsertConnectionFromOffer(
    offer: ConnectionOffer,
    label?: string,
    password?: string,
  ): Promise<HostProfile> {
    const baseConnection = relayConnectionFromOffer(offer);
    await this.ensureHostRegistryLoaded();
    const savedHost = this.hosts.find((host) => host.serverId === offer.serverId);
    const pinnedProtected =
      savedHost?.connections.some(
        (connection) =>
          connection.type === "relay" &&
          connection.daemonPublicKeyB64 === baseConnection.daemonPublicKeyB64 &&
          connection.minimumSecurityMode === "protected",
      ) ?? false;
    const connection =
      pinnedProtected && baseConnection.minimumSecurityMode !== "protected"
        ? { ...baseConnection, minimumSecurityMode: "protected" as const }
        : baseConnection;
    const resolvedHostLabel = savedHost
      ? undefined
      : label?.trim() || offer.hostname?.trim() || undefined;
    const profile = await this.upsertRelayConnection({
      serverId: offer.serverId,
      relayEndpoint: connection.relayEndpoint,
      useTls: connection.useTls,
      daemonPublicKeyB64: connection.daemonPublicKeyB64,
      ...(connection.routeId ? { routeId: connection.routeId } : {}),
      ...(connection.minimumSecurityMode
        ? { minimumSecurityMode: connection.minimumSecurityMode }
        : {}),
      ...(resolvedHostLabel ? { hostLabel: resolvedHostLabel } : {}),
      ...(connection.label ? { relayRouteLabel: connection.label } : {}),
      ...(password ? { password } : {}),
    });
    if (offer.invite && !password && profile.password) {
      await this.updateHost(profile.serverId, (host) => {
        const { password: _previous, ...rest } = host;
        return rest;
      });
      return (
        (await this.ensureHostRegistryLoaded(),
        this.hosts.find((host) => host.serverId === profile.serverId)) ?? profile
      );
    }
    return profile;
  }

  async upsertConnectionFromOfferUrl(
    offerUrlOrFragment: string,
    label?: string,
    password?: string,
  ): Promise<HostProfile> {
    const marker = "#offer=";
    const idx = offerUrlOrFragment.indexOf(marker);
    if (idx === -1) {
      const parsedRelay = parseRelayConnectionUri(offerUrlOrFragment);
      return this.upsertConnectionFromOffer(
        parsedRelay.offer,
        label,
        password ?? parsedRelay.password,
      );
    }
    const encoded = offerUrlOrFragment.slice(idx + marker.length).trim();
    if (!encoded) {
      throw new Error("Offer payload is empty");
    }
    const payload = decodeOfferFragmentPayload(encoded);
    const offer = ConnectionOfferSchema.parse(payload);
    return this.upsertConnectionFromOffer(offer, label, password);
  }

  async upsertConnectionFromListen(input: {
    listenAddress: string;
    serverId: string;
    hostname: string | null;
  }): Promise<HostProfile> {
    const normalizedListenAddress = input.listenAddress.trim();
    const serverId = input.serverId.trim();
    const connection = connectionFromListen(normalizedListenAddress);
    if (!connection) {
      throw new Error(`Unsupported listen address: ${input.listenAddress}`);
    }
    if (!serverId) {
      throw new Error("Desktop daemon did not return a server id.");
    }
    return this.upsertHostConnection({
      serverId,
      label: input.hostname ?? undefined,
      connection,
    });
  }

  private async updateHost(
    serverId: string,
    apply: (host: HostProfile) => HostProfile,
  ): Promise<void> {
    await this.ensureHostRegistryLoaded();
    const updatedAt = new Date().toISOString();
    const next = this.hosts.map((host) =>
      host.serverId === serverId ? { ...apply(host), updatedAt } : host,
    );
    this.replaceHosts(next);
    await Promise.all([this.persistHosts(), this.awaitControllerUpdate(serverId)]);
  }

  private readonly hostConfirmations = new HostConfirmations();

  async confirmLink(offer: ConnectionOffer): Promise<boolean> {
    await this.ensureHostRegistryLoaded();
    return this.hostConfirmations.confirmLink(offer, this.hosts);
  }

  getPendingHostConfirmation(): HostConfirmationRequest | null {
    return this.hostConfirmations.getPending();
  }

  subscribeHostConfirmation(listener: () => void): () => void {
    return this.hostConfirmations.subscribe(listener);
  }

  answerHostConfirmation(input: { requestId: number; approved: boolean }): void {
    this.hostConfirmations.answer(input);
  }

  async setHostPassword(serverId: string, password: string | null): Promise<void> {
    await this.updateHost(serverId, (host) => {
      const { password: _previous, ...rest } = host;
      return password ? { ...rest, password } : rest;
    });
  }

  async submitHostPassword(
    serverId: string,
    password: string,
  ): Promise<HostPasswordSubmissionResult> {
    const existingHost = this.hosts.find((host) => host.serverId === serverId);
    if (!existingHost) {
      return { status: "failed", code: "host_not_found" };
    }
    await this.setHostPassword(serverId, password);
    const controller = this.controllers.get(serverId);
    if (!controller) {
      return { status: "failed", code: "host_not_found" };
    }
    await controller.runProbeCycleNow({ clearRefusals: true });
    const snapshot = controller.getSnapshot();
    if (snapshot.connectionStatus === "online") {
      return { status: "online" };
    }
    if (snapshot.helloRejection) {
      return { status: "rejected", rejection: snapshot.helloRejection };
    }
    const message = snapshot.lastError ?? undefined;
    return {
      status: "failed",
      code: "connection_failed",
      ...(message ? { message } : {}),
    };
  }

  async renameHost(serverId: string, label: string): Promise<void> {
    await this.updateHost(serverId, (host) => ({ ...host, label }));
  }

  async setHostColor(serverId: string, color: HostColor): Promise<void> {
    await this.updateHostAppearance(serverId, (host) => ({
      ...host,
      appearance: { ...host.appearance, color },
    }));
  }

  async setHostIcon(serverId: string, icon: HostIcon | null): Promise<void> {
    await this.updateHostAppearance(serverId, (host) => {
      const { icon: _previousIcon, ...rest } = host.appearance;
      return {
        ...host,
        appearance: icon ? { ...rest, icon } : rest,
      };
    });
  }

  async setHostBadgeDisplay(serverId: string, badgeDisplay: HostBadgeDisplay): Promise<void> {
    await this.updateHostAppearance(serverId, (host) => ({
      ...host,
      appearance: { ...host.appearance, badgeDisplay },
    }));
  }

  private updateHostAppearance(
    serverId: string,
    apply: (host: HostProfile) => HostProfile,
  ): Promise<void> {
    const update = this.hostAppearanceMutationTail.then(() =>
      this.applyHostAppearance(serverId, apply),
    );
    this.hostAppearanceMutationTail = update.catch(() => undefined);
    return update;
  }

  private async applyHostAppearance(
    serverId: string,
    apply: (host: HostProfile) => HostProfile,
  ): Promise<void> {
    // Same cold-load gate as the other mutations: before boot() reads storage,
    // this.hosts is empty and persisting the mapped result would wipe saved hosts.
    await this.ensureHostRegistryLoaded();
    const updatedAt = new Date().toISOString();
    const next = this.hosts.map((host) =>
      host.serverId === serverId ? { ...apply(host), updatedAt } : host,
    );
    await this.persistHosts(next);
    this.replaceHosts(next);
  }

  async removeHost(serverId: string): Promise<void> {
    await this.ensureHostRegistryLoaded();
    await this.revokePushNotifications({
      connection: this.getDaemonConnection(serverId),
      serverId,
    });
    this.services.clearOutbox(serverId);
    const remaining = this.hosts.filter((daemon) => daemon.serverId !== serverId);
    this.replaceHosts(remaining);
    await this.persistHosts();
  }

  async reorderConnections(serverId: string, connectionIds: string[]): Promise<void> {
    await this.updateHost(serverId, (host) => {
      const byId = new Map(host.connections.map((connection) => [connection.id, connection]));
      const hasSameLength = connectionIds.length === host.connections.length;
      const hasUniqueIds = new Set(connectionIds).size === connectionIds.length;
      const hasOnlySavedIds = connectionIds.every((connectionId) => byId.has(connectionId));
      if (!hasSameLength || !hasUniqueIds || !hasOnlySavedIds) {
        throw new Error("Connection order does not match saved connections");
      }
      const connections = connectionIds.map((connectionId) => byId.get(connectionId)!);
      return { ...host, connections };
    });
  }

  async setPinnedConnection(serverId: string, connectionId: string | null): Promise<void> {
    await this.updateHost(serverId, (host) => {
      if (connectionId === null) {
        return { ...host, pinnedConnectionId: null };
      }
      if (!host.connections.some((connection) => connection.id === connectionId)) {
        throw new Error("Pinned connection is not saved on this host");
      }
      return { ...host, pinnedConnectionId: connectionId };
    });
  }

  private async awaitControllerUpdate(serverId: string): Promise<void> {
    const pending = this.hostUpdatePromises.get(serverId);
    if (!pending) return;
    await pending.catch(() => undefined);
  }

  async removeConnection(serverId: string, connectionId: string): Promise<void> {
    await this.ensureHostRegistryLoaded();
    const host = this.hosts.find((candidate) => candidate.serverId === serverId);
    if (host?.connections.length === 1 && host.connections[0]?.id === connectionId) {
      await this.removeHost(serverId);
      return;
    }
    const now = new Date().toISOString();
    const next = this.hosts
      .map((daemon) => {
        if (daemon.serverId !== serverId) return daemon;
        const remaining = daemon.connections.filter((conn) => conn.id !== connectionId);
        if (remaining.length === 0) {
          return null;
        }
        return {
          ...daemon,
          connections: remaining,
          pinnedConnectionId:
            daemon.pinnedConnectionId === connectionId ? null : daemon.pinnedConnectionId,
          updatedAt: now,
        } satisfies HostProfile;
      })
      .filter((entry): entry is HostProfile => entry !== null);
    this.replaceHosts(next);
    await Promise.all([this.persistHosts(), this.awaitControllerUpdate(serverId)]);
  }

  private async upsertHostConnection(input: {
    serverId: string;
    label?: string;
    password?: string;
    clearPassword?: boolean;
    connection: HostConnection;
    existingConnection?: DaemonConnection;
  }): Promise<HostProfile> {
    await this.ensureHostRegistryLoaded();
    const now = new Date().toISOString();
    const existingHost = this.hosts.find((host) => host.serverId === input.serverId);
    const identityReplaced =
      input.connection.type === "relay" &&
      existingHost !== undefined &&
      findReplacedRelayKey(existingHost.connections, input.connection.daemonPublicKeyB64) !== null;
    const next = upsertHostConnectionInProfiles({
      profiles: this.hosts,
      serverId: input.serverId,
      label: input.label,
      password: input.password,
      clearPassword: input.clearPassword,
      connection: input.connection,
      now,
    });
    if (identityReplaced) {
      await forgetHostKey(this.storage, input.serverId).catch((error) =>
        console.error("[HostRuntime] Failed to forget replaced host key", error),
      );
    }
    this.replaceHosts(next, {
      initialConnectionByServerId: input.existingConnection
        ? new Map([
            [
              input.serverId,
              {
                connectionId: input.connection.id,
                existingConnection: input.existingConnection,
              },
            ],
          ])
        : undefined,
    });
    void this.persistHosts().catch((error) =>
      console.error("[HostRuntime] Failed to persist host registry", error),
    );
    const profile = next.find((daemon) => daemon.serverId === input.serverId);
    if (!profile) {
      throw new Error(`Host ${input.serverId} was not inserted`);
    }
    return profile;
  }

  replaceHosts(
    hosts: HostProfile[],
    options?: {
      initialConnectionByServerId?: Map<
        string,
        { connectionId: string; existingConnection: DaemonConnection }
      >;
    },
  ): void {
    this.hosts = hosts;
    this.syncHosts(hosts, options);
    this.emitHostList();
  }

  private async persistHosts(hosts = this.hosts): Promise<void> {
    await this.storage.setItem(REGISTRY_STORAGE_KEY, JSON.stringify(hosts));
  }

  private emitHostList(): void {
    this.hostListVersion += 1;
    for (const listener of this.hostListListeners) {
      listener();
    }
  }

  syncHosts(
    hosts: HostProfile[],
    options?: {
      initialConnectionByServerId?: Map<
        string,
        { connectionId: string; existingConnection: DaemonConnection }
      >;
    },
  ): void {
    this.replicaCache.setHosts(hosts.map((host) => host.serverId));
    this.services.projectIcons.setHosts(hosts.map((host) => host.serverId));
    const nextIds = new Set(hosts.map((host) => host.serverId));
    for (const [serverId, controller] of this.controllers) {
      if (nextIds.has(serverId)) {
        continue;
      }
      this.controllers.delete(serverId);
      this.hostUpdatePromises.delete(serverId);
      this.lastConnectionStatusByServer.delete(serverId);
      this.connectionStatusStartedAtByServer.delete(serverId);
      this.disposeViewedTimelineOwner(serverId);
      this.directorySyncByServer.get(serverId)?.dispose();
      this.directorySyncByServer.delete(serverId);
      this.timelineReplicaByServer.delete(serverId);
      this.clearHostReplica(serverId);
      void controller.stop();
      this.emit(serverId);
    }

    for (const host of hosts) {
      const initialConnection = options?.initialConnectionByServerId?.get(host.serverId);
      const existing = this.controllers.get(host.serverId);
      if (existing) {
        const update = existing.updateHost(host);
        this.hostUpdatePromises.set(host.serverId, update);
        void update
          .catch((error) => console.error("[HostRuntime] Failed to reconcile host", error))
          .finally(() => {
            if (this.hostUpdatePromises.get(host.serverId) === update) {
              this.hostUpdatePromises.delete(host.serverId);
            }
          });
        if (initialConnection) {
          void existing.activateConnection(initialConnection).catch(() => {
            void initialConnection.existingConnection.close().catch(() => undefined);
          });
        }
        continue;
      }
      const controller = new HostRuntimeController({
        host,
        deps: {
          ...this.deps,
          keyStore: this.storage,
          getLocalDaemonServerId: () => this.localDaemonServerId,
          getOriginConnection: (serverId) => this.getDaemonConnection(serverId),
        },
        onReconcileServerId: (oldId, newId) => this.reconcileServerId(oldId, newId),
      });
      this.controllers.set(host.serverId, controller);
      useSessionStore.getState().initializeSession(host.serverId, null);
      const directory = new DirectorySync(
        host.serverId,
        {
          onAgentStoppedRunning: (agentId) =>
            this.drainQueuedAgentMessage(host.serverId, agentId, "turn-closed"),
          markAgentLoading: () => controller.markAgentDirectorySyncLoading(),
          markAgentReady: () => controller.markAgentDirectorySyncReady(),
          markAgentError: (error) => controller.markAgentDirectorySyncError(error),
        },
        this.replicaCache,
        this.services.directorySync,
      );
      this.directorySyncByServer.set(host.serverId, directory);
      this.installHostTimelineRuntime(host.serverId, directory);
      const initialSnapshot = controller.getSnapshot();
      this.lastConnectionStatusByServer.set(host.serverId, initialSnapshot.connectionStatus);
      this.connectionStatusStartedAtByServer.set(host.serverId, Date.now());
      controller.subscribe(() => {
        const snapshot = controller.getSnapshot();
        this.syncSessionReplica(snapshot.serverId, snapshot);
        this.syncDirectoryConnection(snapshot.serverId);
        this.syncViewedTimelineConnection(snapshot.serverId, snapshot);
        this.emit(snapshot.serverId);
      });
      void controller
        .start(
          initialConnection
            ? {
                initialConnection,
              }
            : {},
        )
        .catch((error) => {
          const message = error instanceof Error ? error.message : String(error);
          controller.markStartupError(message);
        });
      this.emit(host.serverId);
    }
  }

  private syncSessionReplica(serverId: string, snapshot: HostRuntimeSnapshot): void {
    const sessionStore = useSessionStore.getState();
    const previous = sessionStore.sessions[serverId];
    if (previous?.connection) {
      const replaced =
        previous.connection !== snapshot.daemonConnection ||
        previous.connectionGeneration !== snapshot.connectionGeneration;
      const disconnected =
        this.lastConnectionStatusByServer.get(serverId) === "online" &&
        snapshot.connectionStatus !== "online";
      if (replaced || disconnected) this.invalidateAgentAccess(serverId, previous.connection);
    }
    if (!snapshot.daemonConnection) return;
    sessionStore.initializeSession(
      serverId,
      snapshot.daemonConnection,
      snapshot.connectionGeneration,
    );
    sessionStore.updateSessionConnection(
      serverId,
      snapshot.daemonConnection,
      snapshot.connectionGeneration,
    );
    const owner = this.viewedTimelineOwnerByServer.get(serverId);
    if (owner && useSessionStore.getState().sessions[serverId]?.viewedTimelineSync !== owner) {
      useSessionStore.getState().setViewedTimelineSync(serverId, owner);
    }
  }

  private clearHostReplica(serverId: string): void {
    this.services.forgetRunningChildTools(serverId);
    useSessionStore.getState().clearSession(serverId);
    this.services.clearWorkspaceSetup(serverId);
  }

  private syncDirectoryConnection(serverId: string): void {
    const controller = this.controllers.get(serverId);
    if (!controller) {
      this.lastConnectionStatusByServer.delete(serverId);
      this.connectionStatusStartedAtByServer.delete(serverId);
      return;
    }
    const snapshot = controller.getSnapshot();
    const directory = this.directorySyncByServer.get(serverId);
    directory?.connectionChanged({
      daemonConnection: snapshot.daemonConnection,
      status: snapshot.connectionStatus === "online" ? "online" : "offline",
      source: {
        connectionGeneration: snapshot.connectionGeneration,
        connectionEpoch: snapshot.connectionEpoch,
      },
    });
    const previousStatus = this.lastConnectionStatusByServer.get(serverId);
    const statusChanged = previousStatus !== snapshot.connectionStatus;
    const isUnavailable =
      snapshot.connectionStatus !== "online" && snapshot.connectionStatus !== "idle";
    const wasUnavailable =
      previousStatus !== undefined && previousStatus !== "online" && previousStatus !== "idle";
    if (statusChanged && (!wasUnavailable || !isUnavailable)) {
      this.connectionStatusStartedAtByServer.set(serverId, Date.now());
    }
    this.lastConnectionStatusByServer.set(serverId, snapshot.connectionStatus);
    const didTransitionOnline =
      snapshot.connectionStatus === "online" && previousStatus !== "online";
    if (didTransitionOnline) {
      useSessionStore.getState().bumpHistorySyncGeneration(serverId);
      this.services.invalidateAfterReconnect(serverId);
    }
  }

  // A fast turn can close before its send is acknowledged, while the directory
  // still says running. Preserve that edge only for the connection that saw it.
  // Manual switches and automatic sends must share this barrier.
  holdQueuedAgentMessages(serverId: string, agentId: string): (resume: boolean) => void {
    const key = JSON.stringify([serverId, agentId]);
    const hold = this.queueHolds.get(key) ?? { count: 0, closedOn: null };
    hold.count++;
    this.queueHolds.set(key, hold);
    return (resume) => {
      if (--hold.count > 0) return;
      this.queueHolds.delete(key);
      if (!resume) return;
      const connection = useSessionStore.getState().sessions[serverId]?.connection;
      const closed = hold.closedOn && hold.closedOn === connection;
      this.drainQueuedAgentMessage(serverId, agentId, closed ? "turn-closed" : "snapshot");
    };
  }

  drainQueuedAgentMessage(
    serverId: string,
    agentId: string,
    source: "snapshot" | "turn-closed" = "snapshot",
  ): void {
    const session = useSessionStore.getState().sessions[serverId];
    const connection = session?.connection;
    if (!connection) return;
    const hold = this.queueHolds.get(JSON.stringify([serverId, agentId]));
    if (hold) {
      if (source === "turn-closed") hold.closedOn = connection;
      return;
    }
    if (this.services.queuedMessages.isBlocked(serverId, agentId)) return;
    const queue = session.queuedMessages.get(agentId);
    if (!queue?.length || session.initializingAgents.get(agentId) === true) {
      return;
    }
    // A timeline can finish loading before the directory publishes the live turn.
    const agent = session.agents.get(agentId) ?? session.agentDetails.get(agentId);
    if (
      agent &&
      (agent.turn.phase === "open" ||
        (source === "snapshot" && agent.status === "running") ||
        agent.archivedAt ||
        agent.pendingPermissions.length)
    )
      return;
    const next = queue[0];
    if (next.held) return;
    const release = this.holdQueuedAgentMessages(serverId, agentId);
    let submitted = false;
    void this.services.queuedMessages
      .sendNow({ serverId, agentId, connection, messageId: next.id })
      .then((result) => {
        submitted = result.status === "submitted";
        if (result.status === "failed") {
          console.error("[HostRuntime] failed to drain queued agent message", {
            serverId,
            agentId,
            error: result.errorMessage,
          });
        }
        return result;
      })
      .finally(() => release(submitted));
  }

  applyAgentTurnLiveness(
    serverId: string,
    agentId: string,
    transition: TurnLivenessTransition | readonly TurnLivenessTransition[],
  ): void {
    this.directorySyncByServer.get(serverId)?.applyAgentTurnLiveness(agentId, transition);
  }

  beginAgentCancellation(serverId: string, agentId: string): number {
    const requestId = ++this.nextCancellationRequestId;
    this.applyAgentTurnLiveness(serverId, agentId, { type: "cancellation_started", requestId });
    return requestId;
  }

  settleAgentCancellation(serverId: string, agentId: string, requestId: number): void {
    this.applyAgentTurnLiveness(serverId, agentId, { type: "cancellation_settled", requestId });
  }

  acceptAgentSnapshot(serverId: string, agent: Agent): Agent {
    return this.requireDirectory(serverId).acceptAgent(agent);
  }

  archiveAgentSnapshot(serverId: string, agentId: string, archivedAt: string): void {
    this.requireDirectory(serverId).archiveAgent(agentId, archivedAt);
  }

  restoreAgentSnapshot(serverId: string, agentId: string, agent: Agent | undefined): void {
    const directory = this.requireDirectory(serverId);
    if (agent) directory.acceptAgent(agent);
    else directory.removeAgent(agentId);
  }

  acceptWorkspaceSnapshots(serverId: string, workspaces: readonly WorkspaceDescriptor[]): void {
    this.requireDirectory(serverId).acceptWorkspaces(workspaces);
  }

  acceptProjectSnapshot(serverId: string, project: ProjectDescriptor): void {
    this.requireDirectory(serverId).acceptProject(project);
  }

  removeWorkspaceSnapshot(serverId: string, workspaceId: string): void {
    this.requireDirectory(serverId).removeWorkspace(workspaceId);
  }

  private requireDirectory(serverId: string): DirectorySync {
    const directory = this.directorySyncByServer.get(serverId);
    if (!directory) throw new Error(`Unknown host runtime for serverId ${serverId}`);
    return directory;
  }

  getSnapshot(serverId: string): HostRuntimeSnapshot | null {
    return this.controllers.get(serverId)?.getSnapshot() ?? null;
  }

  getConnectionStatusSince(serverId: string): number | null {
    return this.connectionStatusStartedAtByServer.get(serverId) ?? null;
  }

  getVersion(): number {
    return this.version;
  }

  getDaemonConnection(serverId: string): DaemonConnection | null {
    return this.controllers.get(serverId)?.getDaemonConnection() ?? null;
  }

  subscribe(serverId: string, listener: () => void): () => void {
    const existing = this.serverListeners.get(serverId) ?? new Set<() => void>();
    existing.add(listener);
    this.serverListeners.set(serverId, existing);
    return () => {
      const set = this.serverListeners.get(serverId);
      if (!set) {
        return;
      }
      set.delete(listener);
      if (set.size === 0) {
        this.serverListeners.delete(serverId);
      }
    };
  }

  subscribeAll(listener: () => void): () => void {
    this.globalListeners.add(listener);
    return () => {
      this.globalListeners.delete(listener);
    };
  }

  getEarliestOnlineHostServerId(): string | null {
    let earliestServerId: string | null = null;
    let earliestOnlineAt: string | null = null;
    for (const host of this.hosts) {
      const snapshot = this.getSnapshot(host.serverId);
      if (!isHostRuntimeConnected(snapshot) || !snapshot?.lastOnlineAt) continue;
      if (!earliestOnlineAt || snapshot.lastOnlineAt < earliestOnlineAt) {
        earliestOnlineAt = snapshot.lastOnlineAt;
        earliestServerId = host.serverId;
      }
    }
    return earliestServerId;
  }

  ensureConnectedAll(): void {
    for (const controller of this.controllers.values()) {
      controller.ensureConnected();
    }
  }

  setAppVisible(visible: boolean): void {
    // Keep normal reconnect backoff running while hidden, for as long as the OS
    // lets us execute. Foregrounding bypasses that backoff without closing healthy sockets.
    if (!visible) {
      void this.replicaCache.flush();
      return;
    }

    this.ensureConnectedAll();
  }

  async testRoutes(serverId: string): Promise<void> {
    await this.controllers.get(serverId)?.testRoutes();
  }

  async retryHostConnection(serverId: string): Promise<void> {
    const controller = this.controllers.get(serverId);
    if (controller) {
      await controller.runProbeCycleNow({ clearRefusals: true });
    }
  }

  runProbeCycleNow(serverId?: string, options?: { clearRefusals?: boolean }): Promise<void> {
    if (serverId) {
      return this.controllers.get(serverId)?.runProbeCycleNow(options) ?? Promise.resolve();
    }
    return Promise.all(
      Array.from(this.controllers.values(), (controller) => controller.runProbeCycleNow(options)),
    ).then(() => undefined);
  }

  invalidateAgentAccess(serverId: string, connection: DaemonConnection) {
    if (useSessionStore.getState().sessions[serverId]?.connection !== connection) return;
    this.directorySyncByServer.get(serverId)?.invalidateAgentAccess();
    this.viewedTimelineOwnerByServer.get(serverId)?.flushAllStreams();
    this.services.forgetRunningChildTools(serverId);
    forgetPrompts(serverId, connection);
  }

  async refreshAgentDirectory(
    input: AgentDirectoryRefreshInput,
  ): Promise<RefreshAgentDirectoryResult> {
    const directory = this.directorySyncByServer.get(input.serverId);
    if (!directory) throw new Error(`Unknown host runtime for serverId ${input.serverId}`);
    return directory.refreshAgents(input);
  }

  async refreshWorkspaceDirectory(input: { serverId: string; subscribe?: boolean }): Promise<void> {
    const directory = this.directorySyncByServer.get(input.serverId);
    if (!directory) throw new Error(`Unknown host runtime for serverId ${input.serverId}`);
    await directory.refreshWorkspaces({ subscribe: input.subscribe });
  }

  async refreshDirectories(serverId: string): Promise<void> {
    const directory = this.directorySyncByServer.get(serverId);
    if (!directory) throw new Error(`Unknown host runtime for serverId ${serverId}`);
    await directory.refreshDemand();
  }

  acquireDirectoryDemand(serverId: string): () => void {
    const directory = this.directorySyncByServer.get(serverId);
    if (!directory) return () => undefined;
    const source = {};
    directory.setDemand(source, true);
    return () => directory.setDemand(source, false);
  }

  async prepareAgentRoute(serverId: string, agentId: string): Promise<void> {
    const directory = this.directorySyncByServer.get(serverId);
    if (!directory) throw new Error(`Unknown host runtime for serverId ${serverId}`);
    await directory.prepareAgentRoute(agentId);
  }

  async prepareWorkspaceRoute(serverId: string, workspaceId: string): Promise<void> {
    const directory = this.directorySyncByServer.get(serverId);
    if (!directory) throw new Error(`Unknown host runtime for serverId ${serverId}`);
    await directory.prepareWorkspaceRoute(workspaceId);
  }

  async prepareAgentTimeline(serverId: string, agentId: string): Promise<void> {
    const replica = this.timelineReplicaByServer.get(serverId);
    if (!replica) throw new Error(`Unknown host runtime for serverId ${serverId}`);
    await replica.prepare(agentId);
  }

  fetchAgentTimeline(
    serverId: string,
    agentId: string,
    request: Parameters<AgentClient["fetchAgentTimeline"]>[1],
  ): Promise<Awaited<ReturnType<AgentClient["fetchAgentTimeline"]>>> {
    const directory = this.directorySyncByServer.get(serverId);
    if (!directory) throw new Error(`Unknown host runtime for serverId ${serverId}`);
    return directory.fetchTimeline(agentId, request);
  }

  getViewedTimelineOwner(serverId: string): ViewedTimelineOwner {
    const owner = this.viewedTimelineOwnerByServer.get(serverId);
    if (!owner) throw new Error(`Unknown host runtime for serverId ${serverId}`);
    return owner;
  }

  setViewedTimelineActive(serverId: string, active: boolean): void {
    this.viewedTimelineOwnerByServer.get(serverId)?.setActive(active);
  }

  applyAgentTimelineResponse(serverId: string, payload: TimelineResponsePayload): void {
    const replacements = this.timelineReplacementRequestsByServer.get(serverId);
    const owner = this.viewedTimelineOwnerByServer.get(serverId);
    if (!replacements || !owner) return;
    const accepted = consumeForcedTimelineTailReplacement(payload, replacements);
    if (!accepted) return;
    owner.applyTimelineResponse(accepted);
  }

  requestAgentTimelineReplacement(
    serverId: string,
    agentId: string,
    options?: { destructive?: boolean },
  ): Promise<Awaited<ReturnType<AgentClient["fetchAgentTimeline"]>>> {
    const replacements = this.timelineReplacementRequestsByServer.get(serverId);
    if (!replacements) {
      return Promise.reject(new Error(`Unknown host runtime for serverId ${serverId}`));
    }
    return requestTimelineReplacement(
      {
        fetchAgentTimeline: (requestedAgentId, request) =>
          this.fetchAgentTimeline(serverId, requestedAgentId, request),
      },
      agentId,
      replacements,
      options,
    );
  }

  enqueueAgentStreamEvent(serverId: string, agentId: string, event: AgentStreamReducerEvent): void {
    this.viewedTimelineOwnerByServer.get(serverId)?.enqueueStreamEvent(agentId, event);
  }

  flushAgentStream(serverId: string, agentId: string): void {
    this.viewedTimelineOwnerByServer.get(serverId)?.flushStreamAgent(agentId);
  }

  private installHostTimelineRuntime(serverId: string, directory: DirectorySync): void {
    const replica = createTimelineReplica({
      serverId,
      storage: this.replicaCache,
      prepareAgent: (agentId) => directory.prepareAgentRoute(agentId),
    });
    this.timelineReplicaByServer.set(serverId, replica);
    const replacements = new TimelineReplacementRequests();
    this.timelineReplacementRequestsByServer.set(serverId, replacements);
    const owner = createViewedTimelineOwner({
      serverId,
      replica,
      replaceDemandedAgentIds: (agentIds) => directory.setAgentRouteDemand(agentIds),
      drainQueuedAgentMessage: (agentId) => this.drainQueuedAgentMessage(serverId, agentId),
      ports: this.createViewedTimelinePorts(serverId, replacements),
    });
    this.viewedTimelineOwnerByServer.set(serverId, owner);
    useSessionStore.getState().setViewedTimelineSync(serverId, owner);
    this.syncViewedTimelineConnection(
      serverId,
      this.controllers.get(serverId)?.getSnapshot() ?? null,
    );
  }

  private disposeViewedTimelineOwner(serverId: string): void {
    const owner = this.viewedTimelineOwnerByServer.get(serverId);
    this.viewedTimelineOwnerByServer.delete(serverId);
    this.timelineReplacementRequestsByServer.delete(serverId);
    this.viewedTimelineConnectionByServer.delete(serverId);
    this.viewedTimelineConnectionListenersByServer.delete(serverId);
    owner?.dispose();
  }

  private createViewedTimelinePorts(
    serverId: string,
    replacements: TimelineReplacementRequests,
  ): ViewedTimelineOwnerPorts {
    return {
      subscribeConnected: (listener) => this.subscribeViewedTimelineConnection(serverId, listener),
      setSubscription: async (agentIds) => {
        const connection = this.getDaemonConnection(serverId);
        if (!connection) throw new Error(`Host ${serverId} is not connected`);
        await connection.agent.setAgentTimelineSubscription(agentIds);
      },
      readCursor: (agentId) => {
        const timeline = selectAgentTimelineState(
          useSessionStore.getState().sessions[serverId],
          agentId,
        );
        return timeline.status === "synced" && timeline.range
          ? { epoch: timeline.range.epoch, endSeq: timeline.range.endSeq }
          : undefined;
      },
      fetchPage: (agentId, request) =>
        this.fetchViewedTimelinePage(serverId, agentId, request, replacements),
      fetchLatestTail: (agentId) =>
        requestTimelineReplacement(
          {
            fetchAgentTimeline: (requestedAgentId, request) =>
              this.fetchAgentTimeline(serverId, requestedAgentId, request),
          },
          agentId,
          replacements,
        ),
      reportError: (error) => {
        console.warn("[Session] viewed timeline synchronization failed", { serverId, error });
      },
      schedule: (task, delayMs) => {
        const timeout = setTimeout(task, delayMs);
        return () => clearTimeout(timeout);
      },
    };
  }

  private subscribeViewedTimelineConnection(
    serverId: string,
    listener: (connected: boolean) => void,
  ): () => void {
    const listeners =
      this.viewedTimelineConnectionListenersByServer.get(serverId) ??
      new Set<(connected: boolean) => void>();
    listeners.add(listener);
    this.viewedTimelineConnectionListenersByServer.set(serverId, listeners);
    return () => {
      listeners.delete(listener);
      if (
        listeners.size === 0 &&
        this.viewedTimelineConnectionListenersByServer.get(serverId) === listeners
      ) {
        this.viewedTimelineConnectionListenersByServer.delete(serverId);
      }
    };
  }

  private syncViewedTimelineConnection(
    serverId: string,
    snapshot: HostRuntimeSnapshot | null,
  ): void {
    const listeners = this.viewedTimelineConnectionListenersByServer.get(serverId);
    if (!listeners || listeners.size === 0) return;
    const online =
      snapshot !== null &&
      snapshot.connectionStatus === "online" &&
      snapshot.daemonConnection !== null;
    const connection = snapshot?.daemonConnection ?? null;
    const connectionGeneration = snapshot?.connectionGeneration ?? 0;
    const previous = this.viewedTimelineConnectionByServer.get(serverId);
    if (
      previous &&
      previous.connection === connection &&
      previous.connectionGeneration === connectionGeneration &&
      previous.online === online
    ) {
      return;
    }
    if (previous?.connected) {
      for (const listener of listeners) listener(false);
    }
    if (online) {
      for (const listener of listeners) listener(true);
    }
    this.viewedTimelineConnectionByServer.set(serverId, {
      connection,
      connectionGeneration,
      online,
      connected: online,
    });
  }

  private async fetchViewedTimelinePage(
    serverId: string,
    agentId: string,
    request: Parameters<ViewedTimelineOwnerPorts["fetchPage"]>[1],
    replacements: TimelineReplacementRequests,
  ): ReturnType<ViewedTimelineOwnerPorts["fetchPage"]> {
    const session = useSessionStore.getState().sessions[serverId];
    const initKey = getInitKey(serverId, agentId);
    const shouldInitialize = selectAgentTimelineState(session, agentId).status !== "synced";
    const setAgentInitializing: SetAgentInitializing = (targetAgentId, initializing) => {
      useSessionStore.getState().setInitializingAgents(serverId, (previous) => {
        if (previous.get(targetAgentId) === initializing) return previous;
        const next = new Map(previous);
        next.set(targetAgentId, initializing);
        return next;
      });
    };
    if (shouldInitialize) {
      if (!getInitDeferred(initKey)) {
        const deferred = createInitDeferred(initKey, request.direction ?? "tail");
        void deferred.promise.catch(() => undefined);
      }
      refreshAgentInitializationTimeout({
        key: initKey,
        agentId,
        setAgentInitializing,
      });
      setAgentInitializing(agentId, true);
    }
    const fencedRequest = fenceTimelineRequest(replacements, agentId, request);
    const requestGeneration = replacements.generation(agentId);
    try {
      const page = await this.fetchAgentTimeline(serverId, agentId, fencedRequest);
      if (replacements.generation(agentId) !== requestGeneration) {
        return { ...page, hasNewer: false, endCursor: null };
      }
      if (shouldInitialize && getInitDeferred(initKey)) {
        refreshAgentInitializationTimeout({
          key: initKey,
          agentId,
          setAgentInitializing,
        });
      }
      return page;
    } catch (error) {
      if (fencedRequest.requestId) {
        replacements.forget(fencedRequest.requestId);
      }
      if (shouldInitialize) {
        setAgentInitializing(agentId, false);
        rejectInitDeferred(initKey, error instanceof Error ? error : new Error(String(error)));
      }
      throw error;
    }
  }

  private emit(serverId: string): void {
    this.version += 1;
    const listeners = this.serverListeners.get(serverId);
    if (!listeners) {
      for (const listener of this.globalListeners) {
        listener();
      }
      return;
    }
    for (const listener of listeners) {
      listener();
    }
    for (const listener of this.globalListeners) {
      listener();
    }
  }
}

let singletonHostRuntimeStore: HostRuntimeStore | null = null;
let hostRuntimeServicesFactory: (() => HostRuntimeServices) | null = null;
const HOST_RUNTIME_STORE_GLOBAL_KEY = "__byspaceHostRuntimeStore";

/** Installed by the app entrypoint before the first store lookup. */
export function configureHostRuntimeStoreServices(
  factory: (() => HostRuntimeServices) | null,
): void {
  hostRuntimeServicesFactory = factory;
}

export function getHostRuntimeStore(): HostRuntimeStore {
  if (singletonHostRuntimeStore) {
    return singletonHostRuntimeStore;
  }

  const existing = Reflect.get(globalThis, HOST_RUNTIME_STORE_GLOBAL_KEY);
  if (existing instanceof HostRuntimeStore) {
    singletonHostRuntimeStore = existing;
    return existing;
  }

  singletonHostRuntimeStore = new HostRuntimeStore(
    hostRuntimeServicesFactory ? { services: hostRuntimeServicesFactory() } : undefined,
  );
  Reflect.set(globalThis, HOST_RUNTIME_STORE_GLOBAL_KEY, singletonHostRuntimeStore);
  return singletonHostRuntimeStore;
}

export function getHostRuntimeConnectionStatusSince(serverId: string): number | null {
  return getHostRuntimeStore().getConnectionStatusSince(serverId);
}

export function useHostRuntimeSnapshot(serverId: string): HostRuntimeSnapshot | null {
  const store = getHostRuntimeStore();
  return useSyncExternalStore(
    (onStoreChange) => store.subscribe(serverId, onStoreChange),
    () => store.getSnapshot(serverId),
    () => store.getSnapshot(serverId),
  );
}

export function useHostRuntimeConnection(serverId: string): DaemonConnection | null {
  const store = getHostRuntimeStore();
  return useSyncExternalStore(
    (onStoreChange) => store.subscribe(serverId, onStoreChange),
    () => store.getSnapshot(serverId)?.daemonConnection ?? null,
    () => store.getSnapshot(serverId)?.daemonConnection ?? null,
  );
}

export function useHostRuntimeHelloRejection(serverId: string): DaemonHelloRejection | null {
  const store = getHostRuntimeStore();
  return useSyncExternalStore(
    (onStoreChange) => store.subscribe(serverId, onStoreChange),
    () => store.getSnapshot(serverId)?.helloRejection ?? null,
    () => store.getSnapshot(serverId)?.helloRejection ?? null,
  );
}

export function useHostRuntimeIsConnected(serverId: string): boolean {
  const store = getHostRuntimeStore();
  return useSyncExternalStore(
    (onStoreChange) => store.subscribe(serverId, onStoreChange),
    () => isHostRuntimeConnected(store.getSnapshot(serverId)),
    () => isHostRuntimeConnected(store.getSnapshot(serverId)),
  );
}

export function useHostRuntimeConnectionEpoch(serverId: string): number {
  const store = getHostRuntimeStore();
  return useSyncExternalStore(
    (onStoreChange) => store.subscribe(serverId, onStoreChange),
    () => store.getSnapshot(serverId)?.connectionEpoch ?? 0,
    () => store.getSnapshot(serverId)?.connectionEpoch ?? 0,
  );
}

export function useHostRuntimeConnectionStatus(serverId: string): HostRuntimeConnectionStatus {
  const store = getHostRuntimeStore();
  return useSyncExternalStore(
    (onStoreChange) => store.subscribe(serverId, onStoreChange),
    () => store.getSnapshot(serverId)?.connectionStatus ?? "connecting",
    () => store.getSnapshot(serverId)?.connectionStatus ?? "connecting",
  );
}

/**
 * Whether each host has a connection attached, as a key-friendly string.
 *
 * The runtime publishes a host's connection status and its connection in separate
 * ticks, so "online" can be observable before the connection lands in the snapshot.
 * Aggregates that build their query key from connection status alone cannot see
 * that second tick, so a fetch that ran during the gap stays cached and never
 * refetches (issue 076). Include this in the key to make the gap a distinct key.
 */
export function useHostRuntimeConnectionReadyKey(serverIds: readonly string[]): string {
  const store = getHostRuntimeStore();
  const version = useSyncExternalStore(
    (onStoreChange) => store.subscribeAll(onStoreChange),
    () => store.getVersion(),
    () => store.getVersion(),
  );

  // `version` is the reactivity trigger: the store exposes no observable
  // snapshot object, so every read is re-done on each tick.
  const readyStates = serverIds.map((serverId) =>
    store.getDaemonConnection(serverId) ? "1" : "0",
  );
  void version;
  return readyStates.join("|");
}

export function useHostRuntimeConnectionStatuses(
  serverIds: readonly string[],
): ReadonlyMap<string, HostRuntimeConnectionStatus> {
  const store = getHostRuntimeStore();
  const readStatuses = useShallow((ids: readonly string[]) => {
    const statuses = new Map<string, HostRuntimeConnectionStatus>();
    for (const id of ids) statuses.set(id, store.getSnapshot(id)?.connectionStatus ?? "connecting");
    return statuses;
  });
  const subscribe = useCallback(
    (notify: () => void) => {
      const releases = serverIds.map((id) => {
        let previous = store.getSnapshot(id)?.connectionStatus;
        return store.subscribe(id, () => {
          const status = store.getSnapshot(id)?.connectionStatus;
          if (previous === status) return;
          previous = status;
          notify();
        });
      });
      return () => releases.forEach((release) => release());
    },
    [store, serverIds],
  );
  function getStatuses() {
    return readStatuses(serverIds);
  }
  return useSyncExternalStore(subscribe, getStatuses, getStatuses);
}

export function useHostRuntimeLastError(serverId: string): string | null {
  const store = getHostRuntimeStore();
  return useSyncExternalStore(
    (onStoreChange) => store.subscribe(serverId, onStoreChange),
    () => store.getSnapshot(serverId)?.lastError ?? null,
    () => store.getSnapshot(serverId)?.lastError ?? null,
  );
}

export function useHosts(): HostProfile[] {
  const store = getHostRuntimeStore();
  return useSyncExternalStore(
    (onStoreChange) => store.subscribeHostList(onStoreChange),
    () => store.getHosts(),
    () => store.getHosts(),
  );
}

export function useHostRegistryStatus(): HostRegistryStatus {
  const store = getHostRuntimeStore();
  return useSyncExternalStore(
    (onStoreChange) => store.subscribeHostList(onStoreChange),
    () => store.getHostRegistryStatus(),
    () => store.getHostRegistryStatus(),
  );
}

export function useHostRegistryLoaded(): boolean {
  const store = getHostRuntimeStore();
  return useSyncExternalStore(
    (onStoreChange) => store.subscribeHostList(onStoreChange),
    () => store.isHostRegistryLoaded(),
    () => store.isHostRegistryLoaded(),
  );
}

export interface HostMutations {
  upsertDirectConnection: (input: {
    serverId: string;
    endpoint: string;
    useTls?: boolean;
    password?: string;
    label?: string;
  }) => Promise<HostProfile>;
  probeAndUpsertDirectConnection: (input: {
    endpoint: string;
    useTls?: boolean;
    password?: string;
    invite?: string;
    label?: string;
  }) => Promise<{ profile: HostProfile; serverId: string; hostname: string | null }>;
  probeAndUpsertConnection: (input: {
    connection: HostConnection;
    password?: string;
    label?: string;
    timeoutMs?: number;
  }) => Promise<{ profile: HostProfile; serverId: string; hostname: string | null }>;
  upsertRelayConnection: (input: {
    serverId: string;
    relayEndpoint: string;
    useTls?: boolean;
    daemonPublicKeyB64: string;
    routeId?: string;
    minimumSecurityMode?: "protected";
    hostLabel?: string;
    relayRouteLabel?: string;
    password?: string;
  }) => Promise<HostProfile>;
  upsertConnectionFromOffer: (
    offer: ConnectionOffer,
    label?: string,
    password?: string,
  ) => Promise<HostProfile>;
  upsertConnectionFromOfferUrl: (
    offerUrlOrFragment: string,
    label?: string,
    password?: string,
  ) => Promise<HostProfile>;
  submitHostPassword: (serverId: string, password: string) => Promise<HostPasswordSubmissionResult>;
  setHostPassword: (serverId: string, password: string | null) => Promise<void>;
  confirmHostLink: (offer: ConnectionOffer) => Promise<boolean>;
  renameHost: (serverId: string, label: string) => Promise<void>;
  setHostColor: (serverId: string, color: HostColor) => Promise<void>;
  setHostIcon: (serverId: string, icon: HostIcon | null) => Promise<void>;
  setHostBadgeDisplay: (serverId: string, badgeDisplay: HostBadgeDisplay) => Promise<void>;
  removeHost: (serverId: string) => Promise<void>;
  reorderConnections: (serverId: string, connectionIds: string[]) => Promise<void>;
  removeConnection: (serverId: string, connectionId: string) => Promise<void>;
  setPinnedConnection: (serverId: string, connectionId: string | null) => Promise<void>;
}

export function useHostMutations(): HostMutations {
  const store = getHostRuntimeStore();
  return useMemo(
    () => ({
      upsertDirectConnection: (input) => store.upsertDirectConnection(input),
      probeAndUpsertDirectConnection: (input) => store.probeAndUpsertDirectConnection(input),
      probeAndUpsertConnection: (input) => store.probeAndUpsertConnection(input),
      upsertRelayConnection: (input) => store.upsertRelayConnection(input),
      upsertConnectionFromOffer: (offer, label, password) =>
        store.upsertConnectionFromOffer(offer, label, password),
      upsertConnectionFromOfferUrl: (url, label, password) =>
        store.upsertConnectionFromOfferUrl(url, label, password),
      submitHostPassword: (serverId, password) => store.submitHostPassword(serverId, password),
      setHostPassword: (serverId, password) => store.setHostPassword(serverId, password),
      confirmHostLink: (offer) => store.confirmLink(offer),
      renameHost: (serverId, label) => store.renameHost(serverId, label),
      setHostColor: (serverId, color) => store.setHostColor(serverId, color),
      setHostIcon: (serverId, icon) => store.setHostIcon(serverId, icon),
      setHostBadgeDisplay: (serverId, badgeDisplay) =>
        store.setHostBadgeDisplay(serverId, badgeDisplay),
      removeHost: (serverId) => store.removeHost(serverId),
      reorderConnections: (serverId, connectionIds) =>
        store.reorderConnections(serverId, connectionIds),
      removeConnection: (serverId, connectionId) => store.removeConnection(serverId, connectionId),
      setPinnedConnection: (serverId, connectionId) =>
        store.setPinnedConnection(serverId, connectionId),
    }),
    [store],
  );
}
