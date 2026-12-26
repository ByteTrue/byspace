import type { DaemonConnection, HostClient, McpClient } from "@/daemon/daemon-connection";
import type { QueryClient } from "@tanstack/react-query";

export type PushConnection = Pick<
  DaemonConnection,
  "isConnected" | "registerPushToken" | "unregisterPushToken"
> & {
  host: Pick<HostClient, "subscribeConnectionStatus">;
  mcp: Pick<McpClient, "getLastServerInfoMessage">;
};

/**
 * Message the service worker posts to an open window when a Web Push notification
 * is clicked. Must stay in sync with `web/public/sw.js`.
 */
export const SERVICE_WORKER_NOTIFICATION_CLICK_MESSAGE = "byspace:notification-click";

export interface StartPushNotificationsInput {
  connection: PushConnection;
  serverId: string;
  queryClient: QueryClient;
}

export interface RevokePushNotificationsInput {
  connection: PushConnection | null;
  serverId: string;
}
