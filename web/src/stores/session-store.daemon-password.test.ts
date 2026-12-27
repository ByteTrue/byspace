import { describe, expect, test } from "vitest";
import { daemonServerInfoFromPayload, useSessionStore } from "./session-store";

describe("session store daemon server info", () => {
  test("keeps password status, local credential auth, permissions, and runtime-state flags", () => {
    const store = useSessionStore;
    store.getState().initializeSession("srv_pw", null);
    store.getState().updateSessionServerInfo(
      "srv_pw",
      daemonServerInfoFromPayload({
        status: "server_info",
        serverId: "srv_pw",
        hostname: "host",
        version: "0.37.1",
        permissions: ["daemon.read", "daemon.manage", "access.manage"],
        passwordConfigured: true,
        passwordManagedByEnv: false,
        localCredentialAuth: true,
        features: {
          webPush: true,
          daemonPasswordManagement: true,
          daemonAccounts: true,
        },
      }),
    );
    expect(store.getState().sessions.srv_pw?.serverInfo).toMatchObject({
      serverId: "srv_pw",
      passwordConfigured: true,
      passwordManagedByEnv: false,
      localCredentialAuth: true,
      permissions: ["daemon.read", "daemon.manage", "access.manage"],
      features: {
        webPush: true,
        daemonPasswordManagement: true,
        daemonAccounts: true,
      },
    });

    store.getState().updateSessionServerInfo(
      "srv_pw",
      daemonServerInfoFromPayload({
        status: "server_info",
        serverId: "srv_pw",
        hostname: "host",
        version: "0.37.1",
        permissions: ["daemon.read", "daemon.manage", "access.manage"],
        passwordConfigured: false,
        passwordManagedByEnv: false,
        localCredentialAuth: true,
        features: {
          webPush: true,
          daemonPasswordManagement: true,
          daemonAccounts: true,
        },
      }),
    );
    expect(store.getState().sessions.srv_pw?.serverInfo?.passwordConfigured).toBe(false);
    store.getState().clearSession("srv_pw");
  });
});
