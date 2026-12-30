import { afterEach, expect, expectTypeOf, test, vi } from "vitest";
import { z } from "zod";
import {
  DaemonConnection,
  normalizeHelloRejection,
  type DaemonConnectionTrace,
  type DaemonTransport,
  type Logger,
} from "./daemon-connection";
import { buildRelayWebSocketUrl } from "@/protocol/daemon-endpoints";
import {
  decodeFileTransferFrame,
  encodeFileTransferFrame,
  FileTransferOpcode,
} from "@/protocol/binary-frames/file-transfer";
import {
  asUint8Array,
  decodeTerminalResizePayload,
  decodeTerminalStreamFrame,
  encodeTerminalSnapshotPayload,
  encodeTerminalStreamFrame,
  TerminalStreamOpcode,
} from "@/protocol/binary-frames/terminal";

expectTypeOf<"getGitDiff" extends keyof DaemonConnection ? true : false>().toEqualTypeOf<false>();
expectTypeOf<
  "getHighlightedDiff" extends keyof DaemonConnection ? true : false
>().toEqualTypeOf<false>();
expectTypeOf<
  "exploreFileSystem" extends keyof DaemonConnection ? true : false
>().toEqualTypeOf<false>();

function createMockLogger() {
  return {
    debug: vi.fn(),
    info: vi.fn(),
    warn: vi.fn(),
    error: vi.fn(),
  };
}

interface TraceRecord {
  phase: "begin" | "end";
  name?: string;
  args?: Record<string, string>;
}

function createTraceRecorder(): { trace: DaemonConnectionTrace; records: TraceRecord[] } {
  const records: TraceRecord[] = [];
  return {
    trace: {
      isEnabled: () => true,
      beginSection: (name, args) => records.push({ phase: "begin", name, args }),
      endSection: () => records.push({ phase: "end" }),
    },
    records,
  };
}

function createMockTransport() {
  const sent: Array<string | Uint8Array | ArrayBuffer> = [];

  let onMessage: (data: unknown, isBinary?: boolean) => void = () => {};
  let onOpen: () => void = () => {};
  let onClose: (_event?: unknown) => void = () => {};
  let onError: (_event?: unknown) => void = () => {};

  const transport: DaemonTransport = {
    send: (data) => {
      sent.push(data);
      if (typeof data !== "string") {
        return;
      }
      const frame = JSON.parse(data) as { type?: string };
      if (frame.type === "ping") {
        onMessage(JSON.stringify({ type: "pong" }));
      }
    },
    close: () => {},
    onMessage: (handler) => {
      onMessage = (data, isBinary = false) => handler(data, isBinary);
      return () => {};
    },
    onOpen: (handler) => {
      onOpen = handler;
      return () => {};
    },
    onClose: (handler) => {
      onClose = handler;
      return () => {};
    },
    onError: (handler) => {
      onError = handler;
      return () => {};
    },
  };

  return {
    transport,
    sent,
    triggerOpen: (options?: {
      preserveSent?: boolean;
      skipServerInfo?: boolean;
      features?: Record<string, boolean>;
    }) => {
      onOpen();
      if (!options?.preserveSent) {
        // Ignore HELLO handshake payloads in assertions.
        sent.length = 0;
      }
      if (options?.skipServerInfo) return;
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
              ...(options?.features ? { features: options.features } : {}),
            },
          },
        }),
      );
    },
    triggerClose: (event?: unknown) => onClose(event),
    triggerError: (event?: unknown) => onError(event),
    triggerMessage: (data: unknown) => onMessage(data),
  };
}

function wrapSessionMessage(message: unknown): string {
  return JSON.stringify({
    type: "session",
    message,
  });
}

function assertStr(data: string | Uint8Array | ArrayBuffer | undefined): string {
  if (typeof data !== "string") throw new Error("Expected string frame");
  return data;
}

function assertUint8Array(data: string | Uint8Array | ArrayBuffer | undefined): Uint8Array {
  if (data instanceof Uint8Array) return data;
  if (data instanceof ArrayBuffer) return new Uint8Array(data);
  throw new Error("Expected binary frame");
}

function parseSentFrame(
  data: string | Uint8Array | ArrayBuffer | undefined,
): Record<string, unknown> {
  return z
    .object({
      type: z.literal("session"),
      message: z.record(z.string(), z.unknown()),
    })
    .parse(JSON.parse(assertStr(data))).message;
}

function respondToScheduleRequest(
  mock: ReturnType<typeof createMockTransport>,
  request: Record<string, unknown>,
): void {
  const responseType =
    request.type === "schedule.create.request"
      ? "schedule.create.response"
      : "schedule.update.response";

  mock.triggerMessage(
    wrapSessionMessage({
      type: responseType,
      payload: {
        requestId: request.requestId,
        schedule: null,
        error: null,
      },
    }),
  );
}

const connections: DaemonConnection[] = [];

afterEach(async () => {
  await Promise.all(connections.map((connection) => connection.close()));
  connections.length = 0;
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

test.each([
  { options: {}, expected: {} },
  {
    options: { sourceId: "omp", refresh: true, requestId: "quota-request" },
    expected: { sourceId: "omp", refresh: true, requestId: "quota-request" },
  },
])("preserves quota RPC scope and refresh options: $options", async ({ options, expected }) => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "quota-reconcile",
    transportFactory: () => mock.transport,
    reconnect: { enabled: false },
  });
  connections.push(connection);
  const ready = connection.connect();
  mock.triggerOpen();
  await ready;
  const pending = connection.listProviderAccountUsage(options);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual({
    type: "provider.usage.list.request",
    requestId: expect.any(String),
    ...expected,
  });
  const payload = {
    requestId: request.requestId,
    fetchedAt: "2030-01-01T00:00:00Z",
    providers: [],
  };
  mock.triggerMessage(wrapSessionMessage({ type: "provider.usage.list.response", payload }));
  await expect(pending).resolves.toEqual(payload);
});

test.each([
  {
    operation: "inspect",
    invoke: (connection: DaemonConnection) =>
      connection.inspectProviderInstallation({ provider: "omp", refresh: true }),
    fields: { refresh: true },
  },
  {
    operation: "check",
    invoke: (connection: DaemonConnection) =>
      connection.checkProviderInstallation({ provider: "omp" }),
    fields: { refresh: false },
  },
  {
    operation: "update",
    invoke: (connection: DaemonConnection) => connection.updateProviderInstallation("omp"),
    fields: {},
  },
  {
    operation: "get_update",
    invoke: (connection: DaemonConnection) => connection.getProviderInstallationUpdate("omp"),
    fields: {},
  },
  {
    operation: "cancel_update",
    invoke: (connection: DaemonConnection) =>
      connection.cancelProviderInstallationUpdate("omp", "operation-id"),
    fields: { operationId: "operation-id" },
  },
])("preserves installation RPC correlation: $operation", async ({ operation, invoke, fields }) => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "installation-reconcile",
    transportFactory: () => mock.transport,
    reconnect: { enabled: false },
  });
  connections.push(connection);
  const ready = connection.connect();
  mock.triggerOpen();
  await ready;
  const pending = invoke(connection);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual({
    type: `provider.installation.${operation}.request`,
    provider: "omp",
    requestId: expect.any(String),
    ...fields,
  });
  const payload = { requestId: request.requestId, provider: "omp", error: null };
  mock.triggerMessage(
    wrapSessionMessage({ type: `provider.installation.${operation}.response`, payload }),
  );
  await expect(pending).resolves.toEqual(payload);
});

test("traces WebSocket frames, message types, and JSON parse duration", async () => {
  const mock = createMockTransport();
  const recorder = createTraceRecorder();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "trace_unit_test",
    transportFactory: () => mock.transport,
    reconnect: { enabled: false },
    trace: recorder.trace,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen({ preserveSent: true });
  await connectPromise;

  expect(recorder.records).toEqual([
    {
      phase: "begin",
      name: "byspace.ws.message.outbound",
      args: { envelopeType: "hello", messageType: "hello" },
    },
    { phase: "end" },
    {
      phase: "begin",
      name: "byspace.ws.frame.outbound",
      args: { kind: "text", size: expect.any(String) },
    },
    { phase: "end" },
    {
      phase: "begin",
      name: "byspace.ws.frame.inbound",
      args: { kind: "text", size: expect.any(String) },
    },
    {
      phase: "begin",
      name: "byspace.ws.json.parse",
      args: { size: expect.any(String) },
    },
    { phase: "end" },
    {
      phase: "begin",
      name: "byspace.ws.message.inbound",
      args: { envelopeType: "session", messageType: "status" },
    },
    { phase: "end" },
    { phase: "end" },
  ]);
});

test("sets the complete viewed timeline subscription", async () => {
  const transport = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "timeline_subscription",
    transportFactory: () => transport.transport,
    reconnect: { enabled: false },
  });
  connections.push(connection);
  const connecting = connection.connect();
  transport.triggerOpen();
  await connecting;

  const setPromise = connection.agent.setAgentTimelineSubscription(["agent-b", "agent-a"]);
  await Promise.resolve();
  const request = parseSentFrame(transport.sent[0]);
  transport.triggerMessage(
    wrapSessionMessage({
      type: "agent.timeline.set_subscription.response",
      payload: {
        requestId: request.requestId,
        agentIds: ["agent-a", "agent-b"],
      },
    }),
  );
  await setPromise;

  expect(request).toEqual({
    type: "agent.timeline.set_subscription.request",
    requestId: expect.any(String),
    agentIds: ["agent-a", "agent-b"],
  });
});

test("delivers dedicated agent attention notifications", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "attention_notification",
    transportFactory: () => mock.transport,
    reconnect: { enabled: false },
  });
  connections.push(connection);
  const connect = connection.connect();
  mock.triggerOpen();
  await connect;
  const notifications: unknown[] = [];
  connection.agent.onAgentAttentionRequired((notification) => notifications.push(notification));
  const payload = {
    agentId: "agent-a",
    reason: "finished",
    timestamp: "2026-07-12T00:00:00.000Z",
    shouldNotify: true,
  } as const;

  mock.triggerMessage(wrapSessionMessage({ type: "agent_attention_required", payload }));

  expect(notifications).toEqual([payload]);
});

test("normalizes hello rejection reasons, accepted methods and messages", () => {
  expect(
    normalizeHelloRejection({
      reason: " incorrect_password ",
      accepts: ["password", "password", "", 7, "invite"],
      message: "  Incorrect password  ",
    }),
  ).toEqual({
    reason: "incorrect_password",
    accepts: ["password", "invite"],
    message: "Incorrect password",
  });
  expect(
    normalizeHelloRejection({ reason: "incompatible_protocol", accepts: ["password"] }),
  ).toEqual({ reason: "incompatible_protocol", accepts: [] });
});

test("normalizes refusal actions and drops unsafe destinations", () => {
  expect(
    normalizeHelloRejection({
      reason: "sso_required",
      accepts: [],
      action: { type: "open_url", url: " https://idp.example.com/login ", label: " Open SSO " },
    }),
  ).toEqual({
    reason: "sso_required",
    accepts: [],
    action: { type: "open_url", url: "https://idp.example.com/login", label: "Open SSO" },
  });
  expect(
    normalizeHelloRejection({
      reason: "sso_required",
      action: { type: "open_url", url: "javascript:alert(1)", label: "Bad" },
    }),
  ).toEqual({ reason: "sso_required", accepts: [] });
});

test("sends hello with the connection identity", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "hello_unit_test",
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen({ preserveSent: true });
  await connectPromise;

  expect(mock.sent).toHaveLength(1);
  expect(JSON.parse(assertStr(mock.sent[0]))).toMatchObject({
    type: "hello",
    clientId: "hello_unit_test",
    clientType: "browser",
    protocolVersion: 1,
  });
});

test("sends the heartbeat named for the connection", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "heartbeat_unit_test",
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  connection.sendHeartbeat({
    focusedAgentId: "agent-1",
    focusedTerminalId: null,
    lastActivityAt: "2026-12-11T10:00:00.000Z",
    appVisible: true,
  });

  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "connection_heartbeat",
    focusedAgentId: "agent-1",
    focusedTerminalId: null,
    lastActivityAt: "2026-12-11T10:00:00.000Z",
    appVisible: true,
  });
});

test("sends the optimistic message identity of a create request as messageId", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "create_unit_test",
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const createPromise = connection.agent.createAgent({
    provider: "codex",
    cwd: "/tmp/project",
    optimisticMessageId: "opt-1",
    initialPrompt: "hello",
  });

  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual(
    expect.objectContaining({ type: "agent.create.request", messageId: "opt-1" }),
  );
  expect(request).not.toHaveProperty("clientMessageId");

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.create.response",
      payload: {
        status: "agent_create_failed",
        requestId: request.requestId,
        error: "naming test sentinel",
      },
    }),
  );

  await expect(createPromise).rejects.toThrow("naming test sentinel");
});

const noopLogger: Logger = {
  debug: () => {},
  info: () => {},
  warn: () => {},
  error: () => {},
};

type PongMode = { kind: "answer"; delayMs: number } | { kind: "silent" };

class FakeDaemon {
  private onMessage: (data: unknown, isBinary?: boolean) => void = () => {};
  private onOpen: () => void = () => {};
  private onClose: (event?: unknown) => void = () => {};
  private onError: (event?: unknown) => void = () => {};
  private pongMode: PongMode = { kind: "answer", delayMs: 0 };
  private withheldPongs = 0;
  private pingsSentAt: number[] = [];
  private closeEvents: Array<{ code?: number; reason?: string }> = [];

  readonly transport: DaemonTransport = {
    send: (data) => {
      if (typeof data !== "string") {
        return;
      }
      const frame = JSON.parse(data) as { type?: string };
      if (frame.type !== "ping") {
        return;
      }
      this.pingsSentAt.push(performance.now());
      if (this.withheldPongs > 0) {
        this.withheldPongs -= 1;
        return;
      }
      if (this.pongMode.kind === "silent") {
        return;
      }
      if (this.pongMode.delayMs === 0) {
        this.onMessage(JSON.stringify({ type: "pong" }));
        return;
      }
      setTimeout(() => {
        this.onMessage(JSON.stringify({ type: "pong" }));
      }, this.pongMode.delayMs);
    },
    close: (code?: number, reason?: string) => {
      this.closeEvents.push({ code, reason });
    },
    onMessage: (handler) => {
      this.onMessage = (data, isBinary = false) => handler(data, isBinary);
      return () => {};
    },
    onOpen: (handler) => {
      this.onOpen = handler;
      return () => {};
    },
    onClose: (handler) => {
      this.onClose = handler;
      return () => {};
    },
    onError: (handler) => {
      this.onError = handler;
      return () => {};
    },
  };

  openConnection(): void {
    this.onOpen();
    this.onMessage(
      JSON.stringify({
        type: "session",
        message: {
          type: "status",
          payload: {
            status: "server_info",
            serverId: "srv_heartbeat_test",
            hostname: null,
            version: null,
          },
        },
      }),
    );
  }

  daemonAnswersPingsAfter(delay: "fast" | `${number}s`): void {
    this.pongMode = {
      kind: "answer",
      delayMs: delay === "fast" ? 0 : Number.parseFloat(delay) * 1000,
    };
  }

  daemonGoesSilent(): void {
    this.pongMode = { kind: "silent" };
  }

  daemonWithholdsNextPongThenAnswersFast(): void {
    this.withheldPongs += 1;
    this.daemonAnswersPingsAfter("fast");
  }

  daemonClosesWith(reason: string): void {
    this.onClose({ reason });
  }

  triggerError(event?: unknown): void {
    this.onError(event);
  }

  pingTimestamps(): string[] {
    return this.pingsSentAt.map((timestamp) => `${timestamp / 1000}s`);
  }

  teardownCount(): number {
    return this.closeEvents.filter((event) => event.reason === "Liveness check timed out").length;
  }

  closesFromConnection(): Array<{ code?: number; reason?: string }> {
    return this.closeEvents;
  }
}

class DaemonConnectionSession {
  private readonly daemon = new FakeDaemon();
  private readonly connection: DaemonConnection;

  constructor() {
    this.connection = new DaemonConnection({
      url: "ws://test",
      connectionId: "clsk_heartbeat_test",
      logger: noopLogger,
      reconnect: { enabled: false },
      transportFactory: () => this.daemon.transport,
    });
    connections.push(this.connection);
  }

  async connect(): Promise<void> {
    const connection = this.connection.connect();
    this.daemon.openConnection();
    await connection;
  }

  resume(): void {
    this.connection.ensureConnected({ verifyLiveness: true });
  }

  async advance(ms: number): Promise<void> {
    await vi.advanceTimersByTimeAsync(ms);
  }

  daemonAnswersPingsAfter(delay: "fast" | `${number}s`): void {
    this.daemon.daemonAnswersPingsAfter(delay);
  }

  daemonGoesSilent(): void {
    this.daemon.daemonGoesSilent();
  }

  daemonWithholdsNextPongThenAnswersFast(): void {
    this.daemon.daemonWithholdsNextPongThenAnswersFast();
  }

  daemonClosesWith(reason: string): void {
    this.daemon.daemonClosesWith(reason);
  }

  pingTimestamps(): string[] {
    return this.daemon.pingTimestamps();
  }

  state(): ReturnType<DaemonConnection["getConnectionState"]> {
    return this.connection.getConnectionState();
  }

  lastError(): string | null {
    return this.connection.lastError;
  }

  teardownCount(): number {
    return this.daemon.teardownCount();
  }

  closesFromConnection(): Array<{ code?: number; reason?: string }> {
    return this.daemon.closesFromConnection();
  }

  lastLivenessRttMs(): number | null {
    return this.connection.getLastLivenessRttMs();
  }

  measureLatency(input: { timeoutMs: number }): Promise<number> {
    return this.connection.measureLatency(input);
  }
}

function useHeartbeatClock(): void {
  vi.useFakeTimers({
    toFake: ["Date", "setTimeout", "clearTimeout", "setInterval", "clearInterval", "performance"],
  });
}

test("dedupes in-flight checkout status requests per agentId", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const p1 = connection.workspaceGit.getCheckoutStatus("/tmp/project");
  const p2 = connection.workspaceGit.getCheckoutStatus("/tmp/project");

  expect(mock.sent).toHaveLength(1);

  const request = parseSentFrame(mock.sent[0]);

  const response = {
    type: "session",
    message: {
      type: "checkout.get_status.response",
      payload: {
        cwd: "/tmp/project",
        error: null,
        requestId: request.requestId,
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
    },
  };

  mock.triggerMessage(JSON.stringify(response));
  const [r1, r2] = await Promise.all([p1, p2]);
  expect(r1).toMatchObject({
    cwd: "/tmp/project",
    requestId: request.requestId,
    isGit: false,
  });
  expect(r2).toMatchObject({
    cwd: "/tmp/project",
    requestId: request.requestId,
    isGit: false,
  });

  // After completion, a new call should issue a new request.
  const p3 = connection.workspaceGit.getCheckoutStatus("/tmp/project");
  expect(mock.sent).toHaveLength(2);

  const request2 = parseSentFrame(mock.sent[1]);

  mock.triggerMessage(
    JSON.stringify({
      ...response,
      message: {
        ...response.message,
        payload: { ...response.message.payload, requestId: request2.requestId },
      },
    }),
  );

  await expect(p3).resolves.toMatchObject({
    cwd: "/tmp/project",
    requestId: request2.requestId,
    isGit: false,
  });
});

test("sends the password in hello auth instead of handshake headers", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();
  const transportFactory = vi.fn(() => mock.transport);

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    password: "shared-secret",
    logger,
    reconnect: { enabled: false },
    transportFactory,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen({ preserveSent: true });
  await connectPromise;

  expect(transportFactory).toHaveBeenCalledWith({ url: "ws://test", headers: {} });
  const hello = JSON.parse(assertStr(mock.sent[0]));
  expect(hello.type).toBe("hello");
  expect(hello.auth).toEqual({ kind: "password", password: "shared-secret" });
});

test("rejects connect with the structured hello rejection", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_rejected_test",
    reconnect: { enabled: true, baseDelayMs: 1, maxDelayMs: 1 },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen({ skipServerInfo: true });
  mock.triggerMessage(
    JSON.stringify({
      type: "hello.rejected",
      reason: "incorrect_password",
      accepts: ["password"],
      message: "Incorrect password",
    }),
  );
  mock.triggerClose({ code: 4401, reason: "Incorrect password" });

  await expect(connectPromise).rejects.toMatchObject({
    name: "DaemonHelloRejectedError",
    reason: "incorrect_password",
  });
  expect(connection.helloRejection).toMatchObject({
    reason: "incorrect_password",
    accepts: ["password"],
  });
});

// A relay connection must not put the password anywhere the relay can read. The subprotocol and
// the Authorization header are plaintext handshake fields the relay sees; the password belongs in
// the first session frame, which the relay transport encrypts.
test("sends the relay password in the encrypted hello auth, not the handshake", async () => {
  vi.resetModules();
  vi.doMock("./daemon-connection-relay-e2ee-transport", () => ({
    createRelayE2eeTransportFactory:
      (args: { baseFactory: (input: unknown) => unknown }) => (input: unknown) =>
        args.baseFactory(input),
  }));
  const { DaemonConnection: RelayDaemonConnection } = await import("./daemon-connection");

  const mock = createMockTransport();
  const transportFactory = vi.fn(() => mock.transport);
  const relayUrl = buildRelayWebSocketUrl({
    endpoint: "relay.example:443",
    useTls: true,
    serverId: "srv_test",
    role: "client",
  });

  const connection = new RelayDaemonConnection({
    url: relayUrl,
    connectionId: "clsk_unit_test",
    password: "shared-secret",
    reconnect: { enabled: false },
    transportFactory,
    e2ee: { enabled: true, daemonPublicKeyB64: "not-a-real-key" },
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen({ preserveSent: true });
  await connectPromise;

  // Nothing in the handshake carries the password: no header, no subprotocol.
  expect(transportFactory).toHaveBeenCalledWith({ url: relayUrl, headers: {} });

  // The password is the first thing sent, inside the hello the relay transport encrypts.
  const frames = mock.sent.map((frame) => JSON.parse(assertStr(frame)));
  expect(frames).toHaveLength(1);
  expect(frames[0]?.type).toBe("hello");
  expect(frames[0]?.auth).toEqual({ kind: "password", password: "shared-secret" });
  expect(JSON.stringify(transportFactory.mock.calls)).not.toContain("shared-secret");

  vi.doUnmock("./daemon-connection-relay-e2ee-transport");
  vi.resetModules();
});

test("sends new-agent run options when creating schedules", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const createPromise = connection.schedules.scheduleCreate({
    requestId: "request-1",
    prompt: "Run the task",
    cadence: { type: "cron", expression: "* * * * *" },
    target: {
      type: "new-agent",
      config: {
        provider: "claude",
        cwd: "/tmp/project",
        thinkingOptionId: "think-hard",
        archiveOnFinish: false,
        isolation: "worktree",
      },
    },
  });

  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual({
    type: "schedule.create.request",
    requestId: "request-1",
    prompt: "Run the task",
    cadence: { type: "cron", expression: "* * * * *" },
    target: {
      type: "new-agent",
      config: {
        provider: "claude",
        cwd: "/tmp/project",
        thinkingOptionId: "think-hard",
        archiveOnFinish: false,
        isolation: "worktree",
      },
    },
  });

  respondToScheduleRequest(mock, request);
  await expect(createPromise).resolves.toEqual({
    requestId: "request-1",
    schedule: null,
    error: null,
  });
});

test("sends new-agent run options when updating schedules", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const updatePromise = connection.schedules.scheduleUpdate({
    expectedRevision: "read-revision",
    id: "schedule-1",
    requestId: "request-1",
    newAgentConfig: {
      thinkingOptionId: "think-hard",
      archiveOnFinish: false,
      isolation: "worktree",
    },
  });

  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual({
    type: "schedule.update.request",
    expectedRevision: "read-revision",
    requestId: "request-1",
    scheduleId: "schedule-1",
    newAgentConfig: {
      thinkingOptionId: "think-hard",
      archiveOnFinish: false,
      isolation: "worktree",
    },
  });

  respondToScheduleRequest(mock, request);
  await expect(updatePromise).resolves.toEqual({
    requestId: "request-1",
    schedule: null,
    error: null,
  });
});

test("does not reconnect after close when ensureConnected is called", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;
  expect(connection.getConnectionState().status).toBe("connected");

  await connection.close();
  expect(connection.getConnectionState().status).toBe("disposed");

  connection.ensureConnected();
  expect(connection.getConnectionState().status).toBe("disposed");
});

test("ensureConnected reconnects immediately without leaving the scheduled retry armed", async () => {
  useHeartbeatClock();
  try {
    const first = createMockTransport();
    const second = createMockTransport();
    const third = createMockTransport();
    const transports = [first, second, third];
    let transportIndex = 0;
    const connection = new DaemonConnection({
      url: "ws://test",
      connectionId: "clsk_immediate_reconnect",
      reconnect: { enabled: true, baseDelayMs: 1_500, maxDelayMs: 1_500 },
      transportFactory: () => {
        const transport = transports[transportIndex];
        if (!transport) throw new Error("unexpected extra reconnect");
        transportIndex += 1;
        return transport.transport;
      },
    });
    connections.push(connection);

    const initialConnect = connection.connect();
    first.triggerOpen();
    await initialConnect;
    first.transport.send = () => {}; // Lose the recovery ping before the close arrives.
    connection.ensureConnected({ verifyLiveness: true });
    first.triggerClose({ code: 1001, reason: "app resumed" });
    expect(connection.getConnectionState().status).toBe("disconnected");

    expect(connection.hasScheduledReconnect).toBe(true);
    connection.ensureConnected();
    expect(connection.hasScheduledReconnect).toBe(false);
    expect(connection.getConnectionState().status).toBe("connecting");
    expect(transportIndex).toBe(2);

    second.triggerOpen();
    expect(connection.getConnectionState().status).toBe("connected");
    // Neither the old resume deadline nor the scheduled retry may tear down the replacement.
    await vi.advanceTimersByTimeAsync(10_001);

    expect(connection.getConnectionState().status).toBe("connected");
    expect(transportIndex).toBe(2);
  } finally {
    vi.useRealTimers();
  }
});

test("disabling reconnect cancels a pending retry until explicitly resumed", async () => {
  useHeartbeatClock();
  try {
    const first = createMockTransport();
    const second = createMockTransport();
    const transports = [first, second];
    let transportIndex = 0;
    const connection = new DaemonConnection({
      url: "ws://test",
      connectionId: "clsk_paused_reconnect",
      reconnect: { enabled: true, baseDelayMs: 1_500, maxDelayMs: 1_500 },
      transportFactory: () => {
        const transport = transports[transportIndex];
        if (!transport) throw new Error("unexpected extra reconnect");
        transportIndex += 1;
        return transport.transport;
      },
    });
    connections.push(connection);

    const initialConnect = connection.connect();
    first.triggerOpen();
    await initialConnect;
    first.triggerClose({ code: 1001, reason: "app backgrounded" });

    expect(connection.hasScheduledReconnect).toBe(true);
    connection.setReconnectEnabled(false);
    expect(connection.hasScheduledReconnect).toBe(false);
    await vi.advanceTimersByTimeAsync(1_500);
    expect(connection.getConnectionState().status).toBe("disconnected");
    expect(transportIndex).toBe(1);

    connection.setReconnectEnabled(true);
    connection.ensureConnected();
    expect(connection.getConnectionState().status).toBe("connecting");
    expect(transportIndex).toBe(2);
  } finally {
    vi.useRealTimers();
  }
});

test("keeps the transport connected when a session RPC ping times out", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;
  expect(connection.getConnectionState().status).toBe("connected");

  await expect(connection.ping({ timeoutMs: 1 })).rejects.toThrow("Timeout waiting for message");

  expect(connection.getConnectionState().status).toBe("connected");
});

test("registers device policy only after the daemon acknowledges it and surfaces rejection", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_push_registration",
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);
  const connected = connection.connect();
  mock.triggerOpen();
  await connected;
  const preferences = {
    enabled: true,
    hidePreviews: true,
    events: {
      agentPermission: true,
      agentError: true,
      agentFinished: false,
      terminalNeedsInput: true,
      terminalFinished: false,
    },
  };
  const registration = connection.registerPushToken("subscription", preferences, "zh-CN");
  const rejected = expect(registration).rejects.toMatchObject({
    requestType: "push.register.request",
    detail: "invalid subscription",
  });
  const request = parseSentFrame(mock.sent.at(-1));
  expect(request).toEqual({
    type: "push.register.request",
    requestId: expect.any(String),
    token: "subscription",
    preferences,
    locale: "zh-CN",
  });
  mock.triggerMessage(
    wrapSessionMessage({
      type: "push.register.response",
      payload: { requestId: request.requestId, error: "invalid subscription" },
    }),
  );
  await rejected;
});

test.each([null, "revocation refused"])(
  "handles a push revocation acknowledgement (%s)",
  async (error) => {
    const mock = createMockTransport();
    const connection = new DaemonConnection({
      url: "ws://test",
      connectionId: "clsk_push_revocation",
      reconnect: { enabled: false },
      transportFactory: () => mock.transport,
    });
    connections.push(connection);
    const connectPromise = connection.connect();
    mock.triggerOpen();
    await connectPromise;

    const revocation = connection.unregisterPushToken("ExponentPushToken[test-device]");
    let acknowledged: Promise<void>;
    if (error)
      acknowledged = expect(revocation).rejects.toMatchObject({
        requestType: "push.unregister.request",
        detail: error,
      });
    else acknowledged = expect(revocation).resolves.toBeUndefined();
    const request = parseSentFrame(mock.sent.at(-1));
    expect(request).toMatchObject({
      type: "push.unregister.request",
      token: "ExponentPushToken[test-device]",
    });
    mock.triggerMessage(
      wrapSessionMessage({
        type: "push.unregister.response",
        payload: { requestId: request.requestId, error },
      }),
    );

    await acknowledged;
  },
);

test("bounds the wait for push token revocation", async () => {
  useHeartbeatClock();
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_push_revocation_timeout",
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);
  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const revocation = connection.unregisterPushToken("ExponentPushToken[test-device]");
  const rejection = expect(revocation).rejects.toThrow("Timeout waiting for message (2000ms)");
  await vi.advanceTimersByTimeAsync(1_999);
  expect(connection.getConnectionState().status).toBe("connected");

  await vi.advanceTimersByTimeAsync(1);
  await rejection;
  expect(connection.getConnectionState().status).toBe("connected");
});

test("defaults session RPC waiters to sixty seconds", async () => {
  useHeartbeatClock();
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.agent.fetchAgent({
    agentId: "agent-1",
    requestId: "req-agent-1",
  });
  let settled = false;
  void responsePromise.then(
    () => {
      settled = true;
      return undefined;
    },
    () => {
      settled = true;
      return undefined;
    },
  );

  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "agent.get.request",
    requestId: "req-agent-1",
    agentId: "agent-1",
  });

  await vi.advanceTimersByTimeAsync(59_999);
  expect(settled).toBe(false);

  await vi.advanceTimersByTimeAsync(1);
  await expect(responsePromise).rejects.toThrow("Timeout waiting for message (60000ms)");
});

test("correlates workspace Undo without letting a stale response settle it", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "undo-test",
    logger: createMockLogger(),
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);
  const connected = connection.connect();
  mock.triggerOpen();
  await connected;
  const undo = connection.workspaceGit.undoWorkspaceArchive("workspace-1", "archive-1", "undo-1");
  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "workspace.archive.undo.request",
    archiveRequestId: "archive-1",
    workspaceId: "workspace-1",
    requestId: "undo-1",
  });
  mock.triggerMessage(
    wrapSessionMessage({
      type: "workspace.archive.undo.response",
      payload: { workspaceId: "workspace-1", requestId: "stale", accepted: false, error: "stale" },
    }),
  );
  mock.triggerMessage(
    wrapSessionMessage({
      type: "workspace.archive.undo.response",
      payload: { workspaceId: "workspace-1", requestId: "undo-1", accepted: true, error: null },
    }),
  );
  await expect(undo).resolves.toEqual({
    workspaceId: "workspace-1",
    requestId: "undo-1",
    accepted: true,
    error: null,
  });
});

test("never queues reviewed commits while the host is connecting", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger: createMockLogger(),
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);
  const connecting = connection.connect();
  const review = "a".repeat(64);
  const git = connection.workspaceGit;
  const commits = Promise.allSettled([
    git.archiveWorkspace("workspace-1", "archive-1", { review }),
    git.removeProject("project-1", "remove-1", review),
  ]);
  mock.triggerOpen();
  await connecting;
  expect(
    mock.sent.map(parseSentFrame).filter((frame) => String(frame.type).endsWith(".commit.request")),
  ).toEqual([]);
  expect((await commits).map((result) => result.status)).toEqual(["rejected", "rejected"]);
});
test("waits five minutes for an archive, which outlives the default session RPC timeout", async () => {
  useHeartbeatClock();
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.workspaceGit.archiveWorkspace("workspace-1", "req-archive-1");
  let settled = false;
  void responsePromise.then(
    () => {
      settled = true;
      return undefined;
    },
    () => {
      settled = true;
      return undefined;
    },
  );

  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "workspace.archive.request",
    requestId: "req-archive-1",
    workspaceId: "workspace-1",
  });

  await vi.advanceTimersByTimeAsync(59_999);
  expect(settled).toBe(false);

  await vi.advanceTimersByTimeAsync(240_000);
  expect(settled).toBe(false);

  await vi.advanceTimersByTimeAsync(1);
  await expect(responsePromise).rejects.toThrow("Timeout waiting for message (300000ms)");
});

test("honors explicit fetchAgent timeout below the session RPC default", async () => {
  useHeartbeatClock();
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.agent.fetchAgent({
    agentId: "agent-1",
    requestId: "req-agent-1",
    timeout: 5_000,
  });
  let settled = false;
  void responsePromise.then(
    () => {
      settled = true;
      return undefined;
    },
    () => {
      settled = true;
      return undefined;
    },
  );

  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "agent.get.request",
    requestId: "req-agent-1",
    agentId: "agent-1",
  });

  await vi.advanceTimersByTimeAsync(4_999);
  expect(settled).toBe(false);

  await vi.advanceTimersByTimeAsync(1);
  await expect(responsePromise).rejects.toThrow("Timeout waiting for message (5000ms)");
});

test("honors explicit fetchAgentTimeline timeout below the session RPC default", async () => {
  useHeartbeatClock();
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.agent.fetchAgentTimeline("agent-1", {
    requestId: "req-timeline-1",
    direction: "tail",
    limit: 0,
    projection: "projected",
    timeout: 2_000,
  });
  let settled = false;
  void responsePromise.then(
    () => {
      settled = true;
      return undefined;
    },
    () => {
      settled = true;
      return undefined;
    },
  );

  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "agent.timeline.get.request",
    requestId: "req-timeline-1",
    agentId: "agent-1",
    direction: "tail",
    limit: 0,
    projection: "projected",
  });

  await vi.advanceTimersByTimeAsync(1_999);
  expect(settled).toBe(false);

  await vi.advanceTimersByTimeAsync(1);
  await expect(responsePromise).rejects.toThrow("Timeout waiting for message (2000ms)");
});

test("lists the full agent prompt index", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.agent.listAgentTimelinePrompts("agent-1", {
    requestId: "req-prompts-1",
  });

  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "agent.timeline.list_prompts.request",
    requestId: "req-prompts-1",
    agentId: "agent-1",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.timeline.list_prompts.response",
      payload: {
        requestId: "req-prompts-1",
        agentId: "agent-1",
        epoch: "epoch-1",
        prompts: [{ seq: 1, timestamp: "2026-01-01T00:00:00.000Z", preview: "First prompt" }],
        error: null,
      },
    }),
  );

  await expect(responsePromise).resolves.toMatchObject({
    epoch: "epoch-1",
    prompts: [{ seq: 1, preview: "First prompt" }],
  });
});

test("honors explicit fetchAgents timeout below the session RPC default", async () => {
  useHeartbeatClock();
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.agent.fetchAgents({
    requestId: "req-agents-1",
    scope: "active",
    timeout: 1_200,
  });
  let settled = false;
  void responsePromise.then(
    () => {
      settled = true;
      return undefined;
    },
    () => {
      settled = true;
      return undefined;
    },
  );

  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "agent.list.request",
    requestId: "req-agents-1",
    scope: "active",
  });

  await vi.advanceTimersByTimeAsync(1_199);
  expect(settled).toBe(false);

  await vi.advanceTimersByTimeAsync(1);
  await expect(responsePromise).rejects.toThrow("Timeout waiting for message (1200ms)");
});

test("honors explicit shutdownServer timeout below the session RPC default", async () => {
  useHeartbeatClock();
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.shutdownServer({
    requestId: "req-shutdown-1",
    timeout: 1_500,
  });
  let settled = false;
  void responsePromise.then(
    () => {
      settled = true;
      return undefined;
    },
    () => {
      settled = true;
      return undefined;
    },
  );

  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "daemon.shutdown.request",
    requestId: "req-shutdown-1",
  });

  await vi.advanceTimersByTimeAsync(1_499);
  expect(settled).toBe(false);

  await vi.advanceTimersByTimeAsync(1);
  await expect(responsePromise).rejects.toThrow("Timeout waiting for message (1500ms)");
});

test("honors explicit getDaemonStatus timeout below the session RPC default", async () => {
  useHeartbeatClock();
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.getDaemonStatus({
    requestId: "req-daemon-status-1",
    timeout: 1_500,
  });
  let settled = false;
  void responsePromise.then(
    () => {
      settled = true;
      return undefined;
    },
    () => {
      settled = true;
      return undefined;
    },
  );

  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "daemon.get_status.request",
    requestId: "req-daemon-status-1",
  });

  await vi.advanceTimersByTimeAsync(1_499);
  expect(settled).toBe(false);

  await vi.advanceTimersByTimeAsync(1);
  await expect(responsePromise).rejects.toThrow("Timeout waiting for message (1500ms)");
});

test("honors explicit getDaemonPairingOffer timeout below the session RPC default", async () => {
  useHeartbeatClock();
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.getDaemonPairingOffer({
    requestId: "req-pairing-offer-1",
    timeout: 1_500,
  });
  let settled = false;
  void responsePromise.then(
    () => {
      settled = true;
      return undefined;
    },
    () => {
      settled = true;
      return undefined;
    },
  );

  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "daemon.get_pairing_offer.request",
    requestId: "req-pairing-offer-1",
  });

  await vi.advanceTimersByTimeAsync(1_499);
  expect(settled).toBe(false);

  await vi.advanceTimersByTimeAsync(1);
  await expect(responsePromise).rejects.toThrow("Timeout waiting for message (1500ms)");
});

test("keeps waitForAgentUpsert initial fetch inside the requested deadline", async () => {
  useHeartbeatClock();
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const waitPromise = connection.agent.waitForAgentUpsert("agent-1", () => false, 5_000);
  let settled = false;
  void waitPromise.then(
    () => {
      settled = true;
      return undefined;
    },
    () => {
      settled = true;
      return undefined;
    },
  );

  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "agent.get.request",
    requestId: expect.any(String),
    agentId: "agent-1",
  });

  await vi.advanceTimersByTimeAsync(4_999);
  expect(settled).toBe(false);

  await vi.advanceTimersByTimeAsync(1);
  await expect(waitPromise).rejects.toThrow("Timed out waiting for agent agent-1");
});

test("keeps default connect timeout shorter than session RPC waiters", async () => {
  useHeartbeatClock();
  try {
    const logger = createMockLogger();
    const mock = createMockTransport();

    const connection = new DaemonConnection({
      url: "ws://test",
      connectionId: "clsk_unit_test",
      logger,
      reconnect: { enabled: false },
      transportFactory: () => mock.transport,
    });
    connections.push(connection);

    let settled = false;
    const pendingConnect = connection.connect().then(
      () => {
        settled = true;
        return { ok: true as const };
      },
      (error) => {
        settled = true;
        return { ok: false as const, error };
      },
    );

    await vi.advanceTimersByTimeAsync(14_999);
    expect(settled).toBe(false);
    expect(connection.getConnectionState().status).toBe("connecting");

    await vi.advanceTimersByTimeAsync(1);
    const result = await pendingConnect;
    expect(result.ok).toBe(false);
    if (!result.ok) {
      expect(result.error).toBeInstanceOf(Error);
      if (result.error instanceof Error) {
        expect(result.error.message).toContain("Connection timed out");
      }
    }
    expect(connection.getConnectionState().status).toBe("disconnected");
  } finally {
    vi.useRealTimers();
  }
});

test("checks a half-open socket on resume without waiting for the next heartbeat", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonGoesSilent();
  await session.connect();
  await session.advance(1_000);
  vi.setSystemTime(Date.now() + 12 * 60 * 60 * 1000);

  session.resume();
  session.resume();
  expect(session.pingTimestamps()).toEqual(["1s"]);
  await session.advance(10_000);
  expect(session.teardownCount()).toBe(1);
  expect(session.state().status).toBe("disconnected");
});

test("gives a fresh ping time to answer when the pre-sleep heartbeat is about to expire", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonGoesSilent();
  await session.connect();
  await session.advance(49_999);
  session.daemonAnswersPingsAfter("5.5s");
  session.resume();
  await session.advance(10_000);

  expect(session.state()).toEqual({ status: "connected" });
  expect(session.teardownCount()).toBe(0);
});

test("checks again instead of disconnecting when the resume probe itself slept", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonGoesSilent();
  await session.connect();
  await session.advance(1_000);
  session.resume();
  vi.setSystemTime(Date.now() + 60 * 60 * 1000);
  session.daemonAnswersPingsAfter("2s");
  await session.advance(12_000);
  expect(session.state()).toEqual({ status: "connected" });
  expect(session.teardownCount()).toBe(0);
});

test("stays online through ten minutes of pongs that arrive five seconds late", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonAnswersPingsAfter("5.5s");

  await session.connect();
  await session.advance(10 * 60 * 1000);

  expect(session.state()).toEqual({ status: "connected" });
  expect(session.teardownCount()).toBe(0);
  expect(session.lastError()).toBeNull();
  expect(session.pingTimestamps().length).toBeGreaterThan(0);
  expect(session.lastLivenessRttMs()).toBe(5500);
});

test("tears down and reports a liveness timeout after the daemon goes silent for two cycles", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonGoesSilent();

  await session.connect();
  await session.advance(51_000);

  expect(session.state()).toEqual({
    status: "disconnected",
    reason: "Liveness check timed out (15000ms)",
  });
  expect(session.teardownCount()).toBe(1);
});

test("a liveness miss inside the wall-clock silence deadline never tears the connection down", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonGoesSilent();

  await session.connect();

  // First genuine heartbeat miss lands at t=25s, less than LIVENESS_DEADLINE_MS
  // after the last inbound traffic (server_info at t=0). Mobile browsers freeze
  // JS timers and fire the backlog as a burst on resume; teardown must depend on
  // how long the socket has actually been silent, not on how many misses fired.
  await session.advance(25_000);
  expect(session.state()).toEqual({ status: "connected" });
  expect(session.teardownCount()).toBe(0);

  // Silence crosses the deadline; the next heartbeat timeout tears it down.
  await session.advance(25_000);
  expect(session.state()).toEqual({
    status: "disconnected",
    reason: "Liveness check timed out (15000ms)",
  });
  expect(session.teardownCount()).toBe(1);
});

test("survives a single missed pong when answers resume", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonWithholdsNextPongThenAnswersFast();

  await session.connect();
  await session.advance(40_000);

  expect(session.state()).toEqual({ status: "connected" });
  expect(session.teardownCount()).toBe(0);
});

test("keeps the connection proven online from heartbeats alone when no other traffic flows", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonAnswersPingsAfter("fast");

  await session.connect();
  await session.advance(35_000);

  expect(session.state()).toEqual({ status: "connected" });
  expect(session.pingTimestamps()).toEqual(["10s", "20s", "30s"]);
});

test("starts pinging one interval after connecting and holds the cadence", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonAnswersPingsAfter("fast");

  await session.connect();
  await session.advance(9_999);
  expect(session.pingTimestamps()).toEqual([]);

  await session.advance(20_001);
  expect(session.pingTimestamps()).toEqual(["10s", "20s", "30s"]);
});

test("stops pinging once the connection is gone", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonAnswersPingsAfter("fast");

  await session.connect();
  await session.advance(10_000);
  session.daemonClosesWith("daemon shutting down");
  await session.advance(30_000);

  expect(session.pingTimestamps()).toEqual(["10s"]);
});

test("sends only one ping while a slow pong is still outstanding", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonAnswersPingsAfter("15.1s");

  await session.connect();
  await session.advance(20_000);

  expect(session.pingTimestamps()).toEqual(["10s"]);
});

test("reports the round-trip time of the last successful heartbeat", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonAnswersPingsAfter("2.3s");

  await session.connect();
  await session.advance(12_300);

  expect(session.lastLivenessRttMs()).toBe(2300);
});

test("treats a pong just under the timeout as alive and just over as a miss", async () => {
  useHeartbeatClock();
  const alive = new DaemonConnectionSession();
  alive.daemonAnswersPingsAfter("14.9s");

  await alive.connect();
  await alive.advance(24_900);

  expect(alive.state()).toEqual({ status: "connected" });

  const missed = new DaemonConnectionSession();
  missed.daemonAnswersPingsAfter("15.1s");

  await missed.connect();
  await missed.advance(25_000);

  expect(missed.state()).toEqual({ status: "connected" });
  expect(missed.lastLivenessRttMs()).toBeNull();
});

test("goes red with the daemon's reason when the connection is closed", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();

  await session.connect();
  session.daemonClosesWith("Control unresponsive");

  expect(session.state()).toEqual({
    status: "disconnected",
    reason: "Control unresponsive",
  });
  expect(session.lastError()).toBe("Control unresponsive");
  expect(session.closesFromConnection()).toEqual([]);
});

test("two candidate latency timeouts do not tear down the live connection", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonGoesSilent();

  await session.connect();
  const firstMeasurement = session.measureLatency({ timeoutMs: 1000 });
  const firstMeasurementError = firstMeasurement.then(
    () => null,
    (error) => error,
  );
  await session.advance(1000);

  await expect(firstMeasurementError).resolves.toEqual(
    expect.objectContaining({
      message: "Latency measurement timed out (1000ms)",
    }),
  );

  const secondMeasurement = session.measureLatency({ timeoutMs: 1000 });
  const secondMeasurementError = secondMeasurement.then(
    () => null,
    (error) => error,
  );
  await session.advance(1000);

  await expect(secondMeasurementError).resolves.toEqual(
    expect.objectContaining({
      message: "Latency measurement timed out (1000ms)",
    }),
  );
  expect(session.state()).toEqual({ status: "connected" });
  expect(session.teardownCount()).toBe(0);
  expect(session.pingTimestamps()).toEqual(["0s", "1s"]);
});

test("a candidate measurement that times out under a heartbeat tick does not count toward teardown", async () => {
  useHeartbeatClock();
  const session = new DaemonConnectionSession();
  session.daemonGoesSilent();

  await session.connect();

  // A candidate measurement is still in flight when the +10s heartbeat tick lands,
  // so the heartbeat shares the in-flight ping. Let the measurement time out.
  await session.advance(9_000);
  const measurement = session.measureLatency({ timeoutMs: 5_000 });
  const measurementError = measurement.then(
    () => null,
    (error) => error,
  );
  await session.advance(5_500);
  await expect(measurementError).resolves.toEqual(
    expect.objectContaining({ message: "Latency measurement timed out (5000ms)" }),
  );

  // The measurement timeout must not have been recorded as a liveness failure: a
  // single genuine heartbeat miss after it must still leave the connection up.
  await session.advance(25_000);

  expect(session.state()).toEqual({ status: "connected" });
  expect(session.teardownCount()).toBe(0);
});

test("file context action RPCs correlate success and error responses", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_context_actions",
    logger: createMockLogger(),
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const createPromise = connection.workspaceGit.createFileEntry({
    cwd: "/tmp/project",
    parentPath: "src",
    name: "new.ts",
    kind: "file",
  });
  const createRequest = parseSentFrame(mock.sent.at(-1));
  expect(createRequest).toEqual({
    type: "fs.entry.create.request",
    cwd: "/tmp/project",
    parentPath: "src",
    name: "new.ts",
    kind: "file",
    requestId: expect.any(String),
  });
  mock.triggerMessage(
    wrapSessionMessage({
      type: "fs.entry.create.response",
      payload: {
        cwd: "/tmp/project",
        parentPath: "src",
        path: "src/new.ts",
        success: true,
        error: null,
        requestId: createRequest.requestId,
      },
    }),
  );
  await expect(createPromise).resolves.toMatchObject({
    path: "src/new.ts",
    success: true,
    error: null,
  });

  const renamePromise = connection.workspaceGit.renameFileEntry({
    cwd: "/tmp/project",
    path: "src/new.ts",
    name: "existing.ts",
  });
  const renameRequest = parseSentFrame(mock.sent.at(-1));
  expect(renameRequest).toMatchObject({
    type: "fs.entry.rename.request",
    cwd: "/tmp/project",
    path: "src/new.ts",
    name: "existing.ts",
  });
  mock.triggerMessage(
    wrapSessionMessage({
      type: "fs.entry.rename.response",
      payload: {
        cwd: "/tmp/project",
        path: "src/new.ts",
        renamedPath: null,
        success: false,
        error: '"existing.ts" already exists',
        requestId: renameRequest.requestId,
      },
    }),
  );
  await expect(renamePromise).resolves.toMatchObject({
    renamedPath: null,
    success: false,
    error: '"existing.ts" already exists',
  });

  const duplicatePromise = connection.workspaceGit.duplicateFileEntry({
    cwd: "/tmp/project",
    path: "src/new.ts",
  });
  const duplicateRequest = parseSentFrame(mock.sent.at(-1));
  expect(duplicateRequest).toMatchObject({
    type: "fs.entry.duplicate.request",
    cwd: "/tmp/project",
    path: "src/new.ts",
  });
  mock.triggerMessage(
    wrapSessionMessage({
      type: "fs.entry.duplicate.response",
      payload: {
        cwd: "/tmp/project",
        path: "src/new.ts",
        duplicatedPath: "src/new copy.ts",
        success: true,
        error: null,
        requestId: duplicateRequest.requestId,
      },
    }),
  );
  await expect(duplicatePromise).resolves.toMatchObject({
    duplicatedPath: "src/new copy.ts",
    success: true,
    error: null,
  });

  const deletePromise = connection.workspaceGit.deleteFileEntry({
    cwd: "/tmp/project",
    path: "src/new.ts",
  });
  const deleteRequest = parseSentFrame(mock.sent.at(-1));
  expect(deleteRequest).toMatchObject({
    type: "fs.entry.delete.request",
    cwd: "/tmp/project",
    path: "src/new.ts",
  });
  mock.triggerMessage(
    wrapSessionMessage({
      type: "fs.entry.delete.response",
      payload: {
        cwd: "/tmp/project",
        path: "src/new.ts",
        success: true,
        error: null,
        requestId: deleteRequest.requestId,
      },
    }),
  );
  await expect(deletePromise).resolves.toMatchObject({ success: true, error: null });

  const discardPromise = connection.workspaceGit.checkoutDiscardChanges("/tmp/project", {
    paths: ["src"],
  });
  const discardRequest = parseSentFrame(mock.sent.at(-1));
  expect(discardRequest).toMatchObject({
    type: "checkout.discard_changes.request",
    cwd: "/tmp/project",
    paths: ["src"],
  });
  mock.triggerMessage(
    wrapSessionMessage({
      type: "checkout.discard_changes.response",
      payload: {
        cwd: "/tmp/project",
        success: false,
        error: { code: "NOT_GIT_REPO", message: "Not a git repository" },
        requestId: discardRequest.requestId,
      },
    }),
  );
  await expect(discardPromise).resolves.toMatchObject({
    success: false,
    error: { code: "NOT_GIT_REPO", message: "Not a git repository" },
  });
});

test("a connection loss rejects an in-flight file context action", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_context_disconnect",
    logger: createMockLogger(),
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const pending = connection.workspaceGit.deleteFileEntry({
    cwd: "/tmp/project",
    path: "src/file.ts",
  });
  mock.triggerClose({ code: 1006, reason: "network lost" });

  await expect(pending).rejects.toThrow(/network lost|disconnected|closed/i);
});

test("listDirectory sends a list file explorer request and returns directory entries", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.workspaceGit.listDirectory("/tmp/project", "src", "req-list");

  expect(JSON.parse(assertStr(mock.sent[0]))).toEqual({
    type: "session",
    message: {
      type: "file.explorer.request",
      cwd: "/tmp/project",
      path: "src",
      mode: "list",
      requestId: "req-list",
    },
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "file.explorer.response",
      payload: {
        cwd: "/tmp/project",
        path: "src",
        mode: "list",
        directory: {
          path: "src",
          entries: [
            {
              name: "index.ts",
              path: "src/index.ts",
              kind: "file",
              size: 12,
              modifiedAt: "2026-05-02T00:00:00.000Z",
            },
          ],
        },
        file: null,
        error: null,
        requestId: "req-list",
      },
    }),
  );

  await expect(responsePromise).resolves.toEqual({
    path: "src",
    entries: [
      {
        name: "index.ts",
        path: "src/index.ts",
        kind: "file",
        size: 12,
        modifiedAt: "2026-05-02T00:00:00.000Z",
      },
    ],
  });
});

test("readFile hides legacy base64 behind bytes", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.workspaceGit.readFile("/tmp/project", "logo.png", "req-file");

  expect(JSON.parse(assertStr(mock.sent[0]))).toEqual({
    type: "session",
    message: {
      type: "file.explorer.request",
      cwd: "/tmp/project",
      path: "logo.png",
      mode: "file",
      acceptBinary: true,
      readWindow: true,
      requestId: "req-file",
    },
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "file.explorer.response",
      payload: {
        cwd: "/tmp/project",
        path: "logo.png",
        mode: "file",
        directory: null,
        file: {
          path: "logo.png",
          kind: "image",
          encoding: "base64",
          content: "aGVsbG8=",
          mimeType: "image/png",
          size: 5,
          modifiedAt: "2026-05-02T00:00:00.000Z",
        },
        error: null,
        requestId: "req-file",
      },
    }),
  );

  const result = await responsePromise;
  expect(result).toMatchObject({
    mime: "image/png",
    size: 5,
    path: "logo.png",
    kind: "image",
    modifiedAt: "2026-05-02T00:00:00.000Z",
  });
  expect(new TextDecoder().decode(result.bytes)).toBe("hello");
});

test("readFile resolves from binary file frames when the daemon supports them", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.workspaceGit.readFile(
    "/tmp/project",
    "logo.png",
    "req-binary",
  );

  expect(JSON.parse(assertStr(mock.sent[0]))).toEqual({
    type: "session",
    message: {
      type: "file.explorer.request",
      cwd: "/tmp/project",
      path: "logo.png",
      mode: "file",
      acceptBinary: true,
      readWindow: true,
      requestId: "req-binary",
    },
  });

  mock.triggerMessage(
    encodeFileTransferFrame({
      opcode: FileTransferOpcode.FileBegin,
      requestId: "req-binary",
      metadata: {
        mime: "image/png",
        size: 5,
        encoding: "binary",
        revision:
          "5:1777680000000000000:2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824",
        modifiedAt: "2026-05-02T00:00:00.000Z",
      },
    }),
  );
  mock.triggerMessage(
    encodeFileTransferFrame({
      opcode: FileTransferOpcode.FileChunk,
      requestId: "req-binary",
      payload: new TextEncoder().encode("hello"),
    }),
  );
  mock.triggerMessage(
    encodeFileTransferFrame({
      opcode: FileTransferOpcode.FileEnd,
      requestId: "req-binary",
    }),
  );

  const result = await responsePromise;
  expect(result).toMatchObject({
    mime: "image/png",
    size: 5,
    path: "logo.png",
    kind: "image",
    modifiedAt: "2026-05-02T00:00:00.000Z",
  });
  expect(new TextDecoder().decode(result.bytes)).toBe("hello");
});

test("an interrupted upload restarts once with the same bytes on the new socket", async () => {
  const first = createMockTransport();
  const second = createMockTransport();
  let current = first;
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger: createMockLogger(),
    reconnect: { enabled: false },
    transportFactory: () => current.transport,
  });
  connections.push(connection);
  const connect = connection.connect();
  first.triggerOpen();
  await connect;
  const bytes = Uint8Array.of(0, 1, 2, 255, 5, 4, 3, 2, 1);
  const result = connection.workspaceGit.uploadFile({
    fileName: "binary.bin",
    mimeType: "application/octet-stream",
    bytes,
    chunkSize: 3,
  });
  const original = JSON.parse(assertStr(first.sent[0])).message.requestId;
  first.triggerClose();
  await vi.waitFor(() => expect(connection.isConnected).toBe(false));
  current = second;
  const reconnect = connection.connect();
  second.triggerOpen();
  await reconnect;
  await vi.waitFor(() => expect(second.sent).toHaveLength(6));
  const requestId = JSON.parse(assertStr(second.sent[0])).message.requestId;
  expect(requestId).not.toBe(original);
  const frames = second.sent.slice(1).map(assertUint8Array).map(decodeFileTransferFrame);
  expect(frames.map((frame) => frame?.requestId)).toEqual(Array(5).fill(requestId));
  expect(frames.slice(1, -1).flatMap((frame) => Array.from(frame?.payload ?? []))).toEqual([
    ...bytes,
  ]);
  second.triggerMessage(
    wrapSessionMessage({
      type: "file.upload.response",
      payload: {
        requestId,
        file: {
          type: "uploaded_file",
          id: "new",
          fileName: "binary.bin",
          mimeType: "application/octet-stream",
          size: bytes.length,
          path: "/uploads/binary.bin",
        },
        error: null,
      },
    }),
  );
  expect((await result).file?.id).toBe("new");
});

test("uploadFile sends metadata request and file bytes as binary chunks", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.workspaceGit.uploadFile({
    fileName: "notes.txt",
    mimeType: "text/plain",
    bytes: new TextEncoder().encode("hello world"),
    modifiedAt: "2026-05-02T00:00:00.000Z",
    requestId: "req-upload",
    chunkSize: 5,
  });

  expect(JSON.parse(assertStr(mock.sent[0]))).toEqual({
    type: "session",
    message: {
      type: "file.upload.request",
      fileName: "notes.txt",
      mimeType: "text/plain",
      size: 11,
      modifiedAt: "2026-05-02T00:00:00.000Z",
      requestId: "req-upload",
    },
  });
  expect(mock.sent.slice(1).map(assertUint8Array).map(decodeFileTransferFrame)).toEqual([
    {
      opcode: FileTransferOpcode.FileBegin,
      requestId: "req-upload",
      metadata: {
        mime: "text/plain",
        size: 11,
        encoding: "binary",
        modifiedAt: "2026-05-02T00:00:00.000Z",
        fileName: "notes.txt",
      },
      payload: new Uint8Array(),
    },
    {
      opcode: FileTransferOpcode.FileChunk,
      requestId: "req-upload",
      payload: new TextEncoder().encode("hello"),
    },
    {
      opcode: FileTransferOpcode.FileChunk,
      requestId: "req-upload",
      payload: new TextEncoder().encode(" worl"),
    },
    {
      opcode: FileTransferOpcode.FileChunk,
      requestId: "req-upload",
      payload: new TextEncoder().encode("d"),
    },
    {
      opcode: FileTransferOpcode.FileEnd,
      requestId: "req-upload",
      payload: new Uint8Array(),
    },
  ]);

  mock.triggerMessage(
    wrapSessionMessage({
      type: "file.upload.response",
      payload: {
        requestId: "req-upload",
        file: {
          type: "uploaded_file",
          id: "upload_req-upload",
          fileName: "notes.txt",
          mimeType: "text/plain",
          size: 11,
          path: "/tmp/byspace-uploads/upload_req-upload/notes.txt",
        },
        error: null,
      },
    }),
  );

  await expect(responsePromise).resolves.toEqual({
    requestId: "req-upload",
    file: {
      type: "uploaded_file",
      id: "upload_req-upload",
      fileName: "notes.txt",
      mimeType: "text/plain",
      size: 11,
      path: "/tmp/byspace-uploads/upload_req-upload/notes.txt",
    },
    error: null,
  });
});

test("normalizes workspace_setup_progress into a workspace-scoped daemon event", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const events: Array<Parameters<Parameters<typeof connection.subscribe>[0]>[0]> = [];
  connection.subscribe((event) => {
    events.push(event);
  });

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  mock.triggerMessage(
    wrapSessionMessage({
      type: "workspace_setup_progress",
      payload: {
        workspaceId: "ws-feature-a",
        status: "running",
        detail: {
          type: "worktree_setup",
          worktreePath: "/tmp/project/.byspace/worktrees/feature-a",
          branchName: "feature-a",
          log: "phase-one\n",
          commands: [
            {
              index: 1,
              command: "npm install",
              cwd: "/tmp/project/.byspace/worktrees/feature-a",
              log: "phase-one\n",
              status: "running",
              exitCode: null,
            },
          ],
        },
        error: null,
      },
    }),
  );

  expect(events).toContainEqual({
    type: "workspace_setup_progress",
    workspaceId: "ws-feature-a",
    payload: {
      workspaceId: "ws-feature-a",
      status: "running",
      detail: {
        type: "worktree_setup",
        worktreePath: "/tmp/project/.byspace/worktrees/feature-a",
        branchName: "feature-a",
        log: "phase-one\n",
        commands: [
          {
            index: 1,
            command: "npm install",
            cwd: "/tmp/project/.byspace/worktrees/feature-a",
            log: "phase-one\n",
            status: "running",
            exitCode: null,
          },
        ],
      },
      error: null,
    },
  });
});

test("sends agent.create.request with workspace and caller identity", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const createPromise = connection.agent.createAgent({
    idempotencyKey: "one-creation",
    provider: "codex",
    cwd: "/tmp/project/.byspace/worktrees/feature-a",
    workspaceId: "ws-feature-a",
    callerAgentId: "parent-agent",
    title: "Compat agent",
    modeId: "default",
  });

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual(
    expect.objectContaining({
      type: "agent.create.request",
      idempotencyKey: "one-creation",
      workspaceId: "ws-feature-a",
      callerAgentId: "parent-agent",
    }),
  );

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.create.response",
      payload: {
        status: "agent_create_failed",
        requestId: request.requestId,
        error: "compat test sentinel",
      },
    }),
  );

  await expect(createPromise).rejects.toThrow("compat test sentinel");
});

test("sends worktree target and autoArchive in agent.create.request", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const createPromise = connection.agent.createAgent({
    provider: "codex",
    cwd: "/tmp/project",
    worktree: {
      mode: "branch-off",
      newBranch: "agent-lifecycle-dispatch",
      base: "main",
    },
    autoArchive: true,
  });

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual(
    expect.objectContaining({
      type: "agent.create.request",
      worktree: {
        mode: "branch-off",
        newBranch: "agent-lifecycle-dispatch",
        base: "main",
      },
      autoArchive: true,
    }),
  );

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.create.response",
      payload: {
        status: "agent_create_failed",
        requestId: request.requestId,
        error: "worktree auto archive sentinel",
      },
    }),
  );

  await expect(createPromise).rejects.toThrow("worktree auto archive sentinel");
});

test("preserves an empty initial prompt when agent.create.request has images", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const createPromise = connection.agent.createAgent({
    provider: "pi",
    cwd: "/tmp/project",
    initialPrompt: "",
    images: [{ data: "aGVsbG8=", mimeType: "image/png" }],
  });

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request.initialPrompt).toBe("");
  expect(request.images).toEqual([{ data: "aGVsbG8=", mimeType: "image/png" }]);

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.create.response",
      payload: {
        status: "agent_create_failed",
        requestId: request.requestId,
        error: "image-only test sentinel",
      },
    }),
  );
  await expect(createPromise).rejects.toThrow("image-only test sentinel");
});

test("sends structured attachments with agent.create.request", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const createPromise = connection.agent.createAgent({
    provider: "codex",
    cwd: "/tmp/project",
    initialPrompt: "Review this PR",
    attachments: [
      {
        type: "forge_change_request",
        mimeType: "application/byspace-forge-change-request",
        forge: "github",
        number: 123,
        title: "Fix race in worktree setup",
        url: "https://github.com/bytetrue/byspace/pull/123",
        baseRefName: "main",
        headRefName: "fix/worktree-race",
      },
      {
        type: "text",
        mimeType: "text/plain",
        contextKind: "future_context",
        title: "Future context",
        text: "Future client hint",
      },
    ],
  });

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request.attachments).toEqual([
    {
      type: "forge_change_request",
      mimeType: "application/byspace-forge-change-request",
      forge: "github",
      number: 123,
      title: "Fix race in worktree setup",
      url: "https://github.com/bytetrue/byspace/pull/123",
      baseRefName: "main",
      headRefName: "fix/worktree-race",
    },
    {
      type: "text",
      mimeType: "text/plain",
      title: "Future context",
      text: "Future client hint",
    },
  ]);

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.create.response",
      payload: {
        status: "agent_create_failed",
        requestId: request.requestId,
        error: "attachment test sentinel",
      },
    }),
  );

  await expect(createPromise).rejects.toThrow("attachment test sentinel");
});

test("sends structured first-agent context attachments with workspace.worktree.create.request", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const createPromise = connection.workspaceGit.createBySpaceWorktree({
    cwd: "/tmp/project",
    worktreeSlug: "review-pr-123",
    firstAgentContext: {
      attachments: [
        {
          type: "forge_change_request",
          mimeType: "application/byspace-forge-change-request",
          forge: "github",
          number: 123,
          title: "Fix race in worktree setup",
          url: "https://github.com/bytetrue/byspace/pull/123",
        },
        {
          type: "text",
          mimeType: "text/plain",
          contextKind: "future_context",
          title: "Future context",
          text: "Future client hint",
        },
      ],
    },
  });

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  const firstAgentContext = z
    .object({ attachments: z.array(z.unknown()) })
    .parse(request.firstAgentContext);
  expect(firstAgentContext.attachments).toEqual([
    {
      type: "forge_change_request",
      mimeType: "application/byspace-forge-change-request",
      forge: "github",
      number: 123,
      title: "Fix race in worktree setup",
      url: "https://github.com/bytetrue/byspace/pull/123",
    },
    {
      type: "text",
      mimeType: "text/plain",
      title: "Future context",
      text: "Future client hint",
    },
  ]);

  mock.triggerMessage(
    wrapSessionMessage({
      type: "workspace.worktree.create.response",
      payload: {
        requestId: request.requestId,
        workspace: null,
        error: "worktree attachment sentinel",
        setupTerminalId: null,
      },
    }),
  );

  await expect(createPromise).resolves.toEqual({
    requestId: request.requestId,
    workspace: null,
    error: "worktree attachment sentinel",
    setupTerminalId: null,
  });
});

test("keeps workspace worktree create request pairing and rejects it on connection loss", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_worktree_pairing",
    logger: createMockLogger(),
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);
  const connected = connection.connect();
  mock.triggerOpen();
  await connected;

  const pending = connection.workspaceGit.createBySpaceWorktree({
    cwd: "/tmp/project",
    worktreeSlug: "pairing",
  });
  const request = parseSentFrame(mock.sent[0]);
  mock.triggerMessage(
    wrapSessionMessage({
      type: "workspace.worktree.create.response",
      payload: {
        requestId: "stale-request",
        workspace: null,
        error: "stale",
        setupTerminalId: null,
      },
    }),
  );
  mock.triggerMessage(
    wrapSessionMessage({
      type: "workspace.worktree.create.response",
      payload: {
        requestId: request.requestId,
        workspace: null,
        error: "paired failure",
        setupTerminalId: null,
      },
    }),
  );
  await expect(pending).resolves.toEqual({
    requestId: request.requestId,
    workspace: null,
    error: "paired failure",
    setupTerminalId: null,
  });

  const interrupted = connection.workspaceGit.createBySpaceWorktree({
    cwd: "/tmp/project",
    worktreeSlug: "interrupted",
  });
  mock.triggerClose({ code: 1006, reason: "network lost" });
  await expect(interrupted).rejects.toThrow(/network lost|disconnected|closed/i);
});

test("sends generated hosts observation request and pairs its response", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_hosts_pairing",
    logger: createMockLogger(),
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);
  const connected = connection.connect();
  mock.triggerOpen();
  await connected;

  const pending = connection.host.observeHosts();
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toMatchObject({
    type: "hosts.list.request",
    observe: true,
  });
  const directory = {
    self: { serverId: "srv_test", label: "Test host" },
    hosts: [],
  };
  mock.triggerMessage(
    wrapSessionMessage({
      type: "hosts.list.response",
      payload: { requestId: "stale", directory },
    }),
  );
  mock.triggerMessage(
    wrapSessionMessage({
      type: "hosts.list.response",
      payload: { requestId: request.requestId, directory, subscriptionId: "sub_hosts" },
    }),
  );
  await expect(pending).resolves.toEqual({ directory, subscriptionId: "sub_hosts" });
});

test("rejects a generated request before sending when the wire contract fails", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_generated_request_rejection",
    logger: createMockLogger(),
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);
  const connected = connection.connect();
  mock.triggerOpen();
  await connected;

  await expect(
    connection.workspaceGit.createBySpaceWorktree({ cwd: "/tmp/project", refName: "" }),
  ).rejects.toThrow();
  expect(mock.sent).toHaveLength(0);
});

test("normalizes agent.message.send.request text attachments before wire validation", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_send_message_attachments",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const sendPromise = connection.agent.sendAgentMessage("agent-1", "Continue", {
    attachments: [
      {
        type: "text",
        mimeType: "text/plain",
        contextKind: "chat_history",
        title: "Chat history",
        text: "Earlier context",
      },
      {
        type: "text",
        mimeType: "text/plain",
        contextKind: "future_context",
        title: "Future context",
        text: "Future client hint",
      },
    ],
  });

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request.attachments).toEqual([
    {
      type: "text",
      mimeType: "text/plain",
      contextKind: "chat_history",
      title: "Chat history",
      text: "Earlier context",
    },
    {
      type: "text",
      mimeType: "text/plain",
      title: "Future context",
      text: "Future client hint",
    },
  ]);

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.message.send.response",
      payload: {
        requestId: request.requestId,
        agentId: "agent-1",
        accepted: true,
        error: null,
      },
    }),
  );

  await expect(sendPromise).resolves.toBeUndefined();
});

test("normalizes fork-context response attachments for display and storage", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_fork_context_attachments",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const forkPromise = connection.agent.buildAgentForkContext("agent-1", {
    requestId: "req-fork-context-attachments",
  });
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual({
    type: "agent.fork_context.request",
    agentId: "agent-1",
    requestId: "req-fork-context-attachments",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.fork_context.response",
      payload: {
        requestId: "req-fork-context-attachments",
        agentId: "agent-1",
        attachment: {
          type: "text",
          mimeType: "text/plain",
          contextKind: "future_context",
          title: "Future context",
          text: "Future daemon hint",
        },
        itemCount: 1,
        boundaryMessageId: null,
        error: null,
      },
    }),
  );

  await expect(forkPromise).resolves.toEqual({
    requestId: "req-fork-context-attachments",
    agentId: "agent-1",
    attachment: {
      type: "text",
      mimeType: "text/plain",
      title: "Future context",
      text: "Future daemon hint",
    },
    itemCount: 1,
    boundaryMessageId: null,
    error: null,
  });
});

test("sends project.add.request without creating a workspace", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const addPromise = connection.workspaceGit.addProject("/tmp/project", "req-add-project");

  expect(mock.sent).toHaveLength(1);
  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "project.add.request",
    requestId: "req-add-project",
    cwd: "/tmp/project",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "project.add.response",
      payload: {
        requestId: "req-add-project",
        project: {
          projectId: "/tmp/project",
          projectDisplayName: "project",
          projectCustomName: null,
          projectRootPath: "/tmp/project",
          projectKind: "git",
        },
        error: null,
      },
    }),
  );

  await expect(addPromise).resolves.toEqual({
    requestId: "req-add-project",
    project: {
      projectId: "/tmp/project",
      projectDisplayName: "project",
      projectCustomName: null,
      projectRootPath: "/tmp/project",
      projectKind: "git",
    },
    error: null,
  });
});

test("marks a workspace unread through the dotted RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const markPromise = connection.workspaceGit.markWorkspaceUnread("workspace-1", "req-mark-unread");
  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "workspace.mark_unread.request",
    workspaceId: "workspace-1",
    requestId: "req-mark-unread",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "workspace.mark_unread.response",
      payload: {
        requestId: "req-mark-unread",
        workspaceId: "workspace-1",
        markedAgentId: "agent-1",
        success: true,
        error: null,
      },
    }),
  );

  await expect(markPromise).resolves.toBeUndefined();
});

test("searches GitHub repositories through the dotted RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const searchPromise = connection.workspaceGit.searchGithubRepositories(
    { query: "byspace", limit: 10 },
    "req-repositories",
  );
  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "workspace.github.search_repositories.request",
    query: "byspace",
    limit: 10,
    requestId: "req-repositories",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "workspace.github.search_repositories.response",
      payload: {
        status: "success",
        requestId: "req-repositories",
        repositories: [
          {
            id: "R_byspace",
            name: "byspace",
            nameWithOwner: "bytetrue/byspace",
            description: "Development environment in your pocket",
            visibility: "public",
            updatedAt: "2026-07-15T10:00:00Z",
            cloneUrl: "git@github.com:bytetrue/byspace.git",
          },
        ],
        available: true,
        error: null,
      },
    }),
  );

  await expect(searchPromise).resolves.toEqual({
    status: "success",
    requestId: "req-repositories",
    repositories: [
      {
        id: "R_byspace",
        name: "byspace",
        nameWithOwner: "bytetrue/byspace",
        description: "Development environment in your pocket",
        visibility: "public",
        updatedAt: "2026-07-15T10:00:00Z",
        cloneUrl: "git@github.com:bytetrue/byspace.git",
      },
    ],
    available: true,
    error: null,
  });
});

test("creates and registers a project directory through the dotted RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const createPromise = connection.workspaceGit.createProjectDirectory(
    { parentPath: "/tmp/projects", name: "new-project" },
    "req-create-project-directory",
  );
  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "project.create_directory.request",
    parentPath: "/tmp/projects",
    name: "new-project",
    requestId: "req-create-project-directory",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "project.create_directory.response",
      payload: {
        requestId: "req-create-project-directory",
        directoryPath: "/tmp/projects/new-project",
        project: {
          projectId: "directory:/tmp/projects/new-project",
          projectDisplayName: "new-project",
          projectCustomName: null,
          projectRootPath: "/tmp/projects/new-project",
          projectKind: "non_git",
        },
        error: null,
        errorCode: null,
      },
    }),
  );

  await expect(createPromise).resolves.toEqual({
    requestId: "req-create-project-directory",
    directoryPath: "/tmp/projects/new-project",
    project: {
      projectId: "directory:/tmp/projects/new-project",
      projectDisplayName: "new-project",
      projectCustomName: null,
      projectRootPath: "/tmp/projects/new-project",
      projectKind: "non_git",
    },
    error: null,
    errorCode: null,
  });
});

test("sends first-agent prompt context with workspace.create.request", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const createPromise = connection.workspaceGit.createWorkspace(
    {
      source: {
        kind: "directory",
        path: "/tmp/project",
        projectId: "local:/tmp/project",
      },
      firstAgentContext: {
        prompt: "Fix login bug",
        attachments: [],
      },
    },
    "req-local-title",
  );

  expect(mock.sent).toHaveLength(1);
  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "workspace.create.request",
    requestId: "req-local-title",
    source: {
      kind: "directory",
      path: "/tmp/project",
      projectId: "local:/tmp/project",
    },
    firstAgentContext: {
      prompt: "Fix login bug",
      attachments: [],
    },
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "workspace.create.response",
      payload: {
        requestId: "req-local-title",
        workspace: null,
        error: "local title sentinel",
        setupTerminalId: null,
      },
    }),
  );

  await expect(createPromise).resolves.toEqual({
    requestId: "req-local-title",
    workspace: null,
    error: "local title sentinel",
    setupTerminalId: null,
  });
});

test("sends project.remove.request", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const removePromise = connection.workspaceGit.removeProject(
    "remote:github.com/acme/app",
    "req-remove-project",
  );

  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "project.remove.request",
    requestId: "req-remove-project",
    projectId: "remote:github.com/acme/app",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "project.remove.response",
      payload: {
        requestId: "req-remove-project",
        projectId: "remote:github.com/acme/app",
        accepted: true,
        removedWorkspaceIds: ["ws-main"],
        error: null,
      },
    }),
  );

  await expect(removePromise).resolves.toEqual({ removedWorkspaceIds: ["ws-main"] });
});

test("sends worktree base-ref fields in workspace.worktree.create.request", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const createPromise = connection.workspaceGit.createBySpaceWorktree(
    {
      cwd: "/tmp/project",
      projectId: "remote:github.com/acme/project",
      worktreeSlug: "review-pr-123",
      refName: "feature/worktree-base-ref",
      action: "checkout",
      checkoutSource: { kind: "change_request", number: 123 },
    },
    "req-worktree-ref",
  );

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual({
    type: "workspace.worktree.create.request",
    cwd: "/tmp/project",
    projectId: "remote:github.com/acme/project",
    worktreeSlug: "review-pr-123",
    refName: "feature/worktree-base-ref",
    action: "checkout",
    checkoutSource: { kind: "change_request", number: 123 },
    requestId: "req-worktree-ref",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "workspace.worktree.create.response",
      payload: {
        requestId: request.requestId,
        workspace: null,
        error: "worktree ref fields sentinel",
        setupTerminalId: null,
      },
    }),
  );

  await expect(createPromise).resolves.toEqual({
    requestId: request.requestId,
    workspace: null,
    error: "worktree ref fields sentinel",
    setupTerminalId: null,
  });
});

test("omitting workspace.worktree.create.request worktree base-ref fields preserves legacy wire shape", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const createPromise = connection.workspaceGit.createBySpaceWorktree(
    {
      cwd: "/tmp/project",
      worktreeSlug: "feature-a",
    },
    "req-worktree-legacy",
  );

  expect(assertStr(mock.sent[0])).toBe(
    JSON.stringify({
      type: "session",
      message: {
        type: "workspace.worktree.create.request",
        cwd: "/tmp/project",
        worktreeSlug: "feature-a",
        requestId: "req-worktree-legacy",
      },
    }),
  );

  mock.triggerMessage(
    wrapSessionMessage({
      type: "workspace.worktree.create.response",
      payload: {
        requestId: "req-worktree-legacy",
        workspace: null,
        error: "legacy worktree shape sentinel",
        setupTerminalId: null,
      },
    }),
  );

  await expect(createPromise).resolves.toEqual({
    requestId: "req-worktree-legacy",
    workspace: null,
    error: "legacy worktree shape sentinel",
    setupTerminalId: null,
  });
});

test("sends explicit daemon.shutdown.request via shutdownServer", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  expect(typeof connection.shutdownServer).toBe("function");
  const promise = connection.shutdownServer({ requestId: "req-shutdown-1" });

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual({
    type: "daemon.shutdown.request",
    requestId: "req-shutdown-1",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "daemon.shutdown.response",
      payload: {
        status: "shutdown_requested",
        connectionId: "clsk_unit_test",
        requestId: "req-shutdown-1",
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    status: "shutdown_requested",
    connectionId: "clsk_unit_test",
    requestId: "req-shutdown-1",
  });
});

test("restartServer remains restart-only and sends daemon.restart.request", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.restartServer("settings_update", "req-restart-1");

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual({
    type: "daemon.restart.request",
    reason: "settings_update",
    requestId: "req-restart-1",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "daemon.restart.response",
      payload: {
        status: "restart_requested",
        connectionId: "clsk_unit_test",
        reason: "settings_update",
        requestId: "req-restart-1",
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    status: "restart_requested",
    connectionId: "clsk_unit_test",
    reason: "settings_update",
    requestId: "req-restart-1",
  });
});

test("transitions out of connecting when connect timeout elapses", async () => {
  useHeartbeatClock();
  try {
    const logger = createMockLogger();
    const mock = createMockTransport();

    const connection = new DaemonConnection({
      url: "ws://test",
      connectionId: "clsk_unit_test",
      logger,
      reconnect: { enabled: false },
      connectTimeoutMs: 100,
      transportFactory: () => mock.transport,
    });
    connections.push(connection);

    const pendingConnect = connection.connect().then(
      () => ({ ok: true as const }),
      (error) => ({ ok: false as const, error }),
    );
    expect(connection.getConnectionState().status).toBe("connecting");

    await vi.advanceTimersByTimeAsync(120);
    const result = await pendingConnect;
    expect(result.ok).toBe(false);
    if (!result.ok) {
      expect(result.error).toBeInstanceOf(Error);
      if (result.error instanceof Error) {
        expect(result.error.message).toContain("Connection timed out");
      }
    }
    expect(connection.getConnectionState().status).toBe("disconnected");
  } finally {
    vi.useRealTimers();
  }
});

test("reconnects after relay close with replaced-by-new-connection reason", async () => {
  useHeartbeatClock();
  try {
    const logger = createMockLogger();
    const first = createMockTransport();
    const second = createMockTransport();
    const transports = [first, second];
    let transportIndex = 0;

    const connection = new DaemonConnection({
      url: "ws://relay.test/ws?role=client&serverId=srv_test&v=2",
      connectionId: "clsk_test",
      logger,
      reconnect: {
        enabled: true,
        baseDelayMs: 5,
        maxDelayMs: 5,
      },
      transportFactory: () => {
        const next = transports[Math.min(transportIndex, transports.length - 1)];
        transportIndex += 1;
        return next.transport;
      },
    });
    connections.push(connection);

    const connectPromise = connection.connect();
    first.triggerOpen();
    await connectPromise;
    expect(connection.getConnectionState().status).toBe("connected");

    first.triggerClose({ code: 1008, reason: "Replaced by new connection" });
    expect(connection.getConnectionState().status).toBe("disconnected");

    await vi.advanceTimersByTimeAsync(10);
    expect(connection.getConnectionState().status).toBe("connecting");

    second.triggerOpen();
    expect(connection.getConnectionState().status).toBe("connected");
  } finally {
    vi.useRealTimers();
  }
});

test("requires non-empty connectionId", () => {
  expect(() => {
    const _connection = new DaemonConnection({
      url: "ws://relay.test/ws?role=client&serverId=srv_test&v=2",
      connectionId: "",
      reconnect: { enabled: false },
    });
    void _connection;
  }).toThrow("Daemon connection requires a non-empty connectionId");
});

test("requires non-empty connectionId for direct connections", () => {
  expect(() => {
    const _connection = new DaemonConnection({
      url: "ws://127.0.0.1:6767/ws",
      connectionId: "   ",
      reconnect: { enabled: false },
    });
    void _connection;
  }).toThrow("Daemon connection requires a non-empty connectionId");
});

test("logs configured runtime generation in connection transition events", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    runtimeGeneration: 7,
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const transitionPayloads = logger.debug.mock.calls.filter(
    ([, message]) => message === "DaemonConnectionTransition",
  );
  expect(transitionPayloads.length).toBeGreaterThan(0);
  for (const [payload] of transitionPayloads) {
    expect(
      z.object({ generation: z.number().nullable().optional() }).parse(payload).generation,
    ).toBe(7);
  }
});

test("subscribes to checkout diff updates via RPC handshake", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.subscribeCheckoutDiff(
    "/tmp/project",
    { mode: "uncommitted" },
    { subscriptionId: "checkout-sub-1" },
  );

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request.type).toBe("checkout.diff.subscribe.request");
  expect(request.subscriptionId).toBe("checkout-sub-1");
  expect(request.cwd).toBe("/tmp/project");
  expect(request.compare).toEqual({ mode: "uncommitted" });

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "checkout.diff.subscribe.response",
        payload: {
          subscriptionId: "checkout-sub-1",
          cwd: "/tmp/project",
          files: [],
          error: null,
          requestId: request.requestId,
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    subscriptionId: "checkout-sub-1",
    cwd: "/tmp/project",
    files: [],
    error: null,
    requestId: request.requestId,
  });
});

test("getCheckoutDiff uses one-shot subscription protocol", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.getCheckoutDiff("/tmp/project", {
    mode: "base",
    baseRef: "main",
  });

  expect(mock.sent).toHaveLength(1);
  const subscribeRequest = parseSentFrame(mock.sent[0]);
  expect(subscribeRequest.type).toBe("checkout.diff.subscribe.request");
  expect(subscribeRequest.cwd).toBe("/tmp/project");
  expect(subscribeRequest.compare).toEqual({
    mode: "base",
    baseRef: "main",
  });

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "checkout.diff.subscribe.response",
        payload: {
          subscriptionId: subscribeRequest.subscriptionId,
          cwd: "/tmp/project",
          files: [],
          error: null,
          requestId: subscribeRequest.requestId,
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    cwd: "/tmp/project",
    files: [],
    error: null,
    requestId: subscribeRequest.requestId,
  });

  expect(mock.sent).toHaveLength(2);
  const unsubscribeRequest = parseSentFrame(mock.sent[1]);
  expect(unsubscribeRequest.type).toBe("checkout.diff.unsubscribe.request");
  expect(unsubscribeRequest.subscriptionId).toBe(subscribeRequest.subscriptionId);
});

test("requests branch suggestions via RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.getBranchSuggestions(
    { cwd: "/tmp/project", query: "mai", limit: 5 },
    "req-branches",
  );

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request.type).toBe("checkout.suggest_branches.request");
  expect(request.cwd).toBe("/tmp/project");
  expect(request.query).toBe("mai");
  expect(request.limit).toBe(5);
  expect(request.requestId).toBe("req-branches");

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "checkout.suggest_branches.response",
        payload: {
          branches: ["main"],
          error: null,
          requestId: "req-branches",
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    branches: ["main"],
    error: null,
    requestId: "req-branches",
  });
});

test("reads project config via correlated RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.readProjectConfig("/repo/app", "read-project-config-1");

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual({
    type: "project.config.read.request",
    requestId: "read-project-config-1",
    repoRoot: "/repo/app",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "project.config.read.response",
      payload: {
        requestId: "read-project-config-1",
        repoRoot: "/repo/app",
        ok: true,
        config: { worktree: { setup: "npm install" } },
        revision: { mtimeMs: 10, size: 20 },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    requestId: "read-project-config-1",
    repoRoot: "/repo/app",
    ok: true,
    config: { worktree: { setup: "npm install" } },
    revision: { mtimeMs: 10, size: 20 },
  });
});

test("writes project config via correlated RPC and returns inline failures", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.writeProjectConfig({
    requestId: "write-project-config-1",
    repoRoot: "/repo/app",
    config: { worktree: { setup: ["npm install"] } },
    expectedRevision: { mtimeMs: 10, size: 20 },
  });

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toEqual({
    type: "project.config.write.request",
    requestId: "write-project-config-1",
    repoRoot: "/repo/app",
    config: { worktree: { setup: ["npm install"] } },
    expectedRevision: { mtimeMs: 10, size: 20 },
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "project.config.write.response",
      payload: {
        requestId: "write-project-config-1",
        repoRoot: "/repo/app",
        ok: false,
        error: {
          code: "stale_project_config",
          currentRevision: { mtimeMs: 11, size: 21 },
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    requestId: "write-project-config-1",
    repoRoot: "/repo/app",
    ok: false,
    error: {
      code: "stale_project_config",
      currentRevision: { mtimeMs: 11, size: 21 },
    },
  });
});

test("requests directory suggestions via RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.getDirectorySuggestions(
    {
      query: "proj",
      limit: 10,
      cwd: "/tmp/project",
      includeFiles: true,
      includeDirectories: true,
      matchMode: "suffix",
    },
    "req-directories",
  );

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request.type).toBe("project.directory.suggest.request");
  expect(request.query).toBe("proj");
  expect(request.cwd).toBe("/tmp/project");
  expect(request.includeFiles).toBe(true);
  expect(request.includeDirectories).toBe(true);
  expect(request.matchMode).toBe("suffix");
  expect(request.limit).toBe(10);
  expect(request.requestId).toBe("req-directories");

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "project.directory.suggest.response",
        payload: {
          directories: ["/Users/test/projects/byspace"],
          entries: [{ path: "README.md", kind: "file" }],
          error: null,
          requestId: "req-directories",
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    directories: ["/Users/test/projects/byspace"],
    entries: [{ path: "README.md", kind: "file" }],
    error: null,
    requestId: "req-directories",
  });
});

test("requests checkout merge from base via RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.checkoutMergeFromBase(
    "/tmp/project",
    { baseRef: "main", requireCleanTarget: true },
    "req-merge-from-base",
  );

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request.type).toBe("checkout.merge_from_base.request");
  expect(request.cwd).toBe("/tmp/project");
  expect(request.baseRef).toBe("main");
  expect(request.requireCleanTarget).toBe(true);
  expect(request.requestId).toBe("req-merge-from-base");

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "checkout.merge_from_base.response",
        payload: {
          cwd: "/tmp/project",
          requestId: "req-merge-from-base",
          success: true,
          error: null,
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    cwd: "/tmp/project",
    requestId: "req-merge-from-base",
    success: true,
    error: null,
  });
});

test("requests forge auto-merge enable via namespaced RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.checkoutForgeSetAutoMerge(
    "/tmp/project",
    { enabled: true, method: "squash" },
    "req-enable-auto-merge",
  );

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request.type).toBe("checkout.forge.set_auto_merge.request");
  expect(request.cwd).toBe("/tmp/project");
  expect(request.enabled).toBe(true);
  expect(request.mergeMethod).toBe("squash");
  expect(request.requestId).toBe("req-enable-auto-merge");

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "checkout.forge.set_auto_merge.response",
        payload: {
          cwd: "/tmp/project",
          enabled: true,
          requestId: "req-enable-auto-merge",
          success: true,
          error: null,
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    cwd: "/tmp/project",
    enabled: true,
    requestId: "req-enable-auto-merge",
    success: true,
    error: null,
  });
});

test("requests forge auto-merge disable via namespaced RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.checkoutForgeSetAutoMerge(
    "/tmp/project",
    { enabled: false },
    "req-disable-auto-merge",
  );

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request.type).toBe("checkout.forge.set_auto_merge.request");
  expect(request.cwd).toBe("/tmp/project");
  expect(request.enabled).toBe(false);
  expect(request.mergeMethod).toBeUndefined();
  expect(request.requestId).toBe("req-disable-auto-merge");

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "checkout.forge.set_auto_merge.response",
        payload: {
          cwd: "/tmp/project",
          enabled: false,
          requestId: "req-disable-auto-merge",
          success: true,
          error: null,
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    cwd: "/tmp/project",
    enabled: false,
    requestId: "req-disable-auto-merge",
    success: true,
    error: null,
  });
});

test("requests forge check details via namespaced RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.checkoutForgeGetCheckDetails(
    {
      cwd: "/tmp/project",
      repoOwner: "bytetrue",
      repoName: "byspace",
      checkRunId: 12345,
      workflowRunId: 456,
    },
    "req-check-details",
  );

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toMatchObject({
    type: "checkout.forge.get_check_details.request",
    cwd: "/tmp/project",
    repoOwner: "bytetrue",
    repoName: "byspace",
    checkRunId: 12345,
    workflowRunId: 456,
    requestId: "req-check-details",
  });

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "checkout.forge.get_check_details.response",
        payload: {
          cwd: "/tmp/project",
          requestId: "req-check-details",
          success: true,
          details: {
            checkRunId: 12345,
            workflowRunId: 456,
            name: "server-tests",
            status: "completed",
            conclusion: "failure",
            annotations: [],
            failedJobs: [],
            truncated: false,
          },
          error: null,
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    cwd: "/tmp/project",
    requestId: "req-check-details",
    success: true,
    details: {
      checkRunId: 12345,
      workflowRunId: 456,
      name: "server-tests",
      status: "completed",
      conclusion: "failure",
      annotations: [],
      failedJobs: [],
      truncated: false,
    },
    error: null,
  });
});

test("requests checkout pull via RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.checkoutPull("/tmp/project", "req-pull");

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request.type).toBe("checkout.pull.request");
  expect(request.cwd).toBe("/tmp/project");
  expect(request.requestId).toBe("req-pull");

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "checkout.pull.response",
        payload: {
          cwd: "/tmp/project",
          requestId: "req-pull",
          success: true,
          error: null,
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    cwd: "/tmp/project",
    requestId: "req-pull",
    success: true,
    error: null,
  });
});

test("renames a branch via RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.renameBranch({
    cwd: "/tmp/project",
    branch: "feature/new-name",
    requestId: "req-rename-branch",
  });

  expect(mock.sent).toHaveLength(1);
  const request = JSON.parse(String(mock.sent[0])) as {
    type: "session";
    message: {
      type: "checkout.rename_branch.request";
      cwd: string;
      branch: string;
      requestId: string;
    };
  };
  expect(request.message.type).toBe("checkout.rename_branch.request");
  expect(request.message.cwd).toBe("/tmp/project");
  expect(request.message.branch).toBe("feature/new-name");
  expect(request.message.requestId).toBe("req-rename-branch");

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "checkout.rename_branch.response",
        payload: {
          requestId: "req-rename-branch",
          success: true,
          cwd: "/tmp/project",
          currentBranch: "feature/new-name",
          error: null,
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    requestId: "req-rename-branch",
    success: true,
    cwd: "/tmp/project",
    currentBranch: "feature/new-name",
    error: null,
  });
});

test("returns renameBranch business failures", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.workspaceGit.renameBranch({
    cwd: "/tmp/project",
    branch: "already-exists",
    requestId: "req-rename-branch-fail",
  });

  expect(mock.sent).toHaveLength(1);

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "checkout.rename_branch.response",
        payload: {
          requestId: "req-rename-branch-fail",
          success: false,
          cwd: "/tmp/project",
          currentBranch: null,
          error: { code: "NOT_ALLOWED", message: "Branch already exists" },
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    requestId: "req-rename-branch-fail",
    success: false,
    cwd: "/tmp/project",
    currentBranch: null,
    error: { code: "NOT_ALLOWED", message: "Branch already exists" },
  });
});

test("resubscribes checkout diff streams after reconnect", async () => {
  const logger = createMockLogger();
  const first = createMockTransport();
  const second = createMockTransport();
  const transports = [first, second];
  let transportIndex = 0;

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => {
      const transport = transports[transportIndex];
      if (!transport) throw new Error("unexpected reconnect");
      transportIndex += 1;
      return transport.transport;
    },
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  first.triggerOpen();
  await connectPromise;

  const subscribePromise = connection.workspaceGit.subscribeCheckoutDiff(
    "/tmp/project",
    { mode: "base", baseRef: "main" },
    { subscriptionId: "checkout-sub-1" },
  );
  const initialRequest = parseSentFrame(first.sent[0]);
  first.triggerMessage(
    wrapSessionMessage({
      type: "checkout.diff.subscribe.response",
      payload: {
        subscriptionId: "checkout-sub-1",
        cwd: "/tmp/project",
        files: [],
        error: null,
        requestId: initialRequest.requestId,
      },
    }),
  );
  await subscribePromise;

  first.triggerClose({ code: 1001, reason: "link dropped" });
  const reconnectPromise = connection.connect();
  second.triggerOpen();
  await reconnectPromise;

  expect(second.sent).toHaveLength(1);
  const request = parseSentFrame(second.sent[0]);
  expect(request.type).toBe("checkout.diff.subscribe.request");
  expect(request.subscriptionId).toBe("checkout-sub-1");
  expect(request.cwd).toBe("/tmp/project");
  expect(request.compare).toEqual({ mode: "base", baseRef: "main" });
  expect(typeof request.requestId).toBe("string");
  expect(z.string().parse(request.requestId).length).toBeGreaterThan(0);
});

test("fetches agents via RPC with filters, sort, and pagination", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.agent.fetchAgents({
    filter: { labels: { surface: "workspace" } },
    sort: [
      { key: "status_priority", direction: "asc" },
      { key: "created_at", direction: "desc" },
    ],
    page: { limit: 25, cursor: "cursor-1" },
    subscribe: { subscriptionId: "sub-1" },
  });

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request.type).toBe("agent.list.request");
  expect(request.sort).toEqual([
    { key: "status_priority", direction: "asc" },
    { key: "created_at", direction: "desc" },
  ]);
  expect(request.page).toEqual({ limit: 25, cursor: "cursor-1" });
  expect(request.subscribe).toEqual({ subscriptionId: "sub-1" });

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "agent.list.response",
        payload: {
          requestId: request.requestId,
          subscriptionId: "sub-1",
          entries: [],
          pageInfo: {
            nextCursor: null,
            prevCursor: "cursor-1",
            hasMore: false,
          },
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    requestId: request.requestId,
    subscriptionId: "sub-1",
    entries: [],
    pageInfo: {
      nextCursor: null,
      prevCursor: "cursor-1",
      hasMore: false,
    },
  });
});

test("detaches an agent through the namespaced detach RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.agent.detachAgent("child-agent");

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toMatchObject({
    type: "agent.detach.request",
    agentId: "child-agent",
  });
  expect(typeof request.requestId).toBe("string");

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.detach.response",
      payload: {
        requestId: request.requestId,
        agentId: "child-agent",
        accepted: true,
        error: null,
      },
    }),
  );

  await expect(promise).resolves.toBeUndefined();
});

test("resolves an uncertain handoff through the explicit operator RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.agent.resolveAgentHandoff("agent-1", {
    attemptId: "attempt-1",
    provider: "native",
    sessionId: "session-1",
  });

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toMatchObject({
    type: "agent.handoff.resolve.request",
    agentId: "agent-1",
    expectedProvider: "native",
    expectedSessionId: "session-1",
    expectedAttemptId: "attempt-1",
    resolution: "continue_without_resending_context",
  });
  expect(typeof request.requestId).toBe("string");

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.handoff.resolve.response",
      payload: {
        requestId: request.requestId,
        agentId: "agent-1",
        accepted: true,
        error: null,
      },
    }),
  );

  await expect(promise).resolves.toBeUndefined();
});

test("throws a structured handoff resolution error when the operator RPC rejects", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_handoff_reject",
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);
  const ready = connection.connect();
  mock.triggerOpen();
  await ready;
  const recovery = { attemptId: "attempt-2", provider: "native", sessionId: "session-2" };
  const promise = connection.agent.resolveAgentHandoff("agent-2", recovery);
  const request = parseSentFrame(mock.sent[0]);
  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.handoff.resolve.response",
      payload: {
        requestId: request.requestId,
        agentId: "agent-2",
        accepted: false,
        error: "handoff changed",
      },
    }),
  );
  await expect(promise).rejects.toMatchObject({
    name: "AgentHandoffResolutionError",
    agentId: "agent-2",
    recovery,
    requestId: request.requestId,
    message: "handoff changed",
  });
});

test("sends active-scoped agent.list.request", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.agent.fetchAgents({
    scope: "active",
    page: { limit: 50 },
  });

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toMatchObject({
    type: "agent.list.request",
    scope: "active",
  });

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "agent.list.response",
        payload: {
          requestId: request.requestId,
          entries: [],
          pageInfo: {
            nextCursor: null,
            prevCursor: null,
            hasMore: false,
          },
        },
      },
    }),
  );

  await expect(promise).resolves.toMatchObject({
    requestId: request.requestId,
    entries: [],
  });
});

test("fetches paginated agent history separately from active agents", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.agent.fetchAgentHistory({
    page: { limit: 25, cursor: "cursor-1" },
    sort: [{ key: "updated_at", direction: "desc" }],
  });

  expect(mock.sent).toHaveLength(1);
  const request = parseSentFrame(mock.sent[0]);
  expect(request.type).toBe("agent.history.list.request");
  expect(request.page).toEqual({ limit: 25, cursor: "cursor-1" });

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "agent.history.list.response",
        payload: {
          requestId: request.requestId,
          entries: [],
          pageInfo: {
            nextCursor: null,
            prevCursor: "cursor-1",
            hasMore: false,
          },
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    requestId: request.requestId,
    entries: [],
    pageInfo: {
      nextCursor: null,
      prevCursor: "cursor-1",
      hasMore: false,
    },
  });
});

test("fetches scoped recent provider sessions", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.agent.fetchRecentProviderSessions({
    cwd: "/tmp/repo",
    providers: ["my-claude"],
    since: "2026-04-30T00:00:00.000Z",
    limit: 25,
    query: "invoice",
  });

  expect(mock.sent).toHaveLength(1);
  const request = JSON.parse(String(mock.sent[0])) as {
    type: "session";
    message: {
      type: "provider.session.list_recent.request";
      requestId: string;
      cwd?: string;
      providers?: string[];
      since?: string;
      limit?: number;
      query?: string;
    };
  };
  expect(request.message).toMatchObject({
    type: "provider.session.list_recent.request",
    cwd: "/tmp/repo",
    providers: ["my-claude"],
    since: "2026-04-30T00:00:00.000Z",
    limit: 25,
    query: "invoice",
  });

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "provider.session.list_recent.response",
        payload: {
          requestId: request.message.requestId,
          entries: [
            {
              providerId: "codex",
              providerLabel: "Codex",
              providerHandleId: "thread-1",
              cwd: "/tmp/repo",
              title: "Import me",
              firstPromptPreview: "first prompt",
              lastPromptPreview: "last prompt",
              lastActivityAt: "2026-04-30T12:34:56.000Z",
            },
          ],
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    requestId: request.message.requestId,
    entries: [
      {
        providerId: "codex",
        providerLabel: "Codex",
        providerHandleId: "thread-1",
        cwd: "/tmp/repo",
        title: "Import me",
        firstPromptPreview: "first prompt",
        lastPromptPreview: "last prompt",
        lastActivityAt: "2026-04-30T12:34:56.000Z",
      },
    ],
  });
});

test("imports an agent by provider handle id", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.agent.importAgent({
    providerId: "custom-codex",
    providerHandleId: "thread-1",
    cwd: "/tmp/repo",
  });

  expect(mock.sent).toHaveLength(1);
  const request = JSON.parse(String(mock.sent[0])) as {
    type: "session";
    message: {
      type: "agent.import.request";
      requestId: string;
      providerId?: string;
      providerHandleId?: string;
      sessionId?: string;
      cwd?: string;
    };
  };
  expect(request.message).toMatchObject({
    type: "agent.import.request",
    providerId: "custom-codex",
    providerHandleId: "thread-1",
    cwd: "/tmp/repo",
  });
  expect(request.message).not.toHaveProperty("sessionId");

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.import.response",
      payload: {
        status: "agent_resumed",
        requestId: request.message.requestId,
        agentId: "agent-1",
        timelineSize: 0,
        agent: {
          id: "agent-1",
          provider: "custom-codex",
          cwd: "/tmp/repo",
          model: null,
          features: [],
          thinkingOptionId: null,
          effectiveThinkingOptionId: null,
          createdAt: "2026-04-30T00:00:00.000Z",
          updatedAt: "2026-04-30T00:00:00.000Z",
          lastUserMessageAt: null,
          status: "idle",
          capabilities: {
            supportsStreaming: false,
            supportsSessionPersistence: false,
            supportsDynamicModes: false,
            supportsMcpServers: false,
            supportsReasoningStream: false,
            supportsToolInvocations: false,
            supportsRewindConversation: false,
            supportsRewindFiles: false,
            supportsRewindBoth: false,
          },
          currentModeId: null,
          availableModes: [],
          pendingPermissions: [],
          persistence: {
            provider: "custom-codex",
            sessionId: "thread-1",
            nativeHandle: "thread-1",
          },
          title: null,
          labels: {},
          requiresAttention: false,
          attentionReason: null,
        },
      },
    }),
  );

  await expect(promise).resolves.toMatchObject({
    id: "agent-1",
    provider: "custom-codex",
  });
});

test("cancels waiters when send fails (no leaked timeouts)", async () => {
  useHeartbeatClock();
  const logger = createMockLogger();
  const mock = createMockTransport();
  let sendCount = 0;

  const transportFactory = () => ({
    ...mock.transport,
    send: () => {
      sendCount += 1;
      if (sendCount > 1) {
        throw new Error("boom");
      }
    },
  });

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const timersBeforeRequest = vi.getTimerCount();
  const promise = connection.workspaceGit.getCheckoutStatus("/tmp/project");
  await expect(promise).rejects.toThrow("boom");

  // The request timeout must be cleared when sending fails.
  expect(vi.getTimerCount()).toBe(timersBeforeRequest);

  await vi.advanceTimersByTimeAsync(0);
  vi.useRealTimers();
});

test("lists available providers via RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.listAvailableProviders();
  expect(mock.sent).toHaveLength(1);

  const request = parseSentFrame(mock.sent[0]);
  expect(request.type).toBe("provider.availability.list.request");

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "provider.availability.list.response",
        payload: {
          providers: [
            { provider: "claude", available: true, error: null },
            { provider: "codex", available: false, error: "Missing binary" },
          ],
          error: null,
          fetchedAt: "2026-02-12T00:00:00.000Z",
          requestId: request.requestId,
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    providers: [
      { provider: "claude", available: true, error: null },
      { provider: "codex", available: false, error: "Missing binary" },
    ],
    error: null,
    fetchedAt: "2026-02-12T00:00:00.000Z",
    requestId: request.requestId,
  });
});

test("requests provider snapshots conditionally and expands the compact response", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_provider_snapshot_test",
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.getProvidersSnapshot({ cwd: "/repo", ifNoneMatch: "previous-hash" });
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toMatchObject({
    type: "provider.snapshot.get.request",
    cwd: "/repo",
    ifNoneMatch: "previous-hash",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "provider.snapshot.get.response",
      payload: {
        entries: [],
        compactSnapshot: {
          entries: [
            {
              provider: "pi",
              status: "ready",
              enabled: true,
              models: [
                { id: "model-a", label: "Model A", thinkingSet: 0 },
                { id: "model-b", label: "Model B", thinkingSet: 0 },
              ],
            },
          ],
          thinkingSets: [
            {
              options: [{ id: "high", label: "High", isDefault: true }],
              defaultOptionId: "high",
            },
          ],
        },
        snapshotHash: "next-hash",
        generatedAt: "2026-08-04T00:00:00.000Z",
        requestId: request.requestId,
      },
    }),
  );

  const response = await promise;
  expect(response.entries[0]?.models).toEqual([
    {
      provider: "pi",
      id: "model-a",
      label: "Model A",
      thinkingOptions: [{ id: "high", label: "High", isDefault: true }],
      defaultThinkingOptionId: "high",
    },
    {
      provider: "pi",
      id: "model-b",
      label: "Model B",
      thinkingOptions: [{ id: "high", label: "High", isDefault: true }],
      defaultThinkingOptionId: "high",
    },
  ]);
  expect(response.entries[0]?.models?.[0]?.thinkingOptions).toBe(
    response.entries[0]?.models?.[1]?.thinkingOptions,
  );
});

test("lists commands with draft config via RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.agent.listCommands({
    agentId: "__new_agent__",
    draftConfig: {
      provider: "codex",
      cwd: "/tmp/project",
      modeId: "bypassPermissions",
      model: "gpt-5",
      thinkingOptionId: "off",
    },
  });
  expect(mock.sent).toHaveLength(1);

  const request = parseSentFrame(mock.sent[0]);
  expect(request.type).toBe("agent.commands.list.request");
  expect(request.agentId).toBe("__new_agent__");
  expect(request.draftConfig).toEqual({
    provider: "codex",
    cwd: "/tmp/project",
    modeId: "bypassPermissions",
    model: "gpt-5",
    thinkingOptionId: "off",
  });

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "agent.commands.list.response",
        payload: {
          agentId: "__new_agent__",
          commands: [{ name: "help", description: "Show help", argumentHint: "" }],
          error: null,
          requestId: request.requestId,
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    agentId: "__new_agent__",
    commands: [{ name: "help", description: "Show help", argumentHint: "" }],
    error: null,
    requestId: request.requestId,
  });
});

test("lists commands with explicit requestId via RPC", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const promise = connection.agent.listCommands({
    agentId: "agent-1",
    requestId: "req-commands",
  });
  expect(mock.sent).toHaveLength(1);

  const request = parseSentFrame(mock.sent[0]);
  expect(request.type).toBe("agent.commands.list.request");
  expect(request.agentId).toBe("agent-1");
  expect(request.requestId).toBe("req-commands");
  expect(request.draftConfig).toBeUndefined();

  mock.triggerMessage(
    JSON.stringify({
      type: "session",
      message: {
        type: "agent.commands.list.response",
        payload: {
          agentId: "agent-1",
          commands: [],
          error: null,
          requestId: "req-commands",
        },
      },
    }),
  );

  await expect(promise).resolves.toEqual({
    agentId: "agent-1",
    commands: [],
    error: null,
    requestId: "req-commands",
  });
});

test("emits output events for the active terminal stream", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const seen: string[] = [];
  const unsubscribe = connection.terminal.onTerminalStreamEvent((event) => {
    if (event.type !== "output") {
      return;
    }
    seen.push(new TextDecoder().decode(event.data));
  });

  const subscribePromise = connection.terminal.subscribeTerminal("term-1", "sub-1");
  mock.triggerMessage(
    wrapSessionMessage({
      type: "terminal.subscribe.response",
      payload: {
        terminalId: "term-1",
        slot: 11,
        error: null,
        requestId: "sub-1",
      },
    }),
  );
  await subscribePromise;

  mock.triggerMessage(
    encodeTerminalStreamFrame({
      opcode: TerminalStreamOpcode.Output,
      slot: 11,
      payload: new TextEncoder().encode("hello"),
    }),
  );

  expect(seen).toEqual(["hello"]);
  expect(mock.sent).toHaveLength(1);
  unsubscribe();
});

test("emits snapshot events for the subscribed terminal stream", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const snapshots: unknown[] = [];
  connection.terminal.onTerminalStreamEvent((event) => {
    if (event.type !== "snapshot") {
      return;
    }
    snapshots.push(event.state);
  });

  const subscribePromise = connection.terminal.subscribeTerminal("term-1", "sub-2");
  mock.triggerMessage(
    wrapSessionMessage({
      type: "terminal.subscribe.response",
      payload: {
        terminalId: "term-1",
        slot: 12,
        error: null,
        requestId: "sub-2",
      },
    }),
  );
  await subscribePromise;

  const state = {
    rows: 1,
    cols: 5,
    grid: [[{ char: "h" }, { char: "e" }, { char: "l" }, { char: "l" }, { char: "o" }]],
    scrollback: [],
    cursor: { row: 0, col: 5 },
  };
  mock.triggerMessage(
    encodeTerminalStreamFrame({
      opcode: TerminalStreamOpcode.Snapshot,
      slot: 12,
      payload: encodeTerminalSnapshotPayload(state),
    }),
  );

  expect(snapshots).toEqual([state]);
});

test("sends input and resize frames for the subscribed terminal slot", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const subscribePromise = connection.terminal.subscribeTerminal("term-1", "sub-3");
  mock.triggerMessage(
    wrapSessionMessage({
      type: "terminal.subscribe.response",
      payload: {
        terminalId: "term-1",
        slot: 13,
        error: null,
        requestId: "sub-3",
      },
    }),
  );
  await subscribePromise;
  mock.sent.length = 0;

  connection.terminal.sendTerminalInput("term-1", {
    type: "input",
    data: "echo hello\r",
  });
  connection.terminal.sendTerminalInput("term-1", {
    type: "resize",
    rows: 24,
    cols: 80,
    intent: "update",
  });

  const palette = {
    type: "palette",
    intent: "update",
    defaultColors: { foreground: "#112233", background: "#445566", cursor: "#abcdef" },
  } as const;
  connection.terminal.sendTerminalInput("term-1", palette);
  expect(parseSentFrame(mock.sent[2])).toMatchObject({
    type: "terminal.input.request",
    terminalId: "term-1",
    message: palette,
  });

  const inputFrame = decodeTerminalStreamFrame(asUint8Array(mock.sent[0])!);
  const resizeFrame = decodeTerminalStreamFrame(asUint8Array(mock.sent[1])!);

  expect(inputFrame?.opcode).toBe(TerminalStreamOpcode.Input);
  expect(inputFrame?.slot).toBe(13);
  expect(new TextDecoder().decode(inputFrame?.payload ?? new Uint8Array())).toBe("echo hello\r");
  expect(resizeFrame?.opcode).toBe(TerminalStreamOpcode.Resize);
  expect(resizeFrame?.slot).toBe(13);
  expect(decodeTerminalResizePayload(resizeFrame?.payload ?? new Uint8Array())).toEqual({
    rows: 24,
    cols: 80,
    intent: "update",
  });
});

test("routes concurrent terminal stream frames by slot", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const seen: string[] = [];
  connection.terminal.onTerminalStreamEvent((event) => {
    if (event.type !== "output") {
      return;
    }
    seen.push(`${event.terminalId}:${new TextDecoder().decode(event.data)}`);
  });

  const subscribeFirstPromise = connection.terminal.subscribeTerminal("term-1", "sub-multi-1");
  mock.triggerMessage(
    wrapSessionMessage({
      type: "terminal.subscribe.response",
      payload: {
        terminalId: "term-1",
        slot: 21,
        error: null,
        requestId: "sub-multi-1",
      },
    }),
  );
  await subscribeFirstPromise;

  const subscribeSecondPromise = connection.terminal.subscribeTerminal("term-2", "sub-multi-2");
  mock.triggerMessage(
    wrapSessionMessage({
      type: "terminal.subscribe.response",
      payload: {
        terminalId: "term-2",
        slot: 22,
        error: null,
        requestId: "sub-multi-2",
      },
    }),
  );
  await subscribeSecondPromise;
  mock.sent.length = 0;

  mock.triggerMessage(
    encodeTerminalStreamFrame({
      opcode: TerminalStreamOpcode.Output,
      slot: 22,
      payload: new TextEncoder().encode("beta"),
    }),
  );
  mock.triggerMessage(
    encodeTerminalStreamFrame({
      opcode: TerminalStreamOpcode.Output,
      slot: 21,
      payload: new TextEncoder().encode("alpha"),
    }),
  );

  connection.terminal.sendTerminalInput("term-2", {
    type: "input",
    data: "echo beta\r",
  });
  connection.terminal.sendTerminalInput("term-1", {
    type: "resize",
    rows: 10,
    cols: 20,
    intent: "update",
  });

  const inputFrame = decodeTerminalStreamFrame(asUint8Array(mock.sent[0])!);
  const resizeFrame = decodeTerminalStreamFrame(asUint8Array(mock.sent[1])!);

  expect(seen).toEqual(["term-2:beta", "term-1:alpha"]);
  expect(inputFrame?.opcode).toBe(TerminalStreamOpcode.Input);
  expect(inputFrame?.slot).toBe(22);
  expect(resizeFrame?.opcode).toBe(TerminalStreamOpcode.Resize);
  expect(resizeFrame?.slot).toBe(21);
});

test("ignores terminal stream frames after terminal_stream_exit", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const seen: string[] = [];
  const unsubscribe = connection.terminal.onTerminalStreamEvent((event) => {
    if (event.type !== "output") {
      return;
    }
    seen.push(new TextDecoder().decode(event.data));
  });

  const subscribePromise = connection.terminal.subscribeTerminal("term-1", "sub-4");
  mock.triggerMessage(
    wrapSessionMessage({
      type: "terminal.subscribe.response",
      payload: {
        terminalId: "term-1",
        slot: 14,
        error: null,
        requestId: "sub-4",
      },
    }),
  );
  await subscribePromise;

  mock.triggerMessage(
    encodeTerminalStreamFrame({
      opcode: TerminalStreamOpcode.Output,
      slot: 14,
      payload: new TextEncoder().encode("before-exit"),
    }),
  );
  expect(seen).toEqual(["before-exit"]);

  mock.triggerMessage(
    wrapSessionMessage({
      type: "terminal_stream_exit",
      payload: {
        terminalId: "term-1",
      },
    }),
  );

  mock.triggerMessage(
    encodeTerminalStreamFrame({
      opcode: TerminalStreamOpcode.Output,
      slot: 14,
      payload: new TextEncoder().encode("after-exit"),
    }),
  );

  expect(seen).toEqual(["before-exit"]);
  unsubscribe();
});

test("parses canonical agent_stream tool_call payloads without crashing", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const received: unknown[] = [];
  const unsubscribe = connection.on("agent_stream", (msg) => {
    received.push(msg);
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent_stream",
      payload: {
        agentId: "agent_cli",
        timestamp: "2026-02-08T20:20:00.000Z",
        event: {
          type: "timeline",
          provider: "codex",
          item: {
            type: "tool_call",
            callId: "call_cli_stream",
            name: "shell",
            status: "running",
            detail: {
              type: "shell",
              command: "pwd",
            },
            error: null,
          },
        },
      },
    }),
  );

  unsubscribe();

  expect(received).toHaveLength(1);
  expect(received[0]).toMatchObject({
    payload: {
      event: {
        item: {
          status: "running",
          error: null,
          detail: { type: "shell" },
        },
      },
    },
  });
  expect(logger.warn).not.toHaveBeenCalled();
});

test("drops legacy agent_stream tool_call payloads and logs validation warning", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const received: unknown[] = [];
  const unsubscribe = connection.on("agent_stream", (msg) => {
    received.push(msg);
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent_stream",
      payload: {
        agentId: "agent_cli",
        timestamp: "2026-02-08T20:20:00.000Z",
        event: {
          type: "timeline",
          provider: "codex",
          item: {
            type: "tool_call",
            callId: "call_cli_stream_legacy",
            name: "shell",
            status: "inProgress",
            detail: {
              type: "unknown",
              input: { command: "pwd" },
              output: null,
            },
          },
        },
      },
    }),
  );

  unsubscribe();

  expect(received).toHaveLength(0);
  expect(logger.warn).toHaveBeenCalled();
});

test("parses canonical agent.timeline.get.response payloads without crashing", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const received: unknown[] = [];
  const unsubscribe = connection.on("agent.timeline.get.response", (msg) => {
    received.push(msg);
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.timeline.get.response",
      payload: {
        requestId: "req-1",
        agentId: "agent_cli",
        agent: null,
        direction: "tail",
        projection: "projected",
        epoch: "epoch-1",
        reset: false,
        staleCursor: false,
        gap: false,
        window: { minSeq: 1, maxSeq: 1, nextSeq: 2 },
        startCursor: { epoch: "epoch-1", seq: 1 },
        endCursor: { epoch: "epoch-1", seq: 1 },
        hasOlder: false,
        hasNewer: false,
        entries: [
          {
            timestamp: "2026-02-08T20:20:00.000Z",
            provider: "codex",
            seqStart: 1,
            seqEnd: 1,
            sourceSeqRanges: [{ startSeq: 1, endSeq: 1 }],
            collapsed: [],
            item: {
              type: "tool_call",
              callId: "call_cli_snapshot",
              name: "shell",
              status: "running",
              detail: {
                type: "shell",
                command: "pwd",
              },
              error: null,
            },
          },
        ],
        error: null,
      },
    }),
  );

  unsubscribe();

  expect(received).toHaveLength(1);
  expect(received[0]).toMatchObject({
    payload: {
      entries: [
        {
          item: {
            type: "tool_call",
            status: "running",
            error: null,
            detail: { type: "shell" },
          },
        },
      ],
    },
  });
  expect(logger.warn).not.toHaveBeenCalled();
});

test("rejects and logs a correlated response that violates the protocol schema", async () => {
  const mock = createMockTransport();
  const warnings: string[] = [];
  const logger: Logger = {
    ...noopLogger,
    warn: (_fields, message) => warnings.push(message ?? ""),
  };

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const response = connection.agent.fetchAgentTimeline("agent_cli", {
    requestId: "req-invalid",
    timeout: 1,
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.timeline.get.response",
      payload: {
        requestId: "req-invalid",
        agentId: "agent_cli",
        agent: null,
        direction: "tail",
        projection: "projected",
        epoch: "epoch-1",
        reset: false,
        staleCursor: false,
        gap: false,
        window: { minSeq: 1, maxSeq: 1, nextSeq: 2 },
        startCursor: { epoch: "epoch-1", seq: 1 },
        endCursor: { epoch: "epoch-1", seq: 1 },
        hasOlder: false,
        hasNewer: false,
        entries: [
          {
            timestamp: "2026-02-08T20:20:00.000Z",
            provider: "codex",
            seqStart: 1,
            seqEnd: 1,
            sourceSeqRanges: [{ startSeq: 1, endSeq: 1 }],
            collapsed: [],
            item: {
              type: "tool_call",
              callId: "call_cli_invalid",
              name: "shell",
              status: "inProgress",
              detail: {
                type: "unknown",
                input: { command: "pwd" },
                output: null,
              },
            },
          },
        ],
        error: null,
      },
    }),
  );

  await expect(response).rejects.toMatchObject({
    requestId: "req-invalid",
    message: expect.stringMatching(/validation/i),
  });
  expect(warnings).toEqual([
    "Message validation failed: agent.timeline.get.response (envelope session)",
  ]);
});

test("does not reject a request for an invalid correlated progress event", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger: noopLogger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const response = connection.checkAndInstallDaemonUpdate("req-update");

  mock.triggerMessage(
    wrapSessionMessage({
      type: "daemon.update.progress",
      payload: {
        requestId: "req-update",
        phase: "verifying",
        downloadedBytes: 0,
        totalBytes: 0,
      },
    }),
  );
  mock.triggerMessage(
    wrapSessionMessage({
      type: "daemon.update.check_and_install.response",
      payload: {
        requestId: "req-update",
        installed: true,
        refusal: null,
        state: {
          currentVersion: "0.1.106",
          installedVersion: "0.1.107",
          pendingRestart: true,
          latestVersion: "0.1.107",
          updateAvailable: false,
          phase: "idle",
          downloadedBytes: 0,
          totalBytes: 0,
          error: null,
        },
      },
    }),
  );

  await expect(response).resolves.toMatchObject({
    requestId: "req-update",
    installed: true,
    refusal: null,
  });
});

test("checkAndInstallDaemonUpdate sends the one check-and-install request and resolves its answer", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger: noopLogger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  useHeartbeatClock();
  const response = connection.checkAndInstallDaemonUpdate("req-door");
  for (let downloadedBytes = 1; downloadedBytes <= 130; downloadedBytes++) {
    vi.advanceTimersByTime(5_000);
    mock.triggerMessage(
      wrapSessionMessage({
        type: "daemon.update.progress",
        payload: { requestId: "req-door", phase: "downloading", downloadedBytes, totalBytes: 130 },
      }),
    );
  }

  expect(mock.sent).toHaveLength(1);
  expect(parseSentFrame(mock.sent[0])).toEqual({
    type: "daemon.update.check_and_install.request",
    requestId: "req-door",
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "daemon.update.check_and_install.response",
      payload: {
        requestId: "req-door",
        installed: false,
        refusal: null,
        state: {
          currentVersion: "0.33.2",
          installedVersion: null,
          pendingRestart: false,
          latestVersion: "0.34.0",
          updateAvailable: true,
          phase: "idle",
          downloadedBytes: 0,
          totalBytes: 0,
          error: null,
        },
      },
    }),
  );

  await expect(response).resolves.toMatchObject({
    requestId: "req-door",
    installed: false,
    refusal: null,
  });
});

test("sends subscribe/unsubscribe terminals messages", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  connection.terminal.subscribeTerminals({ cwd: "/tmp/project" });
  connection.terminal.unsubscribeTerminals({ cwd: "/tmp/project" });

  expect(mock.sent).toHaveLength(2);
  expect(JSON.parse(assertStr(mock.sent[0]))).toEqual({
    type: "session",
    message: expect.objectContaining({
      type: "terminal.list.subscribe.request",
      cwd: "/tmp/project",
    }),
  });
  expect(JSON.parse(assertStr(mock.sent[1]))).toEqual({
    type: "session",
    message: expect.objectContaining({
      type: "terminal.list.unsubscribe.request",
      cwd: "/tmp/project",
    }),
  });
});

test("resubscribes active terminal directory scopes after reconnect", async () => {
  const first = createMockTransport();
  const second = createMockTransport();
  const transports = [first, second];
  let transportIndex = 0;
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_terminal_directory_resubscribe",
    reconnect: { enabled: false },
    transportFactory: () => {
      const transport = transports[transportIndex];
      if (!transport) throw new Error("unexpected reconnect");
      transportIndex += 1;
      return transport.transport;
    },
  });
  connections.push(connection);

  const initialConnect = connection.connect();
  first.triggerOpen();
  await initialConnect;

  connection.terminal.subscribeTerminals({ cwd: "/tmp/project", workspaceId: "wks_1" });
  expect(parseSentFrame(first.sent[0])).toEqual(
    expect.objectContaining({
      type: "terminal.list.subscribe.request",
      cwd: "/tmp/project",
      workspaceId: "wks_1",
    }),
  );

  first.triggerClose({ code: 1001, reason: "link dropped" });
  const reconnecting = connection.connect();
  second.triggerOpen();
  await reconnecting;

  expect(parseSentFrame(second.sent[0])).toEqual(
    expect.objectContaining({
      type: "terminal.list.subscribe.request",
      cwd: "/tmp/project",
      workspaceId: "wks_1",
    }),
  );
  connection.terminal.unsubscribeTerminals({ cwd: "/tmp/project", workspaceId: "wks_1" });
  expect(parseSentFrame(second.sent[1])).toEqual(
    expect.objectContaining({
      type: "terminal.list.unsubscribe.request",
      cwd: "/tmp/project",
      workspaceId: "wks_1",
    }),
  );
});

test("dispatches terminals_changed events to typed listeners", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const received: Array<{ cwd: string; names: string[] }> = [];
  const unsubscribe = connection.on("terminals_changed", (message) => {
    received.push({
      cwd: message.payload.cwd,
      names: message.payload.terminals.map((terminal) => terminal.name),
    });
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "terminals_changed",
      payload: {
        cwd: "/tmp/project",
        terminals: [
          {
            id: "term-1",
            name: "Dev Server",
          },
        ],
      },
    }),
  );

  unsubscribe();

  expect(received).toEqual([
    {
      cwd: "/tmp/project",
      names: ["Dev Server"],
    },
  ]);
});

test("sends agent.close_items.request and resolves agent.close_items.response", async () => {
  const logger = createMockLogger();
  const mock = createMockTransport();

  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger,
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);

  const connectPromise = connection.connect();
  mock.triggerOpen();
  await connectPromise;

  const responsePromise = connection.terminal.closeItems(
    {
      agentIds: ["agent-1"],
      terminalIds: ["term-1"],
    },
    "req-close-items",
  );

  expect(JSON.parse(assertStr(mock.sent[0]))).toEqual({
    type: "session",
    message: {
      type: "agent.close_items.request",
      agentIds: ["agent-1"],
      terminalIds: ["term-1"],
      requestId: "req-close-items",
    },
  });

  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.close_items.response",
      payload: {
        agents: [{ agentId: "agent-1", archivedAt: "2026-04-01T00:00:00.000Z" }],
        terminals: [{ terminalId: "term-1", success: true }],
        requestId: "req-close-items",
      },
    }),
  );

  await expect(responsePromise).resolves.toEqual({
    agents: [{ agentId: "agent-1", archivedAt: "2026-04-01T00:00:00.000Z" }],
    terminals: [{ terminalId: "term-1", success: true }],
    requestId: "req-close-items",
  });
});

test("waitForFinish with timeout=0 omits timeoutMs and has no connection deadline", async () => {
  useHeartbeatClock();
  try {
    const logger = createMockLogger();
    const mock = createMockTransport();

    const connection = new DaemonConnection({
      url: "ws://test",
      connectionId: "clsk_unit_test",
      logger,
      reconnect: { enabled: false },
      transportFactory: () => mock.transport,
    });
    connections.push(connection);

    const connectPromise = connection.connect();
    mock.triggerOpen();
    await connectPromise;

    const waitPromise = connection.agent.waitForFinish("agent-wait-zero-timeout", 0);

    expect(mock.sent).toHaveLength(1);
    const request = parseSentFrame(mock.sent[0]);
    expect(request.type).toBe("agent.wait_for_finish.request");
    expect(request.agentId).toBe("agent-wait-zero-timeout");
    expect(request).not.toHaveProperty("timeoutMs");

    let settled: "pending" | "resolved" | "rejected" = "pending";
    void waitPromise.then(
      () => {
        settled = "resolved";
        return null;
      },
      () => {
        settled = "rejected";
        return null;
      },
    );

    await vi.advanceTimersByTimeAsync(5 * 60 * 1000);
    expect(settled).toBe("pending");

    mock.triggerMessage(
      wrapSessionMessage({
        type: "agent.wait_for_finish.response",
        payload: {
          requestId: request.requestId,
          status: "idle",
          final: null,
          error: null,
          lastMessage: null,
        },
      }),
    );

    await expect(waitPromise).resolves.toEqual({
      status: "idle",
      final: null,
      error: null,
      lastMessage: null,
    });
  } finally {
    vi.useRealTimers();
  }
});

test("wire snapshot callers own expansion and receive hash references unchanged", async () => {
  const transport = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "wire-catalog",
    providerSnapshots: "wire",
    reconnect: { enabled: false },
    transportFactory: () => transport.transport,
  });
  connections.push(connection);
  const connected = connection.connect();
  transport.triggerOpen({ preserveSent: true });
  await connected;
  const received: unknown[] = [];
  connection.on("providers_snapshot_update", (message) => received.push(message.payload));
  const payload = {
    entries: [],
    snapshotHash: "content",
    fetchedAt: { codex: "2026-09-06T12:00:00.000Z" },
    generatedAt: "2026-09-06T12:00:00.000Z",
  };
  transport.triggerMessage(wrapSessionMessage({ type: "providers_snapshot_update", payload }));
  expect(received).toEqual([payload]);
  const request = connection.getProvidersSnapshot();
  const sent = parseSentFrame(transport.sent.at(-1)!);
  const body = {
    ...payload,
    compactSnapshot: {
      entries: [
        {
          provider: "codex",
          enabled: true,
          status: "ready",
          models: [{ id: "astra", label: "Astra" }],
        },
      ],
      thinkingSets: [],
    },
    requestId: sent.requestId,
  };
  transport.triggerMessage(
    wrapSessionMessage({ type: "provider.snapshot.get.response", payload: body }),
  );
  expect(await request).toEqual(body);
});

test("non-generic transport error followed by close schedules reconnect once with baseDelayMs", async () => {
  useHeartbeatClock();
  try {
    const first = createMockTransport();
    const second = createMockTransport();
    const transports = [first, second];
    let transportIndex = 0;
    const connection = new DaemonConnection({
      url: "ws://test",
      connectionId: "clsk_error_then_close",
      reconnect: { enabled: true, baseDelayMs: 250, maxDelayMs: 5_000 },
      transportFactory: () => {
        const next = transports[transportIndex];
        if (!next) throw new Error("unexpected extra reconnect");
        transportIndex += 1;
        return next.transport;
      },
    });
    connections.push(connection);

    const statuses: string[] = [];
    const connected = connection.connect();
    first.triggerOpen();
    await connected;

    connection.subscribeConnectionStatus((state) => {
      statuses.push(state.status);
    });
    statuses.length = 0;

    // Simulate Node ws emitting an ECONNRESET error followed immediately by close.
    first.triggerError(new Error("read ECONNRESET"));
    first.triggerClose({ code: 1006, reason: "abnormal closure" });

    expect(statuses).toEqual(["disconnected"]);

    // First retry must fire at baseDelayMs (250ms), not doubled to 500ms.
    await vi.advanceTimersByTimeAsync(249);
    expect(transportIndex).toBe(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(transportIndex).toBe(2);
    expect(connection.getConnectionState().status).toBe("connecting");

    second.triggerOpen();
    expect(connection.getConnectionState().status).toBe("connected");
  } finally {
    vi.useRealTimers();
  }
});

test("an unconfirmed queue admission permits a receipt lookup without replay", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_queue_receipt",
    logger: createMockLogger(),
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);
  const ready = connection.connect();
  mock.triggerOpen();
  await ready;

  const identity = { agentId: "recipient", messageId: "from-phone" };
  const send = connection.agent.admitQueuedMessage(
    identity.agentId,
    identity.messageId,
    "follow up",
  );
  const request = parseSentFrame(mock.sent[0]);
  expect(request).toMatchObject({
    ...identity,
    type: "agent.queue.admit.request",
    text: "follow up",
  });
  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.queue.admit.response",
      payload: { ...identity, requestId: request.requestId, seq: null, error: null },
    }),
  );
  await expect(send).rejects.toThrow("Delivery unconfirmed");

  const lookup = connection.agent.getMessageReceipt(identity.agentId, identity.messageId);
  const query = parseSentFrame(mock.sent[1]);
  expect(query).toMatchObject({ ...identity, type: "agent.message.get_delivery.request" });
  mock.triggerMessage(
    wrapSessionMessage({
      type: "agent.message.get_delivery.response",
      payload: { ...identity, requestId: query.requestId, status: "unknown", error: null },
    }),
  );
  await expect(lookup).resolves.toMatchObject({ ...identity, status: "unknown" });
  expect(mock.sent).toHaveLength(2);
});

test("readFile rejects short, excess, corrupt and over-budget transfers and releases aborted reads", async () => {
  const mock = createMockTransport();
  const connection = new DaemonConnection({
    url: "ws://test",
    connectionId: "clsk_unit_test",
    logger: createMockLogger(),
    reconnect: { enabled: false },
    transportFactory: () => mock.transport,
  });
  connections.push(connection);
  const connected = connection.connect();
  mock.triggerOpen();
  await connected;
  for (const requestId of ["short", "excess", "corrupt", "limit", "abort", "retry"]) {
    const controller = new AbortController();
    const read = connection.workspaceGit.readFile(
      "/tmp/project",
      "hello",
      requestId,
      requestId === "limit" ? 4 : 5,
      { signal: controller.signal },
    );
    mock.triggerMessage(
      encodeFileTransferFrame({
        opcode: FileTransferOpcode.FileBegin,
        requestId,
        metadata: {
          mime: "text/plain",
          encoding: "utf-8",
          modifiedAt: "2026-05-02T00:00:00.000Z",
          size: 5,
          revision:
            "5:1777680000000000000:2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824",
        },
      }),
    );
    if (requestId === "abort") controller.abort();
    const bodies: Record<string, string> = { short: "hi", excess: "excess", corrupt: "other" };
    mock.triggerMessage(
      encodeFileTransferFrame({
        opcode: FileTransferOpcode.FileChunk,
        requestId,
        payload: new TextEncoder().encode(bodies[requestId] ?? "hello"),
      }),
    );
    mock.triggerMessage(encodeFileTransferFrame({ opcode: FileTransferOpcode.FileEnd, requestId }));
    if (requestId === "retry") expect(new TextDecoder().decode((await read).bytes)).toBe("hello");
    else await expect(read).rejects.toThrow();
  }
});

test.each([
  [undefined, "another"],
  ["srv_remote", "worker"],
])(
  "a durable Agent subscription on %s rejects a reply for another target or Host",
  async (server, target) => {
    const mock = createMockTransport();
    const connection = new DaemonConnection({
      url: "ws://test",
      connectionId: "clsk_subscription",
      logger: createMockLogger(),
      reconnect: { enabled: false },
      transportFactory: () => mock.transport,
    });
    connections.push(connection);
    const ready = connection.connect();
    mock.triggerOpen();
    await ready;

    const edge = connection.agent.updateAgentSubscription("caller", "worker", "add", server);
    const request = parseSentFrame(mock.sent[0]);
    expect(request.targetServerId).toBe(server);
    expect(request).toMatchObject({
      type: "agent.subscription.update.request",
      agentId: "caller",
      targetAgentId: "worker",
      action: "add",
    });
    mock.triggerMessage(
      wrapSessionMessage({
        type: "agent.subscription.update.response",
        payload: {
          requestId: request.requestId,
          agentId: "caller",
          targetAgentId: target,
          subscribed: true,
          error: null,
        },
      }),
    );
    await expect(edge).rejects.toThrow("Delivery unconfirmed");
  },
);
