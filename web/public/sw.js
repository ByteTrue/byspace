/* oxlint-disable unicorn/require-post-message-target-origin -- All messages use Client or MessagePort, not Window. */
/* Push delivery only: no fetch handler or offline shell cache. Each /push/<host>/
 * registration owns its PushManager, durable policy, and delivery cursor. */
const NOTIFICATION_ICON = "/pwa-icon-192.png";
const CLICK_MESSAGE_TYPE = "byspace:notification-click";
const scopeKey = self.registration.scope;
let delivery = Promise.resolve();
let database;

self.addEventListener("install", (event) => event.waitUntil(self.skipWaiting()));
self.addEventListener("push", (event) => {
  event.waitUntil(enqueueDelivery(readPayload(event), false));
});
self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  event.waitUntil(openFromNotification(event.notification.data));
});
self.addEventListener("message", (event) => {
  const message = event.data;
  if (!message || typeof message !== "object") return;
  let work;
  if (message.type === "byspace:push-policy") {
    work = updateRecord((record) => {
      record.policy = message.policy;
      return true;
    });
  } else if (
    message.type === "byspace:notification-policy" ||
    message.type === "byspace:live-policy"
  ) {
    work = updateRecord((record) => {
      const pushEnabled = record.policy?.pushEnabled ?? false;
      // A delayed live display must not overwrite a newer durable push policy.
      if (message.type === "byspace:live-policy" && pushEnabled) return true;
      record.policy = { ...message.policy, pushEnabled };
      return true;
    });
  } else if (message.type === "byspace:push-disable") {
    work = updateRecord((record) => {
      if (record.policy) record.policy.pushEnabled = false;
      return true;
    });
  } else if (message.type === "byspace:notification-show") {
    work = enqueueDelivery(message.payload, true);
  } else return;
  event.waitUntil(
    work.then(
      (result) => event.ports[0]?.postMessage({ result }),
      () => event.ports[0]?.postMessage({ error: "Notification worker operation failed" }),
    ),
  );
});

function openDatabase() {
  database ??= new Promise((resolve, reject) => {
    const request = indexedDB.open("byspace-push", 1);
    request.onupgradeneeded = () => request.result.createObjectStore("hosts");
    request.onsuccess = () => resolve(request.result);
    request.addEventListener("error", () => reject(request.error));
  });
  return database;
}

async function updateRecord(update) {
  const db = await openDatabase();
  return new Promise((resolve, reject) => {
    const transaction = db.transaction("hosts", "readwrite");
    const store = transaction.objectStore("hosts");
    const request = store.get(scopeKey);
    let result;
    request.onsuccess = () => {
      const record = request.result ?? { policy: null, notified: {} };
      result = update(record);
      store.put(record, scopeKey);
    };
    transaction.oncomplete = () => resolve(result);
    transaction.addEventListener("error", () => reject(transaction.error));
    transaction.addEventListener("abort", () => reject(transaction.error));
  });
}

function enqueueDelivery(payload, live) {
  const job = delivery.then(() => showNotification(payload, live));
  delivery = job.catch(() => undefined);
  return job;
}

function readPayload(event) {
  try {
    return event.data?.json();
  } catch {
    return null;
  }
}

function targetEvent(payload) {
  if (!payload || typeof payload !== "object") return null;
  const { serverId, agentId, terminalId, reason, timestamp } = payload;
  if (typeof serverId !== "string" || !serverId) return null;
  if (new URL(`/push/${encodeURIComponent(serverId)}/`, self.location.origin).href !== scopeKey)
    return null;
  if (typeof timestamp !== "string" || !Number.isFinite(Date.parse(timestamp))) return null;
  const agent = typeof agentId === "string" && agentId.length > 0;
  const terminal = typeof terminalId === "string" && terminalId.length > 0;
  if (agent === terminal) return null;
  const event = agent
    ? { permission: "agentPermission", error: "agentError", finished: "agentFinished" }[reason]
    : { needs_input: "terminalNeedsInput", finished: "terminalFinished" }[reason];
  if (!event) return null;
  const entity = agent ? `agent:${agentId}` : `terminal:${terminalId}`;
  return { event, key: `${entity}:${reason}`, tag: `${serverId}:${entity}` };
}

function canDeliver(policy, payload, target, live) {
  if (!policy || policy.serverId !== payload.serverId) return false;
  if (!live && !policy.pushEnabled) return false;
  return policy.preferences?.enabled && policy.preferences.events?.[target.event];
}

async function showNotification(payload, live) {
  const target = targetEvent(payload);
  if (!target) return false;
  let policy = await updateRecord((record) => {
    const previous = record.notified[target.key];
    const timestamp = Date.parse(payload.timestamp);
    if (previous !== undefined && previous >= timestamp) return null;
    delete record.notified[target.key];
    record.notified[target.key] = timestamp;
    const keys = Object.keys(record.notified);
    if (keys.length > 512) delete record.notified[keys[0]];
    return record.policy;
  });
  if (!canDeliver(policy, payload, target, live)) return false;
  if (await targetIsFocused(payload)) return false;
  // Focus checks cross a process boundary. Re-read privacy/opt-out after the wait.
  policy = await updateRecord((record) => record.policy);
  if (!canDeliver(policy, payload, target, live)) return false;
  const preferences = policy.preferences;
  let title = typeof payload.title === "string" ? payload.title : "BySpace";
  let body = typeof payload.body === "string" ? payload.body : "";
  if (preferences.hidePreviews) {
    title = "BySpace";
    body =
      policy.locale === "zh-CN" ? "打开 BySpace 查看更新。" : "Open BySpace to view the update.";
  }
  const { serverId, agentId, terminalId, reason, timestamp } = payload;
  const data = { serverId, reason, timestamp };
  if (agentId) data.agentId = agentId;
  if (terminalId) data.terminalId = terminalId;
  try {
    // The display API enforces browser permission; incoming activity never prompts.
    await self.registration.showNotification(title, {
      body,
      data,
      icon: NOTIFICATION_ICON,
      tag: target.tag,
      renotify: true,
    });
    return true;
  } catch (error) {
    if (error.name === "NotAllowedError" || error.name === "TypeError") return false;
    throw error;
  }
}

async function targetIsFocused(payload) {
  const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
  const focused = windows.filter(
    (client) => client.focused && client.visibilityState === "visible",
  );
  const answers = await Promise.all(focused.map((client) => askIfFocused(client, payload)));
  return answers.some(Boolean);
}

async function askIfFocused(client, payload) {
  const channel = new MessageChannel();
  let timer;
  try {
    const answer = new Promise((resolve) => {
      channel.port1.addEventListener("message", (event) => resolve(event.data?.suppress === true), {
        once: true,
      });
      channel.port1.start();
      client.postMessage({ type: "byspace:notification-check", data: payload }, [channel.port2]);
    });
    const timeout = new Promise((resolve) => {
      timer = setTimeout(() => resolve(false), 300);
    });
    return await Promise.race([answer, timeout]);
  } catch {
    return false; // The window may have closed since matchAll.
  } finally {
    clearTimeout(timer);
    channel.port1.close();
    channel.port2.close();
  }
}

function launchUrl(data) {
  if (typeof data?.serverId !== "string" || !data.serverId.trim()) return "/";
  const params = new URLSearchParams();
  for (const key of ["serverId", "agentId", "terminalId"]) {
    if (typeof data[key] === "string" && data[key].trim()) params.set(key, data[key]);
  }
  return "/#notification=" + params.toString();
}

async function openFromNotification(data) {
  const clientList = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
  for (const client of clientList) {
    if (client.frameType === "nested" || !("focus" in client)) continue;
    try {
      await client.focus();
      // oxlint-disable-next-line unicorn/require-post-message-target-origin
      client.postMessage({ type: CLICK_MESSAGE_TYPE, data: data ?? {} });
      return;
    } catch {
      // A window may close between matchAll and focus. Try the next one.
    }
  }
  if (self.clients.openWindow) await self.clients.openWindow(launchUrl(data));
}
