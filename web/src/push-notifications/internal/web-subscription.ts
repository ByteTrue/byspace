import {
  activeWorker,
  getHostPushRegistration,
  postWorkerMessage,
  registrationScope,
} from "./worker";
import { loadAppSettingsFromStorage } from "@/hooks/use-settings";
import { APP_SETTINGS_QUERY_KEY, type AppSettings } from "@/hooks/use-settings/storage";
import { resolveSupportedLocale } from "@/i18n/locales";
import type {
  RevokePushNotificationsInput,
  StartPushNotificationsInput,
  PushConnection,
} from "./types";

const SERVICE_WORKER_URL = "/sw.js";
// The daemon lease is 48 hours. Renew while open, and on reconnect/resume too.
const RENEW_INTERVAL_MS = 12 * 60 * 60 * 1000;

type HostChoice = "enabled" | "disabled";
export type WebPushState =
  | "unsupported"
  | "unavailable"
  | "denied"
  | "prompt"
  | "enabled"
  | "error";

interface HostOperations {
  intent: number;
  revision: number;
  tail: Promise<unknown>;
  error: boolean;
  listeners: Set<() => void>;
}
const hosts = new Map<string, HostOperations>();

function operations(serverId: string): HostOperations {
  let host = hosts.get(serverId);
  if (!host) {
    host = { intent: 0, revision: 0, tail: Promise.resolve(), error: false, listeners: new Set() };
    hosts.set(serverId, host);
  }
  return host;
}

function notify(host: HostOperations): void {
  for (const listener of host.listeners) listener();
}

export function subscribeWebPushState(serverId: string, listener: () => void): () => void {
  const host = operations(serverId);
  host.listeners.add(listener);
  return () => {
    host.listeners.delete(listener);
  };
}

function choiceKey(serverId: string): string {
  return `byspace:web-push:${serverId}`;
}

function readChoice(serverId: string): HostChoice | null {
  const value = window.localStorage.getItem(choiceKey(serverId));
  return value === "enabled" || value === "disabled" ? value : null;
}

function writeChoice(serverId: string, choice: HostChoice): void {
  window.localStorage.setItem(choiceKey(serverId), choice);
}

export function isWebPushSupported(): boolean {
  return (
    typeof navigator !== "undefined" &&
    "serviceWorker" in navigator &&
    typeof window !== "undefined" &&
    "PushManager" in window &&
    "Notification" in window
  );
}

function readVapidPublicKey(connection: PushConnection | null): string | null {
  const info = connection?.getLastServerInfoMessage();
  if (info?.features?.webPush !== true) return null;
  return info.webPushPublicKey?.trim() || null;
}

function readSettings(input: StartPushNotificationsInput): Promise<AppSettings> {
  return input.queryClient.ensureQueryData({
    queryKey: APP_SETTINGS_QUERY_KEY,
    queryFn: () => loadAppSettingsFromStorage(),
    staleTime: Infinity,
  });
}

export async function getWebPushState(
  connection: PushConnection | null,
  serverId: string,
): Promise<WebPushState> {
  if (!isWebPushSupported()) return "unsupported";
  if (!readVapidPublicKey(connection)) return "unavailable";
  if (Notification.permission === "denied") return "denied";
  if (readChoice(serverId) === "disabled") return "prompt";
  if (operations(serverId).error) return "error";
  if (Notification.permission !== "granted") return "prompt";
  const registration = await getHostPushRegistration(serverId);
  const subscription = await registration?.pushManager.getSubscription();
  return subscription ? "enabled" : "prompt";
}

// Operations for a host are serialized across the session owner and settings UI.
// Changing intent immediately invalidates an in-flight enable/renewal.
function enqueue<T>(serverId: string, run: (current: () => boolean) => Promise<T>): Promise<T> {
  const host = operations(serverId);
  const revision = ++host.revision;
  const job = host.tail.then(() => run(() => host.revision === revision));
  host.tail = job.catch(() => undefined);
  return job;
}

export async function enableWebPush(input: StartPushNotificationsInput): Promise<WebPushState> {
  if (!isWebPushSupported()) return "unsupported";
  if (!readVapidPublicKey(input.connection)) return "unavailable";
  const host = operations(input.serverId);
  const intent = ++host.intent;
  if (Notification.permission === "default") await Notification.requestPermission();
  if (host.intent !== intent) return getWebPushState(input.connection, input.serverId);
  if (Notification.permission !== "granted")
    return getWebPushState(input.connection, input.serverId);
  writeChoice(input.serverId, "enabled");
  await enqueue(input.serverId, (current) => reconcile(input, current));
  return getWebPushState(input.connection, input.serverId);
}

export function startWebSubscription(input: StartPushNotificationsInput): () => void {
  if (!isWebPushSupported()) return () => undefined;
  let stopped = false;
  const host = operations(input.serverId);
  let policyKey = "";
  const sync = () => {
    if (stopped) return;
    void enqueue(input.serverId, (current) => reconcile(input, () => !stopped && current())).catch(
      (error) => console.warn("[WebPush] Reconciliation failed", error),
    );
  };
  const unsubscribeStatus = input.connection.subscribeConnectionStatus((state) => {
    if (state.status === "connected") sync();
  });
  const unsubscribeSettings = input.queryClient.getQueryCache().subscribe(() => {
    const settings = input.queryClient.getQueryData<AppSettings>(APP_SETTINGS_QUERY_KEY);
    if (!settings) return;
    const key = JSON.stringify([settings.notifications, settings.language]);
    if (key === policyKey) return;
    policyKey = key;
    sync();
  });
  const onStorage = (event: StorageEvent) => {
    if (event.key === choiceKey(input.serverId)) {
      ++host.intent;
      sync();
    }
  };
  window.addEventListener("focus", sync);
  window.addEventListener("storage", onStorage);
  let permission: PermissionStatus | undefined;
  void navigator.permissions
    ?.query({ name: "notifications" })
    .then((status) => {
      if (stopped) return undefined;
      permission = status;
      status.addEventListener("change", sync);
      return undefined;
    })
    .catch(() => undefined);
  const interval = setInterval(sync, RENEW_INTERVAL_MS);
  sync();
  return () => {
    stopped = true;
    ++host.revision;
    unsubscribeStatus();
    unsubscribeSettings();
    window.removeEventListener("focus", sync);
    window.removeEventListener("storage", onStorage);
    permission?.removeEventListener("change", sync);
    clearInterval(interval);
  };
}

export async function revokeWebSubscription(input: RevokePushNotificationsInput): Promise<void> {
  if (!isWebPushSupported()) return;
  // Persist first, even when offline or revocation fails. Reconnect cannot undo it.
  ++operations(input.serverId).intent;
  writeChoice(input.serverId, "disabled");
  await enqueue(input.serverId, async () => {
    const registration = await getHostPushRegistration(input.serverId);
    await removeSubscription(input.connection, registration);
    const host = operations(input.serverId);
    host.error = false;
    notify(host);
  });
}

async function reconcile(
  input: StartPushNotificationsInput,
  current: () => boolean,
): Promise<void> {
  const host = operations(input.serverId);
  let registration: ServiceWorkerRegistration | undefined;
  try {
    // No registration or subscription is created before saved privacy is loaded.
    const settings = await readSettings(input);
    if (!current()) return;
    registration = await getHostPushRegistration(input.serverId);
    const locale = resolveSupportedLocale(settings.language, navigator.languages);
    if (registration) {
      // Apply the local veto/redaction even while the daemon is disconnected.
      await postWorkerMessage(registration, {
        type: "byspace:notification-policy",
        policy: { serverId: input.serverId, preferences: settings.notifications, locale },
      });
      await flushRevocation(input.connection, registration);
    }
    const choice = readChoice(input.serverId);
    if (choice === "disabled" || Notification.permission !== "granted") {
      await removeSubscription(input.connection, registration);
      return;
    }
    const existing = await registration?.pushManager.getSubscription();
    if (!choice && !existing) return;
    if (!current() || !input.connection.isConnected) return;
    const publicKey = readVapidPublicKey(input.connection);
    if (!publicKey) return;
    // A pre-existing subscription is a prior explicit opt-in, not permission alone.
    if (!choice) writeChoice(input.serverId, "enabled");
    const applicationServerKey = decodeBase64Url(publicKey);
    if (!applicationServerKey) throw new Error("Invalid Web Push application key");
    registration = await navigator.serviceWorker.register(SERVICE_WORKER_URL, {
      scope: registrationScope(input.serverId),
    });
    await activeWorker(registration);
    if (!current()) return;
    const subscription = await prepareSubscription(
      input.connection,
      registration,
      applicationServerKey,
      current,
    );
    if (!subscription) return;
    const token = serializeSubscription(subscription);
    if (!token) throw new Error("Incomplete Web Push subscription");
    if (!current()) {
      await removeSubscription(input.connection, registration);
      return;
    }
    await postWorkerMessage(registration, {
      type: "byspace:push-policy",
      policy: {
        serverId: input.serverId,
        pushEnabled: true,
        preferences: settings.notifications,
        locale,
      },
    });
    if (!current()) {
      await removeSubscription(input.connection, registration);
      return;
    }
    await input.connection.registerPushToken(token, settings.notifications, locale);
    if (!current()) {
      await removeSubscription(input.connection, registration);
      return;
    }
    host.error = false;
  } catch (error) {
    // A failed update must not leave an older, less-private policy delivering.
    host.error = true;
    await removeSubscription(input.connection, registration).catch((cleanupError) => {
      console.warn("[WebPush] Failed to remove unconfirmed subscription", cleanupError);
    });
    throw error;
  } finally {
    notify(host);
  }
}

async function prepareSubscription(
  connection: PushConnection,
  registration: ServiceWorkerRegistration,
  applicationServerKey: Uint8Array<ArrayBuffer>,
  current: () => boolean,
): Promise<PushSubscription | null> {
  let subscription = await registration.pushManager.getSubscription();
  if (subscription && hasDifferentApplicationServerKey(subscription, applicationServerKey)) {
    await removeSubscription(connection, registration);
    subscription = null;
  }
  if (!current()) return null;
  return (
    subscription ??
    registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey })
  );
}

function revocationKey(registration: ServiceWorkerRegistration): string {
  return `byspace:web-push-revocation:${registration.scope}`;
}

async function flushRevocation(
  connection: PushConnection | null,
  registration: ServiceWorkerRegistration,
): Promise<void> {
  const key = revocationKey(registration);
  const token = window.localStorage.getItem(key);
  if (!token || !connection?.isConnected) return;
  await connection.unregisterPushToken(token);
  window.localStorage.removeItem(key);
}

async function removeSubscription(
  connection: PushConnection | null,
  registration: ServiceWorkerRegistration | undefined,
): Promise<void> {
  if (!registration) return;
  // Persist a local veto before contacting the daemon, including offline opt-outs.
  let workerError: unknown;
  try {
    await postWorkerMessage(registration, { type: "byspace:push-disable" });
  } catch (error) {
    workerError = error;
  }
  const subscription = await registration.pushManager.getSubscription();
  if (!subscription) {
    await flushRevocation(connection, registration);
    if (workerError) throw workerError;
    return;
  }
  const token = serializeSubscription(subscription);
  if (token) window.localStorage.setItem(revocationKey(registration), token);
  // Stop local delivery even if the daemon is unreachable. Keep the registration:
  // its worker also owns click handling for already displayed notifications.
  const removed = await subscription.unsubscribe();
  await flushRevocation(connection, registration);
  if (!removed) throw new Error("Could not remove Web Push subscription");
  if (workerError) throw workerError;
}

function hasDifferentApplicationServerKey(
  subscription: PushSubscription,
  expected: Uint8Array<ArrayBuffer>,
): boolean {
  const current = subscription.options.applicationServerKey;
  if (!current) return false;
  const bytes = new Uint8Array(current);
  return (
    bytes.length !== expected.length || bytes.some((value, index) => value !== expected[index])
  );
}

function serializeSubscription(subscription: PushSubscription): string | null {
  const { endpoint, keys } = subscription.toJSON();
  if (!endpoint || !keys?.p256dh || !keys.auth) return null;
  return JSON.stringify({ endpoint, keys: { p256dh: keys.p256dh, auth: keys.auth } });
}

function decodeBase64Url(value: string): Uint8Array<ArrayBuffer> | null {
  const base64 = value.replace(/-/g, "+").replace(/_/g, "/");
  const padded = base64.padEnd(base64.length + ((4 - (base64.length % 4)) % 4), "=");
  try {
    const binary = atob(padded);
    const bytes = new Uint8Array(new ArrayBuffer(binary.length));
    for (let index = 0; index < binary.length; index += 1) bytes[index] = binary.charCodeAt(index);
    return bytes;
  } catch {
    return null;
  }
}
