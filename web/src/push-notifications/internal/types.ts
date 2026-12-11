import type { DaemonConnection } from "@/daemon/daemon-connection";

/**
 * Message the service worker posts to an open window when a Web Push notification
 * is clicked. Must stay in sync with `archive/expo-app:packages/app/public/sw.js`.
 */
export const SERVICE_WORKER_NOTIFICATION_CLICK_MESSAGE = "byspace:notification-click";

export interface StartPushNotificationsInput {
  connection: DaemonConnection;
  serverId: string;
}

export interface RevokePushNotificationsInput {
  connection: DaemonConnection | null;
  serverId: string;
}
