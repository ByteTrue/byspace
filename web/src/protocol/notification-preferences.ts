import { z } from "zod";

export const NotificationPreferencesSchema = z.object({
  enabled: z.boolean(),
  hidePreviews: z.boolean(),
  events: z.object({
    agentPermission: z.boolean(),
    agentError: z.boolean(),
    agentFinished: z.boolean(),
    terminalNeedsInput: z.boolean(),
    terminalFinished: z.boolean(),
  }),
});

import type { NotificationPreferences } from "./generated/domains/daemon-messages.gen.js";
export type { NotificationPreferences };

export type NotificationEvent = keyof NotificationPreferences["events"];

export const DEFAULT_NOTIFICATION_PREFERENCES: NotificationPreferences = {
  enabled: true,
  hidePreviews: false,
  events: {
    agentPermission: true,
    agentError: true,
    agentFinished: false,
    terminalNeedsInput: true,
    terminalFinished: false,
  },
};

export function shouldDeliverNotification(
  preferences: NotificationPreferences,
  event: NotificationEvent,
): boolean {
  return preferences.enabled && preferences.events[event];
}
