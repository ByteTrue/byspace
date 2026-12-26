import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DaemonHelloRejectedError, type DaemonConnectionConfig } from "@/daemon/daemon-connection";

import type { DaemonConnectionDependencies, DaemonProbeConnection } from "./test-daemon-connection";
import { classifyConnectionFailure } from "@/hosts/connection-failure";

class FakeDaemonConnection implements DaemonProbeConnection {
  readonly lastError: string | null;

  constructor(
    private readonly probe: FakeDaemonProbe,
    readonly config: DaemonConnectionConfig,
  ) {
    this.lastError = probe.nextLastError;
  }

  async connect(): Promise<void> {
    if (this.probe.nextConnectError) {
      throw this.probe.nextConnectError;
    }
  }

  readonly mcp = {
    getLastServerInfoMessage: () => ({
      serverId: "srv_probe_test",
      hostname: "probe-host",
    }),
  };

  async close(): Promise<void> {
    this.probe.closedConnections.push(this);
  }
}

class FakeDaemonProbe {
  createdConnections: FakeDaemonConnection[] = [];
  closedConnections: FakeDaemonConnection[] = [];
  connectionIdsRequested = 0;
  nextConnectError: Error | null = null;
  nextLastError: string | null = null;

  readonly deps: DaemonConnectionDependencies<FakeDaemonConnection> = {
    getConnectionId: async () => {
      this.connectionIdsRequested += 1;
      return "cid_shared_probe_test";
    },
    resolveAppVersion: () => null,
    createConnection: (config) => {
      const connection = new FakeDaemonConnection(this, config);
      this.createdConnections.push(connection);
      return connection;
    },
  };

  failNextConnection(error: Error, lastError: string | null): void {
    this.nextConnectError = error;
    this.nextLastError = lastError;
  }

  createdConfigs(): DaemonConnectionConfig[] {
    return this.createdConnections.map((connection) => connection.config);
  }
}

describe("test-daemon-connection connectToDaemon", () => {
  let probe: FakeDaemonProbe;

  beforeEach(() => {
    vi.stubGlobal("__DEV__", false);
    probe = new FakeDaemonProbe();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("rejects insecure direct TCP from hosted HTTPS before creating a connection", async () => {
    vi.stubGlobal("window", { location: { protocol: "https:" } });
    const { connectToDaemon } = await import("./test-daemon-connection");

    await expect(
      connectToDaemon(
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "192.168.1.20:6767",
        },
        undefined,
        probe.deps,
      ),
    ).rejects.toThrow(
      "Insecure direct connections are unavailable from hosted HTTPS pages. Enable SSL or the relay.",
    );
    expect(probe.createdConnections).toHaveLength(0);
    expect(probe.connectionIdsRequested).toBe(0);
  });

  it("allows loopback direct TCP from hosted HTTPS", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    for (const endpoint of [
      "localhost:6767",
      "dev.localhost:6767",
      "127.0.0.1:6767",
      "[::1]:6767",
    ]) {
      const result = await connectToDaemon(
        {
          id: `direct:${endpoint}`,
          type: "directTcp",
          endpoint,
        },
        {
          browserContext: { isWeb: true, protocol: "https:" },
        },
        probe.deps,
      );
      await result.connection.close();
    }

    expect(probe.createdConnections).toHaveLength(4);
  });

  it("allows TLS direct TCP, relay, HTTP, and non-web connections", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    const tlsResult = await connectToDaemon(
      {
        id: "direct:lan:6767",
        type: "directTcp",
        endpoint: "192.168.1.20:6767",
        useTls: true,
      },
      { browserContext: { isWeb: true, protocol: "https:" } },
      probe.deps,
    );
    await tlsResult.connection.close();

    const relayResult = await connectToDaemon(
      {
        id: "relay:relay.example:443",
        type: "relay",
        relayEndpoint: "relay.example:443",
        useTls: false,
        daemonPublicKeyB64: "pubkey",
      },
      {
        serverId: "srv_probe_test",
        browserContext: { isWeb: true, protocol: "https:" },
      },
      probe.deps,
    );
    await relayResult.connection.close();

    const httpResult = await connectToDaemon(
      {
        id: "direct:lan:6767",
        type: "directTcp",
        endpoint: "192.168.1.20:6767",
      },
      { browserContext: { isWeb: true, protocol: "http:" } },
      probe.deps,
    );
    await httpResult.connection.close();

    const nativeResult = await connectToDaemon(
      {
        id: "direct:lan:6767",
        type: "directTcp",
        endpoint: "192.168.1.20:6767",
      },
      { browserContext: { isWeb: false, protocol: "https:" } },
      probe.deps,
    );
    await nativeResult.connection.close();

    expect(probe.createdConnections).toHaveLength(4);
    expect(probe.createdConfigs()[0]?.url).toMatch(/^wss:\/\//);
  });

  it("reuses the app connection id for direct connections", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    const first = await connectToDaemon(
      {
        id: "direct:lan:6767",
        type: "directTcp",
        endpoint: "lan:6767",
      },
      undefined,
      probe.deps,
    );
    await first.connection.close();

    const second = await connectToDaemon(
      {
        id: "direct:lan:6767",
        type: "directTcp",
        endpoint: "lan:6767",
      },
      undefined,
      probe.deps,
    );
    await second.connection.close();

    const [firstConfig, secondConfig] = probe.createdConfigs();
    expect(firstConfig?.connectionId).toBe("cid_shared_probe_test");
    expect(secondConfig?.connectionId).toBe("cid_shared_probe_test");
    expect(probe.connectionIdsRequested).toBe(2);
  });

  it("keeps direct TCP probes on the renderer WebSocket", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    const deps = {
      ...probe.deps,
      createWebSocketTransportFactory: () => {
        throw new Error("Direct TCP must not use the desktop WebSocket bridge");
      },
    };

    const result = await connectToDaemon(
      {
        id: "direct:lan:6767",
        type: "directTcp",
        endpoint: "lan:6767",
      },
      undefined,
      deps,
    );
    await result.connection.close();

    expect(probe.createdConfigs()[0]?.transportFactory).toBeUndefined();
  });

  it("passes direct TCP connection passwords into the connection config", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    const result = await connectToDaemon(
      {
        id: "direct:lan:6767",
        type: "directTcp",
        endpoint: "lan:6767",
      },
      { password: "shared-secret" },
      probe.deps,
    );
    await result.connection.close();

    expect(probe.createdConfigs()[0]?.password).toBe("shared-secret");
  });

  it("passes performance tracing into the daemon connection", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    const trace = {
      isEnabled: () => true,
      beginSection: vi.fn(),
      endSection: vi.fn(),
    };
    const result = await connectToDaemon(
      {
        id: "direct:lan:6767",
        type: "directTcp",
        endpoint: "lan:6767",
      },
      { trace },
      probe.deps,
    );
    await result.connection.close();

    expect(probe.createdConfigs()[0]?.trace).toBe(trace);
  });

  it("uses relay TLS from the stored connection", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    const tlsResult = await connectToDaemon(
      {
        id: "relay:wss:[::1]:443",
        type: "relay",
        relayEndpoint: "[::1]:443",
        useTls: true,
        daemonPublicKeyB64: "pubkey",
      },
      { serverId: "srv_probe_test" },
      probe.deps,
    );
    await tlsResult.connection.close();

    const plainResult = await connectToDaemon(
      {
        id: "relay:relay.byspace.cc.cd:443",
        type: "relay",
        relayEndpoint: "relay.byspace.cc.cd:443",
        useTls: false,
        daemonPublicKeyB64: "pubkey",
      },
      { serverId: "srv_probe_test" },
      probe.deps,
    );
    await plainResult.connection.close();

    expect(probe.createdConfigs()[0]?.url).toMatch(/^wss:\/\/\[::1\]\/ws\?/);
    expect(probe.createdConfigs()[1]?.url).toMatch(/^ws:\/\/relay\.byspace\.cc\.cd:443\/ws\?/);
  });

  it("surfaces a relay auth rejection as an incorrect password", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    probe.failNextConnection(
      new DaemonHelloRejectedError({ reason: "incorrect_password", accepts: ["password"] }),
      "Incorrect password",
    );

    await expect(
      connectToDaemon(
        {
          id: "relay:wss:relay.example:443",
          type: "relay",
          relayEndpoint: "relay.example:443",
          useTls: true,
          daemonPublicKeyB64: "pubkey",
        },
        { serverId: "srv_probe_test", password: "wrong-secret" },
        probe.deps,
      ),
    ).rejects.toMatchObject({
      message: "Incorrect password",
    });
  });

  // 4001 is the daemon's hello deadline and 1006 is an abnormal drop. Calling either a password
  // error hides a relay outage behind "Incorrect password" on the pairing form.
  it("keeps a relay hello timeout or abnormal drop out of the password error", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");

    for (const lastError of ["Transport closed (code 4001)", "Transport closed (code 1006)"]) {
      probe.failNextConnection(new Error(lastError), lastError);
      await expect(
        connectToDaemon(
          {
            id: "relay:wss:relay.example:443",
            type: "relay",
            relayEndpoint: "relay.example:443",
            useTls: true,
            daemonPublicKeyB64: "pubkey",
          },
          { serverId: "srv_probe_test", password: "shared-secret" },
          probe.deps,
        ),
      ).rejects.toMatchObject({ message: lastError });
    }
  });

  it("surfaces a direct missing-password refusal as password required", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    probe.failNextConnection(
      new DaemonHelloRejectedError({ reason: "password_required", accepts: ["password"] }),
      "Password required",
    );

    await expect(
      connectToDaemon(
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
        undefined,
        probe.deps,
      ),
    ).rejects.toMatchObject({
      message: "Password required",
    });
  });

  it("keeps generic transport failures generic when a password was supplied", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    probe.failNextConnection(new Error("Transport error"), "Transport error");

    await expect(
      connectToDaemon(
        {
          id: "direct:lan:6767",
          type: "directTcp",
          endpoint: "lan:6767",
        },
        { password: "shared-secret" },
        probe.deps,
      ),
    ).rejects.toMatchObject({
      message: "Transport error",
    });
  });

  it("probes relay health after a relay failure and classifies an unreachable relay", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    const probes: Array<{ endpoint: string; useTls: boolean }> = [];
    const deps = {
      ...probe.deps,
      probeRelayHealth: async (input: { endpoint: string; useTls: boolean }) => {
        probes.push({ endpoint: input.endpoint, useTls: input.useTls });
        return { reachable: false, status: null, error: "health check timed out" };
      },
    };
    probe.failNextConnection(new Error("Connection timed out"), "Connection timed out");

    const error = await connectToDaemon(
      {
        id: "relay:wss:relay.example:443",
        type: "relay",
        relayEndpoint: "relay.example:443",
        useTls: true,
        daemonPublicKeyB64: "pubkey",
      },
      { serverId: "srv_probe_test" },
      deps,
    ).catch((caught: unknown) => caught);

    expect(probes).toEqual([{ endpoint: "relay.example:443", useTls: true }]);
    expect(error).toMatchObject({
      transport: "relay",
      relayHealth: { reachable: false },
    });
    expect(classifyConnectionFailure(error, { connectionType: "relay" })).toMatchObject({
      kind: "relay_unreachable",
      phase: "relay",
    });
  });

  it("keeps the original relay failure when the best-effort health probe throws", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    const deps = {
      ...probe.deps,
      probeRelayHealth: async () => {
        throw new Error("probe crashed");
      },
    };
    probe.failNextConnection(new Error("Connection timed out"), "Connection timed out");

    const error = await connectToDaemon(
      {
        id: "relay:wss:relay.example:443",
        type: "relay",
        relayEndpoint: "relay.example:443",
        useTls: true,
        daemonPublicKeyB64: "pubkey",
      },
      { serverId: "srv_probe_test" },
      deps,
    ).catch((caught: unknown) => caught);

    expect(error).toMatchObject({
      message: "Connection timed out",
      relayHealth: { reachable: false, error: "probe crashed" },
    });
  });

  it("does not probe relay health for an E2EE handshake or hello refusal", async () => {
    const { connectToDaemon } = await import("./test-daemon-connection");
    let probeCalls = 0;
    const deps = {
      ...probe.deps,
      probeRelayHealth: async () => {
        probeCalls += 1;
        return { reachable: false };
      },
    };
    probe.failNextConnection(new Error("E2EE handshake failed"), "E2EE handshake failed");
    await connectToDaemon(
      {
        id: "relay:wss:relay.example:443",
        type: "relay",
        relayEndpoint: "relay.example:443",
        useTls: true,
        daemonPublicKeyB64: "pubkey",
      },
      { serverId: "srv_probe_test" },
      deps,
    ).catch(() => undefined);
    expect(probeCalls).toBe(0);

    probe.failNextConnection(
      new DaemonHelloRejectedError({ reason: "incompatible_protocol", accepts: [] }),
      "Incompatible protocol version",
    );
    await connectToDaemon(
      {
        id: "relay:wss:relay.example:443",
        type: "relay",
        relayEndpoint: "relay.example:443",
        useTls: true,
        daemonPublicKeyB64: "pubkey",
      },
      { serverId: "srv_probe_test" },
      deps,
    ).catch(() => undefined);
    expect(probeCalls).toBe(0);
  });
});
