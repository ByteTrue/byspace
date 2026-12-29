import { afterEach, describe, expect, it, vi } from "vitest";
import { bindHostRuntimeAppState } from "@/navigation/host-runtime-bootstrap";
import {
  DaemonConnection,
  type AgentClient,
  type ConnectionState,
  type DaemonEventHandler,
  type FetchAgentsEntry,
  type FetchAgentsOptions,
  type HostClient,
  type McpClient,
  type WorkspaceGitClient,
} from "@/daemon/daemon-connection";
import type { ServerInfoStatusPayload } from "@/protocol/server-info";
import { DaemonConnectionTestError } from "@/utils/test-daemon-connection";
import type { ConnectionOffer } from "@/protocol/connection-offer";
import type { SessionOutboundMessage } from "@/protocol/messages";
import type { AgentPermissionRequest } from "@/protocol/agent-types";
import type { HostConnection, HostProfile } from "@/types/host-connection";
import { defaultHostAppearance } from "@/hosts/appearance";
import { selectAgentTimelineState, useSessionStore, type Agent } from "@/stores/session-store";
import { normalizeAgentSnapshot } from "@/utils/agent-snapshots";
import { acceptHostKey, judgeHostKey } from "./host-keys";
import { isAgentArchiving, setAgentArchiving } from "@/hooks/use-archive-agent";
import { queryClient } from "@/data/query-client";
import { createAppHostRuntimeServices } from "@/app/host-runtime-services";
import {
  connectionUsableOnThisMachine,
  HostRuntimeController,
  HostRuntimeStore,
  readInitialDaemonConnectionHint,
  type HostRuntimeControllerDeps,
  type HostRuntimeStorage,
} from "./host-runtime";
import type { ReplicaRow, ReplicaRowStore } from "./replica-cache/row-store";
import type { AppStateStatus } from "@/platform/app-state";

class FakeDaemonConnection extends DaemonConnection {
  private state: ConnectionState = { status: "idle" };
  private listeners = new Set<(status: ConnectionState) => void>();
  private error: string | null = null;
  private heartbeatRttMs: number | null = null;
  private latencyMeasurementFailure: Error | null = null;
  private latencyMeasurementsRequested: Array<{ timeoutMs?: number }> = [];
  public connectCalls = 0;
  public ensureConnectedCalls = 0;
  public reconnectEnabledChanges: boolean[] = [];
  public retryScheduled = false;
  override get hasScheduledReconnect(): boolean {
    return this.retryScheduled;
  }
  public fetchAgentsCalls: FetchAgentsOptions[] = [];
  public fetchAgentsResponses: Array<
    Awaited<ReturnType<AgentClient["fetchAgents"]>> | ReturnType<AgentClient["fetchAgents"]>
  > = [];
  public timelineSubscriptions: string[][] = [];
  public fetchAgentTimelineCalls: Array<{
    agentId: string;
    request: Parameters<AgentClient["fetchAgentTimeline"]>[1];
  }> = [];
  public sentAgentMessages: Array<Parameters<AgentClient["sendAgentMessage"]>> = [];
  public sendAgentMessageFailures: Error[] = [];
  public sendAgentMessageResponses: Promise<void>[] = [];
  public serverInfo: ServerInfoStatusPayload | null = null;
  private messageHandlers = new Map<
    SessionOutboundMessage["type"],
    Set<(message: SessionOutboundMessage) => void>
  >();
  private fetchWaiters = new Set<() => void>();
  private agentListenerWaiters = new Set<() => void>();
  private sentMessageWaiters = new Set<() => void>();

  constructor() {
    super({ url: "ws://127.0.0.1:1", connectionId: "host-runtime-test" });
  }

  override on<TType extends SessionOutboundMessage["type"]>(
    type: TType,
    listener: (message: Extract<SessionOutboundMessage, { type: TType }>) => void,
  ): () => void;
  override on(handler: DaemonEventHandler): () => void;
  override on(
    arg1: SessionOutboundMessage["type"] | DaemonEventHandler,
    arg2?: (message: SessionOutboundMessage) => void,
  ): () => void {
    if (typeof arg1 === "function") {
      return super.on(arg1);
    }
    const handlers = this.messageHandlers.get(arg1) ?? new Set();
    const listener = arg2!;
    const registered: (message: SessionOutboundMessage) => void = (message) => {
      if (message.type === arg1) listener(message);
    };
    handlers.add(registered);
    this.messageHandlers.set(arg1, handlers);
    if (arg1 === "agent_update") {
      for (const waiter of this.agentListenerWaiters) waiter();
    }
    return () => {
      handlers.delete(registered);
      if (handlers.size === 0) this.messageHandlers.delete(arg1);
    };
  }

  async waitForAgentUpdates(): Promise<void> {
    if ((this.messageHandlers.get("agent_update")?.size ?? 0) > 0) return;
    await new Promise<void>((resolve) => {
      const waiter = () => {
        if ((this.messageHandlers.get("agent_update")?.size ?? 0) === 0) return;
        this.agentListenerWaiters.delete(waiter);
        resolve();
      };
      this.agentListenerWaiters.add(waiter);
    });
  }

  agentUpdate(payload: Extract<SessionOutboundMessage, { type: "agent_update" }>["payload"]): void {
    const message: Extract<SessionOutboundMessage, { type: "agent_update" }> = {
      type: "agent_update",
      payload,
    };
    for (const listener of this.messageHandlers.get("agent_update") ?? []) {
      listener(message);
    }
  }

  override async connect(): Promise<void> {
    this.connectCalls += 1;
    this.setConnectionState({ status: "connected" });
  }

  override async close(): Promise<void> {
    this.setConnectionState({ status: "disconnected", reason: "connection_closed" });
  }

  async sendAgentMessage(
    ...args: Parameters<AgentClient["sendAgentMessage"]>
  ): ReturnType<AgentClient["sendAgentMessage"]> {
    this.sentAgentMessages.push(args);
    for (const waiter of this.sentMessageWaiters) waiter();
    const response = this.sendAgentMessageResponses.shift();
    if (response) await response;
    const failure = this.sendAgentMessageFailures.shift();
    if (failure) throw failure;
  }

  async waitForSentMessages(count: number): Promise<void> {
    if (this.sentAgentMessages.length >= count) return;
    await new Promise<void>((resolve) => {
      const waiter = () => {
        if (this.sentAgentMessages.length < count) return;
        this.sentMessageWaiters.delete(waiter);
        resolve();
      };
      this.sentMessageWaiters.add(waiter);
    });
  }

  override ensureConnected(options?: { verifyLiveness?: boolean }): void {
    void options;
    this.ensureConnectedCalls += 1;
    if (this.state.status !== "connected") {
      this.setConnectionState({ status: "connected" });
    }
  }

  override getConnectionState(): ConnectionState {
    return this.state;
  }

  override get isConnected(): boolean {
    return this.state.status === "connected";
  }

  override get isConnecting(): boolean {
    return this.state.status === "connecting";
  }

  getLastServerInfoMessage(): ServerInfoStatusPayload | null {
    return this.serverInfo;
  }

  override get mcp(): McpClient {
    return {
      ...super.mcp,
      getLastServerInfoMessage: () => this.getLastServerInfoMessage(),
    };
  }

  override get host(): HostClient {
    return {
      ...super.host,
      on: this.on.bind(this),
      subscribeConnectionStatus: (listener) => this.subscribeConnectionStatus(listener),
    };
  }

  override get agent(): AgentClient {
    return {
      ...super.agent,
      fetchAgents: (options?: FetchAgentsOptions) => this.fetchAgents(options),
      fetchAgentTimeline: (
        agentId: string,
        request?: Parameters<AgentClient["fetchAgentTimeline"]>[1],
      ) => this.fetchAgentTimeline(agentId, request),
      setAgentTimelineSubscription: (agentIds: string[]) =>
        this.setAgentTimelineSubscription(agentIds),
      sendAgentMessage: (...args: Parameters<AgentClient["sendAgentMessage"]>) =>
        this.sendAgentMessage(...args),
    };
  }

  async setAgentTimelineSubscription(agentIds: string[]): Promise<void> {
    this.timelineSubscriptions.push([...agentIds]);
  }

  async fetchAgentTimeline(
    agentId: string,
    request?: Parameters<AgentClient["fetchAgentTimeline"]>[1],
  ): Promise<Awaited<ReturnType<AgentClient["fetchAgentTimeline"]>>> {
    this.fetchAgentTimelineCalls.push({ agentId, request });
    return {
      requestId: request?.requestId ?? "timeline",
      agentId,
      agent: null,
      direction: request?.direction ?? "tail",
      projection: "projected",
      epoch: "epoch-1",
      reset: false,
      staleCursor: false,
      gap: false,
      window: { minSeq: 0, maxSeq: 0, nextSeq: 1 },
      startCursor: null,
      endCursor: null,
      hasOlder: false,
      hasNewer: false,
      entries: [],
      error: null,
    };
  }

  override get workspaceGit(): WorkspaceGitClient {
    return {
      ...super.workspaceGit,
      fetchWorkspaces: async () => ({
        requestId: "workspaces",
        entries: [],
        emptyProjects: [],
        pageInfo: { hasMore: false, nextCursor: null, prevCursor: null },
      }),
      listProjects: async () => ({ requestId: "projects", projects: [] }),
      listWorkspaceLabels: async () => ({
        requestId: "labels",
        labels: [],
        sync: { mode: "snapshot", generation: "labels-test", headSeq: 0, removals: [] },
      }),
    };
  }

  override subscribeRawMessages(): () => void {
    return () => {};
  }

  override subscribeConnectionStatus(listener: (status: ConnectionState) => void): () => void {
    this.listeners.add(listener);
    listener(this.state);
    return () => {
      this.listeners.delete(listener);
    };
  }

  override get lastError(): string | null {
    return this.error;
  }

  async fetchAgents(
    options?: FetchAgentsOptions,
  ): Promise<Awaited<ReturnType<AgentClient["fetchAgents"]>>> {
    this.fetchAgentsCalls.push(options ?? {});
    for (const waiter of this.fetchWaiters) waiter();
    const queued = this.fetchAgentsResponses.shift();
    if (queued) {
      return await queued;
    }
    return makeFetchAgentsPayload({
      entries: [],
      subscriptionId: options?.subscribe?.subscriptionId ?? undefined,
    });
  }

  async waitForFetches(count: number): Promise<void> {
    if (this.fetchAgentsCalls.length >= count) return;
    await new Promise<void>((resolve) => {
      const waiter = () => {
        if (this.fetchAgentsCalls.length < count) return;
        this.fetchWaiters.delete(waiter);
        resolve();
      };
      this.fetchWaiters.add(waiter);
    });
  }

  override async ping(): Promise<{
    requestId: string;
    connectionSentAt: number;
    serverReceivedAt: number;
    serverSentAt: number;
    rttMs: number;
  }> {
    return {
      requestId: "ping",
      connectionSentAt: 0,
      serverReceivedAt: 0,
      serverSentAt: 0,
      rttMs: 0,
    };
  }

  override async measureLatency(params?: { timeoutMs?: number }): Promise<number> {
    this.latencyMeasurementsRequested.push(params ?? {});
    if (this.latencyMeasurementFailure) {
      throw this.latencyMeasurementFailure;
    }
    const result = await this.ping();
    return result.rttMs;
  }

  override setReconnectEnabled(enabled: boolean): void {
    this.reconnectEnabledChanges.push(enabled);
  }

  override getLastLivenessRttMs(): number | null {
    return this.heartbeatRttMs;
  }

  heartbeatReportsRtt(rttMs: number | null): void {
    this.heartbeatRttMs = rttMs;
  }

  latencyMeasurementsFailWith(message: string): void {
    this.latencyMeasurementFailure = new Error(message);
  }

  latencyMeasurements(): Array<{ timeoutMs?: number }> {
    return this.latencyMeasurementsRequested;
  }

  clearLatencyMeasurements(): void {
    this.latencyMeasurementsRequested = [];
  }

  isDisposed(): boolean {
    return this.state.status === "disconnected" && this.state.reason === "connection_closed";
  }

  setConnectionState(next: ConnectionState): void {
    this.state = next;
    if (next.status === "disconnected") {
      this.error = next.reason ?? this.error;
    }
    for (const listener of this.listeners) {
      listener(next);
    }
  }
}

class QueueConnection extends DaemonConnection {
  constructor(private readonly peer: FakeDaemonConnection) {
    super({ url: "ws://127.0.0.1:1", connectionId: "queue-test" });
  }

  override get agent(): AgentClient {
    return {
      ...super.agent,
      sendAgentMessage: (...args) => this.peer.sendAgentMessage(...args),
    };
  }
}

afterEach(() => {
  vi.useRealTimers();
  delete (globalThis as Record<string, unknown>).__BYSPACE_INITIAL_DAEMON_CONNECTION__;
  delete (globalThis as { window?: unknown }).window;
});

function useHostRuntimeClock(): void {
  vi.useFakeTimers({
    toFake: ["Date", "setTimeout", "clearTimeout", "setInterval", "clearInterval", "performance"],
  });
}

function pong(rttMs: number) {
  return {
    requestId: "ping",
    connectionSentAt: 0,
    serverReceivedAt: 0,
    serverSentAt: 0,
    rttMs,
  };
}

function expectFakeConnection(
  connection: DaemonConnection | null | undefined,
): FakeDaemonConnection {
  if (!(connection instanceof FakeDaemonConnection)) {
    throw new Error("Expected a FakeDaemonConnection");
  }
  return connection;
}

function makeFetchAgentsPayload(input: {
  entries: FetchAgentsEntry[];
  hasMore?: boolean;
  nextCursor?: string | null;
  subscriptionId?: string;
}): Awaited<ReturnType<AgentClient["fetchAgents"]>> {
  return {
    entries: input.entries,
    pageInfo: {
      nextCursor: input.nextCursor ?? null,
      prevCursor: null,
      hasMore: input.hasMore ?? false,
    } as Awaited<ReturnType<AgentClient["fetchAgents"]>>["pageInfo"],
    ...(input.subscriptionId ? { subscriptionId: input.subscriptionId } : {}),
    requestId: "req_test",
  };
}

class Deferred<T> {
  readonly promise: Promise<T>;
  private resolvePromise!: (value: T) => void;
  private rejectPromise!: (error: Error) => void;

  constructor() {
    this.promise = new Promise((resolve, reject) => {
      this.resolvePromise = resolve;
      this.rejectPromise = reject;
    });
  }

  resolve(value: T): void {
    this.resolvePromise(value);
  }

  reject(error: Error): void {
    this.rejectPromise(error);
  }
}

async function waitForHostOnline(store: HostRuntimeStore, serverId: string): Promise<void> {
  if (store.getSnapshot(serverId)?.connectionStatus === "online") return;
  await new Promise<void>((resolve) => {
    const unsubscribe = store.subscribe(serverId, () => {
      if (store.getSnapshot(serverId)?.connectionStatus !== "online") return;
      unsubscribe();
      resolve();
    });
  });
}

function makeFetchAgentsEntry(input: {
  id: string;
  cwd: string;
  updatedAt: string;
  title?: string | null;
  requiresAttention?: boolean;
  attentionReason?: "permission" | "error" | null;
  archivedAt?: string | null;
}): FetchAgentsEntry {
  return {
    agent: {
      id: input.id,
      provider: "codex",
      status: "idle",
      createdAt: input.updatedAt,
      updatedAt: input.updatedAt,
      lastUserMessageAt: null,
      lastError: undefined,
      runtimeInfo: {
        provider: "codex",
        sessionId: null,
      },
      capabilities: {
        supportsStreaming: true,
        supportsSessionPersistence: true,
        supportsDynamicModes: true,
        supportsMcpServers: true,
        supportsReasoningStream: true,
        supportsToolInvocations: true,
        supportsRewindConversation: false,
        supportsRewindFiles: false,
        supportsRewindBoth: false,
      },
      currentModeId: null,
      availableModes: [],
      pendingPermissions: [],
      persistence: null,
      title: input.title ?? null,
      cwd: input.cwd,
      model: null,
      thinkingOptionId: null,
      requiresAttention: input.requiresAttention ?? false,
      attentionReason: input.attentionReason ?? null,
      attentionTimestamp: input.requiresAttention && input.attentionReason ? input.updatedAt : null,
      archivedAt: input.archivedAt ?? null,
      labels: {},
    },
    project: {
      projectKey: input.cwd,
      projectName: "workspace",
      checkout: {
        cwd: input.cwd,
        isGit: false,
        currentBranch: null,
        remoteUrl: null,
        worktreeRoot: null,
        isBySpaceOwnedWorktree: false,
        mainRepoRoot: null,
      },
    },
  };
}

function replicaAgent(snapshot: FetchAgentsEntry["agent"], serverId: string): Agent {
  return { ...normalizeAgentSnapshot(snapshot, serverId), projectPlacement: null };
}

function agentPermission(id: string): AgentPermissionRequest {
  return { id, provider: "codex", name: id, kind: "tool", title: id };
}

function makeHost(input?: Partial<HostProfile>): HostProfile {
  const direct: HostConnection = {
    id: "direct:lan:6767",
    type: "directTcp",
    endpoint: "lan:6767",
  };
  const relay: HostConnection = {
    id: "relay:relay.byspace.cc.cd:443",
    type: "relay",
    relayEndpoint: "relay.byspace.cc.cd:443",
    daemonPublicKeyB64: "pk_test",
  };

  return {
    serverId: input?.serverId ?? "srv_test",
    label: input?.label ?? "test host",
    appearance: input?.appearance ?? defaultHostAppearance(),
    lifecycle: input?.lifecycle ?? {},
    connections: input?.connections ?? [direct, relay],
    pinnedConnectionId: input?.pinnedConnectionId ?? null,
    createdAt: input?.createdAt ?? new Date(0).toISOString(),
    updatedAt: input?.updatedAt ?? new Date(0).toISOString(),
  };
}

function makeOffer(input?: Partial<ConnectionOffer>): ConnectionOffer {
  return {
    v: 2,
    serverId: input?.serverId ?? "srv_offer",
    daemonPublicKeyB64: input?.daemonPublicKeyB64 ?? "pk_test_offer",
    relay: {
      endpoint: input?.relay?.endpoint ?? "relay.byspace.cc.cd:443",
      useTls: input?.relay?.useTls ?? false,
    },
  };
}

function makeDeps(
  latencyByConnectionId: Record<string, number | Error>,
  createdConnections: FakeDaemonConnection[],
): HostRuntimeControllerDeps {
  return {
    createConnection: () => {
      const connection = new FakeDaemonConnection();
      createdConnections.push(connection);
      return connection;
    },
    connectToDaemon: async ({ host, connection }) => {
      const readLatency = (): number => {
        const value = latencyByConnectionId[connection.id];
        if (value instanceof Error) {
          throw value;
        }
        if (typeof value !== "number") {
          throw new Error(`missing latency for ${connection.id}`);
        }
        return value;
      };
      readLatency();
      const daemonConnection = new FakeDaemonConnection();
      daemonConnection.connectCalls = 1;
      daemonConnection.setConnectionState({ status: "connected" });
      daemonConnection.ping = async () => pong(readLatency());
      createdConnections.push(daemonConnection);
      return {
        connection: daemonConnection,
        serverId: host.serverId,
        hostname: host.label ?? null,
      };
    },
    getConnectionId: async () => "cid_test_runtime",
  };
}

function createDeferred<T>() {
  let resolve: ((value: T | PromiseLike<T>) => void) | null = null;
  let reject: ((reason?: unknown) => void) | null = null;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return {
    promise,
    resolve: (value: T | PromiseLike<T>) => resolve?.(value),
    reject: (reason?: unknown) => reject?.(reason),
  };
}

function makeConnectedProbeConnection(latencyMs: number): FakeDaemonConnection {
  const connection = new FakeDaemonConnection();
  connection.connectCalls = 1;
  connection.setConnectionState({ status: "connected" });
  connection.ping = async () => pong(latencyMs);
  return connection;
}

function connectedProbeDaemonConnection(
  connectionOrLatency: number | FakeDaemonConnection,
): FakeDaemonConnection {
  const connection =
    typeof connectionOrLatency === "number"
      ? makeConnectedProbeConnection(connectionOrLatency)
      : connectionOrLatency;
  return connection;
}

function createMemoryHostRuntimeStorage(entries: Record<string, string> = {}): HostRuntimeStorage {
  const values = new Map(Object.entries(entries));
  return {
    getItem: async (key) => values.get(key) ?? null,
    setItem: async (key, value) => {
      values.set(key, value);
    },
    removeItem: async (key) => {
      values.delete(key);
    },
  };
}

function createMemoryReplicaRowStore(): ReplicaRowStore {
  const rows = new Map<string, ReplicaRow>();
  const keyOf = (row: Pick<ReplicaRow, "serverId" | "kind" | "id">) =>
    `${row.serverId}:${row.kind}:${row.id}`;
  return {
    open: async () => undefined,
    read: async (serverId, kinds, ids) => {
      const acceptedKinds = new Set(kinds);
      const acceptedIds = ids ? new Set(ids) : null;
      return [...rows.values()].filter(
        (row) =>
          row.serverId === serverId &&
          acceptedKinds.has(row.kind) &&
          (!acceptedIds || acceptedIds.has(row.id)),
      );
    },
    readAll: async () => {
      const hosts = new Map<string, ReplicaRow[]>();
      for (const row of rows.values()) {
        const hostRows = hosts.get(row.serverId) ?? [];
        hostRows.push(row);
        hosts.set(row.serverId, hostRows);
      }
      return [...hosts].map(([serverId, hostRows]) => ({ serverId, rows: hostRows }));
    },
    apply: async (changes) => {
      for (const key of changes.deletes) rows.delete(keyOf(key));
      for (const row of changes.upserts) rows.set(keyOf(row), row);
    },
    deleteHost: async (serverId) => {
      for (const [key, row] of rows) if (row.serverId === serverId) rows.delete(key);
    },
    renameHost: async (oldServerId, newServerId) => {
      for (const [key, row] of rows) {
        if (row.serverId !== oldServerId) continue;
        rows.delete(key);
        const renamed = { ...row, serverId: newServerId };
        rows.set(keyOf(renamed), renamed);
      }
    },
    clear: async () => rows.clear(),
  };
}

function createAppearanceStore(storage: HostRuntimeStorage): HostRuntimeStore {
  return new HostRuntimeStore({
    services: createAppHostRuntimeServices(),
    storage,
    deps: {
      createConnection: () => {
        throw new Error("createConnection should not be called");
      },
      connectToDaemon: async () => {
        throw new Error("connectToDaemon should not be called");
      },
      getConnectionId: async () => "cid_test_appearance",
    },
  });
}

function onceHostListMatches(store: HostRuntimeStore, predicate: () => boolean): Promise<void> {
  if (predicate()) {
    return Promise.resolve();
  }
  return new Promise((resolve) => {
    let unsubscribe = (): void => {};
    unsubscribe = store.subscribeHostList(() => {
      if (!predicate()) {
        return;
      }
      unsubscribe();
      resolve();
    });
  });
}

class BrowserConnectionLifecycle {
  public active: Array<{ serverId: string; connectionId: string }> = [];

  mount(input: {
    connection: DaemonConnection;
    host: HostProfile;
    hostConnection: HostConnection;
  }): () => void {
    const entry = { serverId: input.host.serverId, connectionId: input.hostConnection.id };
    this.active.push(entry);
    return () => {
      this.active = this.active.filter((current) => current !== entry);
    };
  }
}

describe("HostRuntimeController", () => {
  it("replaces the active relay connection when re-pairing changes the daemon public key", async () => {
    const oldRelay: HostConnection = {
      id: "relay:wss:relay.byspace.cc.cd:443",
      type: "relay",
      relayEndpoint: "relay.byspace.cc.cd:443",
      useTls: true,
      daemonPublicKeyB64: "pk_old",
    };
    const newRelay: HostConnection = {
      ...oldRelay,
      daemonPublicKeyB64: "pk_new",
    };
    const createdConnections: Array<{
      daemonConnection: FakeDaemonConnection;
      connection: HostConnection;
    }> = [];
    const controller = new HostRuntimeController({
      host: makeHost({
        connections: [oldRelay],
      }),
      deps: {
        createConnection: ({ connection }) => {
          const daemonConnection = new FakeDaemonConnection();
          createdConnections.push({ daemonConnection, connection });
          return daemonConnection;
        },
        connectToDaemon: async ({ host, connection }) => ({
          connection: makeConnectedProbeConnection(5),
          serverId: host.serverId,
          hostname: connection.id,
        }),
        getConnectionId: async () => "cid_test_runtime",
        // The re-pair changes the host key, which the guard blocks until the user accepts it.
        confirmKeyChange: async () => true,
      },
    });

    await controller.activateConnection({ connectionId: oldRelay.id });
    expect(controller.getSnapshot().daemonConnection).toBe(createdConnections[0]?.daemonConnection);

    await controller.updateHost(
      makeHost({
        connections: [newRelay],
      }),
    );

    expect(createdConnections.map((entry) => entry.connection)).toEqual([oldRelay, newRelay]);
    expect(createdConnections[0]?.daemonConnection.isDisposed()).toBe(true);
    expect(controller.getSnapshot().daemonConnection).toBe(createdConnections[1]?.daemonConnection);
  });

  it("keeps known hosts in connecting when a created connection reports idle during connect", async () => {
    const host = makeHost({
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const idleConnection = new FakeDaemonConnection();
    const deps: HostRuntimeControllerDeps = {
      createConnection: () => idleConnection,
      connectToDaemon: async () => {
        throw new Error("probe unavailable");
      },
      getConnectionId: async () => "cid_test_runtime",
    };
    const controller = new HostRuntimeController({
      host,
      deps,
    });

    idleConnection.connect = async () => {
      idleConnection.connectCalls += 1;
      // Intentionally do not emit a connected state; stay in idle.
    };

    await controller.activateConnection({ connectionId: "direct:lan:6767" });

    expect(controller.getSnapshot().activeConnectionId).toBe("direct:lan:6767");
    expect(controller.getSnapshot().connectionStatus).toBe("connecting");
    expect(controller.getSnapshot().agentDirectoryStatus).toBe("initial_loading");
  });

  it("passes the resolved connection id into created active connections", async () => {
    const host = makeHost({
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const seenConnectionIds: string[] = [];
    const fakeConnection = new FakeDaemonConnection();
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: ({ connectionId }) => {
          seenConnectionIds.push(connectionId);
          return fakeConnection;
        },
        connectToDaemon: async () => {
          throw new Error("probe unavailable");
        },
        getConnectionId: async () => "cid_runtime_stable",
      },
    });

    await controller.activateConnection({ connectionId: "direct:lan:6767" });

    expect(seenConnectionIds).toEqual(["cid_runtime_stable"]);
    expect(controller.getSnapshot().connectionStatus).toBe("online");
  });

  it("keeps the browser connection lifecycle tied to the active host runtime connection", async () => {
    const host = makeHost({});
    const fakeConnection = makeConnectedProbeConnection(12);
    const lifecycle = new BrowserConnectionLifecycle();
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host: hostProfile, connection }) => ({
          connection: connectedProbeDaemonConnection(10),
          serverId: hostProfile.serverId,
          hostname: connection.id,
        }),
        getConnectionId: async () => "cid_runtime_stable",
        mountConnectionHandlers: (input) => lifecycle.mount(input),
      },
    });

    await controller.start({
      autoProbe: false,
      initialConnection: {
        connectionId: "direct:lan:6767",
        existingConnection: fakeConnection,
      },
    });

    expect(lifecycle.active).toEqual([{ serverId: "srv_test", connectionId: "direct:lan:6767" }]);

    await controller.stop();

    expect(lifecycle.active).toEqual([]);
  });

  it("probes every route in parallel and selects the first healthy route in saved order", async () => {
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const connections: FakeDaemonConnection[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps(
        {
          [direct.id]: 90,
          [relay.id]: 12,
        },
        connections,
      ),
    });

    await controller.start({ autoProbe: false });

    const snapshot = controller.getSnapshot();
    expect(snapshot.activeConnectionId).toBe(direct.id);
    expect(snapshot.connectionStatus).toBe("online");
    expect(connections).toHaveLength(2);
    expect(snapshot.probeByConnectionId.get(direct.id)).toEqual({
      status: "available",
      latencyMs: 90,
    });
    expect(snapshot.probeByConnectionId.get(relay.id)).toEqual({
      status: "available",
      latencyMs: 12,
    });
  });

  it("activates the first saved route while lower-priority probes are still running", async () => {
    const host = makeHost();
    const slowPing = createDeferred<number>();
    const connections: FakeDaemonConnection[] = [];

    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should adopt the probe connection");
        },
        connectToDaemon: async ({ host: hostProfile, connection }) => {
          const daemonConnection = makeConnectedProbeConnection(
            connection.id === "direct:lan:6767" ? 12 : 30,
          );
          if (connection.id === "relay:relay.byspace.cc.cd:443") {
            daemonConnection.ping = async () => pong(await slowPing.promise);
          }
          connections.push(daemonConnection);
          return {
            connection: daemonConnection,
            serverId: hostProfile.serverId,
            hostname: hostProfile.label ?? null,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    const probeCycle = controller.runProbeCycleNow();

    const timeoutAt = Date.now() + 200;
    while (Date.now() < timeoutAt) {
      const snapshot = controller.getSnapshot();
      if (
        snapshot.activeConnectionId === "direct:lan:6767" &&
        snapshot.connectionStatus === "online"
      ) {
        break;
      }
      await new Promise((resolve) => setTimeout(resolve, 0));
    }

    expect(controller.getSnapshot().activeConnectionId).toBe("direct:lan:6767");
    expect(controller.getSnapshot().connectionStatus).toBe("online");

    slowPing.resolve(30);
    await probeCycle;
  });
  it("probes every route in parallel and leaves unavailable routes marked unavailable", async () => {
    const local: HostConnection = {
      id: "direct:localhost:6777",
      type: "directTcp",
      endpoint: "localhost:6777",
    };
    const lan: HostConnection = {
      id: "direct:lan:6777",
      type: "directTcp",
      endpoint: "192.168.1.9:6777",
    };
    const other: HostConnection = {
      id: "direct:other:6777",
      type: "directTcp",
      endpoint: "host.example:6777",
    };
    const relay: HostConnection = {
      id: "relay:relay.byspace.cc.cd:443",
      type: "relay",
      relayEndpoint: "relay.byspace.cc.cd:443",
      daemonPublicKeyB64: "pk_test",
    };
    const host = makeHost({
      connections: [local, lan, other, relay],
    });
    const attempts: string[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should adopt the probe connection");
        },
        connectToDaemon: async ({ connection }) => {
          attempts.push(connection.id);
          if (connection.id !== local.id) {
            throw new Error(`${connection.id} unavailable`);
          }
          return {
            connection: makeConnectedProbeConnection(0.6),
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });

    const snapshot = controller.getSnapshot();
    expect(attempts).toEqual([local.id, lan.id, other.id, relay.id]);
    expect(snapshot.activeConnectionId).toBe(local.id);
    expect(snapshot.connectionStatus).toBe("online");
    expect(snapshot.probeByConnectionId.get(local.id)).toEqual({
      status: "available",
      latencyMs: 0.6,
    });
    for (const connection of [lan, other, relay]) {
      expect(snapshot.probeByConnectionId.get(connection.id)).toMatchObject({
        status: "unavailable",
        latencyMs: null,
        failure: `${connection.id} unavailable`,
      });
    }
  });

  it("probes every route in parallel during failover and activates the only healthy route", async () => {
    const connections = ["first", "second", "third", "fourth"].map(
      (name): HostConnection => ({
        id: `direct:${name}:6777`,
        type: "directTcp",
        endpoint: `${name}.example:6777`,
      }),
    );
    const host = makeHost({ connections });
    const attempts: string[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should adopt the probe connection");
        },
        connectToDaemon: async ({ connection }) => {
          attempts.push(connection.id);
          if (connection.id !== connections[2]?.id) {
            throw new Error(`${connection.id} unavailable`);
          }
          return {
            connection: connectedProbeDaemonConnection(20),
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });

    expect(attempts).toEqual(connections.map((connection) => connection.id));
    expect(controller.getSnapshot().activeConnectionId).toBe(connections[2]?.id);
    expect(
      controller.getSnapshot().probeByConnectionId.get(connections[3]?.id ?? ""),
    ).toMatchObject({
      status: "unavailable",
      latencyMs: null,
      failure: `${connections[3]?.id} unavailable`,
    });
  });

  it("uses the pinned route even when earlier routes are healthy with lower latency", async () => {
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const probeAttempts: string[] = [];
    const controller = new HostRuntimeController({
      host: { ...host, pinnedConnectionId: relay.id },
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ connection }) => {
          probeAttempts.push(connection.id);
          const latencyMs = connection.id === direct.id ? 5 : 80;
          return {
            connection: connectedProbeDaemonConnection(latencyMs),
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });

    const snapshot = controller.getSnapshot();
    expect(probeAttempts).toEqual([relay.id]);
    expect(snapshot.activeConnectionId).toBe(relay.id);
    expect(snapshot.connectionStatus).toBe("online");
    expect(snapshot.probeByConnectionId.get(relay.id)).toEqual({
      status: "available",
      latencyMs: 80,
    });
    expect(snapshot.probeByConnectionId.has(direct.id)).toBe(false);
  });

  it("keeps a pinned unavailable route disconnected, shows its failure, and retries only itself", async () => {
    useHostRuntimeClock();
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    let relayHealthy = false;
    const probeAttempts: string[] = [];
    const controller = new HostRuntimeController({
      host: { ...host, pinnedConnectionId: relay.id },
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ connection }) => {
          probeAttempts.push(connection.id);
          if (connection.id === direct.id) {
            return {
              connection: connectedProbeDaemonConnection(5),
              serverId: host.serverId,
              hostname: host.label,
            };
          }
          if (!relayHealthy) throw new Error("connect ECONNREFUSED");
          return {
            connection: connectedProbeDaemonConnection(80),
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });

    expect(probeAttempts).toEqual([relay.id]);
    let snapshot = controller.getSnapshot();
    expect(snapshot.activeConnectionId).toBeNull();
    expect(snapshot.connectionStatus).toBe("error");
    expect(snapshot.lastError).toBe("connect ECONNREFUSED");
    expect(snapshot.probeByConnectionId.get(direct.id)).toBeUndefined();
    expect(snapshot.probeByConnectionId.get(relay.id)).toMatchObject({
      status: "unavailable",
      latencyMs: null,
      failure: "connect ECONNREFUSED",
    });

    probeAttempts.length = 0;
    await vi.advanceTimersByTimeAsync(2_000);
    await controller.runProbeCycleNow();

    expect(probeAttempts).toEqual([relay.id]);
    snapshot = controller.getSnapshot();
    expect(snapshot.activeConnectionId).toBeNull();
    expect(snapshot.connectionStatus).toBe("error");
    expect(snapshot.lastError).toBe("connect ECONNREFUSED");
    expect(snapshot.probeByConnectionId.get(direct.id)).toBeUndefined();
    expect(snapshot.probeByConnectionId.get(relay.id)).toMatchObject({
      status: "unavailable",
      latencyMs: null,
      failure: "connect ECONNREFUSED",
    });

    probeAttempts.length = 0;
    relayHealthy = true;
    await vi.advanceTimersByTimeAsync(2_000);
    await controller.runProbeCycleNow();

    expect(probeAttempts).toEqual([relay.id]);
    expect(controller.getSnapshot().activeConnectionId).toBe(relay.id);
    expect(controller.getSnapshot().connectionStatus).toBe("online");
  });

  it("switches immediately when a route is pinned and never falls back to the old active route", async () => {
    useHostRuntimeClock();
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    let relayHealthy = false;
    const probeAttempts: string[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ connection }) => {
          probeAttempts.push(connection.id);
          if (connection.id === relay.id && !relayHealthy) {
            throw new Error("relay unreachable");
          }
          const latencyMs = connection.id === direct.id ? 5 : 80;
          return {
            connection: connectedProbeDaemonConnection(latencyMs),
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    const oldActive = expectFakeConnection(controller.getSnapshot().daemonConnection);
    probeAttempts.length = 0;

    await controller.updateHost({ ...host, pinnedConnectionId: relay.id });

    expect(probeAttempts).toEqual([relay.id]);
    let snapshot = controller.getSnapshot();
    expect(oldActive.isDisposed()).toBe(true);
    expect(snapshot.activeConnectionId).toBeNull();
    expect(snapshot.connectionStatus).toBe("error");
    expect(snapshot.lastError).toBe("relay unreachable");
    expect(snapshot.probeByConnectionId.get(relay.id)).toMatchObject({
      status: "unavailable",
      latencyMs: null,
      failure: "relay unreachable",
    });
    expect(snapshot.probeByConnectionId.get(direct.id)).toEqual({
      status: "available",
      latencyMs: 5,
    });

    probeAttempts.length = 0;
    relayHealthy = true;
    await vi.advanceTimersByTimeAsync(2_000);
    await controller.runProbeCycleNow();

    snapshot = controller.getSnapshot();
    expect(probeAttempts).toEqual([relay.id]);
    expect(snapshot.activeConnectionId).toBe(relay.id);
    expect(snapshot.connectionStatus).toBe("online");
  });

  it("retries only the pinned route after its active connection drops", async () => {
    useHostRuntimeClock();
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    let relayHealthy = true;
    const probeAttempts: string[] = [];
    const controller = new HostRuntimeController({
      host: { ...host, pinnedConnectionId: relay.id },
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ connection }) => {
          probeAttempts.push(connection.id);
          if (connection.id === direct.id) {
            return {
              connection: connectedProbeDaemonConnection(5),
              serverId: host.serverId,
              hostname: host.label,
            };
          }
          if (!relayHealthy) throw new Error("connect ETIMEDOUT");
          return {
            connection: connectedProbeDaemonConnection(80),
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBe(relay.id);
    const activeConnection = expectFakeConnection(controller.getSnapshot().daemonConnection);
    probeAttempts.length = 0;
    relayHealthy = false;
    activeConnection.setConnectionState({ status: "disconnected", reason: "network lost" });

    await controller.runProbeCycleNow();

    expect(probeAttempts).toEqual([relay.id]);
    let snapshot = controller.getSnapshot();
    expect(snapshot.connectionStatus).not.toBe("online");
    expect(snapshot.probeByConnectionId.has(direct.id)).toBe(false);
    const relayProbe = snapshot.probeByConnectionId.get(relay.id);
    expect(relayProbe).toMatchObject({ status: "unavailable", latencyMs: 80 });
    expect(relayProbe?.status === "unavailable" ? relayProbe.failure : null).toBe(
      "connect ETIMEDOUT",
    );

    probeAttempts.length = 0;
    relayHealthy = true;
    await vi.advanceTimersByTimeAsync(2_000);
    await controller.runProbeCycleNow();

    expect(probeAttempts).toEqual([relay.id]);
    snapshot = controller.getSnapshot();
    expect(snapshot.activeConnectionId).toBe(relay.id);
    expect(snapshot.connectionStatus).toBe("online");
  });

  it("returns to automatic order selection after unpinning an unavailable pinned route", async () => {
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const probeAttempts: string[] = [];
    const controller = new HostRuntimeController({
      host: { ...host, pinnedConnectionId: relay.id },
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ connection }) => {
          probeAttempts.push(connection.id);
          if (connection.id === relay.id) throw new Error("relay unreachable");
          return {
            connection: connectedProbeDaemonConnection(5),
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBeNull();
    expect(controller.getSnapshot().connectionStatus).toBe("error");
    expect(controller.getSnapshot().lastError).toBe("relay unreachable");
    probeAttempts.length = 0;

    await controller.updateHost({ ...host, pinnedConnectionId: null });

    expect(probeAttempts).toEqual([direct.id, relay.id]);
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    expect(controller.getSnapshot().connectionStatus).toBe("online");
  });

  it("keeps the pinned route selected across reordering and when manually testing", async () => {
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const probeAttempts: string[] = [];
    const latencies: Record<string, number> = { [direct.id]: 5, [relay.id]: 80 };
    const controller = new HostRuntimeController({
      host: { ...host, pinnedConnectionId: relay.id },
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ connection }) => {
          probeAttempts.push(connection.id);
          return {
            connection: connectedProbeDaemonConnection(latencies[connection.id] ?? 10),
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBe(relay.id);
    probeAttempts.length = 0;

    await controller.updateHost({
      ...host,
      connections: [relay, direct],
      pinnedConnectionId: relay.id,
    });
    expect(controller.getSnapshot().activeConnectionId).toBe(relay.id);

    latencies[direct.id] = 1;
    latencies[relay.id] = 90;
    await controller.testRoutes();

    const snapshot = controller.getSnapshot();
    expect(probeAttempts).toEqual([direct.id]);
    expect(snapshot.activeConnectionId).toBe(relay.id);
    expect(snapshot.connectionStatus).toBe("online");
    expect(snapshot.probeByConnectionId.get(relay.id)).toEqual({
      status: "available",
      latencyMs: 80,
    });
    expect(snapshot.probeByConnectionId.get(direct.id)).toEqual({
      status: "available",
      latencyMs: 1,
    });
  });

  it("stops probing other routes once online and never switches for latency or a faster route", async () => {
    useHostRuntimeClock();
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const probeAttempts: string[] = [];
    const latencies: Record<string, number | Error> = {
      [direct.id]: 80,
      [relay.id]: 10,
    };
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ connection }) => {
          probeAttempts.push(connection.id);
          const value = latencies[connection.id];
          if (value instanceof Error) throw value;
          if (typeof value !== "number") throw new Error(`missing latency for ${connection.id}`);
          return {
            connection: connectedProbeDaemonConnection(value),
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    const activeConnection = expectFakeConnection(controller.getSnapshot().daemonConnection);
    probeAttempts.length = 0;

    activeConnection.heartbeatReportsRtt(5);
    latencies[direct.id] = 300;
    latencies[relay.id] = 1;
    await vi.advanceTimersByTimeAsync(120_000);
    await controller.runProbeCycleNow();

    expect(probeAttempts).toEqual([]);
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    expect(controller.getSnapshot().daemonConnection).toBe(activeConnection);
    expect(controller.getSnapshot().probeByConnectionId.get(direct.id)).toEqual({
      status: "available",
      latencyMs: 80,
    });
    expect(controller.getSnapshot().probeByConnectionId.get(relay.id)).toEqual({
      status: "available",
      latencyMs: 10,
    });
  });

  it("manual route test probes all saved routes in parallel and updates last-known latency without switching", async () => {
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const relayProbe = createDeferred<number>();
    let deferRelayProbe = false;
    const probeAttempts: string[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ connection }) => {
          probeAttempts.push(connection.id);
          const daemonConnection = makeConnectedProbeConnection(10);
          if (deferRelayProbe) {
            daemonConnection.ping = async () => pong(await relayProbe.promise);
          }
          return {
            connection: daemonConnection,
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    const activeConnection = expectFakeConnection(controller.getSnapshot().daemonConnection);
    activeConnection.ping = async () => pong(33);
    activeConnection.clearLatencyMeasurements();
    probeAttempts.length = 0;
    deferRelayProbe = true;

    const testCycle = controller.testRoutes();

    await vi.waitFor(() => {
      expect(activeConnection.latencyMeasurements()).toHaveLength(1);
      expect(probeAttempts).toEqual([relay.id]);
    });
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    expect(controller.getSnapshot().connectionStatus).toBe("online");

    relayProbe.resolve(44);
    await testCycle;

    const snapshot = controller.getSnapshot();
    expect(snapshot.activeConnectionId).toBe(direct.id);
    expect(snapshot.daemonConnection).toBe(activeConnection);
    expect(snapshot.probeByConnectionId.get(direct.id)).toEqual({
      status: "available",
      latencyMs: 33,
    });
    expect(snapshot.probeByConnectionId.get(relay.id)).toEqual({
      status: "available",
      latencyMs: 44,
    });
  });

  it("keeps the active route when reordered while online and uses the new order on the next reconnect", async () => {
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const connections: FakeDaemonConnection[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps(
        {
          [direct.id]: 120,
          [relay.id]: 20,
        },
        connections,
      ),
    });
    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);

    await controller.updateHost({ ...host, connections: [relay, direct] });

    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    expect(controller.getSnapshot().probeByConnectionId.get(direct.id)).toEqual({
      status: "available",
      latencyMs: 120,
    });

    const activeConnection = expectFakeConnection(controller.getSnapshot().daemonConnection);
    activeConnection.setConnectionState({ status: "disconnected", reason: "network lost" });
    await controller.runProbeCycleNow();

    expect(controller.getSnapshot().activeConnectionId).toBe(relay.id);
    expect(controller.getSnapshot().connectionStatus).toBe("online");
  });
  it("discards an in-flight probe when the saved route order changes", async () => {
    useHostRuntimeClock();
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const latencies: Record<string, number | Error> = {
      [direct.id]: new Error("direct unavailable"),
      [relay.id]: new Error("relay unavailable"),
    };
    let slowDirectPing: ReturnType<typeof createDeferred<number>> | null = null;
    const slowDirectConnections: FakeDaemonConnection[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ connection }) => {
          const latency = latencies[connection.id];
          if (latency instanceof Error || typeof latency !== "number") {
            throw latency ?? new Error("missing latency");
          }
          const daemonConnection = makeConnectedProbeConnection(latency);
          if (connection.id === direct.id && slowDirectPing) {
            const pendingPing = slowDirectPing;
            daemonConnection.ping = async () => pong(await pendingPing.promise);
            slowDirectConnections.push(daemonConnection);
          }
          return {
            connection: daemonConnection,
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });
    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBeNull();

    latencies[direct.id] = 5;
    latencies[relay.id] = 20;
    slowDirectPing = createDeferred<number>();
    await vi.advanceTimersByTimeAsync(2_000);
    const previousCycle = controller.runProbeCycleNow();
    await Promise.resolve();
    expect(controller.getSnapshot().probeByConnectionId.get(direct.id)?.status).toBe("pending");

    const update = controller.updateHost({
      ...host,
      connections: [relay, direct],
    });
    slowDirectPing.resolve(5);
    await previousCycle;
    await update;

    expect(controller.getSnapshot().activeConnectionId).toBe(relay.id);
    expect(controller.getSnapshot().connectionStatus).toBe("online");
    expect(controller.getSnapshot().probeByConnectionId.get(direct.id)).toEqual({
      status: "available",
      latencyMs: 5,
    });
    expect(slowDirectConnections[0]?.isDisposed()).toBe(true);
  });
  it("backs off repeated probes while no route is healthy", async () => {
    useHostRuntimeClock();
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const attempts: string[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should not create an active connection");
        },
        connectToDaemon: async ({ connection }) => {
          attempts.push(connection.id);
          throw new Error(`${connection.id} unavailable`);
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });
    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBeNull();
    expect(attempts).toEqual([direct.id, relay.id]);
    attempts.length = 0;

    await controller.runProbeCycleNow();
    expect(attempts).toEqual([]);

    await vi.advanceTimersByTimeAsync(1_999);
    await controller.runProbeCycleNow();
    expect(attempts).toEqual([]);

    await vi.advanceTimersByTimeAsync(1);
    await controller.runProbeCycleNow();
    expect(attempts).toEqual([direct.id, relay.id]);
  });
  it("reruns automatic selection when the active route disconnects and connects the first healthy saved route", async () => {
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const probeAttempts: string[] = [];
    let directHealthy = true;
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ connection }) => {
          probeAttempts.push(connection.id);
          if (connection.id === direct.id && !directHealthy) {
            throw new Error("connect ECONNREFUSED");
          }
          const latencyMs = connection.id === direct.id ? 80 : 10;
          return {
            connection: connectedProbeDaemonConnection(latencyMs),
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    const activeConnection = expectFakeConnection(controller.getSnapshot().daemonConnection);
    probeAttempts.length = 0;
    directHealthy = false;
    activeConnection.setConnectionState({ status: "disconnected", reason: "network lost" });

    await controller.runProbeCycleNow();

    expect(probeAttempts).toEqual([direct.id, relay.id]);
    expect(controller.getSnapshot().activeConnectionId).toBe(relay.id);
    expect(controller.getSnapshot().connectionStatus).toBe("online");
    expect(controller.getSnapshot().probeByConnectionId.get(relay.id)).toEqual({
      status: "available",
      latencyMs: 10,
    });
    expect(controller.getSnapshot().probeByConnectionId.get(direct.id)).toMatchObject({
      status: "unavailable",
      latencyMs: 80,
    });
    const directProbe = controller.getSnapshot().probeByConnectionId.get(direct.id);
    expect(directProbe?.status === "unavailable" ? directProbe.failure : null).toBe(
      "connect ECONNREFUSED",
    );
  });

  it("keeps retry and failure state when no route is healthy, then reconnects the first healthy saved route", async () => {
    useHostRuntimeClock();
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    let directHealthy = true;
    let relayHealthy = true;
    const probeAttempts: string[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ connection }) => {
          probeAttempts.push(connection.id);
          const healthy = connection.id === direct.id ? directHealthy : relayHealthy;
          if (!healthy) throw new Error(`connect ECONNREFUSED ${connection.id}`);
          return {
            connection: connectedProbeDaemonConnection(20),
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });
    const activeConnection = expectFakeConnection(controller.getSnapshot().daemonConnection);
    directHealthy = false;
    relayHealthy = false;
    probeAttempts.length = 0;
    activeConnection.setConnectionState({ status: "disconnected", reason: "network lost" });

    await controller.runProbeCycleNow();

    expect(probeAttempts).toEqual([direct.id, relay.id]);
    expect(controller.getSnapshot().connectionStatus).not.toBe("online");
    expect(controller.getSnapshot().lastError).toBe("network lost");
    for (const connection of [direct, relay]) {
      const probe = controller.getSnapshot().probeByConnectionId.get(connection.id);
      expect(probe).toMatchObject({ status: "unavailable", latencyMs: 20 });
    }

    probeAttempts.length = 0;
    directHealthy = true;
    relayHealthy = true;
    await vi.advanceTimersByTimeAsync(2_000);
    await controller.runProbeCycleNow();

    expect(probeAttempts).toEqual([direct.id, relay.id]);
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    expect(controller.getSnapshot().connectionStatus).toBe("online");
  });

  it("leaves a held reconnect to its transport while still probing alternate routes", async () => {
    useHostRuntimeClock();
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const active = makeConnectedProbeConnection(12);
    const attempts: string[] = [];
    let relayReady = false;
    const controller = new HostRuntimeController({
      host,
      deps: {
        ...makeDeps({}, []),
        connectToDaemon: async ({ connection }) => {
          attempts.push(connection.id);
          if (connection.id !== relay.id || !relayReady) throw new Error("unavailable");
          return {
            connection: makeConnectedProbeConnection(20),
            serverId: host.serverId,
            hostname: host.label,
          };
        },
      },
    });
    await controller.start({
      initialConnection: { connectionId: direct.id, existingConnection: active },
    });
    active.setConnectionState({ status: "disconnected", reason: "network lost" });
    active.setConnectionState({ status: "connecting", attempt: 1 });
    await vi.advanceTimersByTimeAsync(2_000);
    expect(attempts).toEqual([relay.id]);
    expect(controller.getSnapshot().daemonConnection).toBe(active);

    active.setConnectionState({ status: "disconnected", reason: "handshake failed" });
    active.retryScheduled = true;
    await vi.advanceTimersByTimeAsync(2_000);
    expect(attempts).toEqual([relay.id, relay.id]);
    expect(controller.getSnapshot().daemonConnection).toBe(active);

    relayReady = true;
    active.retryScheduled = false;
    active.setConnectionState({ status: "connecting", attempt: 2 });
    await vi.advanceTimersByTimeAsync(2_000);
    expect(attempts).toEqual([relay.id, relay.id, relay.id]);
    expect(controller.getSnapshot().activeConnectionId).toBe(relay.id);
    active.setConnectionState({ status: "connected" });
    expect(controller.getSnapshot().activeConnectionId).toBe(relay.id);
    await controller.stop();
  });

  it("refreshes the active route latency on reconnect without probing other routes", async () => {
    useHostRuntimeClock();
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const probeAttempts: string[] = [];
    const latencies: Record<string, number | Error> = {
      [direct.id]: 12,
      [relay.id]: 65,
    };
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ host: hostProfile, connection }) => {
          probeAttempts.push(connection.id);
          const value = latencies[connection.id];
          if (value instanceof Error) throw value;
          if (typeof value !== "number") throw new Error(`missing latency for ${connection.id}`);
          return {
            connection: connectedProbeDaemonConnection(value),
            serverId: hostProfile.serverId,
            hostname: hostProfile.label ?? null,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    const activeConnection = expectFakeConnection(controller.getSnapshot().daemonConnection);
    activeConnection.heartbeatReportsRtt(42);
    activeConnection.ping = async () => pong(33);
    activeConnection.clearLatencyMeasurements();
    probeAttempts.length = 0;

    activeConnection.setConnectionState({ status: "disconnected", reason: "network lost" });
    activeConnection.setConnectionState({ status: "connected" });
    await vi.advanceTimersByTimeAsync(0);

    expect(probeAttempts).toEqual([]);
    expect(activeConnection.latencyMeasurements()).toEqual([{ timeoutMs: 5000 }]);
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    expect(controller.getSnapshot().connectionStatus).toBe("online");
    expect(controller.getSnapshot().probeByConnectionId.get(direct.id)).toEqual({
      status: "available",
      latencyMs: 33,
    });
    expect(controller.getSnapshot().probeByConnectionId.get(relay.id)).toEqual({
      status: "available",
      latencyMs: 65,
    });
  });
  it("probes a disconnected route again and adopts the fresh connection", async () => {
    const relay: HostConnection = {
      id: "relay:relay.byspace.cc.cd:443",
      type: "relay",
      relayEndpoint: "relay.byspace.cc.cd:443",
      daemonPublicKeyB64: "pk_test",
    };
    const host = makeHost({ connections: [relay] });
    const probeAttempts: string[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should adopt the probe connection");
        },
        connectToDaemon: async ({ connection }) => {
          probeAttempts.push(connection.id);
          return {
            connection: connectedProbeDaemonConnection(10),
            serverId: host.serverId,
            hostname: host.label ?? null,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBe(relay.id);
    const oldActive = expectFakeConnection(controller.getSnapshot().daemonConnection);
    probeAttempts.length = 0;

    oldActive.setConnectionState({ status: "disconnected", reason: "network lost" });
    await controller.runProbeCycleNow();

    expect(probeAttempts).toEqual([relay.id]);
    expect(controller.getSnapshot().connectionStatus).toBe("online");
    expect(controller.getSnapshot().daemonConnection).not.toBe(oldActive);
    expect(oldActive.isDisposed()).toBe(true);
    expect(controller.getSnapshot().probeByConnectionId.get(relay.id)).toEqual({
      status: "available",
      latencyMs: 10,
    });
  });
  it("rejects probes that resolve to a different server id", async () => {
    const host = makeHost({
      serverId: "srv_old",
      connections: [
        {
          id: "direct:localhost:6767",
          type: "directTcp",
          endpoint: "localhost:6767",
        },
      ],
    });
    const mismatchedConnection = makeConnectedProbeConnection(8);
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should not create an active connection");
        },
        connectToDaemon: async () => ({
          connection: mismatchedConnection,
          serverId: "srv_current",
          hostname: "current host",
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });

    expect(controller.getSnapshot().connectionStatus).toBe("error");
    expect(controller.getSnapshot().lastError).toBe(
      "Connection resolved to srv_current, expected srv_old.",
    );
    expect(controller.getSnapshot().activeConnectionId).toBeNull();
    expect(controller.getSnapshot().probeByConnectionId.get("direct:localhost:6767")).toMatchObject(
      {
        status: "unavailable",
        latencyMs: null,
        failure: "Connection resolved to srv_current, expected srv_old.",
      },
    );
    expect(mismatchedConnection.isDisposed()).toBe(true);
  });

  it("manual test failure keeps the active route and preserves its last-known latency", async () => {
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const connections: FakeDaemonConnection[] = [];
    const latencies: Record<string, number | Error> = {
      [direct.id]: 15,
      [relay.id]: 55,
    };
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps(latencies, connections),
    });

    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    const activeConnection = expectFakeConnection(controller.getSnapshot().daemonConnection);
    activeConnection.latencyMeasurementsFailWith("active measurement failed");
    latencies[relay.id] = 42;

    await controller.testRoutes();

    const snapshot = controller.getSnapshot();
    expect(snapshot.activeConnectionId).toBe(direct.id);
    expect(snapshot.connectionStatus).toBe("online");
    expect(snapshot.daemonConnection).toBe(activeConnection);
    expect(activeConnection.isDisposed()).toBe(false);
    const directProbe = snapshot.probeByConnectionId.get(direct.id);
    expect(directProbe).toMatchObject({ status: "unavailable", latencyMs: 15 });
    expect(directProbe?.status === "unavailable" ? directProbe.failure : null).toBe(
      "active measurement failed",
    );
    expect(snapshot.probeByConnectionId.get(relay.id)).toEqual({
      status: "available",
      latencyMs: 42,
    });
  });
  it("does not mark the live connection unavailable before its first heartbeat resolves", async () => {
    useHostRuntimeClock();
    const direct: HostConnection = {
      id: "direct:lan:6767",
      type: "directTcp",
      endpoint: "lan:6767",
    };
    const host = makeHost({
      connections: [direct],
    });
    const activeConnection = new FakeDaemonConnection();
    activeConnection.setConnectionState({ status: "connected" });
    activeConnection.latencyMeasurementsFailWith("heartbeat has not resolved");
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps({ [direct.id]: 12 }, []),
    });

    await controller.start({
      autoProbe: false,
      initialConnection: {
        connectionId: direct.id,
        existingConnection: activeConnection,
      },
    });

    const snapshot = controller.getSnapshot();
    expect(snapshot.activeConnectionId).toBe(direct.id);
    expect(snapshot.connectionStatus).toBe("online");
    expect(snapshot.probeByConnectionId.get(direct.id)).toEqual({
      status: "pending",
      latencyMs: null,
    });
  });

  it("retries discovery on network recovery when startup found no active path", async () => {
    useHostRuntimeClock();
    const host = makeHost();
    const latencies: Record<string, number | Error> = {};
    const connections: FakeDaemonConnection[] = [];
    const controller = new HostRuntimeController({ host, deps: makeDeps(latencies, connections) });
    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBeNull();

    const firstConnectionId = host.connections[0]?.id;
    if (!firstConnectionId) throw new Error("missing test connection");
    latencies[firstConnectionId] = 25;
    controller.ensureConnected();
    controller.ensureConnected();
    await controller.runProbeCycleNow();
    expect(controller.getSnapshot().connectionStatus).toBe("online");
    expect(connections).toHaveLength(1);
    await controller.stop();
  });

  it("uses saved order across network and local IPC routes instead of a local IPC tier", async () => {
    const socket: HostConnection = {
      id: "socket:/tmp/byspace-owner.sock",
      type: "directSocket",
      path: "/tmp/byspace-owner.sock",
    };
    const direct: HostConnection = {
      id: "direct:example:6777",
      type: "directTcp",
      endpoint: "example:6777",
    };
    const host = makeHost({ connections: [direct, socket] });
    const connections: FakeDaemonConnection[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps({ [direct.id]: 90, [socket.id]: 1 }, connections),
    });

    await controller.start({ autoProbe: false });

    const snapshot = controller.getSnapshot();
    expect(snapshot.activeConnectionId).toBe(direct.id);
    expect(snapshot.connectionStatus).toBe("online");
    expect(snapshot.probeByConnectionId.get(direct.id)).toEqual({
      status: "available",
      latencyMs: 90,
    });
    expect(snapshot.probeByConnectionId.get(socket.id)).toEqual({
      status: "available",
      latencyMs: 1,
    });
  });
  it("waits for earlier saved routes before activating a healthy later route", async () => {
    const host = makeHost();
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const directPing = createDeferred<number>();
    const probeAttempts: string[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("should adopt probe connections");
        },
        connectToDaemon: async ({ connection }) => {
          probeAttempts.push(connection.id);
          const daemonConnection = makeConnectedProbeConnection(10);
          if (connection.id === direct.id) {
            daemonConnection.ping = async () => pong(await directPing.promise);
          }
          return {
            connection: daemonConnection,
            serverId: host.serverId,
            hostname: host.label,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    const start = controller.start({ autoProbe: false });
    const timeoutAt = Date.now() + 200;
    while (Date.now() < timeoutAt) {
      const snapshot = controller.getSnapshot();
      if (snapshot.probeByConnectionId.get(relay.id)?.status === "available") break;
      await new Promise((resolve) => setTimeout(resolve, 0));
    }

    expect(probeAttempts).toEqual([direct.id, relay.id]);
    expect(controller.getSnapshot().probeByConnectionId.get(direct.id)?.status).toBe("pending");
    expect(controller.getSnapshot().connectionStatus).not.toBe("online");

    directPing.resolve(50);
    await start;

    const snapshot = controller.getSnapshot();
    expect(snapshot.activeConnectionId).toBe(direct.id);
    expect(snapshot.connectionStatus).toBe("online");
    expect(snapshot.probeByConnectionId.get(direct.id)).toEqual({
      status: "available",
      latencyMs: 50,
    });
  });
  it("switches make-before-break after the replacement route connects", async () => {
    const direct: HostConnection = {
      id: "direct:lan:6767",
      type: "directTcp",
      endpoint: "lan:6767",
    };
    const relay: HostConnection = {
      id: "relay:relay.byspace.cc.cd:443",
      type: "relay",
      relayEndpoint: "relay.byspace.cc.cd:443",
      daemonPublicKeyB64: "pk_test",
    };
    const host = makeHost({ connections: [direct, relay] });
    const oldDirect = makeConnectedProbeConnection(10);
    const newRelay = new FakeDaemonConnection();
    const connectStarted = createDeferred<void>();
    const releaseConnect = createDeferred<void>();
    newRelay.connect = async () => {
      newRelay.connectCalls += 1;
      connectStarted.resolve();
      await releaseConnect.promise;
      newRelay.setConnectionState({ status: "connected" });
    };
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: ({ connection }) => {
          expect(connection.id).toBe(relay.id);
          return newRelay;
        },
        connectToDaemon: async () => {
          throw new Error("probe unavailable");
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });
    await controller.start({
      autoProbe: false,
      initialConnection: {
        connectionId: direct.id,
        existingConnection: oldDirect,
      },
    });
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    expect(controller.getSnapshot().connectionStatus).toBe("online");

    const switchPromise = controller.activateConnection({ connectionId: relay.id });
    await connectStarted.promise;
    expect(oldDirect.isDisposed()).toBe(false);
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    expect(controller.getSnapshot().connectionStatus).toBe("online");
    expect(controller.getSnapshot().daemonConnection).toBe(oldDirect);

    releaseConnect.resolve();
    await switchPromise;

    expect(controller.getSnapshot().activeConnectionId).toBe(relay.id);
    expect(controller.getSnapshot().connectionStatus).toBe("online");
    expect(controller.getSnapshot().daemonConnection).toBe(newRelay);
    expect(oldDirect.isDisposed()).toBe(true);
    expect(newRelay.isDisposed()).toBe(false);
  });

  it("keeps the working route when a replacement route fails to connect", async () => {
    const direct: HostConnection = {
      id: "direct:lan:6767",
      type: "directTcp",
      endpoint: "lan:6767",
    };
    const relay: HostConnection = {
      id: "relay:relay.byspace.cc.cd:443",
      type: "relay",
      relayEndpoint: "relay.byspace.cc.cd:443",
      daemonPublicKeyB64: "pk_test",
    };
    const host = makeHost({ connections: [direct, relay] });
    const oldDirect = makeConnectedProbeConnection(10);
    const newRelay = new FakeDaemonConnection();
    newRelay.connect = async () => {
      newRelay.connectCalls += 1;
      throw new Error("replacement failed");
    };
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => newRelay,
        connectToDaemon: async () => {
          throw new Error("probe unavailable");
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });
    await controller.start({
      autoProbe: false,
      initialConnection: {
        connectionId: direct.id,
        existingConnection: oldDirect,
      },
    });

    await controller.activateConnection({ connectionId: relay.id });

    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    expect(controller.getSnapshot().connectionStatus).toBe("online");
    expect(controller.getSnapshot().daemonConnection).toBe(oldDirect);
    expect(oldDirect.isDisposed()).toBe(false);
    expect(newRelay.isDisposed()).toBe(true);
  });

  it("cleans up a removed active route and activates a remaining route", async () => {
    const host = makeHost({});
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const connections: FakeDaemonConnection[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps(
        {
          [direct.id]: 10,
          [relay.id]: 50,
        },
        connections,
      ),
    });
    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    const oldActive = expectFakeConnection(controller.getSnapshot().daemonConnection);

    await controller.updateHost({
      ...host,
      connections: [relay],
    });

    const snapshot = controller.getSnapshot();
    expect(snapshot.activeConnectionId).toBe(relay.id);
    expect(snapshot.connectionStatus).toBe("online");
    expect(oldActive.isDisposed()).toBe(true);
    expect(snapshot.probeByConnectionId.has(direct.id)).toBe(false);
    expect(snapshot.probeByConnectionId.get(relay.id)).toEqual({
      status: "available",
      latencyMs: 50,
    });
  });

  it("cleans up the active connection when removing its route leaves no reachable replacement", async () => {
    const host = makeHost({});
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const connections: FakeDaemonConnection[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps(
        {
          [direct.id]: 10,
          [relay.id]: new Error("relay unavailable"),
        },
        connections,
      ),
    });
    await controller.start({ autoProbe: false });
    expect(controller.getSnapshot().activeConnectionId).toBe(direct.id);
    const oldActive = expectFakeConnection(controller.getSnapshot().daemonConnection);

    await controller.updateHost({
      ...host,
      connections: [relay],
    });

    const snapshot = controller.getSnapshot();
    expect(snapshot.activeConnectionId).toBeNull();
    expect(snapshot.daemonConnection).toBeNull();
    expect(oldActive.isDisposed()).toBe(true);
    expect(snapshot.probeByConnectionId.has(direct.id)).toBe(false);
    expect(snapshot.probeByConnectionId.get(relay.id)).toMatchObject({
      status: "unavailable",
      latencyMs: null,
      failure: "relay unavailable",
    });
  });

  it("exposes one snapshot with active connection and status from same source", async () => {
    const host = makeHost();
    const connections: FakeDaemonConnection[] = [];
    const latencies: Record<string, number | Error> = {
      "direct:lan:6767": 12,
      "relay:relay.byspace.cc.cd:443": 65,
    };
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps(latencies, connections),
    });

    const observed = new Array<ReturnType<typeof controller.getSnapshot>>();
    const unsubscribe = controller.subscribe(() => {
      observed.push(controller.getSnapshot());
    });

    await controller.start({ autoProbe: false });

    connections[0]?.setConnectionState({
      status: "disconnected",
      reason: "transport closed",
    });

    const latest = observed[observed.length - 1];
    expect(latest?.activeConnectionId).toBe("direct:lan:6767");
    expect(latest?.connectionStatus).toBe("error");
    expect(latest?.lastError).toBe("transport closed");
    unsubscribe();
  });

  it("preserves transport disconnect reasons on the runtime snapshot", async () => {
    const host = makeHost({
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const connections: FakeDaemonConnection[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps(
        {
          "direct:lan:6767": 12,
        },
        connections,
      ),
    });

    await controller.start({ autoProbe: false });
    connections[0]?.setConnectionState({
      status: "disconnected",
      reason: "transport closed",
    });

    expect(controller.getSnapshot()).toMatchObject({
      connectionStatus: "error",
      lastError: "transport closed",
    });
  });

  it("does not emit legacy typed reason-code transition logs", async () => {
    const infoSpy = vi.spyOn(console, "info").mockImplementation(() => undefined);
    try {
      const host = makeHost({
        connections: [
          {
            id: "direct:lan:6767",
            type: "directTcp",
            endpoint: "lan:6767",
          },
        ],
      });
      const connections: FakeDaemonConnection[] = [];
      const controller = new HostRuntimeController({
        host,
        deps: makeDeps(
          {
            "direct:lan:6767": 12,
          },
          connections,
        ),
      });

      await controller.start({ autoProbe: false });
      connections[0]?.setConnectionState({
        status: "disconnected",
        reason: "transport closed",
      });

      const transitionPayloads = infoSpy.mock.calls
        .filter((call) => call[0] === "[HostRuntimeTransition]")
        .map((call) => call[1] as { reasonCode?: string | null });
      const lastTransition = transitionPayloads[transitionPayloads.length - 1] ?? null;

      expect(lastTransition?.reasonCode).toBeUndefined();
    } finally {
      infoSpy.mockRestore();
    }
  });

  it("marks directory loading on first connection before any directory sync succeeds", async () => {
    const host = makeHost();
    const connections: FakeDaemonConnection[] = [];
    const latencies: Record<string, number | Error> = {
      "direct:lan:6767": 12,
      "relay:relay.byspace.cc.cd:443": 65,
    };
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps(latencies, connections),
    });

    await controller.start({ autoProbe: false });

    const snapshot = controller.getSnapshot();
    expect(snapshot.connectionStatus).toBe("online");
    expect(snapshot.hasEverLoadedAgentDirectory).toBe(false);
    expect(snapshot.agentDirectoryStatus).toBe("initial_loading");
  });

  it("keeps directory ready through reconnects after the first successful directory load", async () => {
    const host = makeHost();
    const connections: FakeDaemonConnection[] = [];
    const latencies: Record<string, number | Error> = {
      "direct:lan:6767": 12,
      "relay:relay.byspace.cc.cd:443": 65,
    };
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps(latencies, connections),
    });

    await controller.start({ autoProbe: false });
    const firstEpoch = controller.getSnapshot().connectionEpoch;
    controller.markAgentDirectorySyncReady();
    expect(controller.getSnapshot().agentDirectoryStatus).toBe("ready");
    expect(controller.getSnapshot().hasEverLoadedAgentDirectory).toBe(true);

    connections[0]?.setConnectionState({
      status: "disconnected",
      reason: "connection_closed",
    });
    expect(controller.getSnapshot().connectionStatus).toBe("offline");
    expect(controller.getSnapshot().agentDirectoryStatus).toBe("ready");

    connections[0]?.setConnectionState({ status: "connected" });
    expect(controller.getSnapshot().connectionStatus).toBe("online");
    expect(controller.getSnapshot().agentDirectoryStatus).toBe("ready");
    expect(controller.getSnapshot().connectionEpoch).toBe(firstEpoch + 1);
  });

  it("stores directory sync errors as non-blocking after a successful directory load", async () => {
    const host = makeHost();
    const connections: FakeDaemonConnection[] = [];
    const latencies: Record<string, number | Error> = {
      "direct:lan:6767": 12,
      "relay:relay.byspace.cc.cd:443": 65,
    };
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps(latencies, connections),
    });

    await controller.start({ autoProbe: false });
    controller.markAgentDirectorySyncReady();
    controller.markAgentDirectorySyncError("bootstrap failed");

    const snapshot = controller.getSnapshot();
    expect(snapshot.agentDirectoryStatus).toBe("error_after_ready");
    expect(snapshot.agentDirectoryError).toBe("bootstrap failed");
    expect(snapshot.hasEverLoadedAgentDirectory).toBe(true);
  });

  it("keeps online snapshots coupled to a live connection reference", async () => {
    const host = makeHost();
    const connections: FakeDaemonConnection[] = [];
    const latencies: Record<string, number | Error> = {
      "direct:lan:6767": 12,
      "relay:relay.byspace.cc.cd:443": 65,
    };
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps(latencies, connections),
    });

    const observed = new Array<ReturnType<typeof controller.getSnapshot>>();
    const unsubscribe = controller.subscribe(() => {
      observed.push(controller.getSnapshot());
    });

    await controller.start({ autoProbe: false });

    for (const snapshot of observed) {
      if (snapshot.connectionStatus === "online") {
        expect(snapshot.daemonConnection).toBeTruthy();
      }
    }
    expect(controller.getSnapshot().connectionStatus).toBe("online");
    expect(controller.getSnapshot().daemonConnection).toBeTruthy();
    unsubscribe();
  });

  it("ignores stale switch failures after a newer connection is already online", async () => {
    const host = makeHost({
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
        {
          id: "relay:relay.byspace.cc.cd:443",
          type: "relay",
          relayEndpoint: "relay.byspace.cc.cd:443",
          daemonPublicKeyB64: "pk_test",
        },
      ],
    });
    const firstConnectGate = createDeferred<void>();
    const createdConnections: FakeDaemonConnection[] = [];
    const deps: HostRuntimeControllerDeps = {
      createConnection: ({ connection }) => {
        const daemonConnection = new FakeDaemonConnection();
        if (connection.id === "direct:lan:6767") {
          daemonConnection.connect = async () => {
            daemonConnection.connectCalls += 1;
            await firstConnectGate.promise;
            throw new Error("stale direct connect failed");
          };
        }
        createdConnections.push(daemonConnection);
        return daemonConnection;
      },
      connectToDaemon: async ({ host: hostProfile }) => ({
        connection: connectedProbeDaemonConnection(10),
        serverId: hostProfile.serverId,
        hostname: hostProfile.label ?? null,
      }),
      getConnectionId: async () => "cid_test_runtime",
    };
    const controller = new HostRuntimeController({
      host,
      deps,
    });

    const waitUntil = async (predicate: () => boolean, timeoutMs = 200): Promise<void> => {
      const timeoutAt = Date.now() + timeoutMs;
      while (!predicate()) {
        if (Date.now() >= timeoutAt) {
          throw new Error("timed out waiting for predicate");
        }
        await new Promise((resolve) => setTimeout(resolve, 0));
      }
    };

    const switchDirect = controller.activateConnection({ connectionId: "direct:lan:6767" });
    await waitUntil(() => {
      const snapshot = controller.getSnapshot();
      return (
        createdConnections.length === 1 &&
        snapshot.activeConnectionId === "direct:lan:6767" &&
        snapshot.connectionStatus === "connecting"
      );
    });

    const switchRelay = controller.activateConnection({
      connectionId: "relay:relay.byspace.cc.cd:443",
    });
    await waitUntil(() => {
      const snapshot = controller.getSnapshot();
      return (
        snapshot.activeConnectionId === "relay:relay.byspace.cc.cd:443" &&
        snapshot.connectionStatus === "online"
      );
    });

    firstConnectGate.resolve();
    await Promise.allSettled([switchDirect, switchRelay]);

    const snapshot = controller.getSnapshot();
    expect(snapshot.activeConnectionId).toBe("relay:relay.byspace.cc.cd:443");
    expect(snapshot.connectionStatus).toBe("online");
    expect(snapshot.lastError).toBeNull();
    expect(createdConnections).toHaveLength(2);
    expect(createdConnections[0]?.isDisposed()).toBe(true);
  });

  it("coalesces overlapping probe cycles instead of invalidating the in-flight result", async () => {
    const host = makeHost({
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const slowProbe = createDeferred<number>();
    let probeCalls = 0;

    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host: hostProfile }) => {
          probeCalls += 1;
          const connection = new FakeDaemonConnection();
          connection.connectCalls = 1;
          connection.setConnectionState({ status: "connected" });
          connection.ping = async () => {
            if (probeCalls === 1) {
              return pong(await slowProbe.promise);
            }
            throw new Error("unexpected probe call");
          };
          return {
            connection: connection,
            serverId: hostProfile.serverId,
            hostname: hostProfile.label ?? null,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    const first = controller.runProbeCycleNow();
    const second = controller.runProbeCycleNow();
    expect(probeCalls).toBe(1);

    slowProbe.resolve(900);
    await Promise.all([first, second]);
    const probeAfterCycle = controller.getSnapshot().probeByConnectionId.get("direct:lan:6767");
    expect(probeAfterCycle).toEqual({
      status: "available",
      latencyMs: 900,
    });
  });

  it("keeps the active connection generation stable during background probe cycles", async () => {
    useHostRuntimeClock();
    const host = makeHost({
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const createdConnections: FakeDaemonConnection[] = [];

    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          const connection = new FakeDaemonConnection();
          createdConnections.push(connection);
          return connection;
        },
        connectToDaemon: async ({ host: hostProfile }) => {
          const connection = makeConnectedProbeConnection(10);
          return {
            connection: connection,
            serverId: hostProfile.serverId,
            hostname: hostProfile.label ?? null,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await controller.start({ autoProbe: false });
    const activeConnectionBeforeProbes = controller.getSnapshot().daemonConnection;
    const generationBeforeProbes = controller.getSnapshot().connectionGeneration;

    await vi.advanceTimersByTimeAsync(10_000);
    await controller.runProbeCycleNow();
    expect(controller.getSnapshot().daemonConnection).toBe(activeConnectionBeforeProbes);
    expect(controller.getSnapshot().connectionGeneration).toBe(generationBeforeProbes);
    expect(createdConnections).toHaveLength(0);
  });
});

describe("HostRuntimeStore", () => {
  it.each(["active", "inactive", "background"] as const)(
    "keeps reconnect enabled through inactive/background and resumes immediately (mounted %s)",
    async (currentState) => {
      const relay = (suffix: string): HostConnection => ({
        id: `relay:relay-${suffix}.byspace.cc.cd:443`,
        type: "relay",
        relayEndpoint: `relay-${suffix}.byspace.cc.cd:443`,
        daemonPublicKeyB64: `pk_${suffix}`,
      });
      const hostAConnection = relay("a");
      const hostBConnection = relay("b");
      const hostA = makeHost({
        serverId: "srv_a",
        connections: [hostAConnection],
      });
      const hostB = makeHost({
        serverId: "srv_b",
        connections: [hostBConnection],
      });
      const connectionA = new FakeDaemonConnection();
      const connectionB = new FakeDaemonConnection();
      connectionA.setConnectionState({ status: "connected" });
      connectionB.setConnectionState({ status: "connected" });
      const store = new HostRuntimeStore({
        services: createAppHostRuntimeServices(),
        storage: createMemoryHostRuntimeStorage(),
        deps: {
          createConnection: () => {
            throw new Error("initial connections are supplied");
          },
          connectToDaemon: async () => {
            throw new Error("single-connection hosts reuse their active connections");
          },
          getConnectionId: async () => "cid_test_runtime",
        },
      });

      let changeAppState: (state: AppStateStatus) => void = () => {
        throw new Error("AppState listener not registered");
      };
      const unbind = bindHostRuntimeAppState(store, {
        currentState,
        addEventListener: (_event, listener) => {
          changeAppState = listener;
          return { remove: () => {} };
        },
      });
      store.syncHosts([hostA, hostB], {
        initialConnectionByServerId: new Map([
          [
            hostA.serverId,
            {
              connectionId: hostAConnection.id,
              existingConnection: connectionA,
            },
          ],
          [
            hostB.serverId,
            {
              connectionId: hostBConnection.id,
              existingConnection: connectionB,
            },
          ],
        ]),
      });
      await waitForHostOnline(store, hostA.serverId);
      await waitForHostOnline(store, hostB.serverId);
      expect(connectionA.reconnectEnabledChanges.at(-1)).toBe(true);
      expect(connectionB.reconnectEnabledChanges.at(-1)).toBe(true);
      changeAppState("inactive");
      expect(connectionA.reconnectEnabledChanges.at(-1)).toBe(true);
      expect(connectionB.reconnectEnabledChanges.at(-1)).toBe(true);
      changeAppState("background");
      expect(connectionA.reconnectEnabledChanges.at(-1)).toBe(true);
      expect(connectionB.reconnectEnabledChanges.at(-1)).toBe(true);
      expect(connectionA.getConnectionState()).toEqual({ status: "connected" });
      expect(connectionB.getConnectionState()).toEqual({ status: "connected" });
      expect(connectionA.ensureConnectedCalls).toBe(0);
      expect(connectionB.ensureConnectedCalls).toBe(0);
      connectionA.setConnectionState({ status: "disconnected", reason: "backgrounded" });
      connectionB.setConnectionState({ status: "disconnected", reason: "backgrounded" });

      changeAppState("active");
      expect(connectionA.reconnectEnabledChanges.at(-1)).toBe(true);
      expect(connectionB.reconnectEnabledChanges.at(-1)).toBe(true);
      expect(connectionA.ensureConnectedCalls).toBe(1);
      expect(connectionB.ensureConnectedCalls).toBe(1);
      expect(store.getSnapshot(hostA.serverId)?.connectionStatus).toBe("online");
      expect(store.getSnapshot(hostB.serverId)?.connectionStatus).toBe("online");

      unbind();
      store.syncHosts([]);
    },
  );

  it("revokes push notifications before removing a host", async () => {
    const host = makeHost({ connections: [makeHost().connections[0]!] });
    const revocation = createDeferred<void>();
    const storage = createMemoryHostRuntimeStorage({
      "@byspace:daemon-registry": JSON.stringify([host]),
      "@byspace:e2e": "1",
    });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage,
      deps: makeDeps({}, []),
      revokePushNotifications: async ({ serverId }) => {
        expect(serverId).toBe(host.serverId);
        expect(store.getHosts().map((candidate) => candidate.serverId)).toEqual([host.serverId]);
        await revocation.promise;
      },
    });
    await store.boot();

    const removal = store.removeHost(host.serverId);
    expect(store.getHosts().map((candidate) => candidate.serverId)).toEqual([host.serverId]);
    revocation.resolve();
    await removal;

    expect(store.getHosts()).toEqual([]);
  });

  it("clears the old relay route, password, and key trust when the daemon identity is replaced", async () => {
    const oldRelay: HostConnection = {
      id: "relay:relay-old.byspace.test:443",
      type: "relay",
      relayEndpoint: "relay-old.byspace.test:443",
      daemonPublicKeyB64: "pk_old",
    };
    const host = makeHost({
      serverId: "srv_relay_rekey",
      connections: [oldRelay],
      password: "old-password",
    });
    const storage = createMemoryHostRuntimeStorage({
      "@byspace:daemon-registry": JSON.stringify([host]),
      "@byspace:e2e": "1",
    });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage,
      deps: makeDeps({}, []),
    });
    await store.boot();
    await acceptHostKey(storage, host);
    expect(await judgeHostKey(storage, host)).toBe("trusted");

    await store.upsertRelayConnection({
      serverId: host.serverId,
      relayEndpoint: "relay-new.byspace.test:443",
      daemonPublicKeyB64: "pk_new",
    });

    const updated = store.getHosts().find((candidate) => candidate.serverId === host.serverId);
    expect(updated?.connections).toEqual([
      {
        id: "relay:relay-new.byspace.test:443",
        type: "relay",
        relayEndpoint: "relay-new.byspace.test:443",
        daemonPublicKeyB64: "pk_new",
      },
    ]);
    expect(updated?.password).toBeUndefined();
    expect(updated ? await judgeHostKey(storage, updated) : null).toBe("first-seen");
    store.syncHosts([]);
  });

  it("removes the active route and switches to a remaining route", async () => {
    const host = makeHost({
      serverId: "srv_remove_active",
    });
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const storage = createMemoryHostRuntimeStorage({
      "@byspace:daemon-registry": JSON.stringify([host]),
      "@byspace:e2e": "1",
    });
    const connections: FakeDaemonConnection[] = [];
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage,
      deps: makeDeps(
        {
          [direct.id]: 10,
          [relay.id]: 50,
        },
        connections,
      ),
    });
    await store.boot();
    await waitForHostOnline(store, host.serverId);
    const oldActive = expectFakeConnection(store.getSnapshot(host.serverId)?.daemonConnection);
    expect(store.getSnapshot(host.serverId)?.activeConnectionId).toBe(direct.id);

    await store.removeConnection(host.serverId, direct.id);

    const snapshot = store.getSnapshot(host.serverId);
    expect(snapshot?.activeConnectionId).toBe(relay.id);
    expect(snapshot?.connectionStatus).toBe("online");
    expect(oldActive.isDisposed()).toBe(true);
    expect(snapshot?.probeByConnectionId.has(direct.id)).toBe(false);
    store.syncHosts([]);
  });

  it("appends a new route after saved routes without adding a preferred connection field", async () => {
    const first: HostConnection = {
      id: "direct:first.byspace.test:6777",
      type: "directTcp",
      endpoint: "first.byspace.test:6777",
      useTls: false,
    };
    const second: HostConnection = {
      id: "direct:second.byspace.test:6777",
      type: "directTcp",
      endpoint: "second.byspace.test:6777",
      useTls: false,
    };
    const host = makeHost({
      serverId: "srv_order",
      connections: [first, second],
    });
    const storage = createMemoryHostRuntimeStorage({
      "@byspace:daemon-registry": JSON.stringify([host]),
      "@byspace:e2e": "1",
    });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage,
      deps: makeDeps({}, []),
    });
    await store.boot();

    await store.upsertDirectConnection({
      serverId: host.serverId,
      endpoint: "third.byspace.test:6777",
    });

    const updated = store.getHosts().find((candidate) => candidate.serverId === host.serverId);
    expect(updated?.connections.map((connection) => connection.id)).toEqual([
      first.id,
      second.id,
      "direct:third.byspace.test:6777",
    ]);
    const persisted = JSON.parse(
      (await storage.getItem("@byspace:daemon-registry")) ?? "[]",
    ) as Array<Record<string, unknown>>;
    expect(persisted[0]?.connections).toHaveLength(3);
    expect(persisted[0]).not.toHaveProperty("preferredConnectionId");
    store.syncHosts([]);
  });

  it("persists connection priority and rejects incomplete reordering", async () => {
    const host = makeHost();
    const storage = createMemoryHostRuntimeStorage({
      "@byspace:daemon-registry": JSON.stringify([host]),
      "@byspace:e2e": "1",
    });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage,
      deps: makeDeps({}, []),
    });
    await store.boot();
    const reversedIds = host.connections.map((connection) => connection.id).toReversed();

    await expect(store.reorderConnections(host.serverId, [reversedIds[0]!])).rejects.toThrow(
      "Connection order does not match saved connections",
    );
    await store.reorderConnections(host.serverId, reversedIds);

    const updated = store.getHosts().find((candidate) => candidate.serverId === host.serverId);
    expect(updated?.connections.map((connection) => connection.id)).toEqual(reversedIds);
    const persisted = JSON.parse(
      (await storage.getItem("@byspace:daemon-registry")) ?? "[]",
    ) as HostProfile[];
    expect(persisted[0]?.connections.map((connection) => connection.id)).toEqual(reversedIds);
    store.syncHosts([]);
  });

  it("persists a device-local pinned route across reorder and unpins it", async () => {
    const host = makeHost({ serverId: "srv_pin" });
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const storage = createMemoryHostRuntimeStorage({
      "@byspace:daemon-registry": JSON.stringify([host]),
      "@byspace:e2e": "1",
    });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage,
      deps: makeDeps({}, []),
    });
    await store.boot();

    await store.setPinnedConnection(host.serverId, relay.id);
    let updated = store.getHosts().find((candidate) => candidate.serverId === host.serverId);
    expect(updated?.pinnedConnectionId).toBe(relay.id);
    let persisted = JSON.parse(
      (await storage.getItem("@byspace:daemon-registry")) ?? "[]",
    ) as HostProfile[];
    expect(persisted[0]?.pinnedConnectionId).toBe(relay.id);

    await store.reorderConnections(host.serverId, [relay.id, direct.id]);
    updated = store.getHosts().find((candidate) => candidate.serverId === host.serverId);
    expect(updated?.connections.map((connection) => connection.id)).toEqual([relay.id, direct.id]);
    expect(updated?.pinnedConnectionId).toBe(relay.id);

    await store.setPinnedConnection(host.serverId, null);
    updated = store.getHosts().find((candidate) => candidate.serverId === host.serverId);
    expect(updated?.pinnedConnectionId).toBeNull();
    persisted = JSON.parse(
      (await storage.getItem("@byspace:daemon-registry")) ?? "[]",
    ) as HostProfile[];
    expect(persisted[0]?.pinnedConnectionId).toBeNull();
    await expect(store.setPinnedConnection(host.serverId, "missing")).rejects.toThrow();
    store.syncHosts([]);
  });

  it("clears the pin when its route is removed", async () => {
    const host = makeHost({ serverId: "srv_pin_remove" });
    const [direct, relay] = host.connections;
    if (!direct || !relay) throw new Error("missing test connections");
    const storage = createMemoryHostRuntimeStorage({
      "@byspace:daemon-registry": JSON.stringify([{ ...host, pinnedConnectionId: direct.id }]),
      "@byspace:e2e": "1",
    });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage,
      deps: makeDeps({ [direct.id]: 10, [relay.id]: 50 }, []),
    });
    await store.boot();

    await store.removeConnection(host.serverId, direct.id);

    const updated = store.getHosts().find((candidate) => candidate.serverId === host.serverId);
    expect(updated?.pinnedConnectionId).toBeNull();
    const persisted = JSON.parse(
      (await storage.getItem("@byspace:daemon-registry")) ?? "[]",
    ) as HostProfile[];
    expect(persisted[0]?.pinnedConnectionId).toBeNull();
    store.syncHosts([]);
  });

  it("revokes push notifications when removing a host's final connection", async () => {
    const host = makeHost({ connections: [makeHost().connections[0]!] });
    const revokedServerIds: string[] = [];
    const storage = createMemoryHostRuntimeStorage({
      "@byspace:daemon-registry": JSON.stringify([host]),
      "@byspace:e2e": "1",
    });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage,
      deps: makeDeps({}, []),
      revokePushNotifications: async ({ serverId }) => {
        revokedServerIds.push(serverId);
      },
    });
    await store.boot();

    await store.removeConnection(host.serverId, host.connections[0]!.id);

    expect(revokedServerIds).toEqual([host.serverId]);
    expect(store.getHosts()).toEqual([]);
  });

  it("loads the host registry and restores its cached directory", async () => {
    const host = makeHost();
    const storage = createMemoryHostRuntimeStorage();
    let fullScans = 0;
    const backingStore = createMemoryReplicaRowStore();
    const replicaRowStore: ReplicaRowStore = {
      ...backingStore,
      read: async (...args) => {
        fullScans += 1;
        return backingStore.read(...args);
      },
    };
    await storage.setItem("@byspace:daemon-registry", JSON.stringify([host]));
    await storage.setItem("@byspace:e2e", "1");
    const session = useSessionStore.getState();

    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage,
      replicaRowStore,
      deps: {
        createConnection: () => {
          throw new Error("createConnection should not be called");
        },
        connectToDaemon: async () => {
          throw new Error("connectToDaemon should not be called");
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });
    const registryLoaded = onceHostListMatches(store, () => store.isHostRegistryLoaded());
    store.boot();
    await registryLoaded;

    await vi.waitFor(() => expect(fullScans).toBe(1));
    expect(useSessionStore.getState().sessions[host.serverId]).toMatchObject({
      connection: null,
      hasHydratedAgents: false,
      hasHydratedWorkspaces: false,
    });
    expect(useSessionStore.getState().sessions[host.serverId]?.agents.size).toBe(0);
    expect(useSessionStore.getState().sessions[host.serverId]?.workspaces.size).toBe(0);

    store.syncHosts([]);
    session.clearSession(host.serverId);
  });

  it("marks the host registry loaded after boot reads storage", async () => {
    const previousOverride = process.env.BYSPACE_LOCAL_DAEMON;
    process.env.BYSPACE_LOCAL_DAEMON = "not-an-endpoint";
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => {
          throw new Error("createConnection should not be called");
        },
        connectToDaemon: async () => {
          throw new Error("connectToDaemon should not be called");
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    try {
      let hostListNotifications = 0;
      let unsubscribeHostList = () => {};
      const registryLoaded = new Promise<void>((resolve) => {
        unsubscribeHostList = store.subscribeHostList(() => {
          hostListNotifications += 1;
          if (store.isHostRegistryLoaded()) {
            unsubscribeHostList();
            resolve();
          }
        });
      });

      store.boot();
      await registryLoaded;

      expect(store.isHostRegistryLoaded()).toBe(true);
      expect(hostListNotifications).toBe(2);
    } finally {
      if (previousOverride === undefined) {
        delete process.env.BYSPACE_LOCAL_DAEMON;
      } else {
        process.env.BYSPACE_LOCAL_DAEMON = previousOverride;
      }
    }
  });

  it("exposes the default appearance for a host stored before the field existed", async () => {
    const storage = createMemoryHostRuntimeStorage();
    await storage.setItem(
      "@byspace:daemon-registry",
      JSON.stringify([
        {
          serverId: "srv_legacy",
          label: "Legacy",
          connections: [
            {
              id: "direct:localhost:6777",
              type: "directTcp",
              endpoint: "localhost:6777",
            },
          ],
        },
      ]),
    );
    await storage.setItem("@byspace:e2e", "1");
    const store = createAppearanceStore(storage);

    const registryLoaded = onceHostListMatches(store, () => store.isHostRegistryLoaded());
    store.boot();
    await registryLoaded;

    expect(store.getHosts()[0]?.appearance).toEqual({ color: "none", badgeDisplay: "auto" });

    store.syncHosts([]);
  });

  it("records a chosen host color and writes it through to storage", async () => {
    const host = makeHost({ serverId: "srv_appearance", updatedAt: new Date(0).toISOString() });
    const storage = createMemoryHostRuntimeStorage();
    await storage.setItem("@byspace:daemon-registry", JSON.stringify([host]));
    await storage.setItem("@byspace:e2e", "1");
    const store = createAppearanceStore(storage);

    const registryLoaded = onceHostListMatches(store, () => store.isHostRegistryLoaded());
    store.boot();
    await registryLoaded;

    const hostListChanged = onceHostListMatches(
      store,
      () => store.getHosts()[0]?.appearance.color === "teal",
    );
    await store.setHostColor("srv_appearance", "teal");
    await hostListChanged;

    const updated = store.getHosts()[0];
    expect(updated?.appearance).toEqual({ color: "teal", badgeDisplay: "auto" });
    expect(updated?.updatedAt).not.toBe(host.updatedAt);

    const persisted = await storage.getItem("@byspace:daemon-registry");
    expect(JSON.parse(persisted ?? "[]")[0].appearance).toEqual({
      color: "teal",
      badgeDisplay: "auto",
    });

    store.syncHosts([]);
  });

  it("records a chosen badge display without disturbing the color", async () => {
    const host = makeHost({
      serverId: "srv_appearance",
      appearance: { color: "amber", badgeDisplay: "auto" },
    });
    const storage = createMemoryHostRuntimeStorage();
    await storage.setItem("@byspace:daemon-registry", JSON.stringify([host]));
    await storage.setItem("@byspace:e2e", "1");
    const store = createAppearanceStore(storage);

    const registryLoaded = onceHostListMatches(store, () => store.isHostRegistryLoaded());
    store.boot();
    await registryLoaded;

    const hostListChanged = onceHostListMatches(
      store,
      () => store.getHosts()[0]?.appearance.badgeDisplay === "icon",
    );
    await store.setHostBadgeDisplay("srv_appearance", "icon");
    await hostListChanged;

    expect(store.getHosts()[0]?.appearance).toEqual({ color: "amber", badgeDisplay: "icon" });

    const persisted = await storage.getItem("@byspace:daemon-registry");
    expect(JSON.parse(persisted ?? "[]")[0].appearance).toEqual({
      color: "amber",
      badgeDisplay: "icon",
    });

    store.syncHosts([]);
  });

  it("keeps host appearance unchanged when persistence fails", async () => {
    const host = makeHost({ serverId: "srv_appearance" });
    const storage = createMemoryHostRuntimeStorage();
    await storage.setItem("@byspace:daemon-registry", JSON.stringify([host]));
    await storage.setItem("@byspace:e2e", "1");
    const store = createAppearanceStore(storage);

    const registryLoaded = onceHostListMatches(store, () => store.isHostRegistryLoaded());
    store.boot();
    await registryLoaded;

    storage.setItem = async () => {
      throw new Error("disk full");
    };

    await expect(store.setHostColor("srv_appearance", "teal")).rejects.toThrow("disk full");
    expect(store.getHosts()[0]?.appearance).toEqual(defaultHostAppearance());

    store.syncHosts([]);
  });

  it("serializes overlapping host appearance writes", async () => {
    const host = makeHost({ serverId: "srv_appearance" });
    const storage = createMemoryHostRuntimeStorage();
    await storage.setItem("@byspace:daemon-registry", JSON.stringify([host]));
    await storage.setItem("@byspace:e2e", "1");
    const store = createAppearanceStore(storage);

    const registryLoaded = onceHostListMatches(store, () => store.isHostRegistryLoaded());
    store.boot();
    await registryLoaded;

    const firstWrite = createDeferred<void>();
    let writeCount = 0;
    const setItem = storage.setItem.bind(storage);
    storage.setItem = async (key, value) => {
      writeCount += 1;
      if (writeCount === 1) await firstWrite.promise;
      await setItem(key, value);
    };

    const color = store.setHostColor("srv_appearance", "teal");
    const display = store.setHostBadgeDisplay("srv_appearance", "icon");
    // The appearance mutation awaits the registry-load gate first, so the first
    // write starts after a few microtask hops, not one.
    await vi.waitFor(() => expect(writeCount).toBe(1));

    firstWrite.resolve();
    await Promise.all([color, display]);

    expect(store.getHosts()[0]?.appearance).toEqual({ color: "teal", badgeDisplay: "icon" });
    const persistedHosts = JSON.parse((await storage.getItem("@byspace:daemon-registry")) ?? "[]");
    expect(persistedHosts[0]?.appearance).toEqual({ color: "teal", badgeDisplay: "icon" });
    store.syncHosts([]);
  });

  it("tracks connection status transitions independently of agent panels", async () => {
    useHostRuntimeClock();
    const host = makeHost({
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async ({ host: hostProfile }) => ({
          connection: fakeConnection,
          serverId: hostProfile.serverId,
          hostname: hostProfile.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    store.syncHosts([host]);
    await waitForHostOnline(store, host.serverId);
    await vi.advanceTimersByTimeAsync(1_500);

    const outageStartedAt = Date.now();
    fakeConnection.setConnectionState({ status: "disconnected", reason: "transport closed" });
    expect(store.getConnectionStatusSince(host.serverId)).toBe(outageStartedAt);

    await vi.advanceTimersByTimeAsync(500);
    expect(store.getConnectionStatusSince(host.serverId)).toBe(outageStartedAt);

    const reconnectStartedAt = Date.now();
    fakeConnection.setConnectionState({ status: "connected" });
    expect(store.getConnectionStatusSince(host.serverId)).toBe(reconnectStartedAt);

    store.syncHosts([]);
  });

  it("loads an agent directory only after a consumer requests it", async () => {
    const host = makeHost({
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async ({ host: hostProfile }) => ({
          connection: fakeConnection,
          serverId: hostProfile.serverId,
          hostname: hostProfile.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    useSessionStore.getState().initializeSession(host.serverId, fakeConnection, 1);
    useSessionStore.getState().updateSessionServerInfo(host.serverId, {
      serverId: host.serverId,
      hostname: null,
      version: "test",
    });
    store.syncHosts([host]);
    await waitForHostOnline(store, host.serverId);
    expect(fakeConnection.fetchAgentsCalls).toHaveLength(0);
    const releaseDemand = store.acquireDirectoryDemand(host.serverId);
    await fakeConnection.waitForFetches(1);
    await vi.waitFor(() => {
      expect(store.getSnapshot(host.serverId)?.agentDirectoryStatus).toBe("ready");
    });

    expect(fakeConnection.fetchAgentsCalls).toHaveLength(1);
    expect(fakeConnection.fetchAgentsCalls[0]).toEqual({
      scope: "active",
      sort: [{ key: "updated_at", direction: "desc" }],
      subscribe: {},
      page: { limit: 200 },
      sync: {},
    });

    const snapshot = store.getSnapshot(host.serverId);
    expect(snapshot?.agentDirectoryStatus).toBe("ready");
    expect(snapshot?.hasEverLoadedAgentDirectory).toBe(true);

    fakeConnection.setConnectionState({ status: "disconnected", reason: "transport closed" });
    fakeConnection.setConnectionState({ status: "connected" });
    await fakeConnection.waitForFetches(2);
    expect(fakeConnection.fetchAgentsCalls[1]).toMatchObject({ subscribe: {} });

    await store.refreshAgentDirectory({ serverId: host.serverId });
    expect(fakeConnection.fetchAgentsCalls[2]).toEqual({
      scope: "active",
      sort: [{ key: "updated_at", direction: "desc" }],
      page: { limit: 200 },
      sync: {},
    });

    releaseDemand();
    store.syncHosts([]);
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("owns the session replica for the registered host lifecycle", async () => {
    const host = makeHost({
      serverId: "srv_no_session",
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async ({ host: hostProfile }) => ({
          connection: fakeConnection,
          serverId: hostProfile.serverId,
          hostname: hostProfile.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    store.syncHosts([host]);
    await waitForHostOnline(store, host.serverId);
    const load = store.refreshAgentDirectory({
      serverId: host.serverId,
      subscribe: { subscriptionId: "app:srv_no_session" },
      page: { limit: 200 },
    });
    await fakeConnection.waitForFetches(1);
    await load;

    const session = useSessionStore.getState().sessions[host.serverId];
    expect(session?.connection).toBe(fakeConnection);
    expect(session?.connectionGeneration).toBe(1);
    expect(fakeConnection.fetchAgentsCalls).toHaveLength(1);
    expect(fakeConnection.fetchAgentsCalls[0]).toEqual({
      scope: "active",
      sort: [{ key: "updated_at", direction: "desc" }],
      subscribe: { subscriptionId: "app:srv_no_session" },
      page: { limit: 200 },
      sync: {},
    });

    store.syncHosts([]);
    expect(useSessionStore.getState().sessions[host.serverId]).toBeUndefined();
  });

  it("owns one viewed timeline across reconnects, mounts, and host removal", async () => {
    const host = makeHost({
      serverId: "srv_viewed_owner",
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => connectedProbeDaemonConnection(fakeConnection),
        connectToDaemon: async ({ host: hostProfile }) => ({
          connection: connectedProbeDaemonConnection(fakeConnection),
          serverId: hostProfile.serverId,
          hostname: hostProfile.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    store.syncHosts([host]);
    try {
      await waitForHostOnline(store, host.serverId);
      const owner = store.getViewedTimelineOwner(host.serverId);
      expect(store.getViewedTimelineOwner(host.serverId)).toBe(owner);
      expect(useSessionStore.getState().sessions[host.serverId]?.viewedTimelineSync).toBe(owner);

      owner.replaceVisibleAgentIds("workspace", ["agent-1"]);
      await vi.waitFor(() => expect(fakeConnection.timelineSubscriptions).toEqual([["agent-1"]]));
      await vi.waitFor(() => expect(fakeConnection.fetchAgentTimelineCalls).toHaveLength(1));
      expect(fakeConnection.fetchAgentTimelineCalls[0]).toMatchObject({
        agentId: "agent-1",
        request: { direction: "tail", projection: "projected" },
      });

      const key = "agent-1:pending";
      const session = useSessionStore.getState();
      session.setPendingPermissions(
        host.serverId,
        new Map([
          [
            key,
            {
              key,
              agentId: "agent-1",
              request: {
                id: "pending",
                kind: "tool",
                provider: "codex",
                name: "approval",
                title: "Private",
              },
            },
          ],
        ]),
      );
      fakeConnection.setConnectionState({ status: "disconnected", reason: "transport closed" });
      fakeConnection.setConnectionState({ status: "connected" });
      expect(useSessionStore.getState().sessions[host.serverId]?.pendingPermissions.size).toBe(0);
      await vi.waitFor(() =>
        expect(fakeConnection.timelineSubscriptions).toEqual([["agent-1"], ["agent-1"]]),
      );
      expect(store.getViewedTimelineOwner(host.serverId)).toBe(owner);

      owner.replaceVisibleAgentIds("second-window", ["agent-1"]);
      expect(store.getViewedTimelineOwner(host.serverId)).toBe(owner);
      expect(useSessionStore.getState().sessions[host.serverId]?.viewedTimelineSync).toBe(owner);
    } finally {
      store.syncHosts([]);
    }

    expect(useSessionStore.getState().sessions[host.serverId]).toBeUndefined();
    expect(() => store.getViewedTimelineOwner(host.serverId)).toThrow("Unknown host runtime");
  });

  it("applies authoritative timeline replies through the host-owned viewed timeline", async () => {
    const host = makeHost({
      serverId: "srv_viewed_timeline_reply",
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => connectedProbeDaemonConnection(fakeConnection),
        connectToDaemon: async ({ host: hostProfile }) => ({
          connection: connectedProbeDaemonConnection(fakeConnection),
          serverId: hostProfile.serverId,
          hostname: hostProfile.label ?? null,
        }),
        getConnectionId: async () => "cid_viewed_timeline_reply",
      },
    });

    store.syncHosts([host]);
    try {
      await waitForHostOnline(store, host.serverId);
      const owner = store.getViewedTimelineOwner(host.serverId);
      owner.replaceVisibleAgentIds("workspace", ["agent-1"]);
      await vi.waitFor(() => expect(fakeConnection.fetchAgentTimelineCalls).toHaveLength(1));

      store.applyAgentTimelineResponse(host.serverId, {
        requestId: "timeline-reply",
        agentId: "agent-1",
        agent: null,
        direction: "tail",
        projection: "projected",
        reset: false,
        epoch: "epoch-1",
        window: { minSeq: 1, maxSeq: 0, nextSeq: 1 },
        startCursor: null,
        endCursor: null,
        entries: [],
        error: null,
        hasNewer: false,
        hasOlder: false,
        staleCursor: false,
        gap: false,
      });

      expect(
        selectAgentTimelineState(useSessionStore.getState().sessions[host.serverId], "agent-1"),
      ).toMatchObject({ status: "synced" });
      expect(useSessionStore.getState().sessions[host.serverId]?.viewedTimelineSync).toBe(owner);
    } finally {
      store.syncHosts([]);
    }
  });

  it("creates one fresh viewed timeline owner when a removed host is re-added", async () => {
    const host = makeHost({
      serverId: "srv_viewed_re_add",
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    let activeConnection = new FakeDaemonConnection();
    activeConnection.setConnectionState({ status: "connected" });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => connectedProbeDaemonConnection(activeConnection),
        connectToDaemon: async ({ host: hostProfile }) => {
          activeConnection.setConnectionState({ status: "connected" });
          return {
            connection: connectedProbeDaemonConnection(activeConnection),
            serverId: hostProfile.serverId,
            hostname: hostProfile.label ?? null,
          };
        },
        getConnectionId: async () => "cid_viewed_re_add",
      },
    });

    store.syncHosts([host]);
    try {
      await waitForHostOnline(store, host.serverId);
      const firstOwner = store.getViewedTimelineOwner(host.serverId);
      firstOwner.replaceVisibleAgentIds("workspace", ["agent-1"]);
      await vi.waitFor(() => expect(activeConnection.timelineSubscriptions).toEqual([["agent-1"]]));

      store.syncHosts([]);
      expect(useSessionStore.getState().sessions[host.serverId]).toBeUndefined();
      activeConnection = new FakeDaemonConnection();
      activeConnection.setConnectionState({ status: "connected" });

      store.syncHosts([host]);
      await waitForHostOnline(store, host.serverId);
      const secondOwner = store.getViewedTimelineOwner(host.serverId);
      expect(secondOwner).not.toBe(firstOwner);
      expect(useSessionStore.getState().sessions[host.serverId]?.viewedTimelineSync).toBe(
        secondOwner,
      );
      secondOwner.replaceVisibleAgentIds("workspace", ["agent-2"]);
      await vi.waitFor(() => expect(activeConnection.timelineSubscriptions).toEqual([["agent-2"]]));
      expect(activeConnection.timelineSubscriptions).toHaveLength(1);
    } finally {
      store.syncHosts([]);
    }
  });

  it("fetches all pages during bootstrap within the active agent scope", async () => {
    const host = makeHost({
      serverId: "srv_paged",
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    fakeConnection.fetchAgentsResponses.push(
      makeFetchAgentsPayload({
        entries: [
          makeFetchAgentsEntry({
            id: "agent-recent",
            cwd: "/workspaces/byspace",
            updatedAt: "2026-03-04T12:00:00.000Z",
            title: "Recent agent",
          }),
        ],
        hasMore: true,
        nextCursor: "cursor-page-2",
        subscriptionId: "app:srv_paged",
      }),
      makeFetchAgentsPayload({
        entries: [
          makeFetchAgentsEntry({
            id: "agent-stale-attention",
            cwd: "/workspaces/byspace-pr67-review",
            updatedAt: "2026-02-20T08:00:00.000Z",
            title: "Needs triage",
            requiresAttention: true,
            attentionReason: "error",
          }),
        ],
        hasMore: false,
      }),
    );
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async ({ host: hostProfile }) => ({
          connection: fakeConnection,
          serverId: hostProfile.serverId,
          hostname: hostProfile.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    useSessionStore.getState().initializeSession(host.serverId, fakeConnection, 1);
    store.syncHosts([host]);
    await waitForHostOnline(store, host.serverId);
    const load = store.refreshAgentDirectory({
      serverId: host.serverId,
      subscribe: { subscriptionId: "app:srv_paged" },
      page: { limit: 200 },
    });
    await fakeConnection.waitForFetches(2);
    await load;

    expect(fakeConnection.fetchAgentsCalls).toHaveLength(2);
    expect(fakeConnection.fetchAgentsCalls[0]).toEqual({
      scope: "active",
      sort: [{ key: "updated_at", direction: "desc" }],
      subscribe: { subscriptionId: "app:srv_paged" },
      page: { limit: 200 },
      sync: {},
    });
    expect(fakeConnection.fetchAgentsCalls[1]).toEqual({
      scope: "active",
      sort: [{ key: "updated_at", direction: "desc" }],
      page: { limit: 200, cursor: "cursor-page-2" },
    });

    const staleAgent =
      useSessionStore.getState().sessions[host.serverId]?.agents?.get("agent-stale-attention") ??
      null;
    expect(staleAgent?.requiresAttention).toBe(true);
    expect(staleAgent?.attentionReason).toBe("error");

    const snapshot = store.getSnapshot(host.serverId);
    expect(snapshot?.agentDirectoryStatus).toBe("ready");
    expect(snapshot?.hasEverLoadedAgentDirectory).toBe(true);

    store.syncHosts([]);
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("replays agent updates received while a later bootstrap page is loading", async () => {
    const host = makeHost({
      serverId: "srv_paged_delta",
      connections: [{ id: "direct:lan:6767", type: "directTcp", endpoint: "lan:6767" }],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    let finishPageTwo!: (payload: Awaited<ReturnType<AgentClient["fetchAgents"]>>) => void;
    const pageTwo = new Promise<Awaited<ReturnType<AgentClient["fetchAgents"]>>>((resolve) => {
      finishPageTwo = resolve;
    });
    const pageOneAgent = makeFetchAgentsEntry({
      id: "agent-a",
      cwd: "/repo",
      updatedAt: "2026-07-12T10:00:00.000Z",
      title: "snapshot",
    });
    const recoveredAgent = makeFetchAgentsEntry({
      id: "agent-recovered",
      cwd: "/repo",
      updatedAt: "2026-07-12T10:00:00.000Z",
      title: "before refresh",
    });
    fakeConnection.fetchAgentsResponses.push(
      makeFetchAgentsPayload({
        entries: [pageOneAgent],
        hasMore: true,
        nextCursor: "page-two",
        subscriptionId: "app:srv_paged_delta",
      }),
      pageTwo,
    );
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async () => ({
          connection: fakeConnection,
          serverId: host.serverId,
          hostname: null,
        }),
        getConnectionId: async () => "cid_paged_delta",
      },
    });
    const sessionStore = useSessionStore.getState();
    sessionStore.initializeSession(host.serverId, fakeConnection, 1);
    sessionStore.setAgents(
      host.serverId,
      new Map([[recoveredAgent.agent.id, replicaAgent(recoveredAgent.agent, host.serverId)]]),
    );
    sessionStore.setAgentTimelineCursor(
      host.serverId,
      new Map([[recoveredAgent.agent.id, { epoch: "epoch", startSeq: 10, endSeq: 20 }]]),
    );
    store.syncHosts([host]);
    await waitForHostOnline(store, host.serverId);
    const load = store.refreshAgentDirectory({
      serverId: host.serverId,
      subscribe: { subscriptionId: "app:srv_paged_delta" },
      page: { limit: 200 },
    });
    await fakeConnection.waitForFetches(2);

    fakeConnection.agentUpdate({
      kind: "upsert",
      agent: { ...pageOneAgent.agent, title: "live" },
      project: pageOneAgent.project,
    });
    fakeConnection.agentUpdate({
      kind: "upsert",
      agent: { ...recoveredAgent.agent, title: "recovered by delta" },
      project: recoveredAgent.project,
    });
    finishPageTwo(
      makeFetchAgentsPayload({
        entries: [
          makeFetchAgentsEntry({
            id: "agent-b",
            cwd: "/repo",
            updatedAt: "2026-07-12T09:00:00.000Z",
          }),
        ],
      }),
    );
    await load;

    expect(
      Array.from(useSessionStore.getState().sessions[host.serverId]?.agents.values() ?? []).map(
        (agent) => [agent.id, agent.title],
      ),
    ).toEqual([
      ["agent-a", "live"],
      ["agent-b", null],
      ["agent-recovered", "recovered by delta"],
    ]);
    expect(
      useSessionStore
        .getState()
        .sessions[host.serverId]?.agentTimelineCursor.get(recoveredAgent.agent.id),
    ).toEqual({ epoch: "epoch", startSeq: 10, endSeq: 20 });

    const agentB = makeFetchAgentsEntry({
      id: "agent-b",
      cwd: "/repo",
      updatedAt: "2026-07-12T11:00:00.000Z",
      title: "immediate",
    });
    fakeConnection.agentUpdate({ kind: "upsert", agent: agentB.agent, project: agentB.project });
    expect(useSessionStore.getState().sessions[host.serverId]?.agents.get("agent-b")?.title).toBe(
      "immediate",
    );
    fakeConnection.agentUpdate({ kind: "remove", agentId: "agent-b" });
    expect(useSessionStore.getState().sessions[host.serverId]?.agents.has("agent-b")).toBe(false);

    store.syncHosts([]);
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("applies agent updates received during initial directory bootstrap", async () => {
    const host = makeHost({
      serverId: "srv_pre_session",
      connections: [{ id: "direct:lan:6767", type: "directTcp", endpoint: "lan:6767" }],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    const snapshotEntry = makeFetchAgentsEntry({
      id: "agent-pre-session",
      cwd: "/repo",
      updatedAt: "2026-07-12T10:00:00.000Z",
      title: "snapshot",
    });
    fakeConnection.fetchAgentsResponses.push(makeFetchAgentsPayload({ entries: [snapshotEntry] }));
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async () => ({
          connection: fakeConnection,
          serverId: host.serverId,
          hostname: null,
        }),
        getConnectionId: async () => "cid_pre_session",
      },
    });

    store.syncHosts([host]);
    await fakeConnection.waitForAgentUpdates();
    const load = store.refreshAgentDirectory({
      serverId: host.serverId,
      subscribe: { subscriptionId: `app:${host.serverId}` },
      page: { limit: 200 },
    });
    fakeConnection.agentUpdate({
      kind: "upsert",
      agent: { ...snapshotEntry.agent, title: "before-session" },
      project: snapshotEntry.project,
    });
    useSessionStore.getState().updateSessionServerInfo(host.serverId, {
      serverId: host.serverId,
      hostname: null,
      version: "test",
    });
    await fakeConnection.waitForFetches(1);
    await load;

    expect(
      useSessionStore.getState().sessions[host.serverId]?.agents.get("agent-pre-session")?.title,
    ).toBe("before-session");

    store.syncHosts([]);
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("rejects a superseded refresh without overwriting the newer replica", async () => {
    const host = makeHost({
      serverId: "srv_overlap",
      connections: [{ id: "direct:lan:6767", type: "directTcp", endpoint: "lan:6767" }],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    fakeConnection.fetchAgentsResponses.push(makeFetchAgentsPayload({ entries: [] }));
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async () => ({
          connection: fakeConnection,
          serverId: host.serverId,
          hostname: null,
        }),
        getConnectionId: async () => "cid_overlap",
      },
    });
    useSessionStore.getState().initializeSession(host.serverId, fakeConnection, 1);
    store.syncHosts([host]);
    await waitForHostOnline(store, host.serverId);
    await store.refreshAgentDirectory({ serverId: host.serverId });
    const olderPage = new Deferred<Awaited<ReturnType<AgentClient["fetchAgents"]>>>();
    fakeConnection.fetchAgentsResponses.push(olderPage.promise);
    const olderRefresh = store.refreshAgentDirectory({ serverId: host.serverId });
    await fakeConnection.waitForFetches(2);
    const newerEntry = makeFetchAgentsEntry({
      id: "newer",
      cwd: "/repo",
      updatedAt: "2026-07-12T11:00:00.000Z",
    });
    fakeConnection.fetchAgentsResponses.push(makeFetchAgentsPayload({ entries: [newerEntry] }));

    const newerRefresh = store.refreshAgentDirectory({ serverId: host.serverId });
    await fakeConnection.waitForFetches(3);
    await newerRefresh;
    olderPage.resolve(
      makeFetchAgentsPayload({
        entries: [
          makeFetchAgentsEntry({
            id: "older",
            cwd: "/repo",
            updatedAt: "2026-07-12T09:00:00.000Z",
          }),
        ],
      }),
    );
    await expect(olderRefresh).rejects.toThrow();

    fakeConnection.agentUpdate({
      kind: "upsert",
      agent: { ...newerEntry.agent, title: "after cleanup" },
      project: newerEntry.project,
    });

    expect(
      Array.from(useSessionStore.getState().sessions[host.serverId]?.agents.values() ?? []).map(
        ({ id, title }) => [id, title],
      ),
    ).toEqual([["newer", "after cleanup"]]);

    store.syncHosts([]);
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("replays inherited deltas when a superseding refresh fails", async () => {
    const host = makeHost({
      serverId: "srv_overlap_failure",
      connections: [{ id: "direct:lan:6767", type: "directTcp", endpoint: "lan:6767" }],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    fakeConnection.fetchAgentsResponses.push(makeFetchAgentsPayload({ entries: [] }));
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async () => ({
          connection: fakeConnection,
          serverId: host.serverId,
          hostname: null,
        }),
        getConnectionId: async () => "cid_overlap_failure",
      },
    });
    useSessionStore.getState().initializeSession(host.serverId, fakeConnection, 1);
    store.syncHosts([host]);
    await waitForHostOnline(store, host.serverId);
    await store.refreshAgentDirectory({ serverId: host.serverId });

    const olderPage = new Deferred<Awaited<ReturnType<AgentClient["fetchAgents"]>>>();
    fakeConnection.fetchAgentsResponses.push(olderPage.promise);
    const olderRefresh = store.refreshAgentDirectory({ serverId: host.serverId });
    await fakeConnection.waitForFetches(2);
    const liveEntry = makeFetchAgentsEntry({
      id: "live-delta",
      cwd: "/repo",
      updatedAt: "2026-07-17T10:00:00.000Z",
      title: "preserved",
    });
    fakeConnection.agentUpdate({
      kind: "upsert",
      agent: liveEntry.agent,
      project: liveEntry.project,
    });

    const newerPage = new Deferred<Awaited<ReturnType<AgentClient["fetchAgents"]>>>();
    fakeConnection.fetchAgentsResponses.push(newerPage.promise);
    const newerRefresh = store.refreshAgentDirectory({ serverId: host.serverId });
    await fakeConnection.waitForFetches(3);
    newerPage.reject(new Error("newer refresh failed"));
    await expect(newerRefresh).rejects.toThrow("newer refresh failed");

    expect(
      useSessionStore.getState().sessions[host.serverId]?.agents.get("live-delta")?.title,
    ).toBe("preserved");

    olderPage.resolve(makeFetchAgentsPayload({ entries: [] }));
    await expect(olderRefresh).rejects.toThrow();
    store.syncHosts([]);
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("rejects a refresh when the session generation changes before commit", async () => {
    const host = makeHost({
      serverId: "srv_stale_generation",
      connections: [{ id: "direct:lan:6767", type: "directTcp", endpoint: "lan:6767" }],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    const existingEntry = makeFetchAgentsEntry({
      id: "existing",
      cwd: "/repo",
      updatedAt: "2026-07-12T10:00:00.000Z",
    });
    fakeConnection.fetchAgentsResponses.push(makeFetchAgentsPayload({ entries: [existingEntry] }));
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async () => ({
          connection: fakeConnection,
          serverId: host.serverId,
          hostname: null,
        }),
        getConnectionId: async () => "cid_stale_generation",
      },
    });
    const sessionStore = useSessionStore.getState();
    sessionStore.initializeSession(host.serverId, fakeConnection, 1);
    store.syncHosts([host]);
    await waitForHostOnline(store, host.serverId);
    await store.refreshAgentDirectory({ serverId: host.serverId });
    const stalePage = new Deferred<Awaited<ReturnType<AgentClient["fetchAgents"]>>>();
    fakeConnection.fetchAgentsResponses.push(stalePage.promise);

    const refresh = store.refreshAgentDirectory({ serverId: host.serverId });
    await fakeConnection.waitForFetches(2);
    sessionStore.updateSessionConnection(host.serverId, fakeConnection, 2);
    stalePage.resolve(
      makeFetchAgentsPayload({
        entries: [
          makeFetchAgentsEntry({
            id: "stale",
            cwd: "/repo",
            updatedAt: "2026-07-12T11:00:00.000Z",
          }),
        ],
      }),
    );

    await expect(refresh).rejects.toThrow();
    expect(
      Array.from(useSessionStore.getState().sessions[host.serverId]?.agents.keys() ?? []),
    ).toEqual(["existing"]);

    store.syncHosts([]);
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("waits for a live turn to close before draining under stale running status", async () => {
    const host = makeHost({ serverId: "srv_guarded_queue_drain" });
    const fakeConnection = new FakeDaemonConnection();
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async () => ({
          connection: fakeConnection,
          serverId: host.serverId,
          hostname: null,
        }),
        getConnectionId: async () => "cid_serialized_queue_drain",
      },
    });
    const sessionStore = useSessionStore.getState();
    sessionStore.initializeSession(host.serverId, fakeConnection, 1);
    sessionStore.setQueuedMessages(
      host.serverId,
      new Map([["agent", [{ id: "first", text: "send once", attachments: [] }]]]),
    );

    const entry = makeFetchAgentsEntry({
      id: "agent",
      cwd: "/repo",
      updatedAt: "2026-07-12T10:00:00.000Z",
    });
    const agent = replicaAgent(
      { ...entry.agent, status: "running", activeTurn: null },
      host.serverId,
    );
    sessionStore.setAgents(host.serverId, new Map([["agent", agent]]));
    store.drainQueuedAgentMessage(host.serverId, "agent");
    expect(
      useSessionStore.getState().sessions[host.serverId]?.queuedMessages.get("agent"),
    ).toHaveLength(1);
    expect(fakeConnection.sentAgentMessages).toHaveLength(0);
    // The turn close precedes the directory status update and cancel acknowledgement.
    store.drainQueuedAgentMessage(host.serverId, "agent", "turn-closed");
    expect(
      useSessionStore.getState().sessions[host.serverId]?.queuedMessages.get("agent"),
    ).toHaveLength(0);
    await fakeConnection.waitForSentMessages(1);
    expect(fakeConnection.sentAgentMessages).toHaveLength(1);
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("drains queued messages once for snapshot and buffered running transitions", async () => {
    const host = makeHost({
      serverId: "srv_queued_transitions",
      connections: [{ id: "direct:lan:6767", type: "directTcp", endpoint: "lan:6767" }],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    const pageTwo = new Deferred<Awaited<ReturnType<AgentClient["fetchAgents"]>>>();
    const snapshotAgent = makeFetchAgentsEntry({
      id: "snapshot-transition",
      cwd: "/repo",
      updatedAt: "2026-07-12T10:00:00.000Z",
    });
    const bufferedAgent = makeFetchAgentsEntry({
      id: "buffered-transition",
      cwd: "/repo",
      updatedAt: "2026-07-12T10:00:00.000Z",
    });
    fakeConnection.fetchAgentsResponses.push(
      makeFetchAgentsPayload({
        entries: [
          { ...snapshotAgent, agent: { ...snapshotAgent.agent, status: "idle" } },
          { ...bufferedAgent, agent: { ...bufferedAgent.agent, status: "running" } },
        ],
        hasMore: true,
        nextCursor: "page-two",
      }),
      pageTwo.promise,
    );
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async () => ({
          connection: fakeConnection,
          serverId: host.serverId,
          hostname: null,
        }),
        getConnectionId: async () => "cid_queued_transitions",
      },
    });
    const sessionStore = useSessionStore.getState();
    sessionStore.initializeSession(host.serverId, fakeConnection, 1);
    sessionStore.setAgents(
      host.serverId,
      new Map([
        [
          "snapshot-transition",
          {
            ...replicaAgent(snapshotAgent.agent, host.serverId),
            turn: {
              phase: "open",
              turnId: null,
              startedAt: null,
              cancellationRequestId: null,
            },
          },
        ],
        [
          "buffered-transition",
          {
            ...replicaAgent(bufferedAgent.agent, host.serverId),
            turn: {
              phase: "open",
              turnId: null,
              startedAt: null,
              cancellationRequestId: null,
            },
          },
        ],
      ]),
    );
    sessionStore.setQueuedMessages(
      host.serverId,
      new Map([
        [
          "snapshot-transition",
          [{ id: "message-snapshot", text: "snapshot queued", attachments: [] }],
        ],
        [
          "buffered-transition",
          [{ id: "message-buffered", text: "buffered queued", attachments: [] }],
        ],
      ]),
    );
    store.syncHosts([host]);
    await waitForHostOnline(store, host.serverId);
    const load = store.refreshAgentDirectory({ serverId: host.serverId });
    await fakeConnection.waitForFetches(2);
    fakeConnection.agentUpdate({
      kind: "upsert",
      agent: { ...bufferedAgent.agent, status: "idle" },
      project: bufferedAgent.project,
    });
    pageTwo.resolve(makeFetchAgentsPayload({ entries: [] }));
    await load;
    await fakeConnection.waitForSentMessages(2);

    expect(fakeConnection.sentAgentMessages.map(([agentId, text]) => [agentId, text])).toEqual([
      ["snapshot-transition", "snapshot queued"],
      ["buffered-transition", "buffered queued"],
    ]);
    expect(
      Array.from(useSessionStore.getState().sessions[host.serverId]?.queuedMessages.values() ?? []),
    ).toEqual([[], []]);

    store.syncHosts([]);
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("submits an automatically drained message through the submission producer", async () => {
    const host = makeHost({ serverId: "srv_drain_submission" });
    const fakeConnection = new FakeDaemonConnection();
    const send = new Deferred<void>();
    fakeConnection.sendAgentMessageResponses.push(send.promise);
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async () => ({
          connection: fakeConnection,
          serverId: host.serverId,
          hostname: null,
        }),
        getConnectionId: async () => "cid_drain_submission",
      },
    });
    const sessionStore = useSessionStore.getState();
    sessionStore.initializeSession(host.serverId, fakeConnection, 1);
    sessionStore.updateSessionServerInfo(host.serverId, {
      serverId: host.serverId,
      hostname: null,
      version: null,
    });
    sessionStore.setQueuedMessages(
      host.serverId,
      new Map([
        [
          "agent",
          [
            {
              id: "queued-with-attachment",
              text: "read this file",
              attachments: [
                {
                  kind: "workspace_file" as const,
                  path: "src/main.ts",
                  selection: { kind: "whole_file" as const },
                },
              ],
            },
          ],
        ],
      ]),
    );

    store.drainQueuedAgentMessage(host.serverId, "agent");
    await fakeConnection.waitForSentMessages(1);

    // The row and the pending submission must exist while the RPC is still in flight —
    // the user sees their message and the working footer immediately, exactly as when
    // they press send.
    const session = useSessionStore.getState().sessions[host.serverId];
    const tail = session?.agentStreamTail.get("agent") ?? [];
    expect(tail).toHaveLength(1);
    expect(tail[0]).toMatchObject({
      kind: "user_message",
      text: "read this file",
      attachments: [{ type: "text", title: "main.ts", text: "Workspace file: src/main.ts" }],
    });
    expect(session?.messageSubmissions.get("agent")).toBeDefined();

    send.resolve();
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("restores an automatically drained message when sending fails", async () => {
    const host = makeHost({ serverId: "srv_failed_queue_drain" });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.sendAgentMessageFailures.push(new Error("connection lost"));
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async () => ({
          connection: fakeConnection,
          serverId: host.serverId,
          hostname: null,
        }),
        getConnectionId: async () => "cid_failed_queue_drain",
      },
    });
    const sessionStore = useSessionStore.getState();
    sessionStore.initializeSession(host.serverId, fakeConnection, 1);
    sessionStore.setQueuedMessages(
      host.serverId,
      new Map([
        [
          "agent",
          [
            { id: "first", text: "retry me", attachments: [] },
            { id: "second", text: "keep me behind", attachments: [] },
          ],
        ],
      ]),
    );

    store.drainQueuedAgentMessage(host.serverId, "agent");

    await vi.waitFor(() => {
      expect(fakeConnection.sentAgentMessages).toHaveLength(1);
      expect(
        useSessionStore.getState().sessions[host.serverId]?.queuedMessages.get("agent"),
      ).toEqual([
        { id: "first", text: "retry me", attachments: [] },
        { id: "second", text: "keep me behind", attachments: [] },
      ]);
    });

    useSessionStore.getState().clearSession(host.serverId);
  });

  it("remembers a turn close that arrives before the queued send acknowledgement", async () => {
    const serverId = "srv_fast_queued_turn";
    const connection = new FakeDaemonConnection();
    const send = new Deferred<void>();
    connection.sendAgentMessageResponses.push(send.promise);
    const runtime = new HostRuntimeStore({ services: createAppHostRuntimeServices() });
    const session = useSessionStore.getState();
    session.initializeSession(serverId, new QueueConnection(connection), 1);
    try {
      session.setQueuedMessages(
        serverId,
        new Map([
          [
            "agent",
            [
              { id: "first", text: "switch target", attachments: [] },
              { id: "second", text: "follow-up", attachments: [] },
            ],
          ],
        ]),
      );
      runtime.drainQueuedAgentMessage(serverId, "agent");
      await connection.waitForSentMessages(1);
      // The stream has closed but the directory still reports running. The
      // acknowledgement can arrive between these two notifications.
      const { agent } = makeFetchAgentsEntry({
        id: "agent",
        cwd: "/repo",
        updatedAt: "2026-07-12T10:00:00.000Z",
      });
      session.setAgents(
        serverId,
        new Map([
          ["agent", replicaAgent({ ...agent, status: "running", activeTurn: null }, serverId)],
        ]),
      );
      runtime.drainQueuedAgentMessage(serverId, "agent", "turn-closed");
      runtime.drainQueuedAgentMessage(serverId, "agent");
      expect(connection.sentAgentMessages).toHaveLength(1);
      send.resolve();
      await vi.waitFor(() => expect(connection.sentAgentMessages).toHaveLength(2));
      expect(connection.sentAgentMessages.map(([, text]) => text)).toEqual([
        "switch target",
        "follow-up",
      ]);
    } finally {
      session.clearSession(serverId);
    }
  });

  it("does not carry an observed close into a replacement connection", () => {
    const serverId = "srv_reconnected_queued_turn";
    const session = useSessionStore.getState();
    const oldPeer = new FakeDaemonConnection();
    const newPeer = new FakeDaemonConnection();
    const runtime = new HostRuntimeStore({ services: createAppHostRuntimeServices() });
    session.initializeSession(serverId, new QueueConnection(oldPeer), 1);
    try {
      const release = runtime.holdQueuedAgentMessages(serverId, "agent");
      runtime.drainQueuedAgentMessage(serverId, "agent", "turn-closed");
      session.clearSession(serverId);
      session.initializeSession(serverId, new QueueConnection(newPeer), 2);
      const { agent } = makeFetchAgentsEntry({
        id: "agent",
        cwd: "/repo",
        updatedAt: "2026-07-12T10:00:00.000Z",
      });
      session.setAgents(
        serverId,
        new Map([
          ["agent", replicaAgent({ ...agent, status: "running", activeTurn: null }, serverId)],
        ]),
      );
      const next = { id: "next", text: "wait for this peer", attachments: [] };
      session.setQueuedMessages(serverId, new Map([["agent", [next]]]));
      release(true);
      expect(useSessionStore.getState().sessions[serverId]?.queuedMessages.get("agent")).toEqual([
        next,
      ]);
      expect(newPeer.sentAgentMessages).toHaveLength(0);
    } finally {
      session.clearSession(serverId);
    }
  });

  it("serializes queued-message drains for the same agent", async () => {
    const host = makeHost({ serverId: "srv_serialized_queue_drain" });
    const fakeConnection = new FakeDaemonConnection();
    const send = new Deferred<void>();
    fakeConnection.sendAgentMessageResponses.push(send.promise);
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async () => ({
          connection: fakeConnection,
          serverId: host.serverId,
          hostname: null,
        }),
        getConnectionId: async () => "cid_serialized_queue_drain",
      },
    });
    const sessionStore = useSessionStore.getState();
    sessionStore.initializeSession(host.serverId, fakeConnection, 1);
    sessionStore.setQueuedMessages(
      host.serverId,
      new Map([["agent", [{ id: "first", text: "send once", attachments: [] }]]]),
    );

    store.drainQueuedAgentMessage(host.serverId, "agent");
    store.drainQueuedAgentMessage(host.serverId, "agent");
    await fakeConnection.waitForSentMessages(1);
    expect(fakeConnection.sentAgentMessages).toHaveLength(1);

    send.resolve();
    await vi.waitFor(() => {
      expect(
        useSessionStore.getState().sessions[host.serverId]?.queuedMessages.get("agent"),
      ).toEqual([]);
    });
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("serializes forge change-request attachments when draining a queue", async () => {
    const host = makeHost({ serverId: "srv_legacy_queue_attachment" });
    const fakeConnection = new FakeDaemonConnection();
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async () => ({
          connection: fakeConnection,
          serverId: host.serverId,
          hostname: null,
        }),
        getConnectionId: async () => "cid_legacy_queue_attachment",
      },
    });
    const sessionStore = useSessionStore.getState();
    sessionStore.initializeSession(host.serverId, fakeConnection, 1);
    sessionStore.updateSessionServerInfo(host.serverId, {
      serverId: host.serverId,
      hostname: null,
      version: "0.1.105",
    });
    sessionStore.setQueuedMessages(
      host.serverId,
      new Map([
        [
          "agent",
          [
            {
              id: "queued-legacy-attachment",
              text: "review this",
              attachments: [
                {
                  kind: "forge_change_request" as const,
                  item: {
                    kind: "change_request" as const,
                    number: 42,
                    title: "Compatibility fix",
                    url: "https://github.com/acme/repo/pull/42",
                    state: "open" as const,
                    body: "Details",
                    labels: [],
                    baseRefName: "main",
                    headRefName: "fix",
                  },
                },
              ],
            },
          ],
        ],
      ]),
    );

    store.drainQueuedAgentMessage(host.serverId, "agent");
    await fakeConnection.waitForSentMessages(1);

    expect(fakeConnection.sentAgentMessages[0]?.[2]?.attachments).toEqual([
      {
        type: "forge_change_request",
        mimeType: "application/byspace-forge-change-request",
        forge: "github",
        number: 42,
        title: "Compatibility fix",
        url: "https://github.com/acme/repo/pull/42",
        body: "Details",
        baseRefName: "main",
        headRefName: "fix",
      },
    ]);
    sessionStore.clearSession(host.serverId);
  });

  it("applies buffered stale side effects from the accepted page agent", async () => {
    const host = makeHost({
      serverId: "srv_buffered_stale_side_effects",
      connections: [{ id: "direct:lan:6767", type: "directTcp", endpoint: "lan:6767" }],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    const pageTwo = new Deferred<Awaited<ReturnType<AgentClient["fetchAgents"]>>>();
    const base = makeFetchAgentsEntry({
      id: "stale-side-effects",
      cwd: "/repo",
      updatedAt: "2026-07-12T12:00:00.000Z",
      title: "newer page",
    });
    const pageAgent = {
      ...base.agent,
      status: "running" as const,
      lastUsage: { inputTokens: 10, outputTokens: 5 },
      pendingPermissions: [agentPermission("current-permission")],
    };
    fakeConnection.fetchAgentsResponses.push(
      makeFetchAgentsPayload({
        entries: [{ ...base, agent: pageAgent }],
        hasMore: true,
        nextCursor: "page-two",
      }),
      pageTwo.promise,
    );
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async () => ({
          connection: fakeConnection,
          serverId: host.serverId,
          hostname: null,
        }),
        getConnectionId: async () => "cid_buffered_stale_side_effects",
      },
    });
    const sessionStore = useSessionStore.getState();
    sessionStore.initializeSession(host.serverId, fakeConnection, 1);
    sessionStore.setAgents(
      host.serverId,
      new Map([
        [
          pageAgent.id,
          replicaAgent({ ...pageAgent, updatedAt: "2026-07-12T10:00:00.000Z" }, host.serverId),
        ],
      ]),
    );
    sessionStore.setAgentLastActivity(pageAgent.id, new Date("2026-07-12T12:00:00.000Z"));
    sessionStore.flushAgentLastActivity();
    setAgentArchiving({
      queryClient,
      serverId: host.serverId,
      agentId: pageAgent.id,
      isArchiving: true,
    });
    store.syncHosts([host]);
    await waitForHostOnline(store, host.serverId);
    const load = store.refreshAgentDirectory({ serverId: host.serverId });
    await fakeConnection.waitForFetches(2);
    fakeConnection.agentUpdate({
      kind: "upsert",
      agent: {
        ...pageAgent,
        status: "idle",
        title: "stale live",
        updatedAt: "2026-07-12T11:00:00.000Z",
        lastUsage: { inputTokens: 20, outputTokens: 8 },
        pendingPermissions: [agentPermission("stale-permission")],
        archivedAt: "2026-07-12T11:00:00.000Z",
      },
      project: base.project,
    });
    pageTwo.resolve(makeFetchAgentsPayload({ entries: [] }));
    await load;
    sessionStore.flushAgentLastActivity();

    const state = useSessionStore.getState();
    const agent = state.sessions[host.serverId]?.agents.get(pageAgent.id);
    expect({
      title: agent?.title,
      status: agent?.status,
      usage: agent?.lastUsage,
      permissions: Array.from(state.sessions[host.serverId]?.pendingPermissions.values() ?? []).map(
        ({ request }) => request.id,
      ),
      archivePending: isAgentArchiving({
        queryClient,
        serverId: host.serverId,
        agentId: pageAgent.id,
      }),
      activity: state.agentLastActivity.get(pageAgent.id)?.toISOString(),
      sentMessages: fakeConnection.sentAgentMessages.length,
    }).toEqual({
      title: "newer page",
      status: "running",
      usage: { inputTokens: 20, outputTokens: 8 },
      permissions: ["current-permission"],
      archivePending: true,
      activity: "2026-07-12T12:00:00.000Z",
      sentMessages: 0,
    });

    store.syncHosts([]);
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("re-subscribes agent directory updates when the surface requests after reconnect", async () => {
    const host = makeHost({
      serverId: "srv_resubscribe",
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async ({ host: hostProfile }) => ({
          connection: fakeConnection,
          serverId: hostProfile.serverId,
          hostname: hostProfile.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    useSessionStore.getState().initializeSession(host.serverId, fakeConnection, 1);
    store.syncHosts([host]);
    await waitForHostOnline(store, host.serverId);
    await store.refreshAgentDirectory({
      serverId: host.serverId,
      subscribe: { subscriptionId: "app:srv_resubscribe" },
      page: { limit: 200 },
    });
    await fakeConnection.waitForFetches(1);

    fakeConnection.setConnectionState({ status: "connected" });
    await Promise.resolve();
    await Promise.resolve();
    expect(fakeConnection.fetchAgentsCalls).toHaveLength(1);

    fakeConnection.setConnectionState({
      status: "disconnected",
      reason: "connection_closed",
    });
    fakeConnection.setConnectionState({ status: "connected" });
    await waitForHostOnline(store, host.serverId);
    await store.refreshAgentDirectory({
      serverId: host.serverId,
      subscribe: { subscriptionId: "app:srv_resubscribe" },
      page: { limit: 200 },
    });
    await fakeConnection.waitForFetches(2);

    expect(fakeConnection.fetchAgentsCalls).toEqual([
      {
        scope: "active",
        sort: [{ key: "updated_at", direction: "desc" }],
        subscribe: { subscriptionId: "app:srv_resubscribe" },
        page: { limit: 200 },
        sync: {},
      },
      {
        scope: "active",
        sort: [{ key: "updated_at", direction: "desc" }],
        subscribe: { subscriptionId: "app:srv_resubscribe" },
        page: { limit: 200 },
        sync: {},
      },
    ]);

    store.syncHosts([]);
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("replaces stale active session state when active bootstrap omits an agent", async () => {
    const host = makeHost({
      serverId: "srv_archived_rehydrate",
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const fakeConnection = new FakeDaemonConnection();
    fakeConnection.setConnectionState({ status: "connected" });
    fakeConnection.fetchAgentsResponses.push(
      makeFetchAgentsPayload({
        entries: [],
        subscriptionId: "app:srv_archived_rehydrate",
      }),
    );
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => fakeConnection,
        connectToDaemon: async ({ host: hostProfile }) => ({
          connection: fakeConnection,
          serverId: hostProfile.serverId,
          hostname: hostProfile.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    useSessionStore.getState().initializeSession(host.serverId, fakeConnection, 1);
    useSessionStore.getState().setAgents(host.serverId, () => {
      const stale = makeFetchAgentsEntry({
        id: "agent-archived",
        cwd: "/workspaces/byspace",
        updatedAt: "2026-03-30T15:29:00.000Z",
        archivedAt: null,
        title: "Stale active copy",
      }).agent;
      const staleAgent: Agent = {
        ...stale,
        turn: stale.activeTurn
          ? {
              phase: "open",
              turnId: stale.activeTurn.turnId,
              startedAt: stale.activeTurn.startedAt ? new Date(stale.activeTurn.startedAt) : null,
              cancellationRequestId: null,
            }
          : { phase: "idle", cancellationRequestId: null },
        serverId: host.serverId,
        createdAt: new Date(stale.createdAt),
        updatedAt: new Date(stale.updatedAt),
        lastUserMessageAt: null,
        lastActivityAt: new Date(stale.updatedAt),
        archivedAt: stale.archivedAt ? new Date(stale.archivedAt) : null,
        attentionTimestamp: stale.attentionTimestamp ? new Date(stale.attentionTimestamp) : null,
        parentAgentId: null,
      };
      return new Map([[stale.id, staleAgent]]);
    });

    store.syncHosts([host]);
    await waitForHostOnline(store, host.serverId);
    await store.refreshAgentDirectory({
      serverId: host.serverId,
      subscribe: { subscriptionId: "app:srv_archived_rehydrate" },
      page: { limit: 200 },
    });
    await fakeConnection.waitForFetches(1);

    expect(useSessionStore.getState().sessions[host.serverId]?.agents.has("agent-archived")).toBe(
      false,
    );

    store.syncHosts([]);
    useSessionStore.getState().clearSession(host.serverId);
  });

  it("emits a failure state and unavailable startup probes when no connection can be established", async () => {
    const host = makeHost({
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => {
          throw new Error("create connection failed");
        },
        connectToDaemon: async () => {
          throw new Error("probe unavailable");
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    store.syncHosts([host]);
    let snapshot = store.getSnapshot(host.serverId);
    const timeoutAt = Date.now() + 100;
    while (
      snapshot?.probeByConnectionId.get("direct:lan:6767")?.status !== "unavailable" &&
      Date.now() < timeoutAt
    ) {
      await new Promise((resolve) => setTimeout(resolve, 0));
      snapshot = store.getSnapshot(host.serverId);
    }

    expect(snapshot?.connectionStatus).toBe("error");
    expect(snapshot?.lastError).toBe("probe unavailable");
    expect(snapshot?.probeByConnectionId.get("direct:lan:6767")).toMatchObject({
      status: "unavailable",
      latencyMs: null,
      failure: "probe unavailable",
    });
  });

  it("renameHost updates label in memory", async () => {
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host }) => ({
          connection: makeConnectedProbeConnection(5),
          serverId: host.serverId,
          hostname: host.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    // upsertDirectConnection goes through setHostsAndSync, which both sets
    // this.hosts and syncs controllers — matching the real init path.
    await store.upsertDirectConnection({
      serverId: "srv_rename",
      endpoint: "lan:6767",
      label: "old name",
    });
    expect(store.getHosts().find((h) => h.serverId === "srv_rename")?.label).toBe("old name");

    // persistHosts may throw in test env (no localStorage/window), but the
    // in-memory state should still be updated by setHostsAndSync.
    await store.renameHost("srv_rename", "new name").catch(() => undefined);

    const renamed = store.getHosts().find((h) => h.serverId === "srv_rename");
    expect(renamed?.label).toBe("new name");

    store.syncHosts([]);
  });

  it("preserves a manual host rename when desktop status re-advertises the daemon hostname", async () => {
    const advertisedHostname = "macbook-pro.local";
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host }) => ({
          connection: makeConnectedProbeConnection(5),
          serverId: host.serverId,
          hostname: advertisedHostname,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
      storage: createMemoryHostRuntimeStorage(),
    });

    try {
      await store.upsertConnectionFromListen({
        listenAddress: "127.0.0.1:6767",
        serverId: "srv_desktop",
        hostname: advertisedHostname,
      });
      await store.renameHost("srv_desktop", "mac-dev");

      await store.upsertConnectionFromListen({
        listenAddress: "127.0.0.1:6767",
        serverId: "srv_desktop",
        hostname: advertisedHostname,
      });

      expect(store.getHosts().find((h) => h.serverId === "srv_desktop")?.label).toBe("mac-dev");
    } finally {
      store.syncHosts([]);
    }
  });

  it("upsertDirectConnection stores SSL and password settings", async () => {
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host }) => ({
          connection: makeConnectedProbeConnection(5),
          serverId: host.serverId,
          hostname: host.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await store.upsertDirectConnection({
      serverId: "srv_tls_password",
      endpoint: "example.byspace.test:7443",
      useTls: true,
      password: "shared-secret",
      label: "tls host",
    });

    const host = store.getHosts().find((entry) => entry.serverId === "srv_tls_password");
    expect(host?.connections).toEqual([
      {
        id: "direct:example.byspace.test:7443",
        type: "directTcp",
        endpoint: "example.byspace.test:7443",
        useTls: true,
      },
    ]);
    expect(host?.password).toBe("shared-secret");

    store.syncHosts([]);
  });

  it("probeAndUpsertConnection learns the real server id before storing a direct host", async () => {
    const connection: HostConnection = {
      id: "direct:lan:6767",
      type: "directTcp",
      endpoint: "lan:6767",
    };
    const probeConnection = makeConnectedProbeConnection(5);
    const seenProbeHosts: string[] = [];
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host, connection: probedConnection }) => {
          seenProbeHosts.push(host.serverId);
          expect(probedConnection).toEqual(connection);
          return {
            connection: probeConnection,
            serverId: "srv_real_direct",
            hostname: "mbp",
          };
        },
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    const result = await store.probeAndUpsertConnection({ connection });

    expect(result.serverId).toBe("srv_real_direct");
    expect(result.hostname).toBe("mbp");
    expect(seenProbeHosts).toEqual([""]);
    expect(probeConnection.isDisposed()).toBe(false);
    expect(store.getHosts()).toMatchObject([
      {
        serverId: "srv_real_direct",
        label: "mbp",
        connections: [connection],
      },
    ]);

    store.syncHosts([]);
  });

  it("probeAndUpsertConnection replaces a matching placeholder host with the real server id", async () => {
    const connection: HostConnection = {
      id: "direct:lan:6767",
      type: "directTcp",
      endpoint: "lan:6767",
    };
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async () => ({
          connection: makeConnectedProbeConnection(5),
          serverId: "srv_real_direct",
          hostname: "mbp",
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });
    // replaceHosts goes through the same in-memory sync path as direct pairing.
    const profile = makeHost({
      serverId: "local:lan:6767",
      label: "local:lan:6767",
      connections: [connection],
    });
    store.replaceHosts([profile]);

    await store.probeAndUpsertConnection({ connection });

    expect(store.getHosts().map((host) => host.serverId)).toEqual(["srv_real_direct"]);
    expect(store.getHosts()[0]?.label).toBe("mbp");

    store.syncHosts([]);
  });

  it("uses a trimmed offer hostname when adding a relay host without an explicit label", async () => {
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host }) => ({
          connection: makeConnectedProbeConnection(5),
          serverId: host.serverId,
          hostname: host.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await store.upsertConnectionFromOffer({
      ...makeOffer(),
      hostname: "  mbp.local  ",
    } as ConnectionOffer);

    const pairedHost = store.getHosts().find((host) => host.serverId === "srv_offer");
    expect(pairedHost?.label).toBe("mbp.local");

    store.syncHosts([]);
  });

  it("falls back to serverId when an old pairing offer has no hostname", async () => {
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host }) => ({
          connection: makeConnectedProbeConnection(5),
          serverId: host.serverId,
          hostname: host.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await store.upsertConnectionFromOffer(makeOffer());

    const pairedHost = store.getHosts().find((host) => host.serverId === "srv_offer");
    expect(pairedHost?.label).toBe("srv_offer");

    store.syncHosts([]);
  });

  it("uses an explicit label before the advertised offer hostname", async () => {
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host }) => ({
          connection: makeConnectedProbeConnection(5),
          serverId: host.serverId,
          hostname: host.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await store.upsertConnectionFromOffer(
      { ...makeOffer(), hostname: "offer-host" } as ConnectionOffer,
      "probe-host",
    );

    const pairedHost = store.getHosts().find((host) => host.serverId === "srv_offer");
    expect(pairedHost?.label).toBe("probe-host");

    store.syncHosts([]);
  });

  it("stores relay TLS from a pairing offer", async () => {
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host }) => ({
          connection: makeConnectedProbeConnection(5),
          serverId: host.serverId,
          hostname: host.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
    });

    await store.upsertConnectionFromOffer(
      makeOffer({
        relay: {
          endpoint: "relay.example.com:443",
          useTls: true,
        },
      }),
      "tls relay",
    );

    const pairedHost = store.getHosts().find((host) => host.serverId === "srv_offer");
    expect(pairedHost?.connections).toEqual([
      {
        id: "relay:wss:relay.example.com:443",
        type: "relay",
        relayEndpoint: "relay.example.com:443",
        useTls: true,
        daemonPublicKeyB64: "pk_test_offer",
      },
    ]);

    store.syncHosts([]);
  });

  it("merges a second relay pairing offer into the same host and deduplicates a repeated endpoint", async () => {
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: makeDeps({}, []),
      storage: createMemoryHostRuntimeStorage(),
    });

    await store.upsertConnectionFromOffer(
      {
        ...makeOffer(),
        serverId: "srv_merge",
        daemonPublicKeyB64: "pk_same",
        relay: { endpoint: "relay-a.example.com:443", useTls: true },
        hostname: "mbp.local",
        label: "Home VPS",
      } as ConnectionOffer,
      undefined,
      "shared-secret",
    );
    await store.renameHost("srv_merge", "Laptop");
    await store.setHostColor("srv_merge", "teal");

    await store.upsertConnectionFromOffer({
      ...makeOffer(),
      serverId: "srv_merge",
      daemonPublicKeyB64: "pk_same",
      relay: { endpoint: "RELAY-B.example.com", useTls: true },
      hostname: "other-host",
      label: "Work",
    } as ConnectionOffer);

    let host = store.getHosts().find((entry) => entry.serverId === "srv_merge");
    expect(store.getHosts()).toHaveLength(1);
    expect(host?.label).toBe("Laptop");
    expect(host?.appearance.color).toBe("teal");
    expect(host?.password).toBe("shared-secret");
    expect(host?.connections).toHaveLength(2);
    expect(host?.connections[0]).toMatchObject({
      relayEndpoint: "relay-a.example.com:443",
      useTls: true,
      daemonPublicKeyB64: "pk_same",
      label: "Home VPS",
    });
    expect(host?.connections[1]).toMatchObject({
      relayEndpoint: "relay-b.example.com:443",
      useTls: true,
      daemonPublicKeyB64: "pk_same",
      label: "Work",
    });

    await store.upsertConnectionFromOffer({
      ...makeOffer(),
      serverId: "srv_merge",
      daemonPublicKeyB64: "pk_same",
      relay: { endpoint: "wss://RELAY-B.example.com", useTls: true },
      label: "Work renamed",
    } as ConnectionOffer);

    host = store.getHosts().find((entry) => entry.serverId === "srv_merge");
    expect(host?.connections).toHaveLength(2);
    expect(host?.connections[1]).toMatchObject({
      relayEndpoint: "relay-b.example.com:443",
      useTls: true,
      label: "Work renamed",
    });

    const decision = store.confirmLink({
      ...makeOffer(),
      serverId: "srv_merge",
      daemonPublicKeyB64: "pk_different",
      relay: { endpoint: "relay-b.example.com:443", useTls: true },
    } as ConnectionOffer);
    await vi.waitFor(() => expect(store.getPendingHostConfirmation()).not.toBeNull());
    const pending = store.getPendingHostConfirmation();
    expect(pending).toMatchObject({ kind: "keyChanged", savedLabel: "Laptop" });
    store.answerHostConfirmation({ requestId: pending!.id, approved: false });
    await expect(decision).resolves.toBe(false);
    expect(store.getHosts().find((entry) => entry.serverId === "srv_merge")?.connections).toEqual(
      host?.connections,
    );

    store.syncHosts([]);
  });

  it("reuses a direct-paired host credential when adding its first relay route", async () => {
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host }) => ({
          connection: makeConnectedProbeConnection(5),
          serverId: host.serverId,
          hostname: host.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
      storage: createMemoryHostRuntimeStorage(),
    });

    await store.upsertDirectConnection({
      serverId: "srv_direct_paired",
      endpoint: "127.0.0.1:6777",
      password: "shared-secret",
      label: "Direct host",
    });
    await store.upsertConnectionFromOffer({
      ...makeOffer(),
      serverId: "srv_direct_paired",
      daemonPublicKeyB64: "pk_shared",
      relay: { endpoint: "relay.example.com:443", useTls: true },
      label: "Home VPS",
    } as ConnectionOffer);

    const host = store.getHosts().find((entry) => entry.serverId === "srv_direct_paired");
    expect(host?.password).toBe("shared-secret");
    expect(host?.label).toBe("Direct host");
    expect(host?.connections).toHaveLength(2);
    expect(host?.connections[1]).toMatchObject({
      type: "relay",
      relayEndpoint: "relay.example.com:443",
      label: "Home VPS",
    });

    store.syncHosts([]);
  });

  it("preserves the existing host label when re-pairing an existing relay host", async () => {
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host }) => ({
          connection: makeConnectedProbeConnection(5),
          serverId: host.serverId,
          hostname: host.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
      storage: createMemoryHostRuntimeStorage(),
    });

    await store.upsertRelayConnection({
      serverId: "srv_offer",
      relayEndpoint: "relay.byspace.cc.cd:443",
      daemonPublicKeyB64: "pk_test_offer",
      hostLabel: "Custom name",
    });

    await store.upsertConnectionFromOffer(
      { ...makeOffer(), hostname: "offer-host" } as ConnectionOffer,
      "probe-host",
    );

    const pairedHost = store.getHosts().find((host) => host.serverId === "srv_offer");
    expect(pairedHost?.label).toBe("Custom name");
    expect(store.getHosts()).toHaveLength(1);
    expect(pairedHost?.connections).toHaveLength(1);

    store.syncHosts([]);
  });

  it("accepts an offer whose relay endpoint omits the port", async () => {
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host }) => ({
          connection: makeConnectedProbeConnection(5),
          serverId: host.serverId,
          hostname: host.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
      storage: createMemoryHostRuntimeStorage(),
    });

    // A daemon configured with a bare host hands out exactly this shape, and pairing used to fail
    // with `Invalid host:port (expected localhost:6777)` before any connection was attempted.
    await store.upsertRelayConnection({
      serverId: "srv_bare_host",
      relayEndpoint: "app-beta.byspace.cc.cd",
      useTls: true,
      daemonPublicKeyB64: "pk_test_bare",
    });

    const host = store.getHosts().find((entry) => entry.serverId === "srv_bare_host");
    const connection = host?.connections[0];
    expect(connection?.type).toBe("relay");
    expect(connection?.type === "relay" ? connection.relayEndpoint : null).toBe(
      "app-beta.byspace.cc.cd:443",
    );

    store.syncHosts([]);
  });

  it("merges a cold-load offer import with hosts that are still being read from storage", async () => {
    const storedHost = makeHost({ serverId: "srv_stored", label: "Stored host" });
    const storage = createMemoryHostRuntimeStorage({
      "@byspace:daemon-registry": JSON.stringify([storedHost]),
    });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host }) => ({
          connection: makeConnectedProbeConnection(5),
          serverId: host.serverId,
          hostname: host.label ?? null,
        }),
        getConnectionId: async () => "cid_test_runtime",
      },
      storage,
    });

    // Cold web load: the offer import fires before boot() has read the stored
    // registry, so the upsert must wait for the load instead of computing from
    // an empty list (which would overwrite the stored host).
    await store.upsertConnectionFromOffer(makeOffer(), "Scanned host");

    expect(store.getHosts().map((host) => host.serverId)).toEqual(["srv_stored", "srv_offer"]);
    const persisted = JSON.parse((await storage.getItem("@byspace:daemon-registry")) ?? "[]") as {
      serverId: string;
    }[];
    expect(persisted.map((host) => host.serverId)).toEqual(["srv_stored", "srv_offer"]);

    store.syncHosts([]);
  });
});

describe("readInitialDaemonConnectionHint", () => {
  it("returns null when no hint is present", () => {
    expect(readInitialDaemonConnectionHint({ isWebRuntime: true })).toBeNull();
  });

  it("parses a valid listen-only hint", () => {
    (globalThis as Record<string, unknown>).__BYSPACE_INITIAL_DAEMON_CONNECTION__ = {
      listen: "localhost:6767",
    };
    expect(readInitialDaemonConnectionHint({ isWebRuntime: true })).toEqual({
      listen: "localhost:6767",
      useTls: false,
    });
  });

  it("preserves useTls when explicitly true", () => {
    (globalThis as Record<string, unknown>).__BYSPACE_INITIAL_DAEMON_CONNECTION__ = {
      listen: "byspace.example.com:443",
      useTls: true,
    };
    expect(readInitialDaemonConnectionHint({ isWebRuntime: true })).toEqual({
      listen: "byspace.example.com:443",
      useTls: true,
    });
  });

  it("ignores invalid shapes", () => {
    (globalThis as Record<string, unknown>).__BYSPACE_INITIAL_DAEMON_CONNECTION__ =
      "localhost:6767";
    expect(readInitialDaemonConnectionHint({ isWebRuntime: true })).toBeNull();

    (globalThis as Record<string, unknown>).__BYSPACE_INITIAL_DAEMON_CONNECTION__ = {
      useTls: true,
    };
    expect(readInitialDaemonConnectionHint({ isWebRuntime: true })).toBeNull();
  });
});

describe("HostRuntimeStore initial connection hint bootstrap", () => {
  it("attempts the explicit initial connection hint before default localhost bootstrap", async () => {
    const seenProbes: { endpoint: string; useTls?: boolean }[] = [];
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ connection }) => {
          if (connection.type === "directTcp") {
            seenProbes.push({ endpoint: connection.endpoint, useTls: connection.useTls });
          }
          return {
            connection: makeConnectedProbeConnection(5),
            serverId: "srv_hint",
            hostname: "hint host",
          };
        },
        getConnectionId: async () => "cid_test_runtime",
        readInitialConnectionHint: () => ({
          listen: "daemon-origin:6767",
          useTls: true,
        }),
      },
      storage: createMemoryHostRuntimeStorage(),
    });

    const hostAdded = onceHostListMatches(store, () => store.getHosts().length > 0);
    store.boot();
    await hostAdded;

    expect(seenProbes).toContainEqual({ endpoint: "daemon-origin:6767", useTls: true });
    const host = store.getHosts()[0];
    expect(host?.serverId).toBe("srv_hint");
    expect(host?.connections).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ endpoint: "daemon-origin:6767", useTls: true }),
      ]),
    );

    store.syncHosts([]);
  });

  it("does not infer window.location.host when no explicit hint is present", async () => {
    const seenProbes: { endpoint: string; useTls?: boolean }[] = [];
    const firstProbe = createDeferred<void>();
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ connection }) => {
          if (connection.type === "directTcp") {
            seenProbes.push({ endpoint: connection.endpoint, useTls: connection.useTls });
          }
          firstProbe.resolve();
          throw new Error("probe unavailable");
        },
        getConnectionId: async () => "cid_test_runtime",
        readInitialConnectionHint: () => null,
      },
      storage: createMemoryHostRuntimeStorage(),
    });

    (globalThis as { window?: unknown }).window = {
      location: { host: "metro-host:8081", protocol: "http:" },
    };
    store.boot();
    await firstProbe.promise;

    expect(seenProbes).not.toContainEqual(expect.objectContaining({ endpoint: "metro-host:8081" }));
    expect(store.getHosts()).toHaveLength(0);
  });
});

describe("Host-level password and hello refusal", () => {
  it("records a hello rejection and connects after submitting the host password", async () => {
    const host = makeHost({
      serverId: "srv_password",
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    const storage = createMemoryHostRuntimeStorage({
      "@byspace:daemon-registry": JSON.stringify([host]),
      "@byspace:e2e": "1",
    });
    const passwordsSeen: Array<string | undefined> = [];
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage,
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host: hostProfile }) => {
          passwordsSeen.push(hostProfile.password);
          if (hostProfile.password !== "correct") {
            const rejection = hostProfile.password
              ? { reason: "incorrect_password" as const, accepts: ["password"] as const }
              : { reason: "password_required" as const, accepts: ["password"] as const };
            throw new DaemonConnectionTestError("Connection refused", {
              reason: rejection.reason,
              lastError: null,
              helloRejection: { ...rejection, accepts: [...rejection.accepts] },
            });
          }
          return {
            connection: makeConnectedProbeConnection(5),
            serverId: hostProfile.serverId,
            hostname: hostProfile.label ?? null,
          };
        },
        getConnectionId: async () => "cid_password_test",
      },
    });
    await store.boot();

    await vi.waitFor(() =>
      expect(store.getSnapshot(host.serverId)?.helloRejection).toMatchObject({
        reason: "password_required",
      }),
    );

    const wrong = await store.submitHostPassword(host.serverId, "wrong");
    expect(wrong).toMatchObject({
      status: "rejected",
      rejection: { reason: "incorrect_password" },
    });

    const right = await store.submitHostPassword(host.serverId, "correct");
    expect(right).toEqual({ status: "online" });
    expect(store.getHosts().find((entry) => entry.serverId === host.serverId)?.password).toBe(
      "correct",
    );
    expect(passwordsSeen.at(-1)).toBe("correct");
    const persisted = JSON.parse(
      (await storage.getItem("@byspace:daemon-registry")) ?? "[]",
    ) as HostProfile[];
    expect(persisted[0]?.password).toBe("correct");
    store.syncHosts([]);
  });

  it("bumps helloRejectionEpisode only for a new refusal and clears the rejection when online", async () => {
    const host = makeHost({
      serverId: "srv_episode",
      connections: [
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
      ],
    });
    let nextRefusalReason = "password_required";
    let allowConnect = false;
    let probeAttempts = 0;
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage: createMemoryHostRuntimeStorage({
        "@byspace:daemon-registry": JSON.stringify([host]),
        "@byspace:e2e": "1",
      }),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ host: hostProfile }) => {
          probeAttempts += 1;
          if (!allowConnect) {
            throw new DaemonConnectionTestError("Connection refused", {
              reason: nextRefusalReason,
              lastError: null,
              helloRejection: { reason: nextRefusalReason, accepts: ["password"] },
            });
          }
          return {
            connection: makeConnectedProbeConnection(5),
            serverId: hostProfile.serverId,
            hostname: hostProfile.label ?? null,
          };
        },
        getConnectionId: async () => "cid_episode_test",
      },
    });
    await store.boot();
    await vi.waitFor(() =>
      expect(store.getSnapshot(host.serverId)?.helloRejection?.reason).toBe("password_required"),
    );
    expect(store.getSnapshot(host.serverId)?.helloRejectionEpisode).toBe(1);
    expect(probeAttempts).toBe(1);

    await store.runProbeCycleNow(host.serverId);
    expect(probeAttempts).toBe(1);
    expect(store.getSnapshot(host.serverId)?.helloRejectionEpisode).toBe(1);

    nextRefusalReason = "incorrect_password";
    await store.runProbeCycleNow(host.serverId, { clearRefusals: true });
    expect(store.getSnapshot(host.serverId)?.helloRejection?.reason).toBe("incorrect_password");
    expect(store.getSnapshot(host.serverId)?.helloRejectionEpisode).toBe(2);

    allowConnect = true;
    await store.runProbeCycleNow(host.serverId, { clearRefusals: true });
    await vi.waitFor(() =>
      expect(store.getSnapshot(host.serverId)?.connectionStatus).toBe("online"),
    );
    expect(store.getSnapshot(host.serverId)?.helloRejection).toBeNull();
    expect(store.getSnapshot(host.serverId)?.helloRejectionEpisode).toBe(2);
    store.syncHosts([]);
  });
});

describe("connectionUsableOnThisMachine", () => {
  const loopback: HostConnection = {
    id: "direct:localhost:6777",
    type: "directTcp",
    endpoint: "localhost:6777",
    useTls: false,
  };
  const lan: HostConnection = {
    id: "direct:192.168.1.9:6777",
    type: "directTcp",
    endpoint: "192.168.1.9:6777",
    useTls: false,
  };
  const relay: HostConnection = {
    id: "relay:relay.byspace.cc.cd:443",
    type: "relay",
    relayEndpoint: "relay.byspace.cc.cd:443",
    daemonPublicKeyB64: "pk_test",
  };

  it("keeps a loopback route only for the daemon on this machine", () => {
    expect(
      connectionUsableOnThisMachine({
        connection: loopback,
        hostServerId: "srv_me",
        localDaemonServerId: "srv_me",
      }),
    ).toBe(true);
    expect(
      connectionUsableOnThisMachine({
        connection: loopback,
        hostServerId: "srv_other",
        localDaemonServerId: "srv_me",
      }),
    ).toBe(false);
    // The bootstrap has not learned the local daemon yet: nothing is hidden.
    expect(
      connectionUsableOnThisMachine({
        connection: loopback,
        hostServerId: "srv_other",
        localDaemonServerId: null,
      }),
    ).toBe(true);
  });

  it("does not hide relay or LAN routes", () => {
    for (const connection of [relay, lan]) {
      expect(
        connectionUsableOnThisMachine({
          connection,
          hostServerId: "srv_other",
          localDaemonServerId: "srv_me",
        }),
      ).toBe(true);
    }
  });

  it("does not probe another machine's loopback route", async () => {
    useHostRuntimeClock();
    const host = makeHost({
      serverId: "srv_remote",
      connections: [loopback, relay],
    });
    const probeAttempts: string[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: {
        createConnection: () => {
          throw new Error("probe connections only");
        },
        connectToDaemon: async ({ host: hostProfile, connection }) => {
          probeAttempts.push(connection.id);
          return {
            connection: connectedProbeDaemonConnection(20),
            serverId: hostProfile.serverId,
            hostname: hostProfile.label ?? null,
          };
        },
        getConnectionId: async () => "cid_test_runtime",
        getLocalDaemonServerId: () => "srv_local",
      },
    });

    await controller.start({ autoProbe: false });
    expect(probeAttempts).toEqual([relay.id]);
    expect(controller.getSnapshot().activeConnectionId).toBe(relay.id);
  });
});

describe("Local Web initial connection hint", () => {
  it("drops any password from the hint and keeps the server id only for refusal seeding", async () => {
    (globalThis as Record<string, unknown>).__BYSPACE_INITIAL_DAEMON_CONNECTION__ = {
      listen: "127.0.0.1:6777",
      serverId: "srv_local_web",
      password: "must-not-be-trusted",
    };
    expect(readInitialDaemonConnectionHint({ isWebRuntime: true })).toEqual({
      listen: "127.0.0.1:6777",
      useTls: false,
      serverId: "srv_local_web",
    });
    delete (globalThis as Record<string, unknown>).__BYSPACE_INITIAL_DAEMON_CONNECTION__;

    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage: createMemoryHostRuntimeStorage(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async () => {
          throw new DaemonConnectionTestError("Password required", {
            reason: "password_required",
            lastError: null,
            helloRejection: { reason: "password_required", accepts: ["password"] },
          });
        },
        getConnectionId: async () => "cid_local_web",
        readInitialConnectionHint: () => ({
          listen: "127.0.0.1:6777",
          serverId: "srv_local_web",
        }),
      },
    });
    await store.boot();
    await vi.waitFor(() =>
      expect(store.getSnapshot("srv_local_web")?.helloRejection).toMatchObject({
        reason: "password_required",
      }),
    );
    expect(store.getHosts()).toEqual([
      expect.objectContaining({
        serverId: "srv_local_web",
        connections: [expect.objectContaining({ type: "directTcp", endpoint: "localhost:6777" })],
      }),
    ]);
    expect(store.getHosts()[0]?.password).toBeUndefined();
    store.syncHosts([]);
  });

  it("probes and stores a local socket connection from the initial hint", async () => {
    const seen: string[] = [];
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      storage: createMemoryHostRuntimeStorage(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async ({ connection }) => {
          seen.push(connection.type);
          return {
            connection: makeConnectedProbeConnection(5),
            serverId: "srv_socket",
            hostname: "socket-host",
          };
        },
        getConnectionId: async () => "cid_socket",
        readInitialConnectionHint: () => ({ listen: "unix:///tmp/byspace-owner.sock" }),
      },
    });
    await store.boot();
    await vi.waitFor(() => expect(store.getHosts()).toHaveLength(1));
    expect(seen).toContain("directSocket");
    expect(store.getHosts()[0]?.connections).toEqual([
      expect.objectContaining({
        id: "socket:/tmp/byspace-owner.sock",
        type: "directSocket",
        path: "/tmp/byspace-owner.sock",
      }),
    ]);
    store.syncHosts([]);
  });
});

describe("connection failure persistence", () => {
  it("keeps lastError and lastFailure through reconnect attempts and clears them once online", async () => {
    const host = makeHost({
      connections: [{ id: "direct:lan:6767", type: "directTcp", endpoint: "lan:6767" }],
    });
    const connections: FakeDaemonConnection[] = [];
    const controller = new HostRuntimeController({
      host,
      deps: makeDeps({ "direct:lan:6767": 12 }, connections),
    });
    await controller.start({ autoProbe: false });
    const active = expectFakeConnection(controller.getSnapshot().daemonConnection);

    active.setConnectionState({ status: "disconnected", reason: "connect ECONNREFUSED" });
    expect(controller.getSnapshot()).toMatchObject({
      connectionStatus: "error",
      lastError: "connect ECONNREFUSED",
    });
    expect(controller.getSnapshot().lastFailure?.kind).toBe("refused");

    active.setConnectionState({ status: "connecting", attempt: 1 });
    expect(controller.getSnapshot()).toMatchObject({
      connectionStatus: "connecting",
      lastError: "connect ECONNREFUSED",
    });
    expect(controller.getSnapshot().lastFailure?.kind).toBe("refused");

    active.setConnectionState({ status: "connected" });
    expect(controller.getSnapshot()).toMatchObject({
      connectionStatus: "online",
      lastError: null,
      lastFailure: null,
    });
  });

  it("records structured probe failure details on unavailable routes", async () => {
    const host = makeHost({
      connections: [{ id: "direct:lan:6767", type: "directTcp", endpoint: "lan:6767" }],
    });
    const store = new HostRuntimeStore({
      services: createAppHostRuntimeServices(),
      deps: {
        createConnection: () => new FakeDaemonConnection(),
        connectToDaemon: async () => {
          throw new Error("connect ECONNREFUSED 127.0.0.1:6777");
        },
        getConnectionId: async () => "cid_probe_failure",
      },
    });
    store.syncHosts([host]);
    await store.runProbeCycleNow(host.serverId);
    const probe = store.getSnapshot(host.serverId)?.probeByConnectionId.get("direct:lan:6767");
    expect(probe?.status).toBe("unavailable");
    if (probe?.status !== "unavailable") throw new Error("expected unavailable probe");
    expect(probe.failure).toBe("connect ECONNREFUSED 127.0.0.1:6777");
    expect(probe.failureInfo).toMatchObject({ kind: "refused", transport: "directTcp" });
    store.syncHosts([]);
  });
});
