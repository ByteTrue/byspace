import { DEFAULT_NOTIFICATION_PREFERENCES } from "@getpaseo/protocol/notification-preferences";
import { describe, expect, it } from "vitest";
import {
  hasConnectedHostMissingPushHidePreviews,
  hasConnectedHostMissingPushPreferences,
  setNotificationEventEnabled,
  setNotificationHidePreviews,
} from "./notifications-model";

describe("notifications settings model", () => {
  it("updates individual built-in event switches without mutating other preferences", () => {
    const next = setNotificationEventEnabled(
      DEFAULT_NOTIFICATION_PREFERENCES,
      "agentFinished",
      true,
    );
    expect(next.events.agentFinished).toBe(true);
    expect(next.events.agentPermission).toBe(true);
    expect(next.events.agentError).toBe(true);
    expect(DEFAULT_NOTIFICATION_PREFERENCES.events.agentFinished).toBe(false);
  });

  it("updates hidePreviews without mutating other preferences", () => {
    const next = setNotificationHidePreviews(DEFAULT_NOTIFICATION_PREFERENCES, true);
    expect(next.hidePreviews).toBe(true);
    expect(next.enabled).toBe(true);
    expect(DEFAULT_NOTIFICATION_PREFERENCES.hidePreviews).toBe(false);

    const restored = setNotificationHidePreviews(next, false);
    expect(restored.hidePreviews).toBe(false);
  });

  it("detects when any connected host with serverInfo lacks pushNotificationPreferences", () => {
    const hosts = [{ serverId: "srv-new" }, { serverId: "srv-old" }];

    expect(
      hasConnectedHostMissingPushPreferences(hosts, {
        "srv-new": {
          serverInfo: {
            serverId: "srv-new",
            hostname: "new-host",
            version: "0.18.0",
            machineKind: null,
            capabilities: undefined,
            features: { pushNotificationPreferences: true },
          },
        },
        "srv-old": {
          serverInfo: {
            serverId: "srv-old",
            hostname: "old-host",
            version: "0.17.0",
            machineKind: null,
            capabilities: undefined,
            features: {},
          },
        },
      }),
    ).toBe(true);

    expect(
      hasConnectedHostMissingPushPreferences([{ serverId: "srv-new" }], {
        "srv-new": {
          serverInfo: {
            serverId: "srv-new",
            hostname: "new-host",
            version: "0.18.0",
            machineKind: null,
            capabilities: undefined,
            features: { pushNotificationPreferences: true },
          },
        },
      }),
    ).toBe(false);
  });

  it.each([
    {
      name: "supports preview hiding",
      features: { pushNotificationHidePreviews: true },
      missing: false,
    },
    {
      name: "supports preferences but not preview hiding",
      features: { pushNotificationPreferences: true },
      missing: true,
    },
    { name: "advertises no push features", features: undefined, missing: true },
  ])("reports a host that $name as missing=$missing", ({ features, missing }) => {
    const sessions = {
      "srv-a": {
        serverInfo: {
          serverId: "srv-a",
          hostname: "host-a",
          version: "0.22.0",
          machineKind: null,
          capabilities: undefined,
          features,
        },
      },
    };

    expect(hasConnectedHostMissingPushHidePreviews([{ serverId: "srv-a" }], sessions)).toBe(
      missing,
    );
  });

  it("ignores hosts that have not reported serverInfo yet", () => {
    expect(hasConnectedHostMissingPushHidePreviews([{ serverId: "srv-a" }], {})).toBe(false);
  });
});
