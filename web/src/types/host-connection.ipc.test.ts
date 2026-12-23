import { describe, expect, test } from "vitest";
import {
  connectionFromListen,
  normalizeStoredHostProfile,
  type HostProfile,
} from "./host-connection";
import { describeHostConnection } from "@/hosts/connection-display";
import { orderConnectionsByPriority } from "@/runtime/connection-selection";

describe("local IPC host connections", () => {
  test("connectionFromListen parses unix sockets and windows named pipes", () => {
    expect(connectionFromListen("unix:///tmp/byspace.sock")).toEqual({
      id: "socket:/tmp/byspace.sock",
      type: "directSocket",
      path: "/tmp/byspace.sock",
    });
    expect(connectionFromListen("/tmp/byspace.sock")).toEqual({
      id: "socket:/tmp/byspace.sock",
      type: "directSocket",
      path: "/tmp/byspace.sock",
    });
    expect(connectionFromListen("pipe://\\\\.\\pipe\\byspace-owner")).toEqual({
      id: "pipe:\\\\.\\pipe\\byspace-owner",
      type: "directPipe",
      path: "\\\\.\\pipe\\byspace-owner",
    });
    expect(connectionFromListen("\\\\.\\pipe\\byspace-owner")).toEqual({
      id: "pipe:\\\\.\\pipe\\byspace-owner",
      type: "directPipe",
      path: "\\\\.\\pipe\\byspace-owner",
    });
  });

  test("stored profiles keep socket and named-pipe routes alongside TCP", () => {
    const profile = normalizeStoredHostProfile({
      serverId: "srv_local",
      label: "Local",
      connections: [
        { type: "directTcp", endpoint: "127.0.0.1:6777", useTls: false },
        { type: "directSocket", path: "/tmp/byspace.sock" },
        { type: "directPipe", path: "\\\\.\\pipe\\byspace-owner" },
      ],
      preferredConnectionId: "direct:localhost:6777",
    });
    expect(profile?.connections).toEqual([
      { id: "direct:localhost:6777", type: "directTcp", endpoint: "localhost:6777", useTls: false },
      { id: "socket:/tmp/byspace.sock", type: "directSocket", path: "/tmp/byspace.sock" },
      {
        id: "pipe:\\\\.\\pipe\\byspace-owner",
        type: "directPipe",
        path: "\\\\.\\pipe\\byspace-owner",
      },
    ]);
  });

  test("local IPC routes outrank network routes and have local display labels", () => {
    const host: Pick<HostProfile, "connections" | "preferredConnectionId"> = {
      connections: [
        { id: "direct:lan:6777", type: "directTcp", endpoint: "lan:6777" },
        { id: "socket:/tmp/byspace.sock", type: "directSocket", path: "/tmp/byspace.sock" },
        {
          id: "relay:relay:443",
          type: "relay",
          relayEndpoint: "relay:443",
          daemonPublicKeyB64: "pk",
        },
      ],
      preferredConnectionId: "direct:lan:6777",
    };
    expect(orderConnectionsByPriority(host).map((connection) => connection.id)).toEqual([
      "socket:/tmp/byspace.sock",
      "direct:lan:6777",
      "relay:relay:443",
    ]);
    expect(
      describeHostConnection({ id: "s", type: "directSocket", path: "/tmp/byspace.sock" }),
    ).toEqual({ kind: "local", detail: "/tmp/byspace.sock" });
    expect(
      describeHostConnection({
        id: "p",
        type: "directPipe",
        path: "\\\\.\\pipe\\byspace-owner",
      }),
    ).toEqual({ kind: "local", detail: "byspace-owner" });
  });
});
