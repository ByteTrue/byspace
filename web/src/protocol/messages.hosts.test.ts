import { expect, test } from "vitest";
import {
  HostDirectorySchema,
  HostSummarySchema,
  HostUpdateSchema,
  HostsAddRequestSchema,
  HostsRouteFrameRequestSchema,
  WSHelloMessageSchema,
} from "./messages";

test("host protocol schemas validate summaries, requests and hello host links", () => {
  const host = HostSummarySchema.parse({
    registrationId: "hst_1",
    serverId: "srv_b",
    label: null,
    source: { id: "owner", key: "k" },
    metadata: { team: "infra" },
    enabled: true,
    status: "online",
    targetDescription: "tcp://10.0.0.5:6777",
    lastOnlineAt: "2026-01-01T00:00:00Z",
    nextRetryAt: null,
    error: null,
    version: "1.0.0",
    permissions: ["daemon.read", "tunnel.manage"],
    connectedAt: "2026-01-01T00:00:00Z",
  });
  expect(host.source).toEqual({ id: "owner", key: "k" });
  expect(
    HostDirectorySchema.parse({ self: { serverId: "srv_a", label: "A" }, hosts: [host] }).hosts,
  ).toHaveLength(1);
  expect(
    HostsAddRequestSchema.parse({
      type: "hosts.add.request",
      requestId: "r1",
      input: { connection: "tcp://10.0.0.5:6777?password=x", sourceKey: "k" },
    }).input.sourceKey,
  ).toBe("k");
  expect(
    HostUpdateSchema.parse({ connection: "127.0.0.1:2", replaceIdentity: true }).replaceIdentity,
  ).toBe(true);
  expect(
    HostsRouteFrameRequestSchema.parse({
      type: "hosts.route.frame.request",
      routeId: "r",
      data: "{}",
      binary: false,
    }).binary,
  ).toBe(false);
  expect(
    WSHelloMessageSchema.parse({
      type: "hello",
      clientId: "host-link-a",
      clientType: "cli",
      protocolVersion: 1,
      hostLink: true,
      routed: true,
      producer: { serverId: "srv_a", sourceId: "owner" },
      sessionPermissions: ["daemon.read"],
    }).hostLink,
  ).toBe(true);
});
