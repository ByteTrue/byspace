import { NotificationOperationError, notificationOperation } from "../errors";
import type { NotificationPreferences } from "@/protocol/notification-preferences";
import type { SupportedLocale } from "@/i18n/locales";

export interface WorkerPolicy {
  serverId: string;
  pushEnabled: boolean;
  preferences: NotificationPreferences;
  locale: SupportedLocale;
}

export type WorkerMessage =
  | { type: "byspace:push-policy"; policy: WorkerPolicy }
  | {
      type: "byspace:notification-policy" | "byspace:live-policy";
      policy: Omit<WorkerPolicy, "pushEnabled">;
    }
  | { type: "byspace:push-disable" }
  | { type: "byspace:notification-show"; payload: Record<string, unknown> };

export function registrationScope(serverId: string): string {
  return `/push/${encodeURIComponent(serverId)}/`;
}

export async function getHostPushRegistration(
  serverId: string,
): Promise<ServiceWorkerRegistration | undefined> {
  const scope = new URL(registrationScope(serverId), window.location.href).href;
  const registration = await notificationOperation("worker-lookup", () =>
    navigator.serviceWorker.getRegistration(scope),
  );
  if (registration?.scope !== scope) return undefined;
  const worker = registration.installing ?? registration.waiting ?? registration.active;
  const script = new URL("/sw.js", window.location.href).href;
  return worker?.scriptURL === script ? registration : undefined;
}

export async function ensureHostPushWorker(serverId: string): Promise<ServiceWorkerRegistration> {
  const registration = await notificationOperation("worker-register", () =>
    navigator.serviceWorker.register("/sw.js", {
      scope: registrationScope(serverId),
    }),
  );
  await updateHostPushWorker(registration);
  return registration;
}

export async function updateHostPushWorker(registration: ServiceWorkerRegistration): Promise<void> {
  // Existing registrations can still run a pre-policy worker. Force its update
  // before sending any message whose acknowledgement gates a subscription.
  // update() rejects while a new registration is still installing.
  await activeWorker(registration);
  await notificationOperation("worker-update", () => registration.update());
  await activeWorker(registration);
}

export async function activeWorker(
  registration: ServiceWorkerRegistration,
): Promise<ServiceWorker> {
  const worker = registration.installing ?? registration.waiting ?? registration.active;
  if (!worker) throw new NotificationOperationError("worker-unavailable");
  if (worker.state === "activated") return worker;
  return new Promise((resolve, reject) => {
    const finish = () => {
      if (worker.state !== "activated" && worker.state !== "redundant") return;
      clearTimeout(timer);
      worker.removeEventListener("statechange", finish);
      if (worker.state === "activated") resolve(worker);
      else reject(new NotificationOperationError("worker-activation"));
    };
    const timer = setTimeout(() => {
      worker.removeEventListener("statechange", finish);
      reject(new NotificationOperationError("worker-activation-timeout"));
    }, 10_000);
    worker.addEventListener("statechange", finish);
    finish();
  });
}

export async function postWorkerMessage(
  registration: ServiceWorkerRegistration,
  message: WorkerMessage,
): Promise<boolean> {
  const worker = await activeWorker(registration);
  return new Promise((resolve, reject) => {
    const channel = new MessageChannel();
    const close = () => {
      clearTimeout(timeout);
      channel.port1.close();
      channel.port2.close();
    };
    const timeout = setTimeout(() => {
      close();
      reject(new NotificationOperationError("worker-acknowledgement-timeout"));
    }, 5_000);
    channel.port1.addEventListener(
      "message",
      (event: MessageEvent<unknown>) => {
        close();
        const reply = event.data;
        if (typeof reply !== "object" || reply === null) {
          reject(new NotificationOperationError("worker-response"));
          return;
        }
        const error = Reflect.get(reply, "error");
        if (typeof error === "string")
          reject(new NotificationOperationError("worker-response", new Error(error)));
        else resolve(Reflect.get(reply, "result") === true);
      },
      { once: true },
    );
    channel.port1.start();
    try {
      // oxlint-disable-next-line unicorn/require-post-message-target-origin
      worker.postMessage(message, [channel.port2]);
    } catch (error) {
      close();
      reject(new NotificationOperationError("worker-message", error));
    }
  });
}
