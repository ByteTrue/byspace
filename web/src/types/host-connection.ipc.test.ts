import { describe, expect, test } from "vitest";
import { connectionFromListen, normalizeStoredHostProfile } from "./host-connection";
import { describeHostConnection } from "@/hosts/connection-display";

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

  test("preserves saved order across local IPC and network routes and gives them local display labels", () => {
    const profile = normalizeStoredHostProfile({
      serverId: "srv_local",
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
    });
    expect(profile?.connections.map((connection) => connection.id)).toEqual([
      "direct:lan:6777",
      "socket:/tmp/byspace.sock",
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
