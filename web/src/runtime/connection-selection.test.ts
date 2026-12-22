import { describe, expect, it } from "vitest";
import type { HostConnection } from "@/types/host-connection";
import {
  isLocalIpcConnection,
  orderConnectionsByPriority,
  selectBestConnection,
  shouldSwitchConnection,
  type ConnectionCandidate,
  type ConnectionProbeState,
} from "./connection-selection";

function makeDirect(id: string, endpoint: string): HostConnection {
  return { id, type: "directTcp", endpoint };
}

function makeRelay(id: string, relayEndpoint: string, daemonPublicKeyB64 = "abc"): HostConnection {
  return { id, type: "relay", relayEndpoint, daemonPublicKeyB64 };
}

describe("orderConnectionsByPriority", () => {
  it("promotes the preferred route without mutating the saved order", () => {
    const connections = [
      makeDirect("direct:a", "a:6767"),
      makeRelay("relay:b", "relay.example:443"),
    ];

    const ordered = orderConnectionsByPriority({
      connections,
      preferredConnectionId: "relay:b",
    });

    expect(ordered.map((connection) => connection.id)).toEqual(["relay:b", "direct:a"]);
    expect(connections.map((connection) => connection.id)).toEqual(["direct:a", "relay:b"]);
  });
});

function probes(input: Record<string, ConnectionProbeState>): Map<string, ConnectionProbeState> {
  return new Map(Object.entries(input));
}

function candidate(connection: HostConnection): ConnectionCandidate {
  return { connectionId: connection.id, connection };
}

function makeSocket(id: string, path: string): HostConnection {
  return { id, type: "directSocket", path };
}

describe("isLocalIpcConnection", () => {
  it("recognizes sockets and named pipes as local IPC", () => {
    expect(isLocalIpcConnection(makeSocket("s", "/tmp/a.sock"))).toBe(true);
    expect(
      isLocalIpcConnection({ id: "p", type: "directPipe", path: "\\\\.\\pipe\\byspace" }),
    ).toBe(true);
    expect(isLocalIpcConnection(makeDirect("d", "a:6777"))).toBe(false);
    expect(isLocalIpcConnection(makeRelay("r", "relay.example:443"))).toBe(false);
  });
});

describe("selectBestConnection", () => {
  it("picks the available network connection with lowest latency", () => {
    const candidates = [
      candidate(makeDirect("direct:a", "a:6777")),
      candidate(makeRelay("relay:b", "relay.example:443")),
      candidate(makeDirect("direct:c", "c:6777")),
    ];
    expect(
      selectBestConnection({
        candidates,
        probeByConnectionId: probes({
          "direct:a": { status: "available", latencyMs: 84 },
          "relay:b": { status: "available", latencyMs: 12 },
          "direct:c": { status: "available", latencyMs: 41 },
        }),
      }),
    ).toBe("relay:b");
  });

  it("prefers an available local IPC route over a faster network route", () => {
    const candidates = [
      candidate(makeRelay("relay:b", "relay.example:443")),
      candidate(makeSocket("socket:a", "/tmp/a.sock")),
    ];
    expect(
      selectBestConnection({
        candidates,
        probeByConnectionId: probes({
          "relay:b": { status: "available", latencyMs: 5 },
          "socket:a": { status: "available", latencyMs: 90 },
        }),
      }),
    ).toBe("socket:a");
  });

  it("picks the fastest local IPC route when more than one is available", () => {
    const candidates = [
      candidate(makeSocket("socket:slow", "/tmp/slow.sock")),
      candidate(makeSocket("socket:fast", "/tmp/fast.sock")),
      candidate(makeRelay("relay:b", "relay.example:443")),
    ];
    expect(
      selectBestConnection({
        candidates,
        probeByConnectionId: probes({
          "socket:slow": { status: "available", latencyMs: 30 },
          "socket:fast": { status: "available", latencyMs: 12 },
          "relay:b": { status: "available", latencyMs: 3 },
        }),
      }),
    ).toBe("socket:fast");
  });

  it("honors a preferred local IPC route over another healthy local IPC route", () => {
    const preferredSocket = makeSocket("socket:preferred", "/tmp/preferred.sock");
    const fasterSocket = makeSocket("socket:faster", "/tmp/faster.sock");
    expect(
      selectBestConnection({
        candidates: [candidate(preferredSocket), candidate(fasterSocket)],
        probeByConnectionId: probes({
          "socket:preferred": { status: "available", latencyMs: 80 },
          "socket:faster": { status: "available", latencyMs: 10 },
        }),
        preferredConnectionId: "socket:preferred",
      }),
    ).toBe("socket:preferred");
  });

  it("ignores unavailable and pending probes", () => {
    const candidates = [
      candidate(makeDirect("direct:a", "a:6777")),
      candidate(makeRelay("relay:b", "relay.example:443")),
      candidate(makeDirect("direct:c", "c:6777")),
    ];
    expect(
      selectBestConnection({
        candidates,
        probeByConnectionId: probes({
          "direct:a": { status: "pending", latencyMs: null },
          "relay:b": { status: "unavailable", latencyMs: null },
          "direct:c": { status: "available", latencyMs: 41 },
        }),
      }),
    ).toBe("direct:c");
  });

  it("returns null when no candidates are available", () => {
    expect(
      selectBestConnection({
        candidates: [candidate(makeDirect("direct:a", "a:6777"))],
        probeByConnectionId: probes({
          "direct:a": { status: "unavailable", latencyMs: null },
        }),
      }),
    ).toBeNull();
    expect(selectBestConnection({ candidates: [], probeByConnectionId: new Map() })).toBeNull();
  });
});

describe("shouldSwitchConnection", () => {
  const direct = makeDirect("direct:a", "a:6777");
  const relay = makeRelay("relay:b", "relay.example:443");
  const socket = makeSocket("socket:s", "/tmp/a.sock");

  it("upgrades to an available local IPC route regardless of its latency", () => {
    expect(
      shouldSwitchConnection({
        activeConnection: relay,
        activeLatencyMs: 5,
        candidateConnection: socket,
        candidateLatencyMs: 120,
      }),
    ).toBe(true);
  });

  it("never downgrades from local IPC to a faster network route", () => {
    expect(
      shouldSwitchConnection({
        activeConnection: socket,
        activeLatencyMs: 120,
        candidateConnection: relay,
        candidateLatencyMs: 5,
      }),
    ).toBe(false);
  });

  it("requires both 40ms and 35% improvement before switching network routes", () => {
    expect(
      shouldSwitchConnection({
        activeConnection: direct,
        activeLatencyMs: 100,
        candidateConnection: relay,
        candidateLatencyMs: 20,
      }),
    ).toBe(true);
    // Exactly 40ms and 80% is enough.
    expect(
      shouldSwitchConnection({
        activeConnection: direct,
        activeLatencyMs: 50,
        candidateConnection: relay,
        candidateLatencyMs: 10,
      }),
    ).toBe(true);
    // Less than 40ms is not enough even when the relative gain is large.
    expect(
      shouldSwitchConnection({
        activeConnection: direct,
        activeLatencyMs: 30,
        candidateConnection: relay,
        candidateLatencyMs: 1,
      }),
    ).toBe(false);
    // More than 40ms is not enough when the gain is under 35%.
    expect(
      shouldSwitchConnection({
        activeConnection: direct,
        activeLatencyMs: 180,
        candidateConnection: relay,
        candidateLatencyMs: 120,
      }),
    ).toBe(false);
    // Exactly 35% improvement and over 40ms switches.
    expect(
      shouldSwitchConnection({
        activeConnection: direct,
        activeLatencyMs: 200,
        candidateConnection: relay,
        candidateLatencyMs: 130,
      }),
    ).toBe(true);
  });

  it("does not switch to a slower or equal route", () => {
    expect(
      shouldSwitchConnection({
        activeConnection: direct,
        activeLatencyMs: 20,
        candidateConnection: relay,
        candidateLatencyMs: 20,
      }),
    ).toBe(false);
    expect(
      shouldSwitchConnection({
        activeConnection: direct,
        activeLatencyMs: 20,
        candidateConnection: relay,
        candidateLatencyMs: 80,
      }),
    ).toBe(false);
  });
});
