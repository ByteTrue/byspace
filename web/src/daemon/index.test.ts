import { afterEach, expect, expectTypeOf, test, vi } from "vitest";
import { createBySpaceApi, createBySpaceConnection } from "./index.js";
import { DaemonConnection } from "./daemon-connection.js";
import type {
  BySpaceAgent,
  BySpaceChiefTriggerOptions,
  BySpaceConnection,
  BySpaceWorkspace,
} from "./index.js";

type FakeWebSocketHandler = (...args: unknown[]) => void;

class FakeWebSocket {
  static instances: FakeWebSocket[] = [];

  readyState = 1;
  sent: Array<string | ArrayBuffer | Uint8Array> = [];
  onopen: FakeWebSocketHandler | null = null;
  onmessage: FakeWebSocketHandler | null = null;
  onclose: FakeWebSocketHandler | null = null;
  onerror: FakeWebSocketHandler | null = null;

  constructor(
    readonly url: string,
    readonly protocols?: string | string[],
  ) {
    FakeWebSocket.instances.push(this);
  }

  send(data: string | ArrayBuffer | Uint8Array): void {
    this.sent.push(data);
  }

  close(): void {
    this.readyState = 3;
  }

  open(): void {
    this.onopen?.();
  }

  message(data: string): void {
    this.onmessage?.({ data });
  }
}

afterEach(() => {
  vi.unstubAllGlobals();
  FakeWebSocket.instances.length = 0;
});

function sessionMessage(message: object): string {
  return JSON.stringify({
    type: "session",
    message,
  });
}

function parseSentSessionMessage(data: string | ArrayBuffer | Uint8Array | undefined): {
  type: string;
  requestId?: string;
  agentId?: string;
  workspaceId?: string;
  provider?: string;
  providers?: string[];
  cwd?: string;
  config?: unknown;
  draftConfig?: unknown;
  filter?: unknown;
  page?: unknown;
  sync?: unknown;
  text?: string;
} {
  if (typeof data !== "string") {
    throw new Error("Expected string WebSocket frame");
  }
  const parsed = JSON.parse(data);
  return parsed.message;
}

function parseSentFrame(
  data: string | ArrayBuffer | Uint8Array | undefined,
): Record<string, unknown> {
  if (typeof data !== "string") {
    throw new Error("Expected string WebSocket frame");
  }
  return JSON.parse(data);
}

async function openConnection(): Promise<{ connection: BySpaceConnection; ws: FakeWebSocket }> {
  vi.stubGlobal("WebSocket", FakeWebSocket);
  const connection = createBySpaceConnection({
    url: "ws://daemon.test",
    reconnect: { enabled: false },
  });

  const connectPromise = connection.connect();
  const ws = FakeWebSocket.instances[0];
  ws.open();
  const hello = parseSentFrame(ws.sent.at(-1));
  expect(hello).toMatchObject({
    type: "hello",
    protocolVersion: 1,
  });
  expect(hello.clientId).toEqual(expect.stringMatching(/^byspace-sdk-/));
  expect(hello.clientType).toBe("browser");
  ws.message(
    sessionMessage({
      type: "status",
      payload: {
        status: "server_info",
        serverId: "srv_sdk_test",
        hostname: null,
        version: null,
      },
    }),
  );
  await connectPromise;

  return { connection, ws };
}

function createWorkspace(input: Partial<BySpaceWorkspace> = {}): BySpaceWorkspace {
  return {
    id: "workspace_sdk",
    projectId: "project_sdk",
    projectDisplayName: "SDK",
    projectRootPath: "/repo/sdk",
    workspaceDirectory: "/repo/sdk",
    projectKind: "git",
    workspaceKind: "directory",
    name: "sdk",
    archivingAt: null,
    status: "done",
    statusEnteredAt: null,
    activityAt: "2026-05-16T00:00:00.000Z",
    scripts: [],
    gitRuntime: null,
    githubRuntime: null,
    ...input,
  };
}

function createAgent(input: Partial<BySpaceAgent> = {}): BySpaceAgent {
  return {
    id: "agent_sdk",
    provider: "codex",
    cwd: "/repo/sdk",
    model: null,
    createdAt: "2026-05-16T00:00:00.000Z",
    updatedAt: "2026-05-16T00:00:00.000Z",
    lastUserMessageAt: null,
    status: "idle",
    capabilities: {
      supportsStreaming: true,
      supportsSessionPersistence: true,
      supportsDynamicModes: false,
      supportsMcpServers: true,
      supportsReasoningStream: true,
      supportsRewindBoth: false,
      supportsRewindConversation: false,
      supportsRewindFiles: false,
      supportsToolInvocations: true,
    },
    currentModeId: null,
    availableModes: [],
    pendingPermissions: [],
    persistence: null,
    title: null,
    labels: {},
    archivedAt: null,
    ...input,
  };
}

test("createBySpaceConnection exposes workspace list through the daemon connection", async () => {
  const { connection, ws } = await openConnection();

  const listPromise = connection.workspaces.list({
    filter: { query: "sdk" },
    page: { limit: 10 },
  });
  const request = parseSentSessionMessage(ws.sent.at(-1));

  expect(request).toMatchObject({
    type: "fetch_workspaces_request",
    filter: { query: "sdk" },
    page: { limit: 10 },
  });

  ws.message(
    sessionMessage({
      type: "fetch_workspaces_response",
      payload: {
        requestId: request.requestId,
        entries: [],
        pageInfo: {
          nextCursor: null,
          prevCursor: null,
          hasMore: false,
        },
      },
    }),
  );

  await expect(listPromise).resolves.toEqual({
    requestId: request.requestId,
    entries: [],
    emptyProjects: [],
    pageInfo: {
      nextCursor: null,
      prevCursor: null,
      hasMore: false,
    },
  });
  expect(connection.getConnectionState()).toEqual({ status: "connected" });

  await connection.close();
});

test("createBySpaceApi borrows daemon capabilities without exposing connection ownership", async () => {
  const daemonConnection = new DaemonConnection({
    url: "ws://daemon.test",
    connectionId: "borrowed-api",
    reconnect: { enabled: false },
  });

  const byspace = createBySpaceApi(daemonConnection);

  expect(Object.keys(byspace).sort()).toEqual([
    "agents",
    "chief",
    "config",
    "projects",
    "providers",
    "terminals",
    "workspaces",
  ]);
  expect("connect" in byspace).toBe(false);
  expect("close" in byspace).toBe(false);
  expect("skills" in byspace.agents).toBe(false);

  const getChiefStatus = vi.spyOn(daemonConnection, "getChiefStatus").mockResolvedValue({
    requestId: "chief-status",
    status: null,
    error: null,
  });
  await expect(byspace.chief.getStatus()).resolves.toEqual({
    requestId: "chief-status",
    status: null,
    error: null,
  });
  expect(getChiefStatus).toHaveBeenCalled();
  expectTypeOf<BySpaceChiefTriggerOptions["action"]>().toEqualTypeOf<
    | "heartbeat"
    | "heartbeat_pause"
    | "heartbeat_resume"
    | "dream"
    | "reload"
    | "sync_context"
    | "regenerate_pair_link"
  >();
});

test("agent handles send permission responses for their agent", async () => {
  const { connection, ws } = await openConnection();

  await connection.agents.ref("agent_sdk").respondToPermission({
    requestId: "permission-request",
    response: {
      behavior: "deny",
      selectedActionId: "deny-once",
      message: "Not approved",
      interrupt: true,
    },
  });

  expect(parseSentFrame(ws.sent.at(-1))).toEqual({
    type: "session",
    message: {
      type: "agent.permission.respond.request",
      agentId: "agent_sdk",
      requestId: "permission-request",
      response: {
        behavior: "deny",
        selectedActionId: "deny-once",
        message: "Not approved",
        interrupt: true,
      },
    },
  });

  await connection.close();
});

async function openPermissionConnection() {
  vi.stubGlobal("WebSocket", FakeWebSocket);
  const connection = new DaemonConnection({
    url: "ws://daemon.test",
    connectionId: "permission-test",
    reconnect: { enabled: false },
  });
  const connected = connection.connect();
  const ws = FakeWebSocket.instances[0];
  ws.open();
  ws.message(
    sessionMessage({
      type: "status",
      payload: {
        status: "server_info",
        serverId: "srv_permissions",
        hostname: null,
        version: null,
      },
    }),
  );
  await connected;
  return { connection, ws };
}

test("permission admission acknowledges the command without requiring terminal resolution", async () => {
  const { connection, ws } = await openPermissionConnection();
  const response = connection.respondToPermissionAndWait("agent_sdk", "approval", {
    behavior: "allow",
  });
  ws.message(
    sessionMessage({
      type: "agent.permission.respond.response",
      payload: { agentId: "agent_sdk", requestId: "approval" },
    }),
  );
  await expect(response).resolves.toBeUndefined();
  await connection.close();
});

test("a rejected permission response stays a failure", async () => {
  const { connection, ws } = await openPermissionConnection();
  const response = connection.respondToPermissionAndWait("agent_sdk", "question", {
    behavior: "allow",
  });
  const rejection = expect(response).rejects.toThrow("Native answer rejected");
  ws.message(
    sessionMessage({
      type: "rpc_error",
      payload: {
        requestId: "question",
        requestType: "agent.permission.respond.request",
        error: "Native answer rejected",
      },
    }),
  );
  await rejection;
  await connection.close();
});

test("project actions list registered projects through the existing RPC", async () => {
  const { connection, ws } = await openConnection();

  const listPromise = connection.projects.list({
    requestId: "projects-list-request",
    sync: { generation: "daemon-generation", afterSeq: 7 },
  });
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "project.list.request",
    requestId: "projects-list-request",
    sync: { generation: "daemon-generation", afterSeq: 7 },
  });

  ws.message(
    sessionMessage({
      type: "project.list.response",
      payload: {
        requestId: "projects-list-request",
        projects: [
          {
            projectId: "project_sdk",
            projectKey: "sdk",
            projectDisplayName: "SDK",
            projectCustomName: null,
            projectCustomIconRevision: null,
            projectIconRevision: "icon-revision",
            projectRootPath: "/repo/sdk",
            projectKind: "git",
            syncSeq: 8,
          },
        ],
        sync: {
          generation: "daemon-generation",
          headSeq: 8,
          mode: "changes",
          removals: [],
        },
      },
    }),
  );

  await expect(listPromise).resolves.toEqual({
    requestId: "projects-list-request",
    projects: [
      {
        projectId: "project_sdk",
        projectKey: "sdk",
        projectDisplayName: "SDK",
        projectCustomName: null,
        projectCustomIconRevision: null,
        projectIconRevision: "icon-revision",
        projectRootPath: "/repo/sdk",
        projectKind: "git",
        syncSeq: 8,
      },
    ],
    sync: {
      generation: "daemon-generation",
      headSeq: 8,
      mode: "changes",
      removals: [],
    },
  });
  await connection.close();
});

test("project actions subscribe to existing project updates", async () => {
  const { connection, ws } = await openConnection();
  const updates: string[] = [];
  const unsubscribe = connection.projects.subscribe((update) => {
    updates.push(update.kind === "upsert" ? update.project.projectDisplayName : update.projectId);
  });

  ws.message(
    sessionMessage({
      type: "project.update",
      payload: {
        kind: "upsert",
        project: {
          projectId: "project_sdk",
          projectKey: "sdk",
          projectDisplayName: "Renamed SDK",
          projectCustomName: "Renamed SDK",
          projectCustomIconRevision: null,
          projectIconRevision: "icon-revision",
          projectRootPath: "/repo/sdk",
          projectKind: "git",
          syncSeq: 9,
        },
        generation: "daemon-generation",
        seq: 9,
      },
    }),
  );
  ws.message(
    sessionMessage({
      type: "project.update",
      payload: {
        kind: "remove",
        projectId: "project_removed",
        generation: "daemon-generation",
        seq: 10,
      },
    }),
  );

  expect(updates).toEqual(["Renamed SDK", "project_removed"]);

  unsubscribe();
  ws.message(
    sessionMessage({
      type: "project.update",
      payload: {
        kind: "remove",
        projectId: "project_after_unsubscribe",
      },
    }),
  );
  expect(updates).toEqual(["Renamed SDK", "project_removed"]);

  await connection.close();
});

test("agent actions list the daemon directory without exposing the low-level connection", async () => {
  const { connection, ws } = await openConnection();
  const listedAgent = createAgent({ title: "Planner" });

  const listPromise = connection.agents.list({
    filter: { includeArchived: false },
    page: { limit: 10 },
  });
  const request = parseSentSessionMessage(ws.sent.at(-1));
  expect(request).toMatchObject({
    type: "fetch_agents_request",
    filter: { includeArchived: false },
    page: { limit: 10 },
  });

  ws.message(
    sessionMessage({
      type: "fetch_agents_response",
      payload: {
        requestId: request.requestId,
        entries: [
          {
            agent: listedAgent,
            project: {
              projectKey: "project_sdk",
              projectName: "SDK",
              workspaceName: "main",
              checkout: {
                cwd: "/repo/sdk",
                isGit: false,
                currentBranch: null,
                remoteUrl: null,
                isBySpaceOwnedWorktree: false,
                mainRepoRoot: null,
              },
            },
          },
        ],
        pageInfo: {
          nextCursor: null,
          prevCursor: null,
          hasMore: false,
        },
      },
    }),
  );

  await expect(listPromise).resolves.toMatchObject({
    entries: [{ agent: { id: "agent_sdk", title: "Planner" } }],
  });
  await connection.close();
});

test("workspace handles keep identity and refresh snapshots through existing driver calls", async () => {
  const { connection, ws } = await openConnection();
  const openedWorkspace = createWorkspace();

  const openPromise = connection.workspaces.open("/repo/sdk", "open-workspace-request");
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "open_project_request",
    cwd: "/repo/sdk",
  });

  ws.message(
    sessionMessage({
      type: "open_project_response",
      payload: {
        requestId: "open-workspace-request",
        workspace: openedWorkspace,
        error: null,
      },
    }),
  );

  const workspace = await openPromise;
  expect(workspace.id).toBe("workspace_sdk");
  expect(workspace.projectId).toBe("project_sdk");
  expect(workspace.directory).toBe("/repo/sdk");
  expect(workspace.current()).toEqual(openedWorkspace);

  const refreshedWorkspace = createWorkspace({ name: "sdk refreshed" });
  const refetchPromise = workspace.refresh({ requestId: "workspace-refetch-request" });
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "fetch_workspaces_request",
    requestId: "workspace-refetch-request",
    page: { limit: 200 },
  });

  ws.message(
    sessionMessage({
      type: "fetch_workspaces_response",
      payload: {
        requestId: "workspace-refetch-request",
        entries: [],
        pageInfo: {
          nextCursor: "workspace-page-2",
          prevCursor: null,
          hasMore: true,
        },
      },
    }),
  );

  await new Promise((resolve) => setTimeout(resolve, 0));
  const secondPageRequest = parseSentSessionMessage(ws.sent.at(-1));
  expect(secondPageRequest).toMatchObject({
    type: "fetch_workspaces_request",
    page: { limit: 200, cursor: "workspace-page-2" },
  });
  ws.message(
    sessionMessage({
      type: "fetch_workspaces_response",
      payload: {
        requestId: secondPageRequest.requestId,
        entries: [refreshedWorkspace],
        pageInfo: {
          nextCursor: null,
          prevCursor: null,
          hasMore: false,
        },
      },
    }),
  );

  await expect(refetchPromise).resolves.toEqual(refreshedWorkspace);
  expect(workspace.current()).toEqual(refreshedWorkspace);

  const updates: string[] = [];
  const unsubscribe = workspace.subscribe((update) => {
    if (update.kind === "upsert") {
      updates.push(update.workspace.name);
    }
  });
  const pushedWorkspace = createWorkspace({ name: "sdk pushed" });
  ws.message(
    sessionMessage({
      type: "workspace_update",
      payload: {
        kind: "upsert",
        workspace: pushedWorkspace,
      },
    }),
  );
  expect(updates).toEqual(["sdk pushed"]);
  expect(workspace.current()).toEqual(pushedWorkspace);

  unsubscribe();
  ws.message(
    sessionMessage({
      type: "workspace_update",
      payload: {
        kind: "upsert",
        workspace: createWorkspace({ name: "sdk after unsubscribe" }),
      },
    }),
  );
  expect(updates).toEqual(["sdk pushed"]);

  await connection.close();
});

test("plugin-shaped PR workspace create and agent create use the existing daemon RPCs", async () => {
  const { connection, ws } = await openConnection();
  const createdWorkspace = createWorkspace({ id: "workspace_fresh", name: "Issue 42" });

  const workspacePromise = connection.workspaces.create({
    source: {
      kind: "worktree",
      cwd: "/repo/sdk",
      action: "checkout",
      checkoutSource: { kind: "change_request", forge: "github", number: 42 },
    },
  });
  const workspaceRequest = parseSentSessionMessage(ws.sent.at(-1));
  expect(workspaceRequest).toMatchObject({
    type: "workspace.create.request",
    source: {
      kind: "worktree",
      cwd: "/repo/sdk",
      action: "checkout",
      checkoutSource: { kind: "change_request", forge: "github", number: 42 },
    },
  });
  ws.message(
    sessionMessage({
      type: "workspace.create.response",
      payload: {
        requestId: workspaceRequest.requestId,
        workspace: createdWorkspace,
        setupTerminalId: null,
        error: null,
      },
    }),
  );

  const workspace = await workspacePromise;
  const agentPromise = workspace.agents.create({
    config: { provider: "codex/gpt-5.4" },
    parent: connection.agents.ref("parent_sdk"),
    prompt: "Implement issue 42.",
  });
  const agentRequest = parseSentSessionMessage(ws.sent.at(-1));
  expect(agentRequest).toMatchObject({
    type: "create_agent_request",
    config: { provider: "codex", model: "gpt-5.4", cwd: "/repo/sdk" },
    workspaceId: "workspace_fresh",
    callerAgentId: "parent_sdk",
    initialPrompt: "Implement issue 42.",
  });
  ws.message(
    sessionMessage({
      type: "status",
      payload: {
        status: "agent_created",
        requestId: agentRequest.requestId,
        agentId: "agent_sdk",
        agent: createAgent({ workspaceId: "workspace_fresh" }),
      },
    }),
  );

  const agent = await agentPromise;
  expect(agent.workspaceId).toBe("workspace_fresh");
  expect(agent.cwd).toBe("/repo/sdk");
  await connection.close();
});

test("agent handles delegate create, send, timeline refetch, archive, and local updates", async () => {
  const { connection, ws } = await openConnection();
  const createdAgent = createAgent();

  const createPromise = connection.agents.create({
    config: { provider: "codex/gpt-5.4" },
    cwd: "/repo/sdk",
    prompt: "ship it",
  });
  const createRequest = parseSentSessionMessage(ws.sent.at(-1));
  expect(createRequest).toMatchObject({
    type: "create_agent_request",
    config: {
      provider: "codex",
      model: "gpt-5.4",
      cwd: "/repo/sdk",
    },
    initialPrompt: "ship it",
  });

  ws.message(
    sessionMessage({
      type: "status",
      payload: {
        status: "agent_created",
        requestId: createRequest.requestId,
        agentId: "agent_sdk",
        agent: createdAgent,
      },
    }),
  );

  const agent = await createPromise;
  expect(agent.id).toBe("agent_sdk");
  expect(agent.current()).toEqual(createdAgent);

  const updatedAgents: string[] = [];
  const unsubscribe = agent.subscribe((update) => {
    if (update.kind === "upsert") {
      updatedAgents.push(update.agent.title ?? "");
    }
  });
  const updatedAgent = createAgent({ title: "Updated" });
  ws.message(
    sessionMessage({
      type: "agent_update",
      payload: {
        kind: "upsert",
        agent: updatedAgent,
        project: null,
      },
    }),
  );
  expect(updatedAgents).toEqual(["Updated"]);
  expect(agent.current()).toEqual(updatedAgent);

  const sendPromise = agent.send("hello", { messageId: "message-sdk" });
  const sendRequest = parseSentSessionMessage(ws.sent.at(-1));
  expect(sendRequest).toMatchObject({
    type: "send_agent_message_request",
    agentId: "agent_sdk",
    text: "hello",
    messageId: "message-sdk",
  });

  ws.message(
    sessionMessage({
      type: "send_agent_message_response",
      payload: {
        requestId: sendRequest.requestId,
        agentId: "agent_sdk",
        accepted: true,
        error: null,
      },
    }),
  );
  await sendPromise;

  const runPromise = agent.run("finish the task", {
    messageId: "run-message-sdk",
    timeoutMs: 30_000,
  });
  const runSendRequest = parseSentSessionMessage(ws.sent.at(-1));
  expect(runSendRequest).toMatchObject({
    type: "send_agent_message_request",
    agentId: "agent_sdk",
    text: "finish the task",
    messageId: "run-message-sdk",
  });
  ws.message(
    sessionMessage({
      type: "send_agent_message_response",
      payload: {
        requestId: runSendRequest.requestId,
        agentId: "agent_sdk",
        accepted: true,
        error: null,
      },
    }),
  );
  await new Promise((resolve) => setTimeout(resolve, 0));
  const waitRequest = parseSentSessionMessage(ws.sent.at(-1));
  expect(waitRequest).toMatchObject({
    type: "wait_for_finish_request",
    agentId: "agent_sdk",
    timeoutMs: 30_000,
  });
  const finishedAgent = createAgent({ title: "Finished" });
  ws.message(
    sessionMessage({
      type: "wait_for_finish_response",
      payload: {
        requestId: waitRequest.requestId,
        agentId: "agent_sdk",
        status: "idle",
        final: finishedAgent,
        error: null,
        lastMessage: "DONE",
      },
    }),
  );
  await expect(runPromise).resolves.toMatchObject({ status: "idle", lastMessage: "DONE" });
  expect(agent.current()).toEqual(finishedAgent);

  const defaultWaitPromise = agent.waitForFinish();
  const defaultWaitRequest = parseSentSessionMessage(ws.sent.at(-1));
  expect(defaultWaitRequest).toMatchObject({
    type: "wait_for_finish_request",
    agentId: "agent_sdk",
    timeoutMs: 10 * 60_000,
  });
  ws.message(
    sessionMessage({
      type: "wait_for_finish_response",
      payload: {
        requestId: defaultWaitRequest.requestId,
        agentId: "agent_sdk",
        status: "idle",
        final: finishedAgent,
        error: null,
        lastMessage: "DONE",
      },
    }),
  );
  await expect(defaultWaitPromise).resolves.toMatchObject({ status: "idle" });

  const timelineAgent = createAgent({ title: "Timeline" });
  const timelinePromise = agent.timeline.refetch({ limit: 5 });
  const timelineRequest = parseSentSessionMessage(ws.sent.at(-1));
  expect(timelineRequest).toMatchObject({
    type: "fetch_agent_timeline_request",
    agentId: "agent_sdk",
    limit: 5,
  });
  ws.message(
    sessionMessage({
      type: "fetch_agent_timeline_response",
      payload: {
        requestId: timelineRequest.requestId,
        agentId: "agent_sdk",
        agent: timelineAgent,
        direction: "tail",
        projection: "projected",
        epoch: "epoch-sdk",
        reset: false,
        staleCursor: false,
        gap: false,
        window: {
          minSeq: 0,
          maxSeq: 0,
          nextSeq: 0,
        },
        startCursor: null,
        endCursor: null,
        hasOlder: false,
        hasNewer: false,
        entries: [],
        error: null,
      },
    }),
  );
  await timelinePromise;
  expect(agent.current()).toEqual(timelineAgent);

  const archivePromise = agent.archive();
  const archiveRequest = parseSentSessionMessage(ws.sent.at(-1));
  expect(archiveRequest).toMatchObject({
    type: "archive_agent_request",
    agentId: "agent_sdk",
  });
  ws.message(
    sessionMessage({
      type: "agent_archived",
      payload: {
        requestId: archiveRequest.requestId,
        agentId: "agent_sdk",
        archivedAt: "2026-05-16T01:00:00.000Z",
      },
    }),
  );
  await expect(archivePromise).resolves.toEqual({
    archivedAt: "2026-05-16T01:00:00.000Z",
  });
  expect(agent.current()?.archivedAt).toBe("2026-05-16T01:00:00.000Z");
  expect(agent.archivedAt).toBe("2026-05-16T01:00:00.000Z");

  unsubscribe();
  await connection.close();
});

test("agent handles list the session's own commands through the existing daemon RPC", async () => {
  const { connection, ws } = await openConnection();
  const agent = connection.agents.ref("agent_sdk");

  const commandsPromise = agent.commands({ requestId: "agent-commands-request" });
  const request = parseSentSessionMessage(ws.sent.at(-1));
  expect(request).toMatchObject({
    type: "list_commands_request",
    agentId: "agent_sdk",
    requestId: "agent-commands-request",
  });

  ws.message(
    sessionMessage({
      type: "list_commands_response",
      payload: {
        requestId: "agent-commands-request",
        agentId: "agent_sdk",
        commands: [
          {
            name: "brainstorming",
            description: "Turn an idea into a design",
            argumentHint: "[topic]",
            kind: "skill",
          },
          {
            name: "usage",
            description: "Show usage",
            argumentHint: "",
            kind: "command",
          },
        ],
        error: null,
      },
    }),
  );

  await expect(commandsPromise).resolves.toMatchObject({
    agentId: "agent_sdk",
    error: null,
    commands: [
      { name: "brainstorming", kind: "skill" },
      { name: "usage", kind: "command" },
    ],
  });
  await connection.close();
});

test("agent handles expose the observed snapshot through readonly properties", async () => {
  const { connection, ws } = await openConnection();
  const agent = connection.agents.ref("agent_sdk");

  expect(agent.capabilities).toBeNull();
  expect(agent.availableModes).toBeNull();
  expect(agent.pendingPermissions).toBeNull();
  expect(agent.activeTurn).toBeNull();
  expect(agent.lastUsage).toBeNull();
  expect(agent.lastError).toBeNull();
  expect(agent.features).toBeNull();
  expect(agent.runtimeInfo).toBeNull();
  expect(agent.archivedAt).toBeNull();

  const observedAgent = createAgent({
    capabilities: {
      supportsStreaming: false,
      supportsSessionPersistence: false,
      supportsDynamicModes: true,
      supportsMcpServers: false,
      supportsReasoningStream: false,
      supportsRewindBoth: true,
      supportsRewindConversation: true,
      supportsRewindFiles: true,
      supportsToolInvocations: false,
    },
    availableModes: [{ id: "plan", label: "Plan" }],
    pendingPermissions: [{ id: "permission-sdk", provider: "codex", name: "shell", kind: "tool" }],
    activeTurn: { turnId: "turn-sdk", startedAt: "2026-05-16T00:05:00.000Z" },
    lastUsage: { inputTokens: 120, outputTokens: 45, totalCostUsd: 0.02 },
    lastError: "provider exited",
    features: [{ type: "toggle", id: "web-search", label: "Web search", value: true }],
    runtimeInfo: { provider: "codex", sessionId: "session-sdk", model: "gpt-5.4" },
    archivedAt: "2026-05-16T02:00:00.000Z",
  });
  const unsubscribe = agent.subscribe(() => {});
  ws.message(
    sessionMessage({
      type: "agent_update",
      payload: {
        kind: "upsert",
        agent: observedAgent,
        project: null,
      },
    }),
  );

  expect(agent.capabilities).toEqual(observedAgent.capabilities);
  expect(agent.availableModes).toEqual([{ id: "plan", label: "Plan" }]);
  expect(agent.pendingPermissions).toEqual([
    { id: "permission-sdk", provider: "codex", name: "shell", kind: "tool" },
  ]);
  expect(agent.activeTurn).toEqual({
    turnId: "turn-sdk",
    startedAt: "2026-05-16T00:05:00.000Z",
  });
  expect(agent.lastUsage).toEqual({ inputTokens: 120, outputTokens: 45, totalCostUsd: 0.02 });
  expect(agent.lastError).toBe("provider exited");
  expect(agent.features).toEqual([
    { type: "toggle", id: "web-search", label: "Web search", value: true },
  ]);
  expect(agent.runtimeInfo).toEqual({
    provider: "codex",
    sessionId: "session-sdk",
    model: "gpt-5.4",
  });
  expect(agent.archivedAt).toBe("2026-05-16T02:00:00.000Z");

  unsubscribe();
  await connection.close();
});

test("agent updates apply featureless and explicit-empty snapshots", async () => {
  const { connection, ws } = await openConnection();
  const agent = connection.agents.ref("agent_pi_features");
  const updates: BySpaceAgent[] = [];
  const unsubscribe = agent.subscribe((update) => {
    if (update.kind === "upsert") updates.push(update.agent);
  });

  const featureless = createAgent({
    id: "agent_pi_features",
    provider: "pi",
    title: "Featureless Pi",
  });
  expect(featureless).not.toHaveProperty("features");
  ws.message(
    sessionMessage({
      type: "agent_update",
      payload: { kind: "upsert", agent: featureless, project: null },
    }),
  );
  expect(agent.current()).toEqual(featureless);
  expect(agent.features).toBeNull();
  expect(updates.at(-1)).toEqual(featureless);

  const explicitEmpty = createAgent({
    id: "agent_pi_features",
    provider: "pi",
    title: "Explicit Empty Pi",
    features: [],
  });
  ws.message(
    sessionMessage({
      type: "agent_update",
      payload: { kind: "upsert", agent: explicitEmpty, project: null },
    }),
  );
  expect(agent.current()).toEqual(explicitEmpty);
  expect(agent.features).toEqual([]);
  expect(updates.at(-1)).toEqual(explicitEmpty);

  unsubscribe();
  await connection.close();
});

test("provider actions delegate to existing provider RPCs and local snapshot updates", async () => {
  const { connection, ws } = await openConnection();

  const modelsPromise = connection.providers.listModels("codex", {
    cwd: "/repo/sdk",
    requestId: "provider-models-request",
  });
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "list_provider_models_request",
    requestId: "provider-models-request",
    provider: "codex",
    cwd: "/repo/sdk",
  });
  ws.message(
    sessionMessage({
      type: "list_provider_models_response",
      payload: {
        requestId: "provider-models-request",
        provider: "codex",
        models: [{ provider: "codex", id: "gpt-5.4", label: "GPT-5.4" }],
        error: null,
        fetchedAt: "2026-05-16T00:00:00.000Z",
      },
    }),
  );
  await expect(modelsPromise).resolves.toMatchObject({
    provider: "codex",
    models: [{ provider: "codex", id: "gpt-5.4", label: "GPT-5.4" }],
  });

  const modesPromise = connection.providers.listModes("codex", {
    cwd: "/repo/sdk",
    requestId: "provider-modes-request",
  });
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "list_provider_modes_request",
    requestId: "provider-modes-request",
    provider: "codex",
    cwd: "/repo/sdk",
  });
  ws.message(
    sessionMessage({
      type: "list_provider_modes_response",
      payload: {
        requestId: "provider-modes-request",
        provider: "codex",
        modes: [{ id: "full-access", label: "Full Access" }],
        error: null,
        fetchedAt: "2026-05-16T00:00:00.000Z",
      },
    }),
  );
  await expect(modesPromise).resolves.toMatchObject({
    provider: "codex",
    modes: [{ id: "full-access", label: "Full Access" }],
  });

  const featuresPromise = connection.providers.listFeatures(
    {
      provider: "codex/gpt-5.4",
      cwd: "/repo/sdk",
      modeId: "full-access",
      thinkingOptionId: "high",
      featureValues: { webSearch: true },
    },
    { requestId: "provider-features-request" },
  );
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "list_provider_features_request",
    requestId: "provider-features-request",
    draftConfig: {
      provider: "codex",
      cwd: "/repo/sdk",
      modeId: "full-access",
      model: "gpt-5.4",
      thinkingOptionId: "high",
      featureValues: { webSearch: true },
    },
  });
  ws.message(
    sessionMessage({
      type: "list_provider_features_response",
      payload: {
        requestId: "provider-features-request",
        provider: "codex",
        features: [{ type: "toggle", id: "webSearch", label: "Web Search", value: true }],
        error: null,
        fetchedAt: "2026-05-16T00:00:00.000Z",
      },
    }),
  );
  await expect(featuresPromise).resolves.toMatchObject({
    provider: "codex",
    features: [{ type: "toggle", id: "webSearch", label: "Web Search", value: true }],
  });

  const rejectedFeaturesPromise = connection.providers.listFeatures(
    { provider: "pi/default", cwd: "/repo/sdk" },
    { requestId: "provider-features-error" },
  );
  const rejectedFeaturesRequest = parseSentSessionMessage(ws.sent.at(-1));
  expect(rejectedFeaturesRequest).toMatchObject({
    type: "list_provider_features_request",
    requestId: "provider-features-error",
  });
  ws.message(
    sessionMessage({
      type: "list_provider_features_response",
      payload: {
        requestId: rejectedFeaturesRequest.requestId,
        provider: "pi",
        error: 'provider "pi" option "command" is owned by the host',
        fetchedAt: "2026-05-16T00:00:00.000Z",
      },
    }),
  );
  await expect(rejectedFeaturesPromise).resolves.toMatchObject({
    provider: "pi",
    error: 'provider "pi" option "command" is owned by the host',
  });

  const availablePromise = connection.providers.listAvailable({
    requestId: "providers-available-request",
  });
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "list_available_providers_request",
    requestId: "providers-available-request",
  });
  ws.message(
    sessionMessage({
      type: "list_available_providers_response",
      payload: {
        requestId: "providers-available-request",
        providers: [{ provider: "codex", available: true, error: null }],
        error: null,
        fetchedAt: "2026-05-16T00:00:00.000Z",
      },
    }),
  );
  await expect(availablePromise).resolves.toMatchObject({
    providers: [{ provider: "codex", available: true, error: null }],
  });

  const snapshotPromise = connection.providers.snapshot({
    cwd: "/repo/sdk",
    requestId: "providers-snapshot-request",
  });
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "get_providers_snapshot_request",
    requestId: "providers-snapshot-request",
    cwd: "/repo/sdk",
  });
  ws.message(
    sessionMessage({
      type: "get_providers_snapshot_response",
      payload: {
        requestId: "providers-snapshot-request",
        entries: [{ provider: "codex", status: "ready", enabled: true }],
        generatedAt: "2026-05-16T00:00:00.000Z",
      },
    }),
  );
  await expect(snapshotPromise).resolves.toMatchObject({
    entries: [{ provider: "codex", status: "ready", enabled: true }],
  });

  const readyPromise = connection.providers.waitForReady({ cwd: "/repo/sdk", timeoutMs: 5_000 });
  const readyRequest = parseSentSessionMessage(ws.sent.at(-1));
  expect(readyRequest).toMatchObject({
    type: "get_providers_snapshot_request",
    cwd: "/repo/sdk",
  });
  ws.message(
    sessionMessage({
      type: "get_providers_snapshot_response",
      payload: {
        requestId: readyRequest.requestId,
        cwd: "/repo/sdk",
        entries: [{ provider: "codex", status: "loading", enabled: true }],
        generatedAt: "2026-05-16T00:00:00.000Z",
      },
    }),
  );
  ws.message(
    sessionMessage({
      type: "providers_snapshot_update",
      payload: {
        cwd: "/repo/other",
        entries: [{ provider: "codex", status: "ready", enabled: true }],
        generatedAt: "2026-05-16T00:00:30.000Z",
      },
    }),
  );
  ws.message(
    sessionMessage({
      type: "providers_snapshot_update",
      payload: {
        cwd: "/repo/sdk",
        entries: [{ provider: "codex", status: "ready", enabled: true }],
        generatedAt: "2026-05-16T00:00:01.000Z",
      },
    }),
  );
  await expect(readyPromise).resolves.toMatchObject({
    requestId: readyRequest.requestId,
    entries: [{ provider: "codex", status: "ready", enabled: true }],
    generatedAt: "2026-05-16T00:00:01.000Z",
  });

  const canonicalReadyPromise = connection.providers.waitForReady({
    cwd: "/repo/./sdk",
    timeoutMs: 5_000,
  });
  const canonicalReadyRequest = parseSentSessionMessage(ws.sent.at(-1));
  ws.message(
    sessionMessage({
      type: "providers_snapshot_update",
      payload: {
        cwd: "/repo/sdk",
        entries: [{ provider: "codex", status: "ready", enabled: true }],
        generatedAt: "2026-05-16T00:00:02.000Z",
      },
    }),
  );
  ws.message(
    sessionMessage({
      type: "get_providers_snapshot_response",
      payload: {
        requestId: canonicalReadyRequest.requestId,
        cwd: "/repo/sdk",
        entries: [{ provider: "codex", status: "loading", enabled: true }],
        generatedAt: "2026-05-16T00:00:01.000Z",
      },
    }),
  );
  await expect(canonicalReadyPromise).resolves.toMatchObject({
    requestId: canonicalReadyRequest.requestId,
    cwd: "/repo/sdk",
    entries: [{ provider: "codex", status: "ready", enabled: true }],
  });

  const refreshPromise = connection.providers.refresh({
    cwd: "/repo/sdk",
    providers: ["codex"],
    requestId: "providers-refresh-request",
  });
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "refresh_providers_snapshot_request",
    requestId: "providers-refresh-request",
    cwd: "/repo/sdk",
    providers: ["codex"],
  });
  ws.message(
    sessionMessage({
      type: "refresh_providers_snapshot_response",
      payload: {
        requestId: "providers-refresh-request",
        acknowledged: true,
      },
    }),
  );
  await expect(refreshPromise).resolves.toEqual({
    requestId: "providers-refresh-request",
    acknowledged: true,
  });

  const diagnosticPromise = connection.providers.diagnostic("codex", {
    requestId: "provider-diagnostic-request",
  });
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "provider_diagnostic_request",
    requestId: "provider-diagnostic-request",
    provider: "codex",
  });
  ws.message(
    sessionMessage({
      type: "provider_diagnostic_response",
      payload: {
        requestId: "provider-diagnostic-request",
        provider: "codex",
        diagnostic: "Codex is ready.",
      },
    }),
  );
  await expect(diagnosticPromise).resolves.toEqual({
    requestId: "provider-diagnostic-request",
    provider: "codex",
    diagnostic: "Codex is ready.",
  });
  const snapshotUpdates: string[] = [];
  const snapshotModelDefaults: Array<string | undefined> = [];
  const unsubscribe = connection.providers.subscribe((update) => {
    snapshotUpdates.push(update.generatedAt);
    snapshotModelDefaults.push(update.entries[0]?.models?.[0]?.defaultThinkingOptionId);
  });
  ws.message(
    sessionMessage({
      type: "providers_snapshot_update",
      payload: {
        cwd: "/repo/sdk",
        entries: [
          {
            provider: "codex",
            status: "ready",
            enabled: true,
            models: [
              {
                provider: "codex",
                id: "gpt-5.5",
                label: "GPT-5.5",
                defaultThinkingOptionId: "high",
                thinkingOptions: [{ id: "high", label: "High", isDefault: true }],
              },
            ],
          },
        ],
        generatedAt: "2026-05-16T01:00:00.000Z",
      },
    }),
  );
  expect(snapshotUpdates).toEqual(["2026-05-16T01:00:00.000Z"]);
  expect(snapshotModelDefaults).toEqual(["high"]);

  unsubscribe();
  await connection.close();
});

test("waitForReady scopes provider discovery to the requested cwd", async () => {
  const { connection, ws } = await openConnection();

  const waitPromise = connection.providers.waitForReady({ cwd: "/repo/./sdk" });
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "get_providers_snapshot_request",
    cwd: "/repo/./sdk",
  });
  const request = parseSentSessionMessage(ws.sent.at(-1));
  ws.message(
    sessionMessage({
      type: "get_providers_snapshot_response",
      payload: {
        requestId: request.requestId,
        cwd: "/repo/./sdk",
        entries: [{ provider: "codex", status: "ready", enabled: true, models: [] }],
        generatedAt: "2026-05-16T01:00:00.000Z",
      },
    }),
  );

  await expect(waitPromise).resolves.toMatchObject({ cwd: "/repo/./sdk" });
  await connection.close();
});

test("settings config round-trip retains provider environment removals", async () => {
  vi.stubGlobal("WebSocket", FakeWebSocket);
  const connection = new DaemonConnection({
    url: "ws://daemon.test",
    connectionId: "scoped-settings",
    reconnect: { enabled: false },
  });
  const connected = connection.connect();
  const ws = FakeWebSocket.instances[0];
  ws.open();
  ws.message(
    sessionMessage({
      type: "status",
      payload: {
        status: "server_info",
        serverId: "scoped-settings",
        hostname: null,
        version: null,
      },
    }),
  );
  await connected;
  const providers = {
    codex: { unsetEnv: ["SCOPED_INHERITED"], env: { SCOPED_REPLACEMENT: "configured" } },
  };
  const saved = connection.patchDaemonConfig({ providers }, "scoped-environment");
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "set_daemon_config_request",
    requestId: "scoped-environment",
    config: { providers },
  });
  ws.message(
    sessionMessage({
      type: "set_daemon_config_response",
      payload: {
        requestId: "scoped-environment",
        config: {
          relayEndpoints: [],
          providers,
          autoArchiveAfterMerge: false,
          idleRuntimeCleanup: true,
          update: {
            autoCheck: true,
            autoDownload: true,
            idleAutoRestart: true,
            checkIntervalMinutes: 360,
          },
          keepAwake: "system",
          startAtLogin: true,
        },
      },
    }),
  );
  await expect(saved).resolves.toMatchObject({ config: { providers } });
  await connection.close();
});

test("config actions delegate to existing daemon config RPCs", async () => {
  const { connection, ws } = await openConnection();

  const getPromise = connection.config.get("config-get-request");
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "get_daemon_config_request",
    requestId: "config-get-request",
  });
  ws.message(
    sessionMessage({
      type: "get_daemon_config_response",
      payload: {
        requestId: "config-get-request",
        config: {
          relayEndpoints: [],
          providers: {},
          autoArchiveAfterMerge: false,
          idleRuntimeCleanup: true,
          update: {
            autoCheck: true,
            autoDownload: true,
            idleAutoRestart: true,
            checkIntervalMinutes: 360,
          },
          keepAwake: "system",
          startAtLogin: true,
        },
      },
    }),
  );
  await expect(getPromise).resolves.toEqual({
    requestId: "config-get-request",
    config: {
      relayEndpoints: [],
      providers: {},
      metadataGeneration: { providers: [] },
      autoArchiveAfterMerge: false,
      idleRuntimeCleanup: true,
      appendSystemPrompt: "",
      update: {
        autoCheck: true,
        autoDownload: true,
        idleAutoRestart: true,
        checkIntervalMinutes: 360,
      },
      keepAwake: "system",
      startAtLogin: true,
    },
  });

  const patchPromise = connection.config.patch(
    {
      providers: {
        codex: {
          enabled: false,
        },
      },
    },
    "config-patch-request",
  );
  expect(parseSentSessionMessage(ws.sent.at(-1))).toMatchObject({
    type: "set_daemon_config_request",
    requestId: "config-patch-request",
    config: {
      providers: {
        codex: {
          enabled: false,
        },
      },
    },
  });
  ws.message(
    sessionMessage({
      type: "set_daemon_config_response",
      payload: {
        requestId: "config-patch-request",
        config: {
          relayEndpoints: [],
          providers: {
            codex: {
              enabled: false,
            },
          },
          autoArchiveAfterMerge: false,
          idleRuntimeCleanup: true,
          update: {
            autoCheck: true,
            autoDownload: true,
            idleAutoRestart: true,
            checkIntervalMinutes: 360,
          },
          keepAwake: "system",
          startAtLogin: true,
        },
      },
    }),
  );
  await expect(patchPromise).resolves.toEqual({
    requestId: "config-patch-request",
    config: {
      relayEndpoints: [],
      providers: {
        codex: {
          enabled: false,
        },
      },
      metadataGeneration: { providers: [] },
      autoArchiveAfterMerge: false,
      idleRuntimeCleanup: true,
      appendSystemPrompt: "",
      update: {
        autoCheck: true,
        autoDownload: true,
        idleAutoRestart: true,
        checkIntervalMinutes: 360,
      },
      keepAwake: "system",
      startAtLogin: true,
    },
  });

  await connection.close();
});

test("agent config maps provider/model and provider-native options to the daemon", async () => {
  const { connection, ws } = await openConnection();
  const createdAgent = createAgent({
    model: "gpt-5.4",
    currentModeId: "full-access",
  });
  const createPromise = connection.agents.create({
    config: {
      provider: "codex/gpt-5.4",
      modeId: "full-access",
      thinkingOptionId: "high",
      featureValues: { webSearch: true },
      options: {
        approval_policy: "never",
        sandbox_mode: "workspace-write",
        sandbox_workspace_write: {
          writable_roots: ["/repo/sdk"],
          network_access: false,
        },
      },
    },
    cwd: "/repo/sdk",
    prompt: "use configured provider",
  });
  const request = parseSentSessionMessage(ws.sent.at(-1));
  expect(request).toMatchObject({
    type: "create_agent_request",
    config: {
      provider: "codex",
      cwd: "/repo/sdk",
      model: "gpt-5.4",
      modeId: "full-access",
      thinkingOptionId: "high",
      featureValues: { webSearch: true },
      providerOptions: {
        approval_policy: "never",
        sandbox_mode: "workspace-write",
        sandbox_workspace_write: {
          writable_roots: ["/repo/sdk"],
          network_access: false,
        },
      },
    },
    initialPrompt: "use configured provider",
  });

  ws.message(
    sessionMessage({
      type: "status",
      payload: {
        status: "agent_created",
        requestId: request.requestId,
        agentId: "agent_sdk",
        agent: createdAgent,
      },
    }),
  );

  const agent = await createPromise;
  expect(agent.current()).toEqual(createdAgent);

  await connection.close();
});

test("agent config requires provider/model syntax", async () => {
  const { connection } = await openConnection();

  await expect(
    connection.agents.create({
      config: { provider: "codex" },
      cwd: "/repo/sdk",
    }),
  ).rejects.toThrow('Expected config.provider in "provider/model" format');

  await connection.close();
});
