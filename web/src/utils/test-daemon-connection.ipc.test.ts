import { describe, expect, test } from "vitest";
import { buildConnectionConfig } from "./test-daemon-connection";

const deps = {
  getConnectionId: async () => "cid_ipc",
  resolveAppVersion: () => "0.37.1",
};

describe("local IPC connection configs", () => {
  test("directSocket uses the unix WebSocket URL and keeps the password", async () => {
    const config = await buildConnectionConfig(
      { id: "socket:/tmp/byspace.sock", type: "directSocket", path: "/tmp/byspace.sock" },
      "srv_local",
      { password: "owner-password" },
      deps,
    );
    expect(config.url).toBe("ws+unix:///tmp/byspace.sock:/ws");
    expect(config.password).toBe("owner-password");
  });

  test("directPipe uses the localhost WebSocket URL", async () => {
    const config = await buildConnectionConfig(
      {
        id: "pipe:\\\\.\\pipe\\byspace-owner",
        type: "directPipe",
        path: "\\\\.\\pipe\\byspace-owner",
      },
      "srv_local",
      {},
      deps,
    );
    expect(config.url).toBe("ws://localhost/ws");
  });
});
