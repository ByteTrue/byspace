import { describe, expect, it } from "vitest";
import type { HostConnection } from "@/types/host-connection";
import { orderConnectionsByPriority } from "./connection-selection";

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
