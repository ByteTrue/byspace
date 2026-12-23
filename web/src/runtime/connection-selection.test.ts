import { describe, expect, it } from "vitest";
import type { HostConnection } from "@/types/host-connection";
import {
  isProbeHealthy,
  probeLatencyMs,
  selectFirstHealthyConnection,
  selectSettledFirstHealthyConnection,
  type ConnectionCandidate,
  type ConnectionProbeState,
} from "./connection-selection";

function makeDirect(id: string, endpoint: string): HostConnection {
  return { id, type: "directTcp", endpoint };
}

function makeRelay(id: string, relayEndpoint: string, daemonPublicKeyB64 = "abc"): HostConnection {
  return { id, type: "relay", relayEndpoint, daemonPublicKeyB64 };
}

function candidate(connection: HostConnection): ConnectionCandidate {
  return { connectionId: connection.id, connection };
}

function probes(input: Record<string, ConnectionProbeState>): Map<string, ConnectionProbeState> {
  return new Map(Object.entries(input));
}

describe("selectFirstHealthyConnection", () => {
  it("returns the first healthy route in saved order regardless of latency", () => {
    const candidates = [
      candidate(makeDirect("direct:a", "a:6777")),
      candidate(makeRelay("relay:b", "relay.example:443")),
      candidate(makeDirect("direct:c", "c:6777")),
    ];
    expect(
      selectFirstHealthyConnection({
        candidates,
        probeByConnectionId: probes({
          "direct:a": { status: "available", latencyMs: 84 },
          "relay:b": { status: "available", latencyMs: 12 },
          "direct:c": { status: "available", latencyMs: 41 },
        }),
      }),
    ).toBe("direct:a");
  });

  it("skips unavailable routes and picks the next healthy saved route", () => {
    const candidates = [
      candidate(makeDirect("direct:a", "a:6777")),
      candidate(makeRelay("relay:b", "relay.example:443")),
      candidate(makeDirect("direct:c", "c:6777")),
    ];
    expect(
      selectFirstHealthyConnection({
        candidates,
        probeByConnectionId: probes({
          "direct:a": { status: "unavailable", latencyMs: null },
          "relay:b": { status: "pending", latencyMs: null },
          "direct:c": { status: "available", latencyMs: 41 },
        }),
      }),
    ).toBe("direct:c");
  });

  it("returns null when no route is healthy", () => {
    expect(
      selectFirstHealthyConnection({
        candidates: [candidate(makeDirect("direct:a", "a:6777"))],
        probeByConnectionId: probes({
          "direct:a": { status: "unavailable", latencyMs: null },
        }),
      }),
    ).toBeNull();
    expect(
      selectFirstHealthyConnection({ candidates: [], probeByConnectionId: new Map() }),
    ).toBeNull();
  });
});

describe("pinned route selection", () => {
  const candidates = [
    candidate(makeDirect("direct:a", "a:6777")),
    candidate(makeRelay("relay:b", "relay.example:443")),
  ];

  it("selects only the pinned route even when earlier routes are healthy", () => {
    const probeByConnectionId = probes({
      "direct:a": { status: "available", latencyMs: 5 },
      "relay:b": { status: "available", latencyMs: 80 },
    });
    expect(
      selectFirstHealthyConnection({
        candidates,
        probeByConnectionId,
        pinnedConnectionId: "relay:b",
      }),
    ).toBe("relay:b");
    expect(
      selectFirstHealthyConnection({
        candidates,
        probeByConnectionId: probes({
          "direct:a": { status: "available", latencyMs: 5 },
          "relay:b": { status: "unavailable", latencyMs: null },
        }),
        pinnedConnectionId: "relay:b",
      }),
    ).toBeNull();
  });

  it("waits for the pinned probe and never falls back to another healthy route", () => {
    expect(
      selectSettledFirstHealthyConnection({
        candidates,
        probeByConnectionId: probes({
          "direct:a": { status: "available", latencyMs: 5 },
          "relay:b": { status: "pending", latencyMs: null },
        }),
        pinnedConnectionId: "relay:b",
      }),
    ).toBeUndefined();
    expect(
      selectSettledFirstHealthyConnection({
        candidates,
        probeByConnectionId: probes({
          "direct:a": { status: "available", latencyMs: 5 },
          "relay:b": { status: "unavailable", latencyMs: null },
        }),
        pinnedConnectionId: "relay:b",
      }),
    ).toBeNull();
  });
});

describe("selectSettledFirstHealthyConnection", () => {
  it("keeps waiting while an earlier saved route is still pending", () => {
    const candidates = [
      candidate(makeDirect("direct:a", "a:6777")),
      candidate(makeRelay("relay:b", "relay.example:443")),
    ];
    expect(
      selectSettledFirstHealthyConnection({
        candidates,
        probeByConnectionId: probes({
          "direct:a": { status: "pending", latencyMs: null },
          "relay:b": { status: "available", latencyMs: 5 },
        }),
      }),
    ).toBeUndefined();
  });

  it("selects a later healthy route once earlier routes are unavailable", () => {
    const candidates = [
      candidate(makeDirect("direct:a", "a:6777")),
      candidate(makeRelay("relay:b", "relay.example:443")),
    ];
    expect(
      selectSettledFirstHealthyConnection({
        candidates,
        probeByConnectionId: probes({
          "direct:a": { status: "unavailable", latencyMs: null },
          "relay:b": { status: "available", latencyMs: 5 },
        }),
      }),
    ).toBe("relay:b");
  });
});

describe("probe latency helpers", () => {
  it("keeps a last-known latency on unavailable and pending probes", () => {
    expect(probeLatencyMs({ status: "available", latencyMs: 24 })).toBe(24);
    expect(probeLatencyMs({ status: "pending", latencyMs: 24 })).toBe(24);
    expect(probeLatencyMs({ status: "unavailable", latencyMs: 24 })).toBe(24);
    expect(probeLatencyMs({ status: "unavailable", latencyMs: null })).toBeNull();
    expect(probeLatencyMs(undefined)).toBeNull();
  });

  it("treats only available probes with a finite latency as healthy", () => {
    expect(isProbeHealthy({ status: "available", latencyMs: 24 })).toBe(true);
    expect(isProbeHealthy({ status: "available", latencyMs: Number.NaN })).toBe(false);
    expect(isProbeHealthy({ status: "pending", latencyMs: 24 })).toBe(false);
    expect(isProbeHealthy({ status: "unavailable", latencyMs: 24 })).toBe(false);
  });
});
