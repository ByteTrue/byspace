import notificationIcon from "@/assets/images/notification-icon.png";
import { buildNotificationRoute, resolveNotificationTarget } from "../app/notification-routing";

export interface OsNotificationPayload {
  title: string;
  body?: string;
  data?: Record<string, unknown>;
}

export interface WebNotificationClickDetail {
  data?: Record<string, unknown>;
}

interface WebNotificationInstance {
  close: () => void;
  addEventListener: (type: "click", listener: (event: Event) => void) => void;
}

export const WEB_NOTIFICATION_CLICK_EVENT = "byspace:web-notification-click";

export type BrowserNotificationPermission = NotificationPermission | "unsupported";

export function getNotificationPermission(): BrowserNotificationPermission {
  return typeof Notification === "undefined" ? "unsupported" : Notification.permission;
}

export async function requestNotificationPermission(): Promise<BrowserNotificationPermission> {
  if (typeof Notification === "undefined") return "unsupported";
  return Notification.requestPermission();
}

function hasNotificationClickTarget(data: Record<string, unknown> | undefined): boolean {
  const target = resolveNotificationTarget(data);
  return (
    target.serverId !== null ||
    target.agentId !== null ||
    target.terminalId !== null ||
    target.workspaceId !== null
  );
}

function getWebNotificationIconUrl(): string {
  return notificationIcon;
}

function dispatchWebNotificationClick(detail: WebNotificationClickDetail): boolean {
  const dispatch = (globalThis as { dispatchEvent?: (event: Event) => boolean }).dispatchEvent;
  const CustomEventConstructor = (globalThis as { CustomEvent?: typeof CustomEvent }).CustomEvent;

  if (typeof dispatch !== "function" || !CustomEventConstructor) {
    return false;
  }

  const event = new CustomEventConstructor<WebNotificationClickDetail>(
    WEB_NOTIFICATION_CLICK_EVENT,
    {
      detail,
      cancelable: true,
    },
  );
  return !dispatch(event);
}

function fallbackNavigateToNotificationTarget(data: Record<string, unknown> | undefined): void {
  const route = buildNotificationRoute(data);
  const location = (globalThis as { location?: { assign?: (url: string) => void; href?: string } })
    .location;
  if (!location) {
    return;
  }
  if (typeof location.assign === "function") {
    location.assign(route);
    return;
  }
  if (typeof location.href === "string") {
    location.href = route;
  }
}

function attachWebClickHandler(
  notification: WebNotificationInstance,
  data: Record<string, unknown> | undefined,
): void {
  notification.addEventListener("click", () => {
    notification.close();
    globalThis.focus?.();
    const handledByApp = dispatchWebNotificationClick({ data });
    if (!handledByApp) {
      fallbackNavigateToNotificationTarget(data);
    }
  });
}

export async function sendOsNotification(payload: OsNotificationPayload): Promise<boolean> {
  // Incoming activity must never prompt. Authorization belongs to a settings user gesture.
  if (getNotificationPermission() !== "granted") return false;
  const target = resolveNotificationTarget(payload.data);
  const entity = target.agentId ? `agent:${target.agentId}` : `terminal:${target.terminalId}`;
  const tag = target.serverId ? `${target.serverId}:${entity}` : undefined;
  const options: NotificationOptions = {
    body: payload.body,
    data: payload.data,
    icon: getWebNotificationIconUrl(),
    tag,
  };
  try {
    const serviceWorker = typeof navigator === "undefined" ? undefined : navigator.serviceWorker;
    const registration = await serviceWorker?.getRegistration();
    if (registration?.active) {
      await registration.showNotification(payload.title, options);
      return true;
    }
    const notification = new Notification(payload.title, options);
    if (hasNotificationClickTarget(payload.data)) {
      attachWebClickHandler(notification, payload.data);
    }
    return true;
  } catch (error) {
    if (error instanceof TypeError || error instanceof DOMException) return false;
    throw error;
  }
}
