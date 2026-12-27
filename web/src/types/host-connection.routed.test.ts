import { expect, test } from "vitest";
import {
  createRemoteSshHostConnection,
  createRoutedHostConnection,
  hostConnectionUri,
  normalizeStoredHostProfile,
} from "./host-connection";

test("normalizes and compares remote SSH and routed connections", () => {
  const ssh = createRemoteSshHostConnection({
    host: "me@build-box",
    sshPort: 2222,
    daemonPort: 7000,
  });
  expect(ssh).toEqual({
    id: "ssh:me%40build-box:2222:7000",
    type: "remoteSsh",
    host: "me@build-box",
    sshPort: 2222,
    daemonPort: 7000,
  });
  expect(hostConnectionUri(ssh, "srv_1")).toBe("ssh://me@build-box:2222?daemonPort=7000");
  expect(
    hostConnectionUri(createRemoteSshHostConnection({ host: "box", daemonPort: 6777 }), "srv_1"),
  ).toBe("ssh://box");
  expect(
    hostConnectionUri(createRemoteSshHostConnection({ host: "box", daemonPort: 6767 }), "srv_1"),
  ).toBe("ssh://box?daemonPort=6767");
  expect(() => createRemoteSshHostConnection({ host: "-bad" })).toThrow("SSH host is invalid");
  expect(() => createRemoteSshHostConnection({ host: "box", sshPort: 70000 })).toThrow();

  const routed = createRoutedHostConnection("srv_origin");
  expect(routed).toEqual({ id: "routed:srv_origin", type: "routed", originServerId: "srv_origin" });
  expect(hostConnectionUri(routed, "srv_1")).toBeNull();

  const profile = normalizeStoredHostProfile({
    serverId: "srv_1",
    label: "Box",
    connections: [
      { id: "ssh:me%40box::", type: "remoteSsh", host: "me@box" },
      { id: "routed:srv_origin", type: "routed", originServerId: "srv_origin" },
    ],
  });
  expect(profile?.connections).toEqual([
    { id: "ssh:me%40box::", type: "remoteSsh", host: "me@box" },
    { id: "routed:srv_origin", type: "routed", originServerId: "srv_origin" },
  ]);
});
