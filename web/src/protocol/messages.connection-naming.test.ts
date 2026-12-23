import { describe, expect, test } from "vitest";
import {
  AgentTimelineItemPayloadSchema,
  KnownStatusPayloadSchema,
  SessionInboundMessageSchema,
  SessionOutboundMessageSchema,
  WSHelloMessageSchema,
} from "./messages.js";

// The protocol names connections, not clients. The app and the daemon ship together, so a retired
// name is simply not read: nothing here keeps it alive.

describe("connection naming", () => {
  test("a hello names the client", () => {
    expect(
      WSHelloMessageSchema.parse({
        type: "hello",
        clientId: "client-1",
        protocolVersion: 1,
      }),
    ).toEqual({
      type: "hello",
      clientId: "client-1",
      clientType: "browser",
      protocolVersion: 1,
    });
  });

  test("a hello that names no client is not a hello", () => {
    expect(
      WSHelloMessageSchema.safeParse({
        type: "hello",
        connectionId: "client-1",
        protocolVersion: 1,
      }).success,
    ).toBe(false);
  });

  test("a hello carries a client type", () => {
    const parsed = WSHelloMessageSchema.parse({
      type: "hello",
      clientId: "client-1",
      clientType: "mobile",
      protocolVersion: 1,
    });
    expect(parsed.clientType).toBe("mobile");
  });

  test("the heartbeat is named for the connection", () => {
    const beat = {
      type: "connection_heartbeat",
      focusedAgentId: null,
      focusedTerminalId: null,
      lastActivityAt: "2026-12-11T10:00:00.000Z",
      appVisible: true,
    };
    expect(SessionInboundMessageSchema.parse(beat)).toEqual(beat);
    expect(
      SessionInboundMessageSchema.safeParse({ ...beat, type: "client_heartbeat" }).success,
    ).toBe(false);
  });

  test("a control acknowledgement names the connection", () => {
    for (const status of ["restart_requested", "shutdown_requested"]) {
      const ack = { status, connectionId: "", requestId: "req-1" };
      expect(KnownStatusPayloadSchema.parse(ack)).toEqual(ack);
      expect(
        KnownStatusPayloadSchema.safeParse({ status, clientId: "", requestId: "req-1" }).success,
      ).toBe(false);
    }
  });
});

describe("optimistic message identity", () => {
  test("a create request carries it as messageId", () => {
    const parsed = SessionInboundMessageSchema.parse({
      type: "create_agent_request",
      requestId: "req-1",
      messageId: "opt-1",
      config: { provider: "claude", cwd: "/tmp/project" },
      initialPrompt: "hello",
    });
    expect(parsed).toMatchObject({ type: "create_agent_request", messageId: "opt-1" });
    expect(parsed).not.toHaveProperty("clientMessageId");
  });

  test("a create request that names the retired field carries no identity", () => {
    const parsed = SessionInboundMessageSchema.parse({
      type: "create_agent_request",
      requestId: "req-2",
      clientMessageId: "legacy-1",
      config: { provider: "claude", cwd: "/tmp/project" },
    });
    expect(parsed).not.toHaveProperty("clientMessageId");
    expect(parsed).not.toHaveProperty("messageId");
  });

  test("a user row echoes it as optimisticMessageId beside the row's own messageId", () => {
    const row = {
      type: "user_message",
      text: "hello",
      messageId: "provider-1",
      optimisticMessageId: "opt-1",
    };
    expect(AgentTimelineItemPayloadSchema.parse(row)).toEqual(row);
    expect(
      AgentTimelineItemPayloadSchema.parse({
        type: "user_message",
        text: "hello",
        clientMessageId: "legacy-1",
      }),
    ).not.toHaveProperty("clientMessageId");
  });
});

describe("daemon update responses", () => {
  const pendingState = {
    currentVersion: "0.33.2",
    installedVersion: "0.34.0",
    pendingRestart: true,
    latestVersion: "0.34.0",
    updateAvailable: false,
    phase: "idle",
    downloadedBytes: 0,
    totalBytes: 0,
    error: null,
  };

  test("every update response keeps the restart-required flag", () => {
    const responses: Array<[string, Record<string, unknown>]> = [
      ["daemon.update.get_state.response", { requestId: "req-1", state: pendingState }],
      ["daemon.update.check.response", { requestId: "req-1", state: pendingState }],
      [
        "daemon.update.install.response",
        { requestId: "req-1", installed: true, refusal: null, state: pendingState },
      ],
      [
        "daemon.update.check_and_install.response",
        { requestId: "req-1", installed: true, refusal: null, state: pendingState },
      ],
    ];
    for (const [type, payload] of responses) {
      expect(SessionOutboundMessageSchema.parse({ type, payload })).toEqual({ type, payload });
    }
  });
});
