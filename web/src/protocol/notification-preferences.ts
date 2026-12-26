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

export type NotificationPreferences = z.infer<typeof NotificationPreferencesSchema>;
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
