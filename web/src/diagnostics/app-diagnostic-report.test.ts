import { describe, expect, test } from "vitest";
import {
  formatHostRuntimeSection,
  formatServerInfoSection,
  redactAppDiagnosticReport,
} from "./app-diagnostic-report";
import type { HostRuntimeSnapshot } from "@/runtime/host-runtime";
import type { HostProfile } from "@/types/host-connection";
import { defaultHostAppearance } from "@/hosts/appearance";

function makeHost(): HostProfile {
  return {
    serverId: "srv-secret",
    password: "tcp-password",
    label: "Secret host",
    appearance: defaultHostAppearance(),
    lifecycle: {},
    pinnedConnectionId: null,
    createdAt: "2026-06-25T00:00:00.000Z",
    updatedAt: "2026-06-25T00:00:00.000Z",
    connections: [
      {
        id: "direct:secret.example.test:6767",
        type: "directTcp",
        endpoint: "secret.example.test:6767",
        useTls: true,
      },
      {
        id: "relay:relay.secret.test:443",
        type: "relay",
        relayEndpoint: "relay.secret.test:443",
        useTls: true,
        daemonPublicKeyB64: "daemon-public-key-secret",
      },
    ],
  };
}

describe("app diagnostics report", () => {
  test("reports the connected daemon identity and features", () => {
    const report = formatServerInfoSection({
      status: "server_info",
      serverId: "srv-desktop-managed",
      hostname: "desktop-host.local",
      version: "0.1.108",
      features: { webPush: true },
    });

    expect(report).toContain("Server ID: srv-desktop-managed");
    expect(report).toContain("Hostname: desktop-host.local");
    expect(report).toContain("Version: 0.1.108");
    expect(report).toContain("Features: webPush");
  });

  test("formats connection rows without raw connection details", () => {
    const host = makeHost();
    const snapshot: HostRuntimeSnapshot = {
      serverId: host.serverId,
      activeConnectionId: "relay:relay.secret.test:443",
      activeConnection: {
        type: "relay",
        endpoint: "relay.secret.test:443",
        display: "relay",
        useTls: true,
      },
      connectionStatus: "online",
      daemonConnection: null,
      lastError: null,
      helloRejection: null,
      lastOnlineAt: "2026-06-25T00:00:00.000Z",
      agentDirectoryStatus: "ready",
      agentDirectoryError: null,
      hasEverLoadedAgentDirectory: true,
      probeByConnectionId: new Map([
        ["direct:secret.example.test:6767", { status: "available", latencyMs: 42 }],
        ["relay:relay.secret.test:443", { status: "available", latencyMs: 8 }],
      ]),
      connectionGeneration: 1,
      connectionEpoch: 1,
    };

    const report = formatHostRuntimeSection({ host, snapshot });

    expect(report).toContain("direct TCP");
    expect(report).toContain("relay");
    expect(report).not.toContain("secret.example.test");
    expect(report).not.toContain("relay.secret.test");
    expect(report).not.toContain("daemon-public-key-secret");
    expect(report).not.toContain("tcp-password");
  });

  test("redacts saved connection secrets from collected daemon and desktop text", () => {
    const host = makeHost();
    const routeId = "rt-2nrmx77olntinarpfhkhs7win5pheswrd3tjcup6foc3uqkiz4dq";
    const otherRouteId = "rt-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
    host.connections.push({
      id: "relay:wss:relay.secret.test:443",
      type: "relay",
      relayEndpoint: "relay.secret.test:443",
      useTls: true,
      daemonPublicKeyB64: "daemon-public-key-secret",
      routeId,
    } as never);
    const redacted = redactAppDiagnosticReport(
      [
        "Desktop app log tail",
        "secret.example.test:6767",
        "relay.secret.test:443",
        "daemon-public-key-secret",
        "password=tcp-password",
        "byspace://pairing-secret",
        `route=${otherRouteId}`,
        "route: directTcp",
        `routeId: ${otherRouteId}`,
        "routeSecret=json-route-secret",
        `{"routeSecret":"json-route-secret","secretB64Url":"secret-b64-value"}`,
        `Authorization: Bearer preimage.v1.${"A".repeat(43)}`,
        "tcp://secret.example.test:6767?invite=inv_query_secret",
        `{"invite":"inv_json_secret"}`,
        `https://app.example/#offer=secretOfferPayloadWithInvite`,
        `https://app.example/#connect=secretConnectPayload`,
        "byspace_inv_secretToken",
      ].join("\n"),
      [host],
    );

    expect(redacted).not.toContain("secret.example.test");
    expect(redacted).not.toContain("relay.secret.test");
    expect(redacted).not.toContain("daemon-public-key-secret");
    expect(redacted).not.toContain("tcp-password");
    expect(redacted).not.toContain("pairing-secret");
    expect(redacted).not.toContain(routeId);
    expect(redacted).not.toContain(otherRouteId);
    expect(redacted).not.toContain("json-route-secret");
    expect(redacted).not.toContain("secret-b64-value");
    expect(redacted).not.toContain("inv_query_secret");
    expect(redacted).not.toContain("inv_json_secret");
    expect(redacted).not.toContain("secretOfferPayloadWithInvite");
    expect(redacted).not.toContain("secretConnectPayload");
    expect(redacted).not.toContain("byspace_inv_secretToken");
    expect(redacted).not.toContain(`preimage.v1.${"A".repeat(43)}`);
    expect(redacted).toContain("route: directTcp");
  });

  test("includes failure classification and probe details", () => {
    const host = makeHost();
    const snapshot: HostRuntimeSnapshot = {
      serverId: host.serverId,
      activeConnectionId: "relay:relay.secret.test:443",
      activeConnection: {
        type: "relay",
        endpoint: "relay.secret.test:443",
        display: "relay",
        useTls: true,
      },
      connectionStatus: "error",
      daemonConnection: null,
      lastError: "Could not reach the relay",
      lastFailure: {
        kind: "relay_unreachable",
        phase: "relay",
        transport: "relay",
        closeCode: 1006,
        closeReason: "abnormal closure",
        helloRejection: null,
        relayHealth: { reachable: false, status: null, error: "probe timed out" },
        message: "Connection timed out",
        reason: "Connection timed out",
        lastError: "Connection timed out",
        retryable: true,
        retryAction: "retry",
      },
      helloRejection: null,
      lastOnlineAt: null,
      agentDirectoryStatus: "idle",
      agentDirectoryError: null,
      hasEverLoadedAgentDirectory: false,
      probeByConnectionId: new Map([
        [
          "direct:secret.example.test:6767",
          {
            status: "unavailable",
            latencyMs: null,
            failure: "connect ECONNREFUSED",
            failureInfo: {
              kind: "refused",
              phase: "connect",
              transport: "directTcp",
              closeCode: null,
              closeReason: null,
              helloRejection: null,
              relayHealth: null,
              message: "connect ECONNREFUSED",
              reason: null,
              lastError: null,
              retryable: true,
              retryAction: "retry",
            },
          },
        ],
      ]),
      connectionGeneration: 1,
      connectionEpoch: 1,
    };
    const report = formatHostRuntimeSection({ host, snapshot });
    expect(report).toContain("Failure kind: relay_unreachable");
    expect(report).toContain("Failure phase: relay");
    expect(report).toContain("Failure close code: 1006");
    expect(report).toContain("Relay health probe: unreachable");
    expect(report).toContain("failure=refused");
    expect(report).toContain("connect ECONNREFUSED");
  });
});
