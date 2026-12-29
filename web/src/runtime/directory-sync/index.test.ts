import { extractTaskSnapshotFromStreamEvent, hydrateStreamState } from "@/timeline/stream";
import { HostRuntimeStore } from "@/runtime/host-runtime";
import { createInertHostRuntimeServices } from "@/runtime/host-runtime-services";
import { providerSubagentKey, useProviderSubagentStore } from "@/subagents/provider-store";
import { afterEach, describe, expect, it } from "vitest";
import { createSqliteReplicaCacheFixture } from "@/test/sqlite-replica-row-store";
import {
  DaemonConnection,
  type AgentClient,
  type DaemonEventHandler,
  type FetchAgentTimelinePayload,
  type WorkspaceGitClient,
} from "@/daemon/daemon-connection";
import type { SessionOutboundMessage } from "@/protocol/messages";
import {
  normalizeProjectDescriptor,
  normalizeWorkspaceDescriptor,
  useSessionStore,
} from "@/stores/session-store";
import { normalizeAgentSnapshot, projectAgentSnapshot } from "@/utils/agent-snapshots";
import { selectWorkspaceDirectoryServerIds } from "@/stores/session-store-hooks/selectors";
import type { DirectoryReplicaMutation } from "@/runtime/replica-cache";
import {
  DirectoryRefreshSupersededError,
  DirectorySync,
  type DirectoryCheckpointStorage,
} from "./index";

type WorkspaceFetchResult = Awaited<ReturnType<WorkspaceGitClient["fetchWorkspaces"]>>;
type ProjectListResult = Awaited<ReturnType<WorkspaceGitClient["listProjects"]>>;
type AgentFetchResult = Awaited<ReturnType<AgentClient["fetchAgents"]>>;

class FakeDirectoryConnection extends DaemonConnection {
  fetchAgentTimeline!: AgentClient["fetchAgentTimeline"];
  private readonly rawListeners = new Set<(message: SessionOutboundMessage) => void>();

  constructor() {
    super({ url: "ws://127.0.0.1:1", connectionId: "directory-sync-test" });
  }

  override get host() {
    return { ...super.host, on: this.on.bind(this) };
  }

  override get agent() {
    return {
      ...super.agent,
      fetchAgents: (options?: unknown) => this.fetchAgents(options),
      fetchAgentTimeline: (
        agentId: string,
        options?: Parameters<AgentClient["fetchAgentTimeline"]>[1],
      ) => this.fetchAgentTimeline(agentId, options),
    };
  }

  override get workspaceGit() {
    return {
      ...super.workspaceGit,
      fetchWorkspaces: (options?: unknown) => this.fetchWorkspaces(options),
      listProjects: (options?: unknown) => this.listProjects(options),
      listWorkspaceLabels: () => this.listWorkspaceLabels(),
    };
  }

  override subscribeRawMessages(handler: (message: SessionOutboundMessage) => void): () => void {
    this.rawListeners.add(handler);
    return () => this.rawListeners.delete(handler);
  }

  fetchAgentsCalls = 0;
  lastAgentOptions: unknown;
  fetchWorkspacesCalls = 0;
  lastWorkspaceOptions: unknown;
  listProjectsCalls = 0;
  lastProjectOptions: unknown;
  projectResult: ProjectListResult | null = null;
  private pendingAgentFetch: Promise<AgentFetchResult> | null = null;
  private pendingWorkspaceFetch: Promise<WorkspaceFetchResult> | null = null;
  private readonly handlers = new Map<
    SessionOutboundMessage["type"],
    Set<(message: SessionOutboundMessage) => void>
  >();

  override on<TType extends SessionOutboundMessage["type"]>(
    type: TType,
    handler: (message: Extract<SessionOutboundMessage, { type: TType }>) => void,
  ): () => void;
  override on(handler: DaemonEventHandler): () => void;
  override on(
    arg1: SessionOutboundMessage["type"] | DaemonEventHandler,
    arg2?: (message: SessionOutboundMessage) => void,
  ): () => void {
    if (typeof arg1 === "function") {
      return super.on(arg1);
    }
    const handlers = this.handlers.get(arg1) ?? new Set();
    const handler = arg2!;
    const registered: (message: SessionOutboundMessage) => void = (message) => {
      if (message.type === arg1) handler(message);
    };
    handlers.add(registered);
    this.handlers.set(arg1, handlers);
    return () => handlers.delete(registered);
  }

  emit<TType extends SessionOutboundMessage["type"]>(
    message: Extract<SessionOutboundMessage, { type: TType }>,
  ): void {
    for (const handler of this.rawListeners) handler(message);
    for (const handler of this.handlers.get(message.type) ?? []) handler(message);
  }

  holdWorkspaceFetch(): (result: WorkspaceFetchResult) => void {
    let complete!: (result: WorkspaceFetchResult) => void;
    this.pendingWorkspaceFetch = new Promise((resolve) => {
      complete = resolve;
    });
    return complete;
  }

  holdAgentFetch(): (result: AgentFetchResult) => void {
    let complete!: (result: AgentFetchResult) => void;
    this.pendingAgentFetch = new Promise((resolve) => {
      complete = resolve;
    });
    return complete;
  }

  async fetchAgents(options?: unknown): Promise<Awaited<ReturnType<AgentClient["fetchAgents"]>>> {
    this.fetchAgentsCalls += 1;
    this.lastAgentOptions = options;
    if (this.pendingAgentFetch) {
      const pending = this.pendingAgentFetch;
      this.pendingAgentFetch = null;
      return pending;
    }
    return {
      requestId: "agents",
      entries: [],
      pageInfo: { hasMore: false, nextCursor: null, prevCursor: null },
    };
  }

  async fetchWorkspaces(options?: unknown): Promise<WorkspaceFetchResult> {
    this.fetchWorkspacesCalls += 1;
    this.lastWorkspaceOptions = options;
    if (this.pendingWorkspaceFetch) {
      const pending = this.pendingWorkspaceFetch;
      this.pendingWorkspaceFetch = null;
      return pending;
    }
    return {
      requestId: "workspaces",
      entries: [],
      emptyProjects: [],
      pageInfo: { hasMore: false, nextCursor: null, prevCursor: null },
    };
  }

  async listProjects(options?: unknown): Promise<ProjectListResult> {
    this.listProjectsCalls += 1;
    this.lastProjectOptions = options;
    if (this.projectResult) return this.projectResult;
    return {
      requestId: "projects",
      projects: [
        {
          projectId: "project-1",
          projectKey: "remote:github.com/acme/app",
          projectDisplayName: "acme/app",
          projectRootPath: "/repo/app",
          projectKind: "git",
        },
      ],
    };
  }

  getLastServerInfoMessage(): null {
    return null;
  }

  async listWorkspaceLabels(): Promise<
    Awaited<ReturnType<WorkspaceGitClient["listWorkspaceLabels"]>>
  > {
    return {
      requestId: "labels",
      labels: [],
      sync: { mode: "snapshot", generation: "labels-1", headSeq: 0, removals: [] },
    };
  }
}

const serverIds = new Set<string>();

function createDirectory(serverId: string): {
  connection: FakeDirectoryConnection;
  directory: DirectorySync;
} {
  serverIds.add(serverId);
  const connection = new FakeDirectoryConnection();
  const directory = new DirectorySync(serverId, {
    onAgentStoppedRunning: () => undefined,
    markAgentLoading: () => undefined,
    markAgentReady: () => undefined,
    markAgentError: () => undefined,
  });
  directory.connectionChanged({
    daemonConnection: connection,
    status: "online",
    source: { connectionGeneration: 1, connectionEpoch: 1 },
  });
  return { connection, directory };
}

function createAgent(serverId: string, id: string) {
  return {
    ...normalizeAgentSnapshot(
      {
        id,
        provider: "codex",
        cwd: "/repo",
        model: null,
        createdAt: "2026-08-26T00:00:00.000Z",
        updatedAt: "2026-08-26T00:00:00.000Z",
        lastUserMessageAt: null,
        status: "idle",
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
        title: "Cached",
        labels: {},
      },
      serverId,
    ),
    projectPlacement: null,
  };
}

function holdRejectedAgentFetch(connection: FakeDirectoryConnection): {
  started: Promise<void>;
  reject: (error: Error) => void;
} {
  let markStarted: (() => void) | null = null;
  const started = new Promise<void>((resolve) => {
    markStarted = resolve;
  });
  let rejectFetch: ((error: Error) => void) | null = null;
  connection.fetchAgents = () => {
    markStarted?.();
    return new Promise<AgentFetchResult>((_resolve, reject) => {
      rejectFetch = reject;
    });
  };
  return {
    started,
    reject: (error) => rejectFetch?.(error),
  };
}

afterEach(() => {
  for (const serverId of serverIds) useSessionStore.getState().clearSession(serverId);
  serverIds.clear();
});

describe("DirectorySync session readiness", () => {
  it("publishes an open turn before timeline consumers check the cached idle agent on reload", async () => {
    const serverId = "timeline-before-directory";
    const { connection, directory } = createDirectory(serverId);
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    const cached = createAgent(serverId, "agent");
    store.setAgents(serverId, new Map([[cached.id, cached]]));
    const observed: string[] = [];
    connection.on("agent.timeline.get.response", () => {
      const current = store.getSession(serverId)?.agents.get(cached.id);
      if (current) observed.push(current.turn.phase);
    });
    connection.fetchAgentTimeline = async (agentId, options) => {
      const payload: FetchAgentTimelinePayload = {
        requestId: options?.requestId ?? "generated",
        agentId,
        agent: {
          ...projectAgentSnapshot(cached),
          status: "running",
          activeTurn: { turnId: "turn-2", startedAt: null },
        },
        direction: "tail",
        projection: "projected",
        epoch: "epoch",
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
      connection.emit({ type: "agent.timeline.get.response", payload });
      return payload;
    };

    await directory.fetchTimeline(cached.id, { direction: "tail", requestId: "reload" });

    expect(observed).toEqual(["open"]);
    directory.dispose();
  });

  it("restores the cached directory before network demand", async () => {
    const serverId = "offline-cached-directory";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    const cachedWorkspace = normalizeWorkspaceDescriptor({
      id: "cached-workspace",
      projectId: "cached-project",
      projectDisplayName: "Cached project",
      projectRootPath: "/repo/cached",
      workspaceDirectory: "/repo/cached",
      projectKind: "git",
      workspaceKind: "local_checkout",
      name: "cached",
      status: "done",
      statusEnteredAt: null,
      activityAt: null,
      archivingAt: null,
      diffStat: null,
      scripts: [],
    });
    const cachedProject = normalizeProjectDescriptor({
      projectId: "cached-project",
      projectDisplayName: "Cached project",
      projectRootPath: "/repo/cached",
      projectKind: "git",
    });
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: async () => undefined,
        readWorkspace: async () => undefined,
        readDirectory: async () => ({
          agents: new Map(),
          workspaces: new Map([[cachedWorkspace.id, cachedWorkspace]]),
          projects: new Map([[cachedProject.projectId, cachedProject]]),
        }),
        commitDirectoryMutations: () => undefined,
      },
    );
    useSessionStore.getState().initializeSession(serverId, connection, 1);

    await directory.restoreCachedDirectory();

    expect(
      useSessionStore.getState().sessions[serverId]?.workspaces.get(cachedWorkspace.id),
    ).toEqual(cachedWorkspace);
    expect(selectWorkspaceDirectoryServerIds(useSessionStore.getState(), [serverId])).toEqual([
      serverId,
    ]);
    expect(connection.fetchAgentsCalls).toBe(0);
    expect(connection.fetchWorkspacesCalls).toBe(0);
    directory.dispose();
  });

  it("prepares a cached agent workspace route without sidebar demand", async () => {
    const serverId = "cached-agent-route";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    const cachedAgent = createAgent(serverId, "agent-1");
    const cachedWorkspace = normalizeWorkspaceDescriptor({
      id: "workspace-1",
      projectId: "project-1",
      projectDisplayName: "BySpace",
      projectRootPath: "/repo",
      workspaceDirectory: "/repo",
      projectKind: "git",
      workspaceKind: "local_checkout",
      name: "main",
      status: "done",
      statusEnteredAt: null,
      activityAt: null,
      archivingAt: null,
      diffStat: null,
      scripts: [],
    });
    cachedAgent.workspaceId = cachedWorkspace.id;
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: async () => cachedAgent,
        readWorkspace: async () => ({ workspace: cachedWorkspace }),
        readDirectory: async () => ({
          agents: new Map(),
          workspaces: new Map(),
          projects: new Map(),
        }),
        commitDirectoryMutations: () => undefined,
      },
    );
    useSessionStore.getState().initializeSession(serverId, connection, 1);

    await directory.prepareAgentRoute(cachedAgent.id);

    const session = useSessionStore.getState().sessions[serverId];
    expect(session?.hasHydratedAgents).toBe(false);
    expect(session?.hasWorkspaceDirectorySnapshot).toBe(false);
    expect(session?.agents.get(cachedAgent.id)).toEqual(cachedAgent);
    expect(session?.workspaces.get(cachedWorkspace.id)).toEqual(cachedWorkspace);
    expect(connection.fetchAgentsCalls).toBe(0);
    expect(connection.fetchWorkspacesCalls).toBe(0);
    directory.dispose();
  });

  it("persists accepted script status updates through the directory owner", () => {
    const serverId = "script-status-owner";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    const commits: DirectoryReplicaMutation[][] = [];
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: async () => undefined,
        readWorkspace: async () => undefined,
        readDirectory: async () => ({
          agents: new Map(),
          workspaces: new Map(),
          projects: new Map(),
        }),
        commitDirectoryMutations: (_serverId, mutations) => commits.push([...mutations]),
      },
    );
    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    const workspace = normalizeWorkspaceDescriptor({
      id: "workspace-1",
      projectId: "project-1",
      projectDisplayName: "BySpace",
      projectRootPath: "/repo",
      workspaceDirectory: "/repo",
      projectKind: "git",
      workspaceKind: "local_checkout",
      name: "main",
      status: "running",
      statusEnteredAt: null,
      activityAt: null,
      archivingAt: null,
      diffStat: null,
      scripts: [],
    });
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    directory.acceptWorkspaces([workspace]);
    commits.length = 0;

    connection.emit({
      type: "script_status_update",
      payload: {
        workspaceId: workspace.id,
        scripts: [
          {
            scriptName: "web",
            type: "service",
            port: 3000,
            lifecycle: "running",
            health: "healthy",
            exitCode: null,
            terminalId: null,
          },
        ],
      },
    });

    expect(
      useSessionStore.getState().sessions[serverId]?.workspaces.get(workspace.id)?.scripts[0]
        ?.lifecycle,
    ).toBe("running");
    const persisted = commits
      .flat()
      .find(
        (
          mutation,
        ): mutation is Extract<DirectoryReplicaMutation, { kind: "workspace"; type: "upsert" }> =>
          mutation.kind === "workspace" &&
          mutation.type === "upsert" &&
          mutation.id === workspace.id,
      );
    expect(persisted?.value.scripts[0]?.lifecycle).toBe("running");
    directory.dispose();
  });

  it("subscribes to live agent updates when the directory is demanded", async () => {
    const serverId = "demanded-directory-subscription";
    const { connection, directory } = createDirectory(serverId);
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });

    await directory.refreshAll();

    expect(connection.lastAgentOptions).toMatchObject({ subscribe: {} });
    expect(connection.lastWorkspaceOptions).toMatchObject({ subscribe: {} });
    directory.dispose();
  });

  it("re-establishes directory subscriptions after reconnect", async () => {
    const serverId = "reconnected-directory-subscription";
    const { connection, directory } = createDirectory(serverId);
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });

    directory.setDemand({}, true);
    await directory.refreshDemand();
    await expect.poll(() => connection.fetchAgentsCalls).toBe(1);
    await expect.poll(() => connection.fetchWorkspacesCalls).toBe(1);
    expect(connection.lastAgentOptions).toMatchObject({ subscribe: {} });
    expect(connection.lastWorkspaceOptions).toMatchObject({ subscribe: {} });

    directory.connectionChanged({
      daemonConnection: null,
      status: "offline",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 2, connectionEpoch: 1 },
    });
    store.updateSessionConnection(serverId, connection, 2);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });

    await expect.poll(() => connection.fetchAgentsCalls).toBe(2);
    await expect.poll(() => connection.fetchWorkspacesCalls).toBe(2);
    expect(connection.lastAgentOptions).toMatchObject({ subscribe: {} });
    expect(connection.lastWorkspaceOptions).toMatchObject({ subscribe: {} });
    directory.dispose();
  });

  it("coalesces overlapping route and full-directory demand", async () => {
    const serverId = "coalesced-directory-demand";
    const { connection, directory } = createDirectory(serverId);
    const releaseAgents = connection.holdAgentFetch();
    const releaseWorkspaces = connection.holdWorkspaceFetch();
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });

    directory.setAgentRouteDemand(["agent-1"]);
    directory.setDemand({}, true);
    await expect.poll(() => connection.fetchAgentsCalls).toBe(1);
    await expect.poll(() => connection.fetchWorkspacesCalls).toBe(1);

    releaseAgents({
      requestId: "agents",
      entries: [],
      pageInfo: { hasMore: false, nextCursor: null, prevCursor: null },
    });
    releaseWorkspaces({
      requestId: "workspaces",
      entries: [],
      emptyProjects: [],
      pageInfo: { hasMore: false, nextCursor: null, prevCursor: null },
    });
    await directory.refreshDemand();

    expect(connection.fetchAgentsCalls).toBe(1);
    expect(connection.fetchWorkspacesCalls).toBe(1);
    directory.dispose();
  });

  it("publishes cached directory data before the authoritative request completes", async () => {
    const serverId = "cached-directory";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    const releaseNetwork = connection.holdWorkspaceFetch();
    let cacheReads = 0;
    const cachedWorkspace = normalizeWorkspaceDescriptor({
      id: "cached-workspace",
      projectId: "cached-project",
      projectDisplayName: "Cached project",
      projectRootPath: "/repo/cached",
      workspaceDirectory: "/repo/cached",
      projectKind: "git",
      workspaceKind: "local_checkout",
      name: "cached",
      status: "done",
      statusEnteredAt: null,
      activityAt: null,
      archivingAt: null,
      diffStat: null,
      scripts: [],
    });
    const cachedProject = normalizeProjectDescriptor({
      projectId: "cached-project",
      projectDisplayName: "Cached project",
      projectRootPath: "/repo/cached",
      projectKind: "git",
    });
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: async () => undefined,
        readWorkspace: async () => undefined,
        readDirectory: async () => {
          cacheReads += 1;
          return {
            agents: new Map(),
            workspaces: new Map([[cachedWorkspace.id, cachedWorkspace]]),
            projects: new Map([[cachedProject.projectId, cachedProject]]),
          };
        },
        commitDirectoryMutations: () => undefined,
      },
    );
    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });

    const refresh = directory.refreshWorkspaces();
    await expect.poll(() => connection.fetchWorkspacesCalls).toBe(1);

    expect(cacheReads).toBe(1);
    expect(
      useSessionStore.getState().sessions[serverId]?.workspaces.get("cached-workspace")?.name,
    ).toBe("cached");

    releaseNetwork({
      requestId: "workspaces",
      entries: [],
      emptyProjects: [],
      pageInfo: { hasMore: false, nextCursor: null, prevCursor: null },
    });
    await refresh;
    expect(useSessionStore.getState().sessions[serverId]?.workspaces.size).toBe(0);
    directory.dispose();
  });

  it("reconciles workspace changes on top of the accepted cached baseline", async () => {
    const serverId = "cached-workspace-changes";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    const cachedWorkspace = normalizeWorkspaceDescriptor({
      id: "cached-workspace",
      projectId: "cached-project",
      projectDisplayName: "Cached project",
      projectRootPath: "/repo/cached",
      workspaceDirectory: "/repo/cached",
      projectKind: "git",
      workspaceKind: "local_checkout",
      name: "cached",
      status: "done",
      statusEnteredAt: null,
      activityAt: null,
      archivingAt: null,
      diffStat: null,
      scripts: [],
    });
    const cachedProject = normalizeProjectDescriptor({
      projectId: "cached-project",
      projectDisplayName: "Cached project",
      projectRootPath: "/repo/cached",
      projectKind: "git",
    });
    const releaseNetwork = connection.holdWorkspaceFetch();
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: async () => undefined,
        readWorkspace: async () => undefined,
        readDirectory: async () => ({
          agents: new Map(),
          workspaces: new Map([[cachedWorkspace.id, cachedWorkspace]]),
          projects: new Map([[cachedProject.projectId, cachedProject]]),
          checkpoint: { workspaces: { generation: "g", afterSeq: 7 } },
        }),
        commitDirectoryMutations: () => undefined,
      },
    );
    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });

    const refresh = directory.refreshWorkspaces();
    await expect.poll(() => connection.fetchWorkspacesCalls).toBe(1);
    releaseNetwork({
      requestId: "workspaces",
      entries: [],
      emptyProjects: [],
      pageInfo: { hasMore: false, nextCursor: null, prevCursor: null },
      sync: { generation: "g", headSeq: 7, mode: "changes", removals: [] },
    });
    await refresh;

    expect(connection.lastWorkspaceOptions).toMatchObject({
      sync: { generation: "g", afterSeq: 7 },
    });
    expect(useSessionStore.getState().sessions[serverId]?.workspaces.has(cachedWorkspace.id)).toBe(
      true,
    );
    directory.dispose();
  });

  it("does not use a cached checkpoint when the corresponding cache read loses its race", async () => {
    const serverId = "late-directory-cache";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    let releaseCache!: (
      value: Awaited<ReturnType<DirectoryCheckpointStorage["readDirectory"]>>,
    ) => void;
    const cacheRead = new Promise<Awaited<ReturnType<DirectoryCheckpointStorage["readDirectory"]>>>(
      (resolve) => {
        releaseCache = resolve;
      },
    );
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: async () => undefined,
        readWorkspace: async () => undefined,
        readDirectory: () => cacheRead,
        commitDirectoryMutations: () => undefined,
      },
    );
    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });

    const refresh = directory.refreshWorkspaces();
    await Promise.resolve();
    connection.emit({
      type: "workspace_update",
      payload: { kind: "remove", id: "deleted-live" },
    });
    releaseCache({
      agents: new Map(),
      workspaces: new Map(),
      projects: new Map(),
      checkpoint: { workspaces: { generation: "stale", afterSeq: 99 } },
    });
    await refresh;

    expect(connection.lastWorkspaceOptions).not.toHaveProperty("sync.generation");
    directory.dispose();
  });

  it("does not resurrect an agent deleted while its targeted cache row is loading", async () => {
    const serverId = "late-agent-cache";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    const cachedAgent = {
      ...normalizeAgentSnapshot(
        {
          id: "agent-1",
          provider: "codex",
          cwd: "/repo",
          model: null,
          createdAt: "2026-08-26T00:00:00.000Z",
          updatedAt: "2026-08-26T00:00:00.000Z",
          lastUserMessageAt: null,
          status: "idle",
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
          title: "Cached",
          labels: {},
        },
        serverId,
      ),
      projectPlacement: null,
    };
    let releaseAgent!: (agent: typeof cachedAgent) => void;
    const agentRead = new Promise<typeof cachedAgent>((resolve) => {
      releaseAgent = resolve;
    });
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: () => agentRead,
        readWorkspace: async () => undefined,
        readDirectory: async () => ({
          agents: new Map(),
          workspaces: new Map(),
          projects: new Map(),
        }),
        commitDirectoryMutations: () => undefined,
      },
    );
    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    useSessionStore.getState().initializeSession(serverId, connection, 1);

    const load = directory.loadCachedAgent(cachedAgent.id);
    connection.emit({
      type: "agent_deleted",
      payload: { agentId: cachedAgent.id, requestId: "delete-live" },
    });
    releaseAgent(cachedAgent);
    await load;

    expect(useSessionStore.getState().sessions[serverId]?.agents.has(cachedAgent.id)).toBe(false);
    directory.dispose();
  });

  it("does not resurrect an agent removed by an authoritative snapshot while cache loads", async () => {
    const serverId = "late-agent-authoritative-snapshot";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    const cachedAgent = createAgent(serverId, "agent-1");
    const releaseNetwork = connection.holdAgentFetch();
    let releaseAgent!: (agent: typeof cachedAgent) => void;
    const agentRead = new Promise<typeof cachedAgent>((resolve) => {
      releaseAgent = resolve;
    });
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: () => agentRead,
        readWorkspace: async () => undefined,
        readDirectory: async () => ({
          agents: new Map(),
          workspaces: new Map(),
          projects: new Map(),
        }),
        commitDirectoryMutations: () => undefined,
      },
    );
    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });

    const refresh = directory.refreshAgents();
    const load = directory.loadCachedAgent(cachedAgent.id);
    releaseNetwork({
      requestId: "authoritative-snapshot",
      entries: [],
      pageInfo: { hasMore: false, nextCursor: null, prevCursor: null },
    });
    await refresh;
    releaseAgent(cachedAgent);
    await load;

    expect(useSessionStore.getState().sessions[serverId]?.agents.has(cachedAgent.id)).toBe(false);
    directory.dispose();
  });

  it("uses the saved agent sequence while bounding the bootstrap page", async () => {
    const serverId = "agent-list-sequence-page";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: async () => undefined,
        readWorkspace: async () => undefined,
        readDirectory: async () => ({
          agents: new Map(),
          workspaces: new Map(),
          projects: new Map(),
          checkpoint: { agents: { generation: "generation", afterSeq: 12 } },
        }),
        commitDirectoryMutations: () => undefined,
      },
    );
    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });

    await directory.refreshAgents({
      subscribe: { subscriptionId: `app:${serverId}` },
      page: { limit: 200 },
    });

    expect(connection.lastAgentOptions).toEqual({
      scope: "active",
      sort: [{ key: "updated_at", direction: "desc" }],
      subscribe: { subscriptionId: `app:${serverId}` },
      page: { limit: 200 },
      sync: { generation: "generation", afterSeq: 12 },
    });
    directory.dispose();
  });

  it("waits for workspace capability metadata before choosing the workspace protocol", async () => {
    const serverId = "workspace-metadata";
    const { connection, directory } = createDirectory(serverId);

    const refresh = directory.refreshWorkspaces({ subscribe: true });
    await Promise.resolve();
    expect(connection.fetchWorkspacesCalls).toBe(0);

    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    await Promise.resolve();
    expect(connection.fetchWorkspacesCalls).toBe(0);

    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });
    await refresh;

    expect(connection.fetchWorkspacesCalls).toBe(1);
    expect(useSessionStore.getState().sessions[serverId]?.hasHydratedWorkspaces).toBe(true);
    directory.dispose();
  });

  it("fetches the project descriptor channel when the daemon advertises it", async () => {
    const serverId = "project-list";
    const { connection, directory } = createDirectory(serverId);
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });

    await directory.refreshWorkspaces();

    expect(connection.listProjectsCalls).toBe(1);
    expect(useSessionStore.getState().sessions[serverId]?.projects.get("project-1")).toMatchObject({
      projectId: "project-1",
      projectKey: "remote:github.com/acme/app",
    });
    directory.dispose();
  });

  it("merges project changes from the existing list RPC and advances its cursor", async () => {
    const serverId = "project-list-sequence";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    const writes: Array<{
      mutations: readonly DirectoryReplicaMutation[];
      checkpoint: unknown;
    }> = [];
    const cachedProjects = [
      normalizeProjectDescriptor({
        projectId: "project-1",
        projectDisplayName: "Old name",
        projectRootPath: "/repo/one",
        projectKind: "git",
      }),
      normalizeProjectDescriptor({
        projectId: "project-2",
        projectDisplayName: "Removed",
        projectRootPath: "/repo/two",
        projectKind: "git",
      }),
      normalizeProjectDescriptor({
        projectId: "untouched-project",
        projectDisplayName: "Untouched",
        projectRootPath: "/repo/untouched",
        projectKind: "git",
      }),
    ];
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: async () => undefined,
        readWorkspace: async () => undefined,
        readDirectory: async () => ({
          agents: new Map(),
          workspaces: new Map(),
          projects: new Map(cachedProjects.map((project) => [project.projectId, project])),
          checkpoint: { projects: { generation: "generation", afterSeq: 4 } },
        }),
        commitDirectoryMutations: (_serverId, mutations, checkpoint) =>
          writes.push({ mutations: [...mutations], checkpoint }),
      },
    );
    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });
    connection.projectResult = {
      requestId: "projects",
      projects: [
        {
          projectId: "project-1",
          projectDisplayName: "New name",
          projectRootPath: "/repo/one",
          projectKind: "git",
          syncSeq: 5,
        },
      ],
      sync: {
        generation: "generation",
        headSeq: 6,
        mode: "changes",
        removals: [{ id: "project-2", seq: 6 }],
      },
    };

    await directory.refreshWorkspaces();

    expect(connection.lastProjectOptions).toEqual({
      sync: { generation: "generation", afterSeq: 4 },
    });
    const projects = useSessionStore.getState().sessions[serverId]?.projects;
    expect(Array.from(projects?.keys() ?? [])).toEqual(["project-1", "untouched-project"]);
    expect(projects?.get("project-1")?.projectDisplayName).toBe("New name");
    expect(writes.map(({ checkpoint }) => checkpoint)).toContainEqual({
      projects: { generation: "generation", afterSeq: 6 },
    });
    const writtenProjectIds = writes
      .flatMap(({ mutations }) => mutations)
      .filter((mutation) => mutation.kind === "project")
      .map((mutation) => mutation.id);
    expect(writtenProjectIds).toEqual(["project-1", "project-2"]);
    expect(writtenProjectIds).not.toContain("untouched-project");
    directory.dispose();
  });

  it("rejects a session wait on disconnect so the reconnect can refresh", async () => {
    const serverId = "session-wait-reconnect";
    const { connection, directory } = createDirectory(serverId);
    const staleRefresh = directory.refreshAgents();
    await Promise.resolve();

    directory.connectionChanged({
      daemonConnection: null,
      status: "offline",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    await expect(staleRefresh).rejects.toBeInstanceOf(DirectoryRefreshSupersededError);

    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 1, connectionEpoch: 2 },
    });
    const currentRefresh = directory.refreshAgents();
    useSessionStore.getState().initializeSession(serverId, connection, 1);
    await currentRefresh;

    expect(connection.fetchAgentsCalls).toBe(1);
    directory.dispose();
  });

  it("buffers workspace and project updates in the same hydration transaction", async () => {
    const serverId = "workspace-project-transaction";
    const { connection, directory } = createDirectory(serverId);
    connection.projectResult = { requestId: "projects", projects: [] };
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });
    const completeFetch = connection.holdWorkspaceFetch();

    const refresh = directory.refreshWorkspaces({ subscribe: true });
    await Promise.resolve();
    connection.emit({
      type: "workspace_update",
      payload: {
        kind: "remove",
        id: "removed-workspace",
        emptyProject: {
          projectId: "workspace-project",
          projectDisplayName: "Project from workspace update",
          projectRootPath: "/repo/workspace-project",
          projectKind: "git",
        },
      },
    });
    connection.emit({
      type: "project.update",
      payload: {
        kind: "upsert",
        project: {
          projectId: "snapshot-project",
          projectDisplayName: "Renamed during hydration",
          projectRootPath: "/moved/snapshot-project",
          projectKind: "directory",
        },
      },
    });
    completeFetch({
      requestId: "workspaces",
      entries: [],
      emptyProjects: [
        {
          projectId: "snapshot-project",
          projectDisplayName: "Stale snapshot project",
          projectRootPath: "/repo/snapshot-project",
          projectKind: "git",
        },
      ],
      pageInfo: { hasMore: false, nextCursor: null, prevCursor: null },
    });
    await refresh;

    const projects = useSessionStore.getState().sessions[serverId]?.projects;
    expect(Array.from(projects?.keys() ?? [])).toEqual(["snapshot-project", "workspace-project"]);
    expect(projects?.get("snapshot-project")).toMatchObject({
      projectDisplayName: "Renamed during hydration",
      projectRootPath: "/moved/snapshot-project",
      projectKind: "directory",
    });
    expect(projects?.get("workspace-project")).toMatchObject({
      projectDisplayName: "Project from workspace update",
    });
    directory.dispose();
  });

  it("buffers project updates from the online epoch before workspace hydration starts", async () => {
    const serverId = "project-before-workspace-hydration";
    const { connection, directory } = createDirectory(serverId);
    connection.projectResult = { requestId: "projects", projects: [] };
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, {
      serverId,
      hostname: null,
      version: "test",
    });

    connection.emit({
      type: "project.update",
      payload: {
        kind: "upsert",
        project: {
          projectId: "early-project",
          projectDisplayName: "Early project",
          projectRootPath: "/repo/early-project",
          projectKind: "git",
        },
      },
    });

    expect(useSessionStore.getState().sessions[serverId]?.hasHydratedWorkspaces).toBe(false);

    await directory.refreshWorkspaces({ subscribe: true });

    expect(useSessionStore.getState().sessions[serverId]?.hasHydratedWorkspaces).toBe(true);
    expect(
      useSessionStore.getState().sessions[serverId]?.projects.get("early-project"),
    ).toMatchObject({
      projectDisplayName: "Early project",
      projectRootPath: "/repo/early-project",
    });
    directory.dispose();
  });

  it("restores the cached directory rows and snapshot marker in one session projection", async () => {
    const serverId = "cached-directory-atomic";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    const cachedAgent = createAgent(serverId, "cached-agent");
    const cachedWorkspace = normalizeWorkspaceDescriptor({
      id: "cached-workspace",
      projectId: "cached-project",
      projectDisplayName: "Cached project",
      projectRootPath: "/repo/cached",
      workspaceDirectory: "/repo/cached",
      projectKind: "git",
      workspaceKind: "local_checkout",
      name: "cached",
      status: "done",
      statusEnteredAt: null,
      activityAt: null,
      archivingAt: null,
      diffStat: null,
      scripts: [],
    });
    const cachedProject = normalizeProjectDescriptor({
      projectId: "cached-project",
      projectDisplayName: "Cached project",
      projectRootPath: "/repo/cached",
      projectKind: "git",
    });
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: async () => undefined,
        readWorkspace: async () => undefined,
        readDirectory: async () => ({
          agents: new Map([[cachedAgent.id, cachedAgent]]),
          workspaces: new Map([[cachedWorkspace.id, cachedWorkspace]]),
          projects: new Map([[cachedProject.projectId, cachedProject]]),
        }),
        commitDirectoryMutations: () => undefined,
      },
    );
    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);

    const projections: Array<{
      agents: number;
      activity: string | null;
      workspaces: number;
      projects: number;
      snapshot: boolean;
    }> = [];
    const unsubscribe = useSessionStore.subscribe((state) => {
      const session = state.sessions[serverId];
      projections.push({
        agents: session?.agents.size ?? 0,
        activity: state.agentLastActivity.get(cachedAgent.id)?.toISOString() ?? null,
        workspaces: session?.workspaces.size ?? 0,
        projects: session?.projects.size ?? 0,
        snapshot: session?.hasWorkspaceDirectorySnapshot ?? false,
      });
    });
    try {
      await directory.restoreCachedDirectory();
      store.flushAgentLastActivity();
      expect(projections).toEqual([
        {
          agents: 1,
          activity: "2026-08-26T00:00:00.000Z",
          workspaces: 1,
          projects: 1,
          snapshot: true,
        },
      ]);
    } finally {
      unsubscribe();
      directory.dispose();
    }
  });

  it("persists workspace snapshot changes and their checkpoint in one storage commit", async () => {
    const serverId = "workspace-refresh-persistence-atomic";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    const workspace = {
      id: "workspace-1",
      projectId: "project-1",
      projectDisplayName: "BySpace",
      projectRootPath: "/repo",
      workspaceDirectory: "/repo",
      projectKind: "git" as const,
      workspaceKind: "local_checkout" as const,
      name: "main",
      status: "running" as const,
      statusEnteredAt: null,
      activityAt: null,
      archivingAt: null,
      diffStat: null,
      scripts: [],
    };
    const writes: Array<{
      mutations: readonly DirectoryReplicaMutation[];
      checkpoint: unknown;
    }> = [];
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: async () => undefined,
        readWorkspace: async () => undefined,
        readDirectory: async () => ({
          agents: new Map(),
          workspaces: new Map(),
          projects: new Map(),
        }),
        commitDirectoryMutations: (_serverId, mutations, checkpoint) =>
          writes.push({ mutations: [...mutations], checkpoint }),
      },
    );
    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, { serverId, hostname: null, version: "test" });
    connection.fetchWorkspaces = async () => ({
      requestId: "workspaces",
      entries: [workspace],
      emptyProjects: [],
      pageInfo: { hasMore: false, nextCursor: null, prevCursor: null },
      sync: { mode: "snapshot", generation: "generation", headSeq: 5, removals: [] },
    });

    await directory.refreshWorkspaces();
    writes.length = 0;

    try {
      connection.emit({
        type: "workspace_update",
        payload: {
          kind: "upsert",
          workspace: { ...workspace, name: "renamed" },
          generation: "generation",
          seq: 6,
        },
      });

      expect(writes).toHaveLength(1);
      expect(writes[0]?.mutations).toEqual(
        expect.arrayContaining([
          expect.objectContaining({ kind: "workspace", type: "upsert", id: "workspace-1" }),
        ]),
      );
      expect(writes[0]?.checkpoint).toEqual({
        workspaces: { generation: "generation", afterSeq: 6 },
      });
    } finally {
      directory.dispose();
    }
  });

  it("restores a cached agent and activity in one session projection", async () => {
    const serverId = "cached-agent-activity-atomic";
    serverIds.add(serverId);
    const connection = new FakeDirectoryConnection();
    const cachedAgent = createAgent(serverId, "agent-1");
    const directory = new DirectorySync(
      serverId,
      {
        onAgentStoppedRunning: () => undefined,
        markAgentLoading: () => undefined,
        markAgentReady: () => undefined,
        markAgentError: () => undefined,
      },
      {
        readAgent: async () => cachedAgent,
        readWorkspace: async () => undefined,
        readDirectory: async () => ({
          agents: new Map(),
          workspaces: new Map(),
          projects: new Map(),
        }),
        commitDirectoryMutations: () => undefined,
      },
    );
    directory.connectionChanged({
      daemonConnection: connection,
      status: "online",
      source: { connectionGeneration: 1, connectionEpoch: 1 },
    });
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    const projections: Array<{ title: string | null | undefined; activity: string | undefined }> =
      [];
    const unsubscribe = useSessionStore.subscribe((state) => {
      projections.push({
        title: state.sessions[serverId]?.agents.get(cachedAgent.id)?.title,
        activity: state.agentLastActivity.get(cachedAgent.id)?.toISOString(),
      });
    });

    try {
      await directory.loadCachedAgent(cachedAgent.id);
      store.flushAgentLastActivity();
      expect(projections).toEqual([{ title: "Cached", activity: "2026-08-26T00:00:00.000Z" }]);
    } finally {
      unsubscribe();
      directory.dispose();
    }
  });

  it("replays buffered agent activity on reconnect in one session projection", async () => {
    const serverId = "reconnect-agent-activity-atomic";
    const { connection, directory } = createDirectory(serverId);
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, { serverId, hostname: null, version: "test" });
    const heldFetch = holdRejectedAgentFetch(connection);
    const projections: Array<{ title: string | null | undefined; activity: string | undefined }> =
      [];
    const unsubscribe = useSessionStore.subscribe((state) => {
      projections.push({
        title: state.sessions[serverId]?.agents.get("agent-1")?.title,
        activity: state.agentLastActivity.get("agent-1")?.toISOString(),
      });
    });

    try {
      const refresh = directory.refreshAgents({ subscribe: {} });
      await heldFetch.started;
      const updated = {
        ...createAgent(serverId, "agent-1"),
        title: "live after reconnect",
        updatedAt: new Date("2026-09-01T12:00:00.000Z"),
        lastActivityAt: new Date("2026-09-01T12:00:00.000Z"),
      };
      connection.emit({
        type: "agent_update",
        payload: { kind: "upsert", agent: projectAgentSnapshot(updated) },
      });
      directory.connectionChanged({
        daemonConnection: connection,
        status: "online",
        source: { connectionGeneration: 2, connectionEpoch: 2 },
      });
      heldFetch.reject(new Error("superseded by reconnect"));
      await expect(refresh).rejects.toThrow("superseded by reconnect");
      const immediate = {
        activity: store.getSession(serverId)?.agents.get("agent-1")?.lastActivityAt.toISOString(),
        topLevelActivity: useSessionStore
          .getState()
          .agentLastActivity.get("agent-1")
          ?.toISOString(),
      };
      store.flushAgentLastActivity();
      expect({ immediate, projections }).toEqual({
        immediate: {
          activity: "2026-09-01T12:00:00.000Z",
          topLevelActivity: "2026-09-01T12:00:00.000Z",
        },
        projections: [{ title: "live after reconnect", activity: "2026-09-01T12:00:00.000Z" }],
      });
    } finally {
      unsubscribe();
      directory.dispose();
    }
  });

  it("clears task projections of running tools while keeping completed tasks", () => {
    const serverId = "task-access";
    const { connection, directory } = createDirectory(serverId);
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    try {
      for (const status of ["running", "completed"] as const) {
        const event = {
          type: "timeline",
          provider: "claude",
          item: {
            type: "tool_call",
            name: "TodoWrite",
            callId: status,
            status,
            error: null,
            detail: {
              type: "unknown",
              input: { todos: [{ content: status, status: "pending" }] },
              output: null,
            },
          },
        } as const;
        store.setAgentStreamState(serverId, status, {
          tail: hydrateStreamState([{ event, timestamp: new Date(0) }]),
          taskSnapshot: extractTaskSnapshotFromStreamEvent(event),
        });
      }
      const session = () => useSessionStore.getState().sessions[serverId];
      expect(session()?.agentTasks.get("running")?.[0]?.text).toBe("running");
      expect(session()?.agentStreamTail.get("running")?.[0]?.kind).toBe("todo_list");
      new HostRuntimeStore().invalidateAgentAccess(serverId, connection);
      expect(session()?.agentTasks.has("running")).toBe(false);
      expect(session()?.agentStreamTail.get("running")).toEqual([]);
      expect(session()?.agentTasks.get("completed")?.[0]?.text).toBe("completed");
      expect(session()?.agentStreamTail.get("completed")?.[0]?.kind).toBe("todo_list");
    } finally {
      directory.dispose();
    }
  });

  it("removes running child inputs from stored and rendered history on access loss", () => {
    const serverId = "child-access";
    const { connection, directory } = createDirectory(serverId);
    useSessionStore.getState().initializeSession(serverId, connection, 1);
    const children = useProviderSubagentStore.getState();
    const key = providerSubagentKey(serverId, "parent", "child");
    try {
      for (const [seq, status] of [
        [1, "completed"],
        [2, "running"],
      ] as const) {
        children.applyUpdate(serverId, {
          kind: "timeline",
          parentAgentId: "parent",
          subagentId: "child",
          provider: "claude",
          epoch: "test",
          seq,
          timestamp: "2026-07-12T10:00:00.000Z",
          item: {
            type: "tool_call",
            callId: String(seq),
            name: "example",
            status,
            error: null,
            detail: { type: "unknown", input: { text: status }, output: null },
          },
        });
      }
      children.applyUpdate(serverId, {
        kind: "upsert",
        subagent: {
          id: "child",
          parentAgentId: "parent",
          provider: "claude",
          status: "running",
          title: "Private title",
          description: "Private task",
          toolCallId: "task",
          createdAt: "2026-07-12T10:00:00.000Z",
          updatedAt: "2026-07-12T10:00:00.000Z",
        },
      });
      const history = () => useProviderSubagentStore.getState().timelines.get(key);
      expect(history()?.rows.size).toBe(2);
      const runtime = new HostRuntimeStore({
        services: {
          ...createInertHostRuntimeServices(),
          forgetRunningChildTools: children.forgetRunningTools,
        },
      });
      runtime.invalidateAgentAccess(serverId, connection);
      const timeline = history();
      expect(useProviderSubagentStore.getState().descriptors.has(key)).toBe(false);
      expect(Array.from(timeline?.rows.keys() ?? [])).toEqual([1]);
      expect(
        [...(timeline?.head ?? []), ...(timeline?.tail ?? [])].map((item) => item.kind),
      ).toEqual(["tool_call"]);
    } finally {
      children.replaceList(serverId, "parent", []);
      directory.dispose();
    }
  });

  it("discards buffered prompts when access changes during a failed refresh", async () => {
    const serverId = "revoked-permission";
    const { connection, directory } = createDirectory(serverId);
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, { serverId, hostname: null, version: "test" });
    const held = holdRejectedAgentFetch(connection);
    try {
      const refresh = directory.refreshAgents({ subscribe: {} });
      await held.started;
      const agent = projectAgentSnapshot(createAgent(serverId, "agent-1"));
      connection.emit({
        type: "agent_update",
        payload: {
          kind: "upsert",
          agent: {
            ...agent,
            pendingPermissions: [
              {
                id: "occurrence",
                provider: "codex",
                name: "approval",
                title: "Private",
                kind: "tool",
              },
            ],
          },
        },
      });
      directory.invalidateAgentAccess();
      held.reject(new Error("access changed"));
      await expect(refresh).rejects.toThrow("access changed");
      const session = useSessionStore.getState().sessions[serverId];
      expect(session?.pendingPermissions.size).toBe(0);
      expect(session?.agents.has("agent-1")).toBe(false);
    } finally {
      directory.dispose();
    }
  });

  it("replays buffered agent activity when a refresh fails in one session projection", async () => {
    const serverId = "refresh-failure-agent-activity-atomic";
    const { connection, directory } = createDirectory(serverId);
    const store = useSessionStore.getState();
    store.initializeSession(serverId, connection, 1);
    store.updateSessionServerInfo(serverId, { serverId, hostname: null, version: "test" });
    const heldFetch = holdRejectedAgentFetch(connection);
    const projections: Array<{ title: string | null | undefined; activity: string | undefined }> =
      [];
    const unsubscribe = useSessionStore.subscribe((state) => {
      projections.push({
        title: state.sessions[serverId]?.agents.get("agent-1")?.title,
        activity: state.agentLastActivity.get("agent-1")?.toISOString(),
      });
    });

    try {
      const refresh = directory.refreshAgents({ subscribe: {} });
      await heldFetch.started;
      const updated = {
        ...createAgent(serverId, "agent-1"),
        title: "replayed after failure",
        updatedAt: new Date("2026-09-01T12:05:00.000Z"),
        lastActivityAt: new Date("2026-09-01T12:05:00.000Z"),
      };
      connection.emit({
        type: "agent_update",
        payload: { kind: "upsert", agent: projectAgentSnapshot(updated) },
      });
      heldFetch.reject(new Error("refresh failed"));
      await expect(refresh).rejects.toThrow("refresh failed");
      const immediate = useSessionStore.getState().agentLastActivity.get("agent-1")?.toISOString();
      store.flushAgentLastActivity();
      expect({ immediate, projections }).toEqual({
        immediate: "2026-09-01T12:05:00.000Z",
        projections: [{ title: "replayed after failure", activity: "2026-09-01T12:05:00.000Z" }],
      });
    } finally {
      unsubscribe();
      directory.dispose();
    }
  });
});

it("fills every cached workspace beneath live updates received during the SQLite read", async () => {
  const serverId = "sqlite-directory-race";
  serverIds.add(serverId);
  const { cache, database, holdRead } = createSqliteReplicaCacheFixture();
  cache.setHosts([serverId]);
  const project = normalizeProjectDescriptor({
    projectId: "project",
    projectDisplayName: "Cached",
    projectRootPath: "/repo",
    projectKind: "git",
  });
  const workspaces = ["first", "second", "third"].map((id) =>
    normalizeWorkspaceDescriptor({
      id,
      projectId: "project",
      projectDisplayName: "Cached",
      projectRootPath: "/repo",
      workspaceDirectory: `/repo/${id}`,
      projectKind: "git",
      workspaceKind: "local_checkout",
      name: id,
      status: "done",
      statusEnteredAt: null,
      activityAt: null,
      archivingAt: null,
      diffStat: null,
      scripts: [],
    }),
  );
  cache.replaceDirectoryBaseline(serverId, {
    agents: new Map([["agent", createAgent(serverId, "agent")]]),
    workspaces: new Map(workspaces.map((workspace) => [workspace.id, workspace])),
    projects: new Map([[project.projectId, project]]),
  });
  await cache.flush();
  const connection = new FakeDirectoryConnection();
  const directory = new DirectorySync(
    serverId,
    {
      onAgentStoppedRunning: () => {},
      markAgentLoading: () => {},
      markAgentReady: () => {},
      markAgentError: () => {},
    },
    cache,
  );
  useSessionStore.getState().initializeSession(serverId, connection, 1);
  directory.connectionChanged({
    daemonConnection: connection,
    status: "online",
    source: { connectionGeneration: 1, connectionEpoch: 1 },
  });
  let updated = false;
  holdRead(async () => {
    if (updated) return;
    updated = true;
    connection.emit({
      type: "workspace_update",
      payload: {
        kind: "upsert",
        workspace: { ...workspaces[0], name: "Live", activityAt: null, statusEnteredAt: null },
      },
    });
  });
  await directory.restoreCachedDirectory();
  const session = useSessionStore.getState().sessions[serverId];
  expect(
    [...session.workspaces.values()]
      .map(({ id, name }) => ({ id, name }))
      .sort((a, b) => a.id.localeCompare(b.id)),
  ).toEqual([
    { id: "first", name: "Live" },
    { id: "second", name: "second" },
    { id: "third", name: "third" },
  ]);
  expect(session.agents.get("agent")?.title).toBe("Cached");
  expect(session.hasWorkspaceDirectorySnapshot).toBe(true);
  directory.dispose();
  await cache.flush();
  database.close();
});
