import type {
  AgentClient,
  DaemonConnection,
  FetchAgentsEntry,
  FetchAgentsOptions,
  FetchAgentTimelineOptions,
  FetchAgentTimelinePayload,
  HostClient,
  WorkspaceGitClient,
} from "@/daemon/daemon-connection";
import { fetchAgentTimelineOnce } from "@/timeline/fetch-agent-timeline-once";
import {
  normalizeProjectDescriptor,
  normalizeWorkspaceDescriptor,
  useSessionStore,
  type Agent,
  type ProjectDescriptor,
  type WorkspaceDescriptor,
} from "@/stores/session-store";
import type { AgentDirectoryDelta } from "@/runtime/directory-sync/agent-directory-sync";
import { AgentDirectoryReplica } from "./agent-replica";
import { DirectoryProjectionTransaction } from "./session-projection";
import {
  WorkspaceDirectoryReplica,
  type WorkspaceDirectoryDelta,
  type WorkspaceDirectorySnapshot,
} from "./workspace-replica";
import {
  DirectoryTransactionOwner,
  type DirectorySourceToken,
  type DirectoryTransaction,
} from "./transaction";
import { createInertDirectorySyncPorts, type DirectorySyncPorts } from "./ports";
import type {
  CachedDirectory,
  CachedWorkspace,
  DirectoryCheckpoint,
  DirectoryCursor,
  DirectoryReplicaMutation,
} from "@/runtime/replica-cache";
import type { TurnLivenessTransition } from "@/timeline/turn-liveness";

const PAGE_LIMIT = 200;
const AGENT_SORT: NonNullable<FetchAgentsOptions["sort"]> = [
  { key: "updated_at", direction: "desc" },
];

interface AgentSnapshot {
  entries: FetchAgentsEntry[];
  subscriptionId: string | null;
  syncMode?: "snapshot" | "changes";
  syncCursor?: DirectoryCursor;
  syncRemovals: Array<{ id: string; seq: number }>;
}

function applyWorkspaceSnapshotPage(
  snapshot: WorkspaceDirectorySnapshot,
  payload: Awaited<ReturnType<WorkspaceGitClient["fetchWorkspaces"]>>,
  firstPage: boolean,
): void {
  if (firstPage && payload.sync?.mode !== "changes") snapshot.workspaces.clear();
  if (firstPage) (snapshot.syncModes ??= {}).workspaces = payload.sync?.mode ?? "snapshot";
  for (const entry of payload.entries) {
    const workspace = normalizeWorkspaceDescriptor(entry);
    snapshot.workspaces.set(workspace.id, workspace);
    (snapshot.touchedWorkspaceIds ??= new Set()).add(workspace.id);
    (snapshot.touchedProjectIds ??= new Set()).add(workspace.projectId);
  }
  for (const removal of payload.sync?.removals ?? []) {
    snapshot.workspaces.delete(removal.id);
    (snapshot.touchedWorkspaceIds ??= new Set()).add(removal.id);
  }
  if (payload.sync) {
    (snapshot.syncCursors ??= {}).workspaces = {
      generation: payload.sync.generation,
      afterSeq: payload.sync.headSeq,
    };
  }
  for (const entry of payload.emptyProjects ?? []) {
    const project = normalizeProjectDescriptor(entry);
    snapshot.projects.set(project.projectId, project);
    (snapshot.touchedProjectIds ??= new Set()).add(project.projectId);
  }
}

export interface DirectoryDaemonConnection {
  host: Pick<HostClient, "on">;
  agent: Pick<AgentClient, "fetchAgents" | "fetchAgentTimeline">;
  workspaceGit: Pick<
    WorkspaceGitClient,
    | "fetchWorkspaces"
    | "listProjects"
    | "listWorkspaceLabels"
    | "setWorkspaceLabel"
    | "updateWorkspaceLabel"
    | "deleteWorkspaceLabel"
    | "inspectWorkspaceLabelDelete"
  >;
  subscribeRawMessages: DaemonConnection["subscribeRawMessages"];
}

export interface DirectoryConnection {
  daemonConnection: DirectoryDaemonConnection | null;
  status: "online" | "offline";
  source: DirectorySourceToken;
}

export interface DirectoryCheckpointStorage {
  readAgent(serverId: string, agentId: string): Promise<Agent | undefined>;
  readWorkspace(serverId: string, workspaceId: string): Promise<CachedWorkspace | undefined>;
  readDirectory(serverId: string): Promise<CachedDirectory>;
  commitDirectoryMutations(
    serverId: string,
    mutations: readonly DirectoryReplicaMutation[],
    checkpoint?: DirectoryCheckpoint,
  ): void;
  replaceDirectoryBaseline?(serverId: string, directory: CachedDirectory): void;
}

export interface RefreshAgentDirectoryInput {
  filter?: FetchAgentsOptions["filter"];
  subscribe?: FetchAgentsOptions["subscribe"];
  page?: FetchAgentsOptions["page"];
}

export interface RefreshAgentDirectoryResult {
  agents: Map<string, Agent>;
  subscriptionId: string | null;
}

export class DirectorySync {
  private readonly agentTransactions = new DirectoryTransactionOwner<
    AgentSnapshot,
    AgentDirectoryDelta
  >();
  private readonly workspaceTransactions = new DirectoryTransactionOwner<
    WorkspaceDirectorySnapshot,
    WorkspaceDirectoryDelta
  >();
  private readonly agents: AgentDirectoryReplica;
  private readonly workspaces: WorkspaceDirectoryReplica;
  private connection: DirectoryConnection = {
    daemonConnection: null,
    status: "offline",
    source: { connectionGeneration: 0, connectionEpoch: 0 },
  };
  private unsubscribe: (() => void) | null = null;
  private timelineReader: Pick<AgentClient, "fetchAgentTimeline"> | null = null;
  private readonly abortSessionWaits = new Set<() => void>();
  private cacheLoad: Promise<void> | null = null;
  private cacheAccepted = false;
  private revision = 0;
  private workspaceRevision = 0;
  private readonly routeDemandIds = new Set<string>();
  private readonly fullDemandSources = new Set<object>();
  private demandRefresh: Promise<void> | null = null;
  private satisfiedDemandSource: DirectorySourceToken | null = null;
  private cursors: DirectoryCheckpoint = {};
  private pendingDirectoryPersistence: { mutations: DirectoryReplicaMutation[] } | null = null;

  constructor(
    private readonly serverId: string,
    private readonly callbacks: {
      onAgentStoppedRunning: (agentId: string) => void;
      markAgentLoading: () => void;
      markAgentReady: () => void;
      markAgentError: (error: string) => void;
    },
    private readonly checkpoints?: DirectoryCheckpointStorage,
    private readonly ports: DirectorySyncPorts = createInertDirectorySyncPorts(),
  ) {
    const persist = (mutations: readonly DirectoryReplicaMutation[]) =>
      this.persistMutations(mutations);
    this.agents = new AgentDirectoryReplica(
      serverId,
      callbacks.onAgentStoppedRunning,
      persist,
      ports,
    );
    this.workspaces = new WorkspaceDirectoryReplica(serverId, ports);
  }

  private transaction(): DirectoryProjectionTransaction {
    return new DirectoryProjectionTransaction((serverId, state) => {
      this.ports.saveOutbox(serverId, state);
    });
  }

  connectionChanged(connection: DirectoryConnection): boolean {
    const changed =
      this.connection.daemonConnection !== connection.daemonConnection ||
      this.connection.source.connectionGeneration !== connection.source.connectionGeneration ||
      this.connection.source.connectionEpoch !== connection.source.connectionEpoch;
    const wentOffline = this.connection.status === "online" && connection.status === "offline";
    if (!changed && !wentOffline) {
      this.connection = connection;
      return false;
    }
    this.flushAbortedTransactions();
    this.unsubscribe?.();
    this.unsubscribe = null;
    this.ports.workspaceLabels.disconnect(this.serverId);
    this.connection = connection;
    this.timelineReader = null;
    this.abortPendingSessionWaits();
    if (!connection.daemonConnection || connection.status !== "online") return true;
    const daemonConnection = connection.daemonConnection;
    const source = connection.source;
    const subscriptions = [
      daemonConnection.host.on("agent_update", (message) => {
        if (message.type !== "agent_update" || !this.isCurrent(daemonConnection, source)) return;
        this.revision += 1;
        const recorded = this.agentTransactions.record(source, message.payload);
        if (!recorded) {
          this.commitDirectoryPersistence(() => {
            this.agents.applyDelta(message.payload);
            this.noteLiveCursor("agents", message.payload);
            this.persistCheckpoint();
          });
        }
      }),
      daemonConnection.host.on("workspace_update", (message) => {
        if (message.type !== "workspace_update" || !this.isCurrent(daemonConnection, source))
          return;
        this.revision += 1;
        this.workspaceRevision += 1;
        const recorded = this.workspaceTransactions.record(source, message.payload);
        if (!recorded) {
          this.commitDirectoryPersistence(() => {
            this.applyWorkspaceDelta(message.payload);
            this.noteLiveCursor("workspaces", message.payload);
            this.persistCheckpoint();
          });
        }
      }),
      daemonConnection.host.on("project.update", (message) => {
        if (message.type !== "project.update" || !this.isCurrent(daemonConnection, source)) return;
        this.revision += 1;
        this.workspaceRevision += 1;
        const recorded = this.workspaceTransactions.record(source, message.payload);
        if (!recorded) {
          this.commitDirectoryPersistence(() => {
            this.applyWorkspaceDelta(message.payload);
            this.noteLiveCursor("projects", message.payload);
            this.persistCheckpoint();
          });
        }
      }),
      daemonConnection.host.on("script_status_update", (message) => {
        if (message.type !== "script_status_update" || !this.isCurrent(daemonConnection, source))
          return;
        this.revision += 1;
        this.workspaceRevision += 1;
        const delta: WorkspaceDirectoryDelta = {
          kind: "script_status",
          update: message.payload,
        };
        const recorded = this.workspaceTransactions.record(source, delta);
        if (!recorded) {
          this.commitDirectoryPersistence(() => {
            this.applyWorkspaceDelta(delta);
            this.persistCheckpoint();
          });
        }
      }),
      daemonConnection.host.on("agent_deleted", (message) => {
        if (message.type === "agent_deleted" && this.isCurrent(daemonConnection, source)) {
          this.revision += 1;
          this.commitDirectoryPersistence(() => {
            this.agents.remove(message.payload.agentId);
            this.persistCheckpoint();
          });
        }
      }),
      daemonConnection.host.on("agent_archived", (message) => {
        if (message.type === "agent_archived" && this.isCurrent(daemonConnection, source)) {
          this.revision += 1;
          this.commitDirectoryPersistence(() => {
            this.agents.archive(message.payload.agentId, message.payload.archivedAt);
            this.persistCheckpoint();
          });
        }
      }),
    ];
    this.unsubscribe = () => {
      for (const unsubscribe of subscriptions) unsubscribe();
    };
    if (this.hasDemand()) void this.requestDemandRefresh().catch(() => undefined);
    return true;
  }

  setDemand(source: object, demanded: boolean): void {
    const wasDemanded = this.fullDemandSources.size > 0;
    if (demanded) this.fullDemandSources.add(source);
    else this.fullDemandSources.delete(source);
    if (!wasDemanded && this.fullDemandSources.size > 0) {
      void this.loadCachedDirectory().catch(() => undefined);
      if (this.getOnlineConnection()) void this.requestDemandRefresh().catch(() => undefined);
    }
  }

  setAgentRouteDemand(agentIds: readonly string[]): void {
    const next = new Set(agentIds);
    if (
      next.size === this.routeDemandIds.size &&
      [...next].every((agentId) => this.routeDemandIds.has(agentId))
    ) {
      return;
    }
    this.routeDemandIds.clear();
    for (const agentId of next) this.routeDemandIds.add(agentId);
    if (this.routeDemandIds.size > 0 && this.getOnlineConnection()) {
      void this.requestDemandRefresh().catch(() => undefined);
    }
  }

  dispose(): void {
    this.flushAbortedTransactions();
    this.abortPendingSessionWaits();
    this.unsubscribe?.();
    this.unsubscribe = null;
    this.timelineReader = null;
    this.fullDemandSources.clear();
    this.routeDemandIds.clear();
    this.ports.workspaceLabels.disconnect(this.serverId);
  }

  private hasDemand(): boolean {
    return this.fullDemandSources.size > 0 || this.routeDemandIds.size > 0;
  }

  private requestDemandRefresh(force = false): Promise<void> {
    if (this.demandRefresh) return this.demandRefresh;
    if (!this.hasDemand()) return Promise.resolve();
    if (!this.getOnlineConnection()) {
      return this.fullDemandSources.size > 0 ? this.loadCachedDirectory() : Promise.resolve();
    }
    const source = this.connection.source;
    if (
      !force &&
      this.satisfiedDemandSource?.connectionGeneration === source.connectionGeneration &&
      this.satisfiedDemandSource.connectionEpoch === source.connectionEpoch
    ) {
      return Promise.resolve();
    }
    const refresh =
      this.fullDemandSources.size > 0
        ? this.refreshAll()
        : Promise.all([
            this.refreshAgentsInternal({ subscribe: {} }, false),
            this.refreshWorkspacesInternal({ subscribe: true }, false),
          ]).then(() => undefined);
    this.demandRefresh = refresh
      .then(() => {
        this.satisfiedDemandSource = source;
        return undefined;
      })
      .finally(() => {
        this.demandRefresh = null;
        const current = this.connection.source;
        if (
          this.hasDemand() &&
          (current.connectionGeneration !== source.connectionGeneration ||
            current.connectionEpoch !== source.connectionEpoch)
        ) {
          void this.requestDemandRefresh().catch(() => undefined);
        }
      });
    return this.demandRefresh;
  }

  refreshDemand(): Promise<void> {
    return this.requestDemandRefresh(true);
  }

  async loadCachedAgent(agentId: string): Promise<void> {
    if (!this.checkpoints) return;
    if (useSessionStore.getState().sessions[this.serverId]?.agents.has(agentId)) return;
    const token = this.agents.captureCache(agentId);
    const agent = await this.checkpoints.readAgent(this.serverId, agentId);
    if (!agent) return;
    const session = useSessionStore.getState().sessions[this.serverId];
    if (!session || session.agents.has(agentId)) return;
    this.agents.commitCachedAgent(token, agent);
  }

  async prepareAgentRoute(agentId: string): Promise<void> {
    await this.loadCachedAgent(agentId);
    const agent = useSessionStore.getState().sessions[this.serverId]?.agents.get(agentId);
    if (agent?.workspaceId) await this.loadCachedWorkspace(agent.workspaceId);
  }

  async prepareWorkspaceRoute(workspaceId: string): Promise<void> {
    await this.loadCachedWorkspace(workspaceId);
  }

  private async loadCachedWorkspace(workspaceId: string): Promise<void> {
    if (!this.checkpoints) return;
    if (useSessionStore.getState().sessions[this.serverId]?.workspaces.has(workspaceId)) return;
    const revision = this.workspaceRevision;
    const cached = await this.checkpoints.readWorkspace(this.serverId, workspaceId);
    if (!cached) return;
    if (this.workspaceRevision !== revision) return;
    const session = useSessionStore.getState().sessions[this.serverId];
    if (!session) return;
    this.workspaces.commitCachedWorkspace(cached.workspace, cached.project);
  }

  private loadCachedDirectory(): Promise<void> {
    const checkpoints = this.checkpoints;
    if (!checkpoints) return Promise.resolve();
    this.cacheLoad ??= (async () => {
      const revision = this.revision;
      const cached = await checkpoints.readDirectory(this.serverId);
      if (this.cacheAccepted) return;
      if (!useSessionStore.getState().sessions[this.serverId]) return;
      if (this.revision === revision) this.cursors = cached.checkpoint ?? {};
      this.cacheAccepted = true;
      const transaction = this.transaction();
      this.agents.commitCached(cached.agents, transaction);
      this.workspaces.commitCached(cached, transaction);
      transaction.commit(this.serverId);
    })();
    return this.cacheLoad;
  }

  restoreCachedDirectory(): Promise<void> {
    return this.loadCachedDirectory();
  }

  applyAgentTurnLiveness(
    agentId: string,
    transition: TurnLivenessTransition | readonly TurnLivenessTransition[],
  ): void {
    this.agents.applyTurnLiveness(agentId, transition);
  }

  acceptAgent(agent: Agent): Agent {
    return this.agents.accept(agent);
  }

  async fetchTimeline(
    agentId: string,
    request: FetchAgentTimelineOptions | undefined,
  ): Promise<FetchAgentTimelinePayload> {
    const { daemonConnection } = this.requireOnline();
    // Allocate request IDs inside the shared read so identical reads still coalesce.
    this.timelineReader ??= {
      fetchAgentTimeline: (id, options) => this.readTimeline(daemonConnection, id, options),
    };
    return fetchAgentTimelineOnce(this.timelineReader, agentId, request);
  }

  private async readTimeline(
    connection: DirectoryDaemonConnection,
    agentId: string,
    request?: FetchAgentTimelineOptions,
  ): Promise<FetchAgentTimelinePayload> {
    const token = this.agents.captureTimeline(agentId);
    const requestId = request?.requestId ?? crypto.randomUUID();
    const reader = this.timelineReader;
    // Timeline listeners can drain a restored queue before the RPC promise resolves.
    // Publish this page's agent first so they never act on a cached idle turn.
    const unsubscribe = connection.subscribeRawMessages((message) => {
      if (message.type !== "agent.timeline.get.response" || reader !== this.timelineReader) return;
      const page = message.payload;
      if (page.requestId !== requestId || page.agentId !== agentId || page.error || !page.agent)
        return;
      const agent = page.agent;
      this.commitDirectoryPersistence(() => {
        if (this.agents.submitTimelineAgent(token, agent)) {
          this.revision += 1;
          this.persistCheckpoint();
        }
      });
    });
    try {
      return await connection.agent.fetchAgentTimeline(agentId, { ...request, requestId });
    } finally {
      unsubscribe();
    }
  }

  invalidateAgentAccess() {
    this.agentTransactions.abort();
    this.revision += 1;
    this.satisfiedDemandSource = null;
    this.cacheAccepted = true;
    delete this.cursors.agents;
    this.persistCheckpoint();
  }

  async refreshAgents(
    input: RefreshAgentDirectoryInput = {},
  ): Promise<RefreshAgentDirectoryResult> {
    return this.refreshAgentsInternal(input, true);
  }

  private async refreshAgentsInternal(
    input: RefreshAgentDirectoryInput,
    loadDirectoryCache: boolean,
  ): Promise<RefreshAgentDirectoryResult> {
    if (loadDirectoryCache) {
      this.primeAgentTransactionForCacheLoad();
      await this.loadCachedDirectory();
    }
    const onlineConnection = this.getOnlineConnection();
    if (!onlineConnection) {
      this.callbacks.markAgentReady();
      return {
        agents: new Map(useSessionStore.getState().sessions[this.serverId]?.agents),
        subscriptionId: null,
      };
    }
    const { daemonConnection, source } = onlineConnection;
    const transaction = this.agentTransactions.begin(source, () => ({
      entries: [],
      subscriptionId: null,
      syncRemovals: [],
    }));
    this.callbacks.markAgentLoading();
    try {
      await this.waitForSession(daemonConnection, source);
      await this.fetchAgents(daemonConnection, source, transaction, input);
      if (
        !this.isCurrent(daemonConnection, source) ||
        !this.hasMatchingSession(daemonConnection, source)
      ) {
        throw new DirectoryRefreshSupersededError("agent completion no longer current");
      }
      const completion = this.agentTransactions.complete(transaction);
      if (completion.kind === "stale") {
        throw new DirectoryRefreshSupersededError("agent completion was superseded");
      }
      const deltas = completion.deltas;
      this.revision += 1;
      const committedAgents = this.commitDirectoryPersistence(() => {
        const agents = this.commitAgentSnapshot(completion.snapshot, deltas);
        this.persistAgentCursors(completion.snapshot, completion.deltas);
        this.persistCheckpoint();
        return agents;
      });
      this.callbacks.markAgentReady();
      return { agents: committedAgents, subscriptionId: completion.snapshot.subscriptionId };
    } catch (error) {
      const deltas = this.agentTransactions.fail(transaction);
      if (deltas) {
        this.commitDirectoryPersistence(() => {
          for (const delta of deltas) this.agents.applyDelta(delta);
        });
      }
      if (!(error instanceof DirectoryRefreshSupersededError)) {
        this.callbacks.markAgentError(error instanceof Error ? error.message : String(error));
      }
      throw error;
    }
  }

  async refreshWorkspaces(input?: { subscribe?: boolean }): Promise<void> {
    return this.refreshWorkspacesInternal(input, true);
  }

  private async refreshWorkspacesInternal(
    input: { subscribe?: boolean } | undefined,
    loadDirectoryCache: boolean,
  ): Promise<void> {
    if (loadDirectoryCache) await this.loadCachedDirectory();
    const onlineConnection = this.getOnlineConnection();
    if (!onlineConnection) return;
    const { daemonConnection, source } = onlineConnection;
    const transaction = this.workspaceTransactions.begin(source, () => ({
      workspaces: new Map(useSessionStore.getState().sessions[this.serverId]?.workspaces),
      projects: new Map(useSessionStore.getState().sessions[this.serverId]?.projects),
      syncCursors: {},
      syncModes: {},
      touchedWorkspaceIds: new Set(),
      touchedProjectIds: new Set(),
    }));
    try {
      await this.waitForSessionMetadata(daemonConnection, source);
      await this.fetchProjectSnapshot(daemonConnection, source, transaction);
      await this.fetchWorkspaceSnapshot(
        daemonConnection,
        source,
        transaction,
        input?.subscribe === true,
      );
      this.completeWorkspaceRefresh(daemonConnection, source, transaction);
    } catch (error) {
      const deltas = this.workspaceTransactions.fail(transaction);
      if (deltas) {
        this.commitDirectoryPersistence(() => {
          for (const delta of deltas) this.applyWorkspaceDelta(delta);
        });
      }
      throw error;
    }
  }

  private async fetchWorkspaceSnapshot(
    connection: DirectoryDaemonConnection,
    source: DirectorySourceToken,
    transaction: DirectoryTransaction<WorkspaceDirectorySnapshot, WorkspaceDirectoryDelta>,
    initialSubscribe: boolean,
  ): Promise<void> {
    let cursor: string | null = null;
    let subscribe = initialSubscribe;
    while (true) {
      const payload = await connection.workspaceGit.fetchWorkspaces({
        sort: [{ key: "activity_at", direction: "desc" }],
        ...(subscribe ? { subscribe: {} } : {}),
        page: cursor ? { limit: PAGE_LIMIT, cursor } : { limit: PAGE_LIMIT },
        sync: this.readCursors().workspaces ?? {},
      });
      this.assertWorkspaceTransactionCurrent(connection, source, transaction);
      applyWorkspaceSnapshotPage(transaction.snapshot, payload, cursor === null);
      if (!payload.pageInfo.hasMore || !payload.pageInfo.nextCursor) return;
      cursor = payload.pageInfo.nextCursor;
      subscribe = false;
    }
  }

  async refreshAll(): Promise<void> {
    await Promise.all([
      this.refreshAgents({ subscribe: {} }),
      this.refreshWorkspaces({ subscribe: true }),
    ]);
    this.checkpoints?.replaceDirectoryBaseline?.(this.serverId, {
      agents: this.agents.snapshot(),
      ...this.workspaces.snapshot(),
      checkpoint: this.cursors,
    });
    if (this.getOnlineConnection()) await this.connectWorkspaceLabels();
  }

  async connectWorkspaceLabels(): Promise<void> {
    const { daemonConnection } = this.requireOnline();
    await this.ports.workspaceLabels.connect(this.serverId, daemonConnection);
  }

  acceptWorkspaces(workspaces: readonly WorkspaceDescriptor[]): void {
    const mutations = this.workspaces.acceptWorkspaces(workspaces);
    this.persistMutations(mutations);
  }

  archiveAgent(agentId: string, archivedAt: string): void {
    this.agents.archive(agentId, archivedAt);
  }

  removeAgent(agentId: string): void {
    this.agents.remove(agentId);
  }

  acceptProject(project: ProjectDescriptor): void {
    const mutations = this.workspaces.acceptProject(project);
    this.persistMutations(mutations);
  }

  removeWorkspace(workspaceId: string): void {
    const mutations = this.workspaces.removeWorkspaceSnapshot(workspaceId);
    this.persistMutations(mutations);
  }

  markWorkspacesHydrated(hydrated: boolean): void {
    useSessionStore.getState().setHasHydratedWorkspaces(this.serverId, hydrated);
  }

  private async fetchAgents(
    connection: DirectoryDaemonConnection,
    source: DirectorySourceToken,
    transaction: DirectoryTransaction<AgentSnapshot, AgentDirectoryDelta>,
    input: RefreshAgentDirectoryInput,
  ): Promise<void> {
    let cursor = input.page?.cursor ?? null;
    let subscribe = input.subscribe;
    while (true) {
      const limit = input.page?.limit ?? PAGE_LIMIT;
      const payload = await connection.agent.fetchAgents({
        ...(input.filter ? { filter: input.filter } : { scope: "active" as const }),
        sort: AGENT_SORT,
        ...(subscribe ? { subscribe } : {}),
        page: cursor ? { limit, cursor } : { limit },
        ...(!input.filter && cursor === null ? { sync: this.readCursors().agents ?? {} } : {}),
      });
      this.assertAgentTransactionCurrent(connection, source, transaction);
      transaction.snapshot.entries.push(...payload.entries);
      transaction.snapshot.subscriptionId ??= payload.subscriptionId ?? null;
      this.recordAgentSync(transaction.snapshot, payload.sync);
      const { hasMore, nextCursor } = payload.pageInfo;
      if (!hasMore || !nextCursor) break;
      cursor = nextCursor;
      subscribe = undefined;
    }
  }

  private assertAgentTransactionCurrent(
    connection: DirectoryDaemonConnection,
    source: DirectorySourceToken,
    transaction: DirectoryTransaction<AgentSnapshot, AgentDirectoryDelta>,
  ): void {
    if (!this.agentTransactions.isCurrent(transaction) || !this.isCurrent(connection, source)) {
      throw new DirectoryRefreshSupersededError("agent page no longer current");
    }
  }

  private assertWorkspaceTransactionCurrent(
    connection: DirectoryDaemonConnection,
    source: DirectorySourceToken,
    transaction: DirectoryTransaction<WorkspaceDirectorySnapshot, WorkspaceDirectoryDelta>,
  ): void {
    if (!this.workspaceTransactions.isCurrent(transaction) || !this.isCurrent(connection, source)) {
      throw new DirectoryRefreshSupersededError("workspace fetch no longer current");
    }
  }

  private requireOnline(): {
    daemonConnection: DirectoryDaemonConnection;
    source: DirectorySourceToken;
  } {
    const connection = this.getOnlineConnection();
    if (!connection) {
      throw new Error(`Host ${this.serverId} is not connected`);
    }
    return connection;
  }

  private getOnlineConnection(): {
    daemonConnection: DirectoryDaemonConnection;
    source: DirectorySourceToken;
  } | null {
    if (!this.connection.daemonConnection || this.connection.status !== "online") return null;
    return { daemonConnection: this.connection.daemonConnection, source: this.connection.source };
  }

  private primeAgentTransactionForCacheLoad(): void {
    const connection = this.getOnlineConnection();
    if (!connection) return;
    this.agentTransactions.begin(connection.source, () => ({
      entries: [],
      subscriptionId: null,
      syncRemovals: [],
    }));
  }

  private commitAgentSnapshot(
    snapshot: AgentSnapshot,
    deltas: readonly AgentDirectoryDelta[],
  ): Map<string, Agent> {
    return snapshot.syncMode === "changes"
      ? this.agents.commitChanges(snapshot.entries, snapshot.syncRemovals, deltas)
      : this.agents.commitSnapshot(snapshot.entries, deltas);
  }

  private persistAgentCursors(
    snapshot: AgentSnapshot,
    deltas: readonly AgentDirectoryDelta[],
  ): void {
    if (snapshot.syncCursor) this.writeCursor("agents", snapshot.syncCursor);
    for (const delta of deltas) this.noteLiveCursor("agents", delta);
  }

  private async fetchProjectSnapshot(
    connection: DirectoryDaemonConnection,
    source: DirectorySourceToken,
    transaction: DirectoryTransaction<WorkspaceDirectorySnapshot, WorkspaceDirectoryDelta>,
  ): Promise<void> {
    const payload = await connection.workspaceGit.listProjects({
      sync: this.readCursors().projects ?? {},
    });
    this.assertWorkspaceTransactionCurrent(connection, source, transaction);
    // A snapshot response is as of its send time; buffered live deltas may be
    // newer. Keep the store's rows so replaying those deltas stays authoritative.
    if (payload.sync?.mode !== "changes") {
      for (const [projectId, project] of useSessionStore.getState().sessions[this.serverId]
        ?.projects ?? []) {
        if (!transaction.snapshot.projects.has(projectId)) {
          transaction.snapshot.projects.set(projectId, project);
        }
      }
    }
    (transaction.snapshot.syncModes ??= {}).projects = payload.sync?.mode ?? "snapshot";
    for (const entry of payload.projects) {
      const project = normalizeProjectDescriptor(entry);
      transaction.snapshot.projects.set(project.projectId, project);
      (transaction.snapshot.touchedProjectIds ??= new Set()).add(project.projectId);
    }
    for (const removal of payload.sync?.removals ?? []) {
      transaction.snapshot.projects.delete(removal.id);
      (transaction.snapshot.touchedProjectIds ??= new Set()).add(removal.id);
    }
    if (payload.sync) {
      (transaction.snapshot.syncCursors ??= {}).projects = {
        generation: payload.sync.generation,
        afterSeq: payload.sync.headSeq,
      };
    }
  }

  private completeWorkspaceRefresh(
    connection: DirectoryDaemonConnection,
    source: DirectorySourceToken,
    transaction: DirectoryTransaction<WorkspaceDirectorySnapshot, WorkspaceDirectoryDelta>,
  ): void {
    if (!this.isCurrent(connection, source) || !this.hasMatchingSession(connection, source)) {
      throw new DirectoryRefreshSupersededError("workspace completion no longer current");
    }
    const completion = this.workspaceTransactions.complete(transaction);
    if (completion.kind === "stale") {
      throw new DirectoryRefreshSupersededError("workspace completion was superseded");
    }
    this.revision += 1;
    this.workspaceRevision += 1;
    const previous = this.readWorkspaceState();
    const deltaMutations = this.workspaces.commitSnapshot(completion.snapshot, completion.deltas);
    const next = this.workspaces.snapshot();
    const workspaceIds =
      completion.snapshot.syncModes?.workspaces === "changes"
        ? new Set(completion.snapshot.touchedWorkspaceIds)
        : new Set([...previous.workspaces.keys(), ...next.workspaces.keys()]);
    const projectIds =
      completion.snapshot.syncModes?.projects === "changes"
        ? new Set(completion.snapshot.touchedProjectIds)
        : new Set([...previous.projects.keys(), ...next.projects.keys()]);
    for (const mutation of deltaMutations) {
      if (mutation.kind === "workspace") workspaceIds.add(mutation.id);
      if (mutation.kind === "project") projectIds.add(mutation.id);
    }
    this.commitDirectoryPersistence(() => {
      this.persistWorkspaceChanges(previous, workspaceIds, projectIds);
      for (const [entity, cursor] of Object.entries(completion.snapshot.syncCursors ?? {})) {
        if (cursor) this.writeCursor(entity as "projects" | "workspaces", cursor);
      }
      for (const delta of completion.deltas) {
        if (delta.kind === "script_status") continue;
        const entity = "projectId" in delta || "project" in delta ? "projects" : "workspaces";
        this.noteLiveCursor(entity, delta);
      }
      this.persistCheckpoint();
    });
  }

  private persistCheckpoint(): void {
    this.persistMutations([]);
  }

  private readWorkspaceState(): WorkspaceDirectorySnapshot {
    return this.workspaces.snapshot();
  }

  private applyWorkspaceDelta(delta: WorkspaceDirectoryDelta): void {
    const mutations = this.workspaces.applyDelta(delta);
    this.persistMutations(mutations);
  }

  private persistMutations(mutations: readonly DirectoryReplicaMutation[]): void {
    if (this.pendingDirectoryPersistence) {
      this.pendingDirectoryPersistence.mutations.push(...mutations);
      return;
    }
    this.checkpoints?.commitDirectoryMutations(this.serverId, mutations, this.cursors);
  }

  private commitDirectoryPersistence<T>(operation: () => T): T {
    const outermost = this.pendingDirectoryPersistence === null;
    const buffer = this.pendingDirectoryPersistence ?? { mutations: [] };
    if (outermost) this.pendingDirectoryPersistence = buffer;
    try {
      const result = operation();
      if (outermost) {
        this.pendingDirectoryPersistence = null;
        this.checkpoints?.commitDirectoryMutations(this.serverId, buffer.mutations, this.cursors);
      }
      return result;
    } catch (error) {
      if (outermost) this.pendingDirectoryPersistence = null;
      throw error;
    }
  }

  private persistWorkspaceChanges(
    previous: WorkspaceDirectorySnapshot,
    workspaceIds: Set<string>,
    projectIds: Set<string>,
  ): void {
    const next = this.workspaces.snapshot();
    const mutations: DirectoryReplicaMutation[] = [];
    for (const id of workspaceIds) {
      const value = next.workspaces.get(id);
      if (value) mutations.push({ kind: "workspace", type: "upsert", id, value });
      else if (previous.workspaces.has(id))
        mutations.push({ kind: "workspace", type: "delete", id });
    }
    for (const id of projectIds) {
      const value = next.projects.get(id);
      if (value) mutations.push({ kind: "project", type: "upsert", id, value });
      else if (previous.projects.has(id)) mutations.push({ kind: "project", type: "delete", id });
    }
    this.persistMutations(mutations);
  }

  private recordAgentSync(
    snapshot: AgentSnapshot,
    sync: Awaited<ReturnType<AgentClient["fetchAgents"]>>["sync"],
  ): void {
    if (!sync) return;
    snapshot.syncMode = sync.mode;
    snapshot.syncRemovals.push(...sync.removals);
    snapshot.syncCursor = { generation: sync.generation, afterSeq: sync.headSeq };
  }

  private noteLiveCursor(
    entity: keyof DirectoryCheckpoint,
    payload: { generation?: string; seq?: number },
  ): void {
    if (!payload.generation || payload.seq === undefined) return;
    this.writeCursor(entity, {
      generation: payload.generation,
      afterSeq: payload.seq,
    });
  }

  private readCursors(): DirectoryCheckpoint {
    return this.cursors;
  }

  private writeCursor(
    entity: keyof DirectoryCheckpoint,
    cursor: { generation: string; afterSeq: number },
  ): void {
    const current = this.readCursors();
    const previous = current[entity];
    if (previous?.generation === cursor.generation && previous.afterSeq >= cursor.afterSeq) return;
    this.cursors = { ...current, [entity]: cursor };
  }

  private isCurrent(connection: DirectoryDaemonConnection, source: DirectorySourceToken): boolean {
    return (
      this.connection.daemonConnection === connection &&
      this.connection.status === "online" &&
      this.connection.source.connectionGeneration === source.connectionGeneration &&
      this.connection.source.connectionEpoch === source.connectionEpoch
    );
  }

  private async waitForSession(
    connection: DirectoryDaemonConnection,
    source: DirectorySourceToken,
  ): Promise<void> {
    await this.waitForSessionState(connection, source, () =>
      this.hasMatchingSession(connection, source),
    );
  }

  private async waitForSessionMetadata(
    connection: DirectoryDaemonConnection,
    source: DirectorySourceToken,
  ): Promise<void> {
    await this.waitForSessionState(connection, source, () => {
      const session = useSessionStore.getState().sessions[this.serverId];
      return this.hasMatchingSession(connection, source) && session?.serverInfo !== null;
    });
  }

  private async waitForSessionState(
    connection: DirectoryDaemonConnection,
    source: DirectorySourceToken,
    matches: () => boolean,
  ): Promise<void> {
    if (matches()) return;
    await new Promise<void>((resolve, reject) => {
      let settled = false;
      let unsubscribe: () => void = () => undefined;
      const finish = (result: "ready" | "aborted") => {
        if (settled) return;
        settled = true;
        unsubscribe();
        this.abortSessionWaits.delete(abort);
        if (result === "ready") resolve();
        else reject(new DirectoryRefreshSupersededError("session wait no longer current"));
      };
      const abort = () => finish("aborted");
      const check = () => {
        if (matches()) {
          finish("ready");
        } else if (!this.isCurrent(connection, source)) {
          finish("aborted");
        }
      };
      this.abortSessionWaits.add(abort);
      unsubscribe = useSessionStore.subscribe(check);
      check();
    });
  }

  private hasMatchingSession(
    connection: DirectoryDaemonConnection,
    source: DirectorySourceToken,
  ): boolean {
    const session = useSessionStore.getState().sessions[this.serverId];
    return (
      session?.connection === connection &&
      session.connectionGeneration === source.connectionGeneration
    );
  }

  private flushAbortedTransactions(): void {
    this.commitDirectoryPersistence(() => {
      for (const delta of this.agentTransactions.abort()) this.agents.applyDelta(delta);
      for (const delta of this.workspaceTransactions.abort()) this.applyWorkspaceDelta(delta);
    });
  }

  private abortPendingSessionWaits(): void {
    for (const abort of this.abortSessionWaits) abort();
  }
}

export class DirectoryRefreshSupersededError extends Error {}

export type { DirectorySourceToken } from "./transaction";
