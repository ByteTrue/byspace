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

// Storage accepts partial/corrupt preferences without discarding valid neighboring choices.
const StoredNotificationPreferencesSchema = z
  .object({
    enabled: z.boolean().catch(true),
    hidePreviews: z.boolean().catch(false),
    events: z
      .object({
        agentPermission: z.boolean().catch(true),
        agentError: z.boolean().catch(true),
        agentFinished: z.boolean().catch(false),
        terminalNeedsInput: z.boolean().catch(true),
        terminalFinished: z.boolean().catch(false),
      })
      .catch(DEFAULT_NOTIFICATION_PREFERENCES.events),
  })
  .catch(DEFAULT_NOTIFICATION_PREFERENCES);

export function normalizeNotificationPreferences(value: unknown): NotificationPreferences {
  return StoredNotificationPreferencesSchema.parse(value);
}

export function shouldDeliverNotification(
  preferences: NotificationPreferences,
  event: NotificationEvent,
): boolean {
  return preferences.enabled && preferences.events[event];
}
