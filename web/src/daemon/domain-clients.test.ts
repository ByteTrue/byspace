import { expect, expectTypeOf, test } from "vitest";
import { z } from "zod";
import { DaemonRpcError } from "@/rpc/error";
import { fetchCheckoutStatus } from "@/git/checkout-status-cache";
import {
  DaemonConnection,
  type AgentClient,
  type DaemonTransport,
  type HostClient,
  type McpClient,
  type SchedulesClient,
  type TerminalClient,
  type WorkspaceGitClient,
} from "./daemon-connection";

expectTypeOf<DaemonConnection extends AgentClient ? true : false>().toEqualTypeOf<true>();
expectTypeOf<DaemonConnection extends WorkspaceGitClient ? true : false>().toEqualTypeOf<true>();
expectTypeOf<DaemonConnection extends TerminalClient ? true : false>().toEqualTypeOf<true>();
expectTypeOf<DaemonConnection extends HostClient ? true : false>().toEqualTypeOf<true>();
expectTypeOf<DaemonConnection extends SchedulesClient ? true : false>().toEqualTypeOf<true>();
expectTypeOf<DaemonConnection extends McpClient ? true : false>().toEqualTypeOf<true>();

expectTypeOf<"connect" extends keyof AgentClient ? true : false>().toEqualTypeOf<false>();
expectTypeOf<"connect" extends keyof WorkspaceGitClient ? true : false>().toEqualTypeOf<false>();
expectTypeOf<"connect" extends keyof TerminalClient ? true : false>().toEqualTypeOf<false>();
expectTypeOf<"connect" extends keyof HostClient ? true : false>().toEqualTypeOf<false>();
expectTypeOf<"connect" extends keyof SchedulesClient ? true : false>().toEqualTypeOf<false>();
expectTypeOf<"connect" extends keyof McpClient ? true : false>().toEqualTypeOf<false>();

expectTypeOf<"createTerminal" extends keyof AgentClient ? true : false>().toEqualTypeOf<false>();
expectTypeOf<
  "fetchAgentTimeline" extends keyof WorkspaceGitClient ? true : false
>().toEqualTypeOf<false>();
expectTypeOf<"scheduleList" extends keyof AgentClient ? true : false>().toEqualTypeOf<false>();
expectTypeOf<
  "getCheckoutStatus" extends keyof SchedulesClient ? true : false
>().toEqualTypeOf<false>();
expectTypeOf<"observeHosts" extends keyof McpClient ? true : false>().toEqualTypeOf<false>();

type SixDomainClients =
  | AgentClient
  | WorkspaceGitClient
  | TerminalClient
  | HostClient
  | SchedulesClient
  | McpClient;
type UnrelatedDomainMethods =
  | "getAccessStatus"
  | "listAccessAccounts"
  | "getProvidersSnapshot"
  | "refreshProvidersSnapshot"
  | "listProviderModels"
  | "getDaemonConfig"
  | "patchDaemonConfig"
  | "getDaemonStatus"
  | "getChiefStatus"
  | "triggerChief";
expectTypeOf<Extract<UnrelatedDomainMethods, keyof SixDomainClients>>().toEqualTypeOf<never>();

const sentFrameSchema = z.object({
  type: z.string(),
  message: z
    .object({
      type: z.string(),
      requestId: z.string().optional(),
    })
    .passthrough()
    .optional(),
});

type RequestHandler = (
  message: Record<string, unknown> & { type: string; requestId?: string },
) => Record<string, unknown> | null;

function defaultResponses(): RequestHandler {
  return (message) => {
    const requestId = message.requestId ?? "";
    switch (message.type) {
      case "fetch_agents_request":
        return {
          type: "fetch_agents_response",
          payload: {
            requestId,
            entries: [],
            pageInfo: { nextCursor: null, prevCursor: null, hasMore: false },
          },
        };
      case "project.list.request":
        return { type: "project.list.response", payload: { requestId, projects: [] } };
      case "list_terminals_request":
        return { type: "list_terminals_response", payload: { requestId, terminals: [] } };
      case "hosts.route.open.request":
        return {
          type: "hosts.route.open.response",
          payload: { requestId, routeId: "route-1" },
        };
      case "schedule/list":
        return {
          type: "schedule/list/response",
          payload: { requestId, schedules: [], error: null },
        };
      case "checkout_status_request":
        return {
          type: "checkout_status_response",
          payload: {
            cwd: "/repo",
            error: null,
            requestId,
            isGit: false,
            isBySpaceOwnedWorktree: false,
            repoRoot: null,
            currentBranch: null,
            isDirty: null,
            baseRef: null,
            aheadBehind: null,
            aheadOfOrigin: null,
            behindOfOrigin: null,
            hasRemote: false,
            remoteUrl: null,
          },
        };
      case "mcp_server.approvals.decide.request":
        return {
          type: "mcp_server.approvals.decide.response",
          payload: { requestId, approvalId: "approval-1" },
        };
      default:
        return null;
    }
  };
}

function createHarness(respond: RequestHandler = defaultResponses()) {
  const sent: Array<z.infer<typeof sentFrameSchema>> = [];
  let onMessage: (data: unknown, isBinary?: boolean) => void = () => {};
  let onOpen: () => void = () => {};
  let onClose: (event?: unknown) => void = () => {};
  let onError: (event?: unknown) => void = () => {};

  const transport: DaemonTransport = {
    send(data) {
      if (typeof data !== "string") return;
      const frame = sentFrameSchema.parse(JSON.parse(data));
      sent.push(frame);
      if (frame.type === "hello") {
        onMessage(
          JSON.stringify({
            type: "session",
            message: {
              type: "status",
              payload: {
                status: "server_info",
                serverId: "srv_test",
                hostname: null,
                version: null,
                features: { connectedHosts: true, mcpServer: true, mcpServerOAuth: true },
              },
            },
          }),
        );
        return;
      }
      if (frame.type !== "session" || !frame.message) return;
      const response = respond(frame.message);
      if (!response) return;
      onMessage(JSON.stringify({ type: "session", message: response }));
    },
    close() {},
    onMessage(handler) {
      onMessage = (data, isBinary = false) => handler(data, isBinary);
      return () => {};
    },
    onOpen(handler) {
      onOpen = handler;
      return () => {};
    },
    onClose(handler) {
      onClose = handler;
      return () => {};
    },
    onError(handler) {
      onError = handler;
      return () => {};
    },
  };

  return {
    transport,
    sent,
    triggerOpen: () => onOpen(),
    triggerClose: (event?: unknown) => onClose(event),
    triggerError: (event?: unknown) => onError(event),
    emitMessage: (message: Record<string, unknown>) =>
      onMessage(JSON.stringify({ type: "session", message })),
  };
}

test("one connection serves every domain client over the same transport kernel", async () => {
  const harness = createHarness();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "domain-clients-shared",
    transportFactory: () => harness.transport,
    reconnect: { enabled: false },
  });
  try {
    const connected = connection.connect();
    harness.triggerOpen();
    await connected;

    expect(connection.agent).toBe(connection);
    expect(connection.workspaceGit).toBe(connection);
    expect(connection.terminal).toBe(connection);
    expect(connection.host).toBe(connection);
    expect(connection.schedules).toBe(connection);
    expect(connection.mcp).toBe(connection);

    const agents: AgentClient = connection.agent;
    const workspaceGit: WorkspaceGitClient = connection.workspaceGit;
    const terminal: TerminalClient = connection.terminal;
    const host: HostClient = connection.host;
    const schedules: SchedulesClient = connection.schedules;
    const mcp: McpClient = connection.mcp;

    const [agentsPayload, projects, terminals, routeId, schedulePayload, approval] =
      await Promise.all([
        agents.fetchAgents(),
        workspaceGit.listProjects(),
        terminal.listTerminals(),
        host.openHostRoute("srv_b", "scope_1"),
        schedules.scheduleList(),
        mcp.decideMcpServerApproval({ approvalId: "approval-1", decision: "deny" }),
      ]);

    expect(agentsPayload.entries).toEqual([]);
    expect(projects.projects).toEqual([]);
    expect(terminals.terminals).toEqual([]);
    expect(routeId).toBe("route-1");
    expect(schedulePayload.schedules).toEqual([]);
    expect(approval).toBeUndefined();
    expect(harness.sent.filter((frame) => frame.type === "hello")).toHaveLength(1);
    expect(
      harness.sent
        .filter((frame) => frame.type === "session")
        .map((frame) => frame.message?.type)
        .sort(),
    ).toEqual([
      "fetch_agents_request",
      "hosts.route.open.request",
      "list_terminals_request",
      "mcp_server.approvals.decide.request",
      "project.list.request",
      "schedule/list",
    ]);
  } finally {
    await connection.close();
  }
});

test("host domain event methods subscribe and release on the shared connection", async () => {
  const harness = createHarness();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "domain-clients-host-events",
    transportFactory: () => harness.transport,
    reconnect: { enabled: false },
  });
  try {
    const connected = connection.connect();
    harness.triggerOpen();
    await connected;

    const frames: string[] = [];
    const closed: string[] = [];
    const stopFrames = connection.host.onHostRouteFrame((message) => {
      frames.push(message.payload.data);
    });
    const stopClosed = connection.host.onHostRouteClosed((message) => {
      closed.push(message.payload.code);
    });

    harness.emitMessage({
      type: "hosts.route.frame",
      payload: { subscriptionId: "route-1", data: "hello", binary: false },
    });
    harness.emitMessage({
      type: "hosts.route.closed",
      payload: { subscriptionId: "route-1", code: "canceled", message: "closed" },
    });
    stopFrames();
    stopClosed();
    harness.emitMessage({
      type: "hosts.route.frame",
      payload: { subscriptionId: "route-1", data: "ignored", binary: false },
    });

    expect(frames).toEqual(["hello"]);
    expect(closed).toEqual(["canceled"]);
  } finally {
    await connection.close();
  }
});

test("domain clients surface daemon RPC errors and the connection recovers", async () => {
  let failed = false;
  const harness = createHarness((message) => {
    if (message.type === "schedule/list" && !failed) {
      failed = true;
      return {
        type: "rpc_error",
        payload: {
          requestId: message.requestId ?? "",
          requestType: "schedule/list",
          error: "schedule host unavailable",
          code: "unavailable",
        },
      };
    }
    return defaultResponses()(message);
  });
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "domain-clients-error",
    transportFactory: () => harness.transport,
    reconnect: { enabled: false },
  });
  try {
    const connected = connection.connect();
    harness.triggerOpen();
    await connected;

    let failure: unknown;
    try {
      await connection.schedules.scheduleList();
    } catch (error) {
      failure = error;
    }
    expect(failure).toBeInstanceOf(DaemonRpcError);
    expect(failure).toMatchObject({
      detail: "schedule host unavailable",
      code: "unavailable",
      requestType: "schedule/list",
    });

    await expect(connection.schedules.scheduleList()).resolves.toMatchObject({
      schedules: [],
      error: null,
    });
    expect(connection.getConnectionState()).toEqual({ status: "connected" });
  } finally {
    await connection.close();
  }
});

test("a pending domain request is canceled when the connection closes", async () => {
  const harness = createHarness(() => null);
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "domain-clients-close",
    transportFactory: () => harness.transport,
    reconnect: { enabled: false },
  });
  const connected = connection.connect();
  harness.triggerOpen();
  await connected;

  const pending = connection.terminal.listTerminals();
  await connection.close();

  await expect(pending).rejects.toThrow("Daemon connection closed");
});

test("domain clients use the replacement transport after reconnect", async () => {
  const first = createHarness();
  const second = createHarness();
  const transports = [first.transport, second.transport];
  let transportIndex = 0;
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "domain-clients-reconnect",
    transportFactory: () => {
      const transport = transports[transportIndex];
      if (!transport) throw new Error("unexpected reconnect");
      transportIndex += 1;
      return transport;
    },
    reconnect: { enabled: false },
  });
  try {
    const connected = connection.connect();
    first.triggerOpen();
    await connected;
    await expect(connection.schedules.scheduleList()).resolves.toMatchObject({ schedules: [] });

    first.triggerClose({ code: 1001, reason: "link dropped" });
    expect(connection.getConnectionState().status).not.toBe("connected");

    const reconnected = connection.connect();
    second.triggerOpen();
    await reconnected;
    await expect(connection.schedules.scheduleList()).resolves.toMatchObject({ schedules: [] });

    expect(
      [...first.sent, ...second.sent].filter(
        (frame) => frame.type === "session" && frame.message?.type === "schedule/list",
      ),
    ).toHaveLength(2);
  } finally {
    await connection.close();
  }
});

test("a migrated caller keeps errors and reconnect recovery through its workspaceGit handle", async () => {
  let failNext = true;
  const first = createHarness((message) => {
    if (message.type === "checkout_status_request" && failNext) {
      failNext = false;
      return {
        type: "rpc_error",
        payload: {
          requestId: message.requestId ?? "",
          requestType: "checkout_status_request",
          error: "checkout unavailable",
          code: "unavailable",
        },
      };
    }
    return defaultResponses()(message);
  });
  const second = createHarness();
  const transports = [first.transport, second.transport];
  let transportIndex = 0;
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "domain-clients-caller-reconnect",
    transportFactory: () => {
      const transport = transports[transportIndex];
      if (!transport) throw new Error("unexpected reconnect");
      transportIndex += 1;
      return transport;
    },
    reconnect: { enabled: false },
  });
  try {
    const connected = connection.connect();
    first.triggerOpen();
    await connected;

    await expect(
      fetchCheckoutStatus({ connection: connection.workspaceGit, serverId: "srv", cwd: "/repo" }),
    ).rejects.toMatchObject({
      detail: "checkout unavailable",
      code: "unavailable",
      requestType: "checkout_status_request",
    });

    first.triggerClose({ code: 1001, reason: "link dropped" });
    expect(connection.getConnectionState().status).not.toBe("connected");
    const reconnected = connection.connect();
    second.triggerOpen();
    await reconnected;

    await expect(
      fetchCheckoutStatus({ connection: connection.workspaceGit, serverId: "srv", cwd: "/repo" }),
    ).resolves.toMatchObject({ cwd: "/repo", requestId: expect.any(String), isGit: false });
    expect(
      second.sent.some(
        (frame) => frame.type === "session" && frame.message?.type === "checkout_status_request",
      ),
    ).toBe(true);
  } finally {
    await connection.close();
  }
});

test("a migrated caller keeps errors and reconnect recovery through its workspaceGit handle", async () => {
  let failNext = true;
  const first = createHarness((message) => {
    if (message.type === "checkout_status_request" && failNext) {
      failNext = false;
      return {
        type: "rpc_error",
        payload: {
          requestId: message.requestId ?? "",
          requestType: "checkout_status_request",
          error: "checkout unavailable",
          code: "unavailable",
        },
      };
    }
    return defaultResponses()(message);
  });
  const second = createHarness();
  const transports = [first.transport, second.transport];
  let transportIndex = 0;
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "domain-clients-caller-reconnect",
    transportFactory: () => {
      const transport = transports[transportIndex];
      if (!transport) throw new Error("unexpected reconnect");
      transportIndex += 1;
      return transport;
    },
    reconnect: { enabled: false },
  });
  try {
    const connected = connection.connect();
    first.triggerOpen();
    await connected;

    await expect(
      fetchCheckoutStatus({ connection: connection.workspaceGit, serverId: "srv", cwd: "/repo" }),
    ).rejects.toMatchObject({
      detail: "checkout unavailable",
      code: "unavailable",
      requestType: "checkout_status_request",
    });

    first.triggerClose({ code: 1001, reason: "link dropped" });
    expect(connection.getConnectionState().status).not.toBe("connected");
    const reconnected = connection.connect();
    second.triggerOpen();
    await reconnected;

    await expect(
      fetchCheckoutStatus({ connection: connection.workspaceGit, serverId: "srv", cwd: "/repo" }),
    ).resolves.toMatchObject({ cwd: "/repo", requestId: expect.any(String), isGit: false });
    expect(
      second.sent.some(
        (frame) => frame.type === "session" && frame.message?.type === "checkout_status_request",
      ),
    ).toBe(true);
  } finally {
    await connection.close();
  }
});
