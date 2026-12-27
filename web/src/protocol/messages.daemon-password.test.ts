import { describe, expect, test } from "vitest";
import { parseServerInfoStatusPayload, ServerInfoStatusPayloadSchema } from "./server-info.js";
import {
  DaemonAuthPasswordSetRequestSchema,
  DaemonAuthPasswordSetResponseSchema,
  DaemonClientsChangedSchema,
  DaemonClientsListRequestSchema,
  DaemonClientsListResponseSchema,
  MutableDaemonConfigSchema,
  SessionInboundMessageSchema,
  SessionOutboundMessageSchema,
  WSHelloMessageSchema,
} from "./messages.js";

const sessionSummary = {
  sessionId: "sess_1",
  deviceKey: "client:owner:cid_1",
  principalId: "owner",
  isCurrentSession: true,
  name: null,
  platform: null,
  clientType: "browser" as const,
  appVersion: "0.37.1",
  transport: "direct" as const,
  authMethod: "password",
  permissions: ["daemon.read" as const],
  connectedAt: "2026-01-01T00:00:00Z",
  socketCount: 1,
};

describe("daemon password and connected-clients protocol", () => {
  test("parses password set requests with null, current password, and responses", () => {
    expect(
      DaemonAuthPasswordSetRequestSchema.parse({
        type: "daemon.auth.password.set.request",
        requestId: "r1",
        password: null,
      }),
    ).toMatchObject({ password: null });
    expect(
      DaemonAuthPasswordSetRequestSchema.parse({
        type: "daemon.auth.password.set.request",
        requestId: "r2",
        password: "new-password",
        currentPassword: "old-password",
      }),
    ).toMatchObject({ password: "new-password", currentPassword: "old-password" });
    expect(
      SessionInboundMessageSchema.safeParse({
        type: "daemon.auth.password.set.request",
        requestId: "r3",
        password: "new-password",
      }).success,
    ).toBe(true);
    expect(
      DaemonAuthPasswordSetResponseSchema.parse({
        type: "daemon.auth.password.set.response",
        payload: { requestId: "r1", passwordConfigured: true, disconnectedSessionCount: 2 },
      }).payload,
    ).toMatchObject({ passwordConfigured: true, disconnectedSessionCount: 2 });
  });

  test("parses connected-clients list, changed, and observation flags", () => {
    expect(
      DaemonClientsListRequestSchema.parse({
        type: "daemon.clients.list.request",
        requestId: "c1",
        observe: true,
        includeInternal: false,
      }),
    ).toMatchObject({ observe: true, includeInternal: false });
    const list = DaemonClientsListResponseSchema.parse({
      type: "daemon.clients.list.response",
      payload: {
        requestId: "c1",
        subscriptionId: "sub_1",
        sessions: [sessionSummary],
      },
    });
    expect(list.payload.sessions[0]).toMatchObject({
      sessionId: "sess_1",
      isCurrentSession: true,
      transport: "direct",
    });
    const changed = DaemonClientsChangedSchema.parse({
      type: "daemon.clients.changed",
      payload: { subscriptionId: "sub_1", sessions: [sessionSummary] },
    });
    expect(changed.payload.subscriptionId).toBe("sub_1");
    expect(
      SessionOutboundMessageSchema.safeParse({
        type: "daemon.clients.list.response",
        payload: { requestId: "c1", sessions: [sessionSummary] },
      }).success,
    ).toBe(true);
  });

  test("server info carries password status and runtime-state capability flags", () => {
    const payload = {
      status: "server_info",
      serverId: "srv_1",
      hostname: "host",
      version: "0.37.1",
      permissions: ["daemon.read"],
      passwordConfigured: true,
      passwordManagedByEnv: false,
      localCredentialAuth: true,
      features: {
        webPush: false,
        daemonPasswordManagement: true,
        daemonAccounts: true,
        connectedClients: true,
        mcpServer: true,
      },
    };
    const parsed = parseServerInfoStatusPayload(payload);
    expect(parsed).toMatchObject({
      passwordConfigured: true,
      passwordManagedByEnv: false,
      localCredentialAuth: true,
      features: { webPush: false, daemonPasswordManagement: true, daemonAccounts: true },
    });
    expect(ServerInfoStatusPayloadSchema.safeParse(payload).success).toBe(true);
  });

  test("hello accepts optional clientInfo and clientType", () => {
    const parsed = WSHelloMessageSchema.parse({
      type: "hello",
      clientId: "cid_1",
      clientType: "mobile",
      protocolVersion: 1,
      clientInfo: {
        name: "Phone",
        platform: "ios",
        appKind: "mobile",
        osName: "iOS",
        osVersion: "18.3",
        deviceModel: "iPhone",
        browserName: "Safari",
      },
    });
    expect(parsed.clientInfo?.name).toBe("Phone");
    expect(parsed.clientInfo?.platform).toBe("ios");
  });

  test("retires hub connection kinds and the config auth view", () => {
    for (const override of [{ clientType: "hub" }, { transport: "hub" }]) {
      expect(
        DaemonClientsListResponseSchema.safeParse({
          type: "daemon.clients.list.response",
          payload: {
            requestId: "c1",
            sessions: [{ ...sessionSummary, ...override }],
          },
        }).success,
      ).toBe(false);
    }
    expect(Object.keys(MutableDaemonConfigSchema.shape)).not.toContain("auth");
  });
});
