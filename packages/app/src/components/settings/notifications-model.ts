import {
  normalizeNotificationPreferences,
  type NotificationPreferences,
} from "@getpaseo/protocol/notification-preferences";
import type { HostFeatureName, HostFeatureSessionState } from "@/runtime/host-features";

export type NotificationEventKey = keyof NotificationPreferences["events"];

export function setNotificationEventEnabled(
  preferences: NotificationPreferences,
  eventKey: NotificationEventKey,
  enabled: boolean,
): NotificationPreferences {
  return normalizeNotificationPreferences({
    ...preferences,
    events: {
      ...preferences.events,
      [eventKey]: enabled,
    },
  });
}

export function setNotificationHidePreviews(
  preferences: NotificationPreferences,
  hidePreviews: boolean,
): NotificationPreferences {
  return normalizeNotificationPreferences({
    ...preferences,
    hidePreviews,
  });
}

function hasConnectedHostMissingFeature(
  hosts: readonly { serverId: string }[],
  sessions: HostFeatureSessionState["sessions"],
  feature: HostFeatureName,
): boolean {
  for (const host of hosts) {
    const serverInfo = sessions[host.serverId]?.serverInfo;
    if (!serverInfo) {
      continue;
    }
    if (serverInfo.features?.[feature] !== true) {
      return true;
    }
  }
  return false;
}

export function hasConnectedHostMissingPushPreferences(
  hosts: readonly { serverId: string }[],
  sessions: HostFeatureSessionState["sessions"],
): boolean {
  // COMPAT(pushNotificationPreferences): added in v0.18.0, remove gate after 2027-06-01.
  return hasConnectedHostMissingFeature(hosts, sessions, "pushNotificationPreferences");
}

export function hasConnectedHostMissingPushHidePreviews(
  hosts: readonly { serverId: string }[],
  sessions: HostFeatureSessionState["sessions"],
): boolean {
  // COMPAT(pushNotificationHidePreviews): added in v0.22.0, remove gate after 2027-06-18.
  return hasConnectedHostMissingFeature(hosts, sessions, "pushNotificationHidePreviews");
}
