import type { Href } from "@/platform/navigation";
import { buildHostAgentDetailRoute, buildHostRootRoute } from "@/utils/host-routes";

type NotificationData = Record<string, unknown> | null | undefined;
type NotificationRoute = Extract<Href, string>;

function readNonEmptyString(data: NotificationData, key: string): string | null {
  const value = data?.[key];
  if (typeof value !== "string") {
    return null;
  }
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

export function resolveNotificationTarget(data: NotificationData): {
  serverId: string | null;
  agentId: string | null;
  workspaceId: string | null;
  terminalId: string | null;
} {
  return {
    serverId: readNonEmptyString(data, "serverId"),
    agentId: readNonEmptyString(data, "agentId"),
    workspaceId: readNonEmptyString(data, "workspaceId"),
    terminalId: readNonEmptyString(data, "terminalId"),
  };
}

export function notificationLaunchRoute(hash: string): NotificationRoute | null {
  const prefix = "#notification=";
  if (!hash.startsWith(prefix)) return null;
  return buildNotificationRoute(Object.fromEntries(new URLSearchParams(hash.slice(prefix.length))));
}

export function buildNotificationRoute(data: NotificationData): NotificationRoute {
  const { serverId, agentId, terminalId } = resolveNotificationTarget(data);
  if (serverId && agentId) {
    return buildHostAgentDetailRoute(serverId, agentId);
  }
  if (serverId && terminalId) {
    return `${buildHostRootRoute(serverId)}/terminal/${encodeURIComponent(terminalId)}`;
  }
  if (serverId) {
    return buildHostRootRoute(serverId);
  }
  return "/" as const;
}
